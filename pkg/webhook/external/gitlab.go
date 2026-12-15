package external

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	xhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/urls"
)

const (
	gitlab = "gitlab"

	gitLabSecretDataKey       = "secret-token"
	gitLabSigningTokenDataKey = "signing-token"

	gitlabTokenHeader = "X-Gitlab-Token" // nolint: gosec
	gitlabEventHeader = "X-Gitlab-Event"

	// GitLab signs webhook requests according to the Standard Webhooks spec:
	// https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md
	gitlabWebhookIDHeader        = "webhook-id"
	gitlabWebhookTimestampHeader = "webhook-timestamp"
	gitlabWebhookSignatureHeader = "webhook-signature"

	gitlabSigningTokenPrefix = "whsec_"
	gitlabSignatureVersion   = "v1"

	// gitlabSignatureTolerance is how far a request's timestamp may be from
	// the current time before the request is rejected as a possible replay.
	// This matches the Standard Webhooks reference implementations.
	gitlabSignatureTolerance = 5 * time.Minute
)

func init() {
	defaultWebhookReceiverRegistry.MustRegister(
		webhookReceiverRegistration{
			Predicate: func(_ context.Context, cfg kargoapi.WebhookReceiverConfig) (bool, error) {
				return cfg.GitLab != nil, nil
			},
			Value: newGitLabWebhookReceiver,
		},
	)
}

// gitlabWebhookReceiver is an implementation of WebhookReceiver that handles
// inbound webhooks from GitLab.
type gitlabWebhookReceiver struct {
	*baseWebhookReceiver
}

// newGitLabWebhookReceiver returns a new instance of gitlabWebhookReceiver.
func newGitLabWebhookReceiver(
	c client.Client,
	project string,
	cfg kargoapi.WebhookReceiverConfig,
) WebhookReceiver {
	return &gitlabWebhookReceiver{
		baseWebhookReceiver: &baseWebhookReceiver{
			client:     c,
			project:    project,
			secretName: cfg.GitLab.SecretRef.Name,
		},
	}
}

// GetDetails implements WebhookReceiver.
func (g *gitlabWebhookReceiver) getReceiverType() string {
	return gitlab
}

// getSecretValues implements WebhookReceiver.
func (g *gitlabWebhookReceiver) getSecretValues(
	secretData map[string][]byte,
) ([]string, error) {
	secretToken, hasSecretToken := secretData[gitLabSecretDataKey]
	signingToken, hasSigningToken := secretData[gitLabSigningTokenDataKey]
	if !hasSecretToken && !hasSigningToken {
		return nil, fmt.Errorf(
			"missing data key %q or %q for GitLab WebhookReceiver",
			gitLabSecretDataKey,
			gitLabSigningTokenDataKey,
		)
	}
	// The secret token comes first so that a Secret with only a secret token
	// produces the same values, and therefore the same URL, as it did before
	// signing tokens were supported.
	var values []string
	if hasSecretToken {
		values = append(values, string(secretToken))
	}
	if hasSigningToken {
		if _, err := decodeGitLabSigningToken(signingToken); err != nil {
			return nil, fmt.Errorf(
				"invalid data key %q for GitLab WebhookReceiver: %w",
				gitLabSigningTokenDataKey,
				err,
			)
		}
		values = append(values, string(signingToken))
	}
	return values, nil
}

// getHandler implements WebhookReceiver.
func (g *gitlabWebhookReceiver) getHandler(requestBody []byte) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		logger := logging.LoggerFromContext(ctx)

		if err := g.authenticate(r, requestBody, time.Now()); err != nil {
			if errors.Is(err, errGitLabUnauthorized) {
				logger.Debug("rejected GitLab webhook request", "reason", err.Error())
				xhttp.WriteErrorJSON(w, xhttp.Error(nil, http.StatusUnauthorized))
				return
			}
			logger.Error(err, "error authenticating GitLab webhook request")
			xhttp.WriteErrorJSON(w, nil)
			return
		}

		eventType := gl.HookEventType(r)
		switch eventType {
		case gl.EventTypeMergeRequest, gl.EventTypePush, gl.EventTypeTagPush:
		default:
			xhttp.WriteErrorJSON(
				w,
				xhttp.Error(
					fmt.Errorf("event type %s is not supported", eventType),
					http.StatusBadRequest,
				),
			)
			return
		}

		logger = logger.WithValues("eventType", eventType)
		ctx = logging.ContextWithLogger(ctx, logger)

		event, err := gl.ParseWebhook(eventType, requestBody)
		if err != nil {
			xhttp.WriteErrorJSON(
				w,
				xhttp.Error(errors.New("invalid request body"), http.StatusBadRequest),
			)
			return
		}

		switch e := event.(type) {
		case *gl.MergeEvent:
			g.handleMergeRequestEvent(ctx, w, e)
		case *gl.PushEvent:
			g.handlePushEvent(ctx, w, e)
		case *gl.TagEvent:
			g.handleTagPushEvent(ctx, w, e)
		}
	})
}

// errGitLabUnauthorized wraps every reason for which a request fails
// authentication, as opposed to errors in the receiver's own configuration.
var errGitLabUnauthorized = errors.New("unauthorized")

// authenticate checks the request against every credential present in the
// receiver's Secret: the secret token, compared with the X-Gitlab-Token header,
// and the signing token, used to verify the webhook-signature header. Which
// checks apply depends only on the Secret, never on the request, so a request
// cannot opt out of either check.
func (g *gitlabWebhookReceiver) authenticate(
	r *http.Request,
	requestBody []byte,
	now time.Time,
) error {
	secretToken, hasSecretToken := g.secretData[gitLabSecretDataKey]
	signingToken, hasSigningToken := g.secretData[gitLabSigningTokenDataKey]
	if !hasSecretToken && !hasSigningToken {
		return fmt.Errorf(
			"missing data key %q or %q for GitLab WebhookReceiver",
			gitLabSecretDataKey,
			gitLabSigningTokenDataKey,
		)
	}
	if hasSecretToken &&
		subtle.ConstantTimeCompare(secretToken, []byte(gl.HookEventToken(r))) != 1 {
		return fmt.Errorf("%w: secret token mismatch", errGitLabUnauthorized)
	}
	if hasSigningToken {
		key, err := decodeGitLabSigningToken(signingToken)
		if err != nil {
			return fmt.Errorf(
				"invalid data key %q for GitLab WebhookReceiver: %w",
				gitLabSigningTokenDataKey,
				err,
			)
		}
		if err = verifyGitLabSignature(key, r.Header, requestBody, now); err != nil {
			return fmt.Errorf("%w: %w", errGitLabUnauthorized, err)
		}
	}
	return nil
}

// decodeGitLabSigningToken returns the HMAC key held by a GitLab signing
// token, which takes the form "whsec_<base64-encoded key>".
func decodeGitLabSigningToken(token []byte) ([]byte, error) {
	encoded := strings.TrimPrefix(string(token), gitlabSigningTokenPrefix)
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("error decoding signing token: %w", err)
	}
	if len(key) == 0 {
		return nil, errors.New("signing token is empty")
	}
	return key, nil
}

// verifyGitLabSignature verifies a request signed according to the Standard
// Webhooks spec. The signed content is "{webhook-id}.{webhook-timestamp}.{body}"
// and the webhook-signature header holds one or more space-separated signatures
// of the form "v1,<base64-encoded HMAC-SHA256>", any of which may match.
func verifyGitLabSignature(
	key []byte,
	header http.Header,
	body []byte,
	now time.Time,
) error {
	id := header.Get(gitlabWebhookIDHeader)
	timestamp := header.Get(gitlabWebhookTimestampHeader)
	signatures := header.Get(gitlabWebhookSignatureHeader)
	if id == "" || timestamp == "" || signatures == "" {
		return errors.New("missing signature headers")
	}

	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errors.New("invalid timestamp")
	}
	if age := now.Sub(time.Unix(seconds, 0)); age > gitlabSignatureTolerance ||
		age < -gitlabSignatureTolerance {
		return errors.New("timestamp outside of tolerance")
	}

	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(id + "." + timestamp + "."))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)

	for _, signature := range strings.Fields(signatures) {
		version, encoded, ok := strings.Cut(signature, ",")
		if !ok || version != gitlabSignatureVersion {
			continue
		}
		decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			continue
		}
		if hmac.Equal(decoded, expected) {
			return nil
		}
	}
	return errors.New("no matching signature")
}

func (g *gitlabWebhookReceiver) handleMergeRequestEvent(
	ctx context.Context,
	w http.ResponseWriter,
	e *gl.MergeEvent,
) {
	action := e.ObjectAttributes.Action
	if action != "close" && action != "merge" {
		xhttp.WriteResponseJSON(w, http.StatusOK, nil)
		return
	}
	prURL := e.ObjectAttributes.URL
	logger := logging.LoggerFromContext(ctx)
	logger = logger.WithValues("prURL", prURL)
	ctx = logging.ContextWithLogger(ctx, logger)
	refreshPromotionsByPrURL(ctx, w, g.client, g.project, prURL)
}

func (g *gitlabWebhookReceiver) handlePushEvent(
	ctx context.Context,
	w http.ResponseWriter,
	e *gl.PushEvent,
) {
	logger := logging.LoggerFromContext(ctx)

	var repoURLs []string
	if e.Repository != nil {
		repoURLs = []string{
			urls.NormalizeGit(e.Repository.GitHTTPURL),
			urls.NormalizeGit(e.Repository.GitSSHURL),
		}
	}
	var changedFiles []string
	if e.TotalCommitsCount > int64(len(e.Commits)) {
		logger.Info(
			"push event commits were truncated by GitLab; "+
				"skipping path filtering for this event",
			"totalCommits", e.TotalCommitsCount,
			"receivedCommits", len(e.Commits),
		)
	} else {
		changedFiles = collectPaths(e.Commits, func(c *gl.PushEventCommit) []string {
			return slices.Concat(c.Added, c.Modified, c.Removed)
		})
	}
	logger = logger.WithValues(
		"repoURLs", repoURLs,
		"ref", e.Ref,
	)
	ctx = logging.ContextWithLogger(ctx, logger)
	refreshWarehouses(ctx, w, g.client, g.project, repoURLs, changedFiles, e.Ref)
}

func (g *gitlabWebhookReceiver) handleTagPushEvent(
	ctx context.Context,
	w http.ResponseWriter,
	e *gl.TagEvent,
) {
	var repoURLs []string
	if e.Repository != nil {
		repoURLs = []string{
			urls.NormalizeGit(e.Repository.GitHTTPURL),
			urls.NormalizeGit(e.Repository.GitSSHURL),
		}
	}
	logger := logging.LoggerFromContext(ctx)
	logger = logger.WithValues(
		"repoURLs", repoURLs,
		"tag", e.Ref,
	)
	ctx = logging.ContextWithLogger(ctx, logger)
	refreshWarehouses(ctx, w, g.client, g.project, repoURLs, nil, e.Ref)
}

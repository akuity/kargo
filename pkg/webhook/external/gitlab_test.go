package external

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	gl "gitlab.com/gitlab-org/api/client-go"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/indexer"
)

const gitlabMergeRequestEventMerged = `
{
	"object_attributes": {
		"iid": 42,
		"action": "merge",
		"state": "merged",
		"url": "https://gitlab.com/example/repo/-/merge_requests/42"
	},
	"project": {
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	}
}`

const gitlabMergeRequestEventClosed = `
{
	"object_attributes": {
		"iid": 42,
		"action": "close",
		"state": "closed",
		"url": "https://gitlab.com/example/repo/-/merge_requests/42"
	},
	"project": {
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	}
}`

const gitlabMergeRequestEventOpened = `
{
	"object_attributes": {
		"iid": 42,
		"action": "open",
		"state": "opened",
		"url": "https://gitlab.com/example/repo/-/merge_requests/42"
	},
	"project": {
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	}
}`

const gitlabPushEventRequestBody = `
{
	"ref": "refs/heads/main",
	"repository":{
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	}
}`

const gitlabTagPushEventRequestBody = `
{
	"ref": "refs/tags/v1.0.0",
	"repository":{
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	}
}`

const gitlabPushEventRequestBodyTruncated = `
{
	"ref": "refs/heads/main",
	"repository":{
		"git_http_url": "https://gitlab.com/example/repo.git",
		"git_ssh_url": "git@gitlab.com:example/repo.git"
	},
	"commits": [
		{
			"added": ["apps/bar/values.yaml"],
			"modified": [],
			"removed": []
		}
	],
	"total_commits_count": 25
}`

// gitlabTestSigningToken is the secret from the Standard Webhooks test vector
// used in TestVerifyGitLabSignature.
const gitlabTestSigningToken = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"

// signGitLabRequest sets the headers GitLab sends when a webhook has a signing
// token, signing gitlabMergeRequestEventOpened, the body of every signed request
// in TestGitLabHandler, with the key held by gitlabTestSigningToken.
func signGitLabRequest(req *http.Request, ts time.Time) {
	key, _ := base64.StdEncoding.DecodeString("MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	id := "msg_test"
	timestamp := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(id + "." + timestamp + "." + gitlabMergeRequestEventOpened))
	req.Header.Set(gitlabWebhookIDHeader, id)
	req.Header.Set(gitlabWebhookTimestampHeader, timestamp)
	req.Header.Set(
		gitlabWebhookSignatureHeader,
		"v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	)
}

func TestGitLabGetSecretValues(t *testing.T) {
	testCases := []struct {
		name       string
		secretData map[string][]byte
		assert     func(*testing.T, []string, error)
	}{
		{
			name: "neither key present",
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "missing data key")
			},
		},
		{
			name:       "secret token only",
			secretData: map[string][]byte{gitLabSecretDataKey: []byte("token")},
			assert: func(t *testing.T, values []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"token"}, values)
			},
		},
		{
			name: "signing token only",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			assert: func(t *testing.T, values []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{gitlabTestSigningToken}, values)
			},
		},
		{
			name: "both keys present",
			secretData: map[string][]byte{
				gitLabSecretDataKey:       []byte("token"),
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			assert: func(t *testing.T, values []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"token", gitlabTestSigningToken}, values)
			},
		},
		{
			name: "invalid signing token",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte("whsec_not base64!"),
			},
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, `invalid data key "signing-token"`)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			values, err := (&gitlabWebhookReceiver{}).getSecretValues(
				testCase.secretData,
			)
			testCase.assert(t, values, err)
		})
	}
}

func TestDecodeGitLabSigningToken(t *testing.T) {
	testCases := []struct {
		name   string
		token  string
		assert func(*testing.T, []byte, error)
	}{
		{
			name:  "with prefix",
			token: "whsec_c2VjcmV0",
			assert: func(t *testing.T, key []byte, err error) {
				require.NoError(t, err)
				require.Equal(t, []byte("secret"), key)
			},
		},
		{
			name:  "without prefix",
			token: "c2VjcmV0",
			assert: func(t *testing.T, key []byte, err error) {
				require.NoError(t, err)
				require.Equal(t, []byte("secret"), key)
			},
		},
		{
			name:  "not base64",
			token: "whsec_not base64!",
			assert: func(t *testing.T, _ []byte, err error) {
				require.ErrorContains(t, err, "error decoding signing token")
			},
		},
		{
			name:  "empty",
			token: "whsec_",
			assert: func(t *testing.T, _ []byte, err error) {
				require.ErrorContains(t, err, "signing token is empty")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			key, err := decodeGitLabSigningToken([]byte(testCase.token))
			testCase.assert(t, key, err)
		})
	}
}

func TestVerifyGitLabSignature(t *testing.T) {
	// Test vector published with the Standard Webhooks reference libraries.
	const (
		testID        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
		testTimestamp = "1614265330"
		testBody      = `{"test": 2432232314}`
		testSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	)
	testNow := time.Unix(1614265330, 0)
	testKey, err := decodeGitLabSigningToken([]byte(gitlabTestSigningToken))
	require.NoError(t, err)

	testCases := []struct {
		name      string
		id        string
		timestamp string
		signature string
		body      string
		now       time.Time
		assert    func(*testing.T, error)
	}{
		{
			name:      "valid signature",
			id:        testID,
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "one of several signatures matches",
			id:        testID,
			timestamp: testTimestamp,
			signature: "v2,abc v1,bm90LWl0 nonsense v1,!!! " + testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "timestamp within tolerance",
			id:        testID,
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow.Add(gitlabSignatureTolerance),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "missing id",
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "missing signature headers")
			},
		},
		{
			name:      "missing timestamp",
			id:        testID,
			signature: testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "missing signature headers")
			},
		},
		{
			name:      "missing signature",
			id:        testID,
			timestamp: testTimestamp,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "missing signature headers")
			},
		},
		{
			name:      "invalid timestamp",
			id:        testID,
			timestamp: "yesterday",
			signature: testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "invalid timestamp")
			},
		},
		{
			name:      "timestamp too old",
			id:        testID,
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow.Add(gitlabSignatureTolerance + time.Second),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "timestamp outside of tolerance")
			},
		},
		{
			name:      "timestamp too new",
			id:        testID,
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow.Add(-gitlabSignatureTolerance - time.Second),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "timestamp outside of tolerance")
			},
		},
		{
			name:      "tampered body",
			id:        testID,
			timestamp: testTimestamp,
			signature: testSignature,
			body:      `{"test": 1}`,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "no matching signature")
			},
		},
		{
			name:      "tampered id",
			id:        "msg_other",
			timestamp: testTimestamp,
			signature: testSignature,
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "no matching signature")
			},
		},
		{
			name:      "unsupported signature version",
			id:        testID,
			timestamp: testTimestamp,
			signature: "v1a,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=",
			body:      testBody,
			now:       testNow,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "no matching signature")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			header := http.Header{}
			if testCase.id != "" {
				header.Set(gitlabWebhookIDHeader, testCase.id)
			}
			if testCase.timestamp != "" {
				header.Set(gitlabWebhookTimestampHeader, testCase.timestamp)
			}
			if testCase.signature != "" {
				header.Set(gitlabWebhookSignatureHeader, testCase.signature)
			}
			testCase.assert(
				t,
				verifyGitLabSignature(
					testKey,
					header,
					[]byte(testCase.body),
					testCase.now,
				),
			)
		})
	}
}

func TestGitLabHandler(t *testing.T) {
	const testURL = "https://webhooks.kargo.example.com/nonsense"

	const testProjectName = "fake-project"

	testScheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(testScheme))

	const testToken = "mysupersecrettoken"
	testSecretData := map[string][]byte{
		gitLabSecretDataKey: []byte(testToken),
	}

	testCases := []struct {
		name       string
		client     client.Client
		secretData map[string][]byte
		req        func() *http.Request
		assertions func(*testing.T, *httptest.ResponseRecorder)
	}{
		{
			name: "token missing from Secret data",
			req: func() *http.Request {
				return httptest.NewRequest(http.MethodPost, testURL, nil)
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, rr.Code)
				require.JSONEq(t, "{}", rr.Body.String())
			},
		},
		{
			name:       "unauthorized",
			secretData: testSecretData,
			req: func() *http.Request {
				return httptest.NewRequest(http.MethodPost, testURL, nil)
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name:       "secret token compared in full",
			secretData: testSecretData,
			req: func() *http.Request {
				req := httptest.NewRequest(http.MethodPost, testURL, nil)
				req.Header.Set(gitlabTokenHeader, testToken[:len(testToken)-1])
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name: "invalid signing token in Secret data",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte("whsec_not base64!"),
			},
			req: func() *http.Request {
				return httptest.NewRequest(http.MethodPost, testURL, nil)
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, rr.Code)
				require.JSONEq(t, "{}", rr.Body.String())
			},
		},
		{
			name: "signing token configured but request unsigned",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name: "signing token configured and request signed",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				signGitLabRequest(req, time.Now())
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, "{}", rr.Body.String())
			},
		},
		{
			name: "signing token configured and request replayed",
			secretData: map[string][]byte{
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				signGitLabRequest(req, time.Now().Add(-time.Hour))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name: "both tokens configured but secret token missing",
			secretData: map[string][]byte{
				gitLabSecretDataKey:       []byte(testToken),
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				signGitLabRequest(req, time.Now())
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name: "both tokens configured but request unsigned",
			secretData: map[string][]byte{
				gitLabSecretDataKey:       []byte(testToken),
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnauthorized, rr.Code)
			},
		},
		{
			name: "both tokens configured and both present",
			secretData: map[string][]byte{
				gitLabSecretDataKey:       []byte(testToken),
				gitLabSigningTokenDataKey: []byte(gitlabTestSigningToken),
			},
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				signGitLabRequest(req, time.Now())
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, "{}", rr.Body.String())
			},
		},
		{
			name:       "unsupported event type",
			secretData: testSecretData,
			req: func() *http.Request {
				req := httptest.NewRequest(http.MethodPost, testURL, nil)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, "nonsense")
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, rr.Code)
				require.JSONEq(
					t,
					`{"error":"event type nonsense is not supported"}`,
					rr.Body.String(),
				)
			},
		},
		{
			name:       "malformed request body",
			secretData: testSecretData,
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte("invalid json"))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypePush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, rr.Code)
				require.JSONEq(t, `{"error":"invalid request body"}`, rr.Body.String())
			},
		},
		{
			name:       "non-close/merge action returns 200 OK",
			secretData: testSecretData,
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventOpened))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, "{}", rr.Body.String())
			},
		},
		{
			name:       "merged merge request refreshes matching Promotion",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Promotion{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "promo-wait-for-pr",
					},
					Spec: kargoapi.PromotionSpec{
						Stage: "test-stage",
						Steps: []kargoapi.PromotionStep{{
							Uses: "git-wait-for-pr",
							As:   "wait-pr",
						}},
					},
					Status: kargoapi.PromotionStatus{
						Phase:       kargoapi.PromotionPhaseRunning,
						CurrentStep: 0,
						State: &apiextensionsv1.JSON{
							Raw: []byte(`{
								"wait-pr": {
									"pr": {
										"url": "https://gitlab.com/example/repo/-/merge_requests/42",
										"open": true,
										"merged": false
									}
								}
							}`),
						},
					},
				},
			).WithIndex(
				&kargoapi.Promotion{},
				indexer.RunningPromotionsByPullRequestURLField,
				indexer.RunningPromotionsByPullRequestURL,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventMerged))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, `{"msg":"refreshed 1 promotion(s)"}`, rr.Body.String())
			},
		},
		{
			name:       "closed merge request refreshes matching Promotion",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Promotion{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "promo-wait-for-pr",
					},
					Spec: kargoapi.PromotionSpec{
						Stage: "test-stage",
						Steps: []kargoapi.PromotionStep{{
							Uses: "git-wait-for-pr",
							As:   "wait-pr",
						}},
					},
					Status: kargoapi.PromotionStatus{
						Phase:       kargoapi.PromotionPhaseRunning,
						CurrentStep: 0,
						State: &apiextensionsv1.JSON{
							Raw: []byte(`{
								"wait-pr": {
									"pr": {
										"url": "https://gitlab.com/example/repo/-/merge_requests/42",
										"open": true,
										"merged": false
									}
								}
							}`),
						},
					},
				},
			).WithIndex(
				&kargoapi.Promotion{},
				indexer.RunningPromotionsByPullRequestURLField,
				indexer.RunningPromotionsByPullRequestURL,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventClosed))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, `{"msg":"refreshed 1 promotion(s)"}`, rr.Body.String())
			},
		},
		{
			name:       "merge request event with no matching Promotions",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithIndex(
				&kargoapi.Promotion{},
				indexer.RunningPromotionsByPullRequestURLField,
				indexer.RunningPromotionsByPullRequestURL,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabMergeRequestEventMerged))
				req := httptest.NewRequest(http.MethodPost, testURL, bodyBuf)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeMergeRequest))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(t, `{"msg":"refreshed 0 promotion(s)"}`, rr.Body.String())
			},
		},
		{
			name: "no ref match (push event)",
			// This event would prompt the Warehouse to refresh if not for the ref in
			// the event being for the main branch whilst the subscription is
			// interested in commits from a different branch.
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL: "https://gitlab.com/example/repo",
								Branch:  "not-main", // This constraint won't be met
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypePush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 0 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name:       "warehouse refreshed (push event, https)",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL: "https://gitlab.com/example/repo",
								Branch:  "main",
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypePush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 1 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name:       "warehouse refreshed (push event, ssh)",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL: "git@gitlab.com:example/repo",
								Branch:  "main",
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypePush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 1 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name: "no ref match (tag event)",
			// This event would prompt the Warehouse to refresh if not for the ref in
			// the event being for a tag falling outside the subscription's semver
			// range.
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL:                 "https://gitlab.com/example/repo",
								CommitSelectionStrategy: kargoapi.CommitSelectionStrategySemVer,
								SemverConstraint:        "^2.0.0", // Constraint won't be met
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabTagPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeTagPush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 0 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name:       "warehouse refreshed (tag event, https)",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL:                 "https://gitlab.com/example/repo",
								CommitSelectionStrategy: kargoapi.CommitSelectionStrategySemVer,
								SemverConstraint:        "^1.0.0",
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabTagPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeTagPush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 1 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name:       "warehouse refreshed (tag event, ssh)",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL:                 "git@gitlab.com:example/repo",
								CommitSelectionStrategy: kargoapi.CommitSelectionStrategySemVer,
								SemverConstraint:        "^1.0.0",
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabTagPushEventRequestBody))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypeTagPush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 1 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
		{
			name:       "truncated commits — path filtering skipped, warehouse refreshed",
			secretData: testSecretData,
			client: fake.NewClientBuilder().WithScheme(testScheme).WithObjects(
				&kargoapi.Warehouse{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProjectName,
						Name:      "fake-warehouse",
					},
					Spec: kargoapi.WarehouseSpec{
						InternalSubscriptions: []kargoapi.RepoSubscription{{
							Git: &kargoapi.GitSubscription{
								RepoURL:      "https://gitlab.com/example/repo",
								IncludePaths: []string{"glob:apps/foo/**"},
							},
						}},
					},
				},
			).WithIndex(
				&kargoapi.Warehouse{},
				indexer.WarehousesBySubscribedURLsField,
				indexer.WarehousesBySubscribedURLs,
			).Build(),
			req: func() *http.Request {
				bodyBuf := bytes.NewBuffer([]byte(gitlabPushEventRequestBodyTruncated))
				req := httptest.NewRequest(
					http.MethodPost,
					testURL,
					bodyBuf,
				)
				req.Header.Set(gitlabTokenHeader, testToken)
				req.Header.Set(gitlabEventHeader, string(gl.EventTypePush))
				return req
			},
			assertions: func(t *testing.T, rr *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, rr.Code)
				require.JSONEq(
					t, `{"msg":"refreshed 1 warehouse(s)"}`, rr.Body.String(),
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			requestBody, err := io.ReadAll(testCase.req().Body)
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = testCase.req().Body.Close()
			})

			w := httptest.NewRecorder()
			(&gitlabWebhookReceiver{
				baseWebhookReceiver: &baseWebhookReceiver{
					client:     testCase.client,
					project:    testProjectName,
					secretData: testCase.secretData,
				},
			}).getHandler(requestBody)(w, testCase.req())

			testCase.assertions(t, w)
		})
	}
}

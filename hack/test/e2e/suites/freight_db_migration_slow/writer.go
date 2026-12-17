package freight_db_migration_slow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/hack/test/e2e/framework/freightmigration"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
	"github.com/akuity/kargo/pkg/x/client/generated"
)

// writeKind is a kind of Freight write made by the writer.
type writeKind string

const (
	// writeCreate creates Freight via the old Kargo API (resources API).
	writeCreate writeKind = "create"
	// writeApprove approves Freight for a Stage via the old Kargo API.
	writeApprove writeKind = "approve"
	// writeAlias changes the alias of Freight via the old Kargo API.
	writeAlias writeKind = "alias"
	// writeVerify marks Freight verified in a Stage by patching its status
	// via the Kubernetes API, as old controllers do.
	writeVerify writeKind = "verify"
	// writePromote promotes Freight to a Stage via the old Kargo API, which
	// creates a Promotion.
	writePromote writeKind = "promote"
)

var writeKinds = []writeKind{writeCreate, writeApprove, writeAlias, writeVerify, writePromote}

// writeInterval is the pause between rounds of writes.
const writeInterval = time.Second

// expectedFreight is the state of Freight created by the writer, as of its
// successful writes.
type expectedFreight struct {
	Project  string
	Name     string
	Origin   kargoapi.FreightOrigin
	Commits  []kargoapi.GitCommit
	Alias    string
	Approved []string
	Verified []string
}

// windowPromotion is a Promotion created by the writer.
type windowPromotion struct {
	Project string
	Name    string
	Freight string
}

// maxErrorLength is the length error messages are truncated to.
const maxErrorLength = 500

// writeStats counts the writes of a kind.
type writeStats struct {
	Succeeded int
	Failed    int
	LastError string
	// Errors counts the failed writes by error message.
	Errors map[string]int
}

// freightWriter keeps writing Freight through the old version, recording the
// writes which succeeded. Freight it writes is created by itself, so that the
// Freight captured before the upgrade is not changed.
type freightWriter struct {
	apiClient generated.APIClient
	k8sClient client.Client
	repoURL   string

	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	round      int
	freight    map[string]*expectedFreight
	promotions []windowPromotion
	stats      map[writeKind]*writeStats
}

func newFreightWriter(
	apiClient generated.APIClient,
	k8sClient client.Client,
	repoURL string,
) *freightWriter {
	stats := map[writeKind]*writeStats{}
	for _, kind := range writeKinds {
		stats[kind] = &writeStats{}
	}
	return &freightWriter{
		apiClient: apiClient,
		k8sClient: k8sClient,
		repoURL:   repoURL,
		freight:   map[string]*expectedFreight{},
		stats:     stats,
	}
}

// start writes in the background until stop is called.
func (w *freightWriter) start(ctx context.Context) {
	ctx, w.cancel = context.WithCancel(ctx)
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		for {
			w.writeRound(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(writeInterval):
			}
		}
	}()
}

// stop stops writing and waits for the current round to finish.
func (w *freightWriter) stop() {
	w.cancel()
	<-w.done
}

// writeRound creates Freight in every Project and writes to it.
func (w *freightWriter) writeRound(ctx context.Context) {
	w.mu.Lock()
	w.round++
	round := w.round
	w.mu.Unlock()
	for _, project := range freightmigration.Projects {
		freight, err := w.createFreight(ctx, project)
		if !w.record(writeCreate, err) {
			continue
		}
		w.mu.Lock()
		w.freight[freightKey(project, freight.Name)] = freight
		w.mu.Unlock()

		err = utils.TryApproveFreight(ctx, project, freight.Name, freightmigration.StageProd)
		if w.record(writeApprove, err) {
			w.update(freight, func(f *expectedFreight) {
				f.Approved = append(f.Approved, freightmigration.StageProd)
			})
		}

		alias := fmt.Sprintf("slow-%d-%s", round, freight.Name[:7])
		if w.record(writeAlias, w.patchAlias(ctx, project, freight.Name, alias)) {
			w.update(freight, func(f *expectedFreight) { f.Alias = alias })
		}

		if w.record(writeVerify, w.markVerified(ctx, project, freight.Name, freightmigration.StageTest)) {
			w.update(freight, func(f *expectedFreight) {
				f.Verified = append(f.Verified, freightmigration.StageTest)
			})
		}

		// The Freight is available to prod as approved for it and verified
		// in test
		promotion, err := w.promote(ctx, project, freight.Name, freightmigration.StageProd)
		if w.record(writePromote, err) {
			w.mu.Lock()
			w.promotions = append(w.promotions, windowPromotion{
				Project: project,
				Name:    promotion,
				Freight: freight.Name,
			})
			w.mu.Unlock()
		}
	}
}

func (w *freightWriter) update(freight *expectedFreight, fn func(*expectedFreight)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fn(freight)
}

// record counts a write and reports whether it succeeded. Errors of a
// canceled context are not counted: the write may or may not have happened.
func (w *freightWriter) record(kind writeKind, err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	stats := w.stats[kind]
	if err != nil {
		message := errorMessage(err)
		stats.Failed++
		stats.LastError = message
		if stats.Errors == nil {
			stats.Errors = map[string]int{}
		}
		stats.Errors[message]++
		return false
	}
	stats.Succeeded++
	return true
}

// createFreight creates Freight for a random commit of the gits Warehouse.
func (w *freightWriter) createFreight(ctx context.Context, project string) (*expectedFreight, error) {
	created, err := utils.CreateGitFreight(
		ctx,
		w.apiClient,
		project,
		freightmigration.OriginGits,
		w.repoURL,
		freightmigration.BranchGits,
	)
	if err != nil {
		return nil, err
	}
	return &expectedFreight{
		Project: project,
		Name:    created.Name,
		Origin:  created.Origin,
		Commits: created.Commits,
		Alias:   created.Alias,
	}, nil
}

func (w *freightWriter) patchAlias(ctx context.Context, project, freight, alias string) error {
	httpRes, err := w.apiClient.CoreAPI.PatchFreightAlias(ctx, project, freight).NewAlias(alias).Execute()
	if httpRes != nil {
		_ = httpRes.Body.Close()
	}
	return err
}

// promote promotes the Freight to the Stage, returning the name of the
// Promotion.
func (w *freightWriter) promote(ctx context.Context, project, freight, stage string) (string, error) {
	res, httpRes, err := w.apiClient.CoreAPI.
		PromoteToStage(ctx, project, stage).
		Body(generated.PromoteToStageRequest{Freight: &freight}).
		Execute()
	statusCode := 0
	if httpRes != nil {
		statusCode = httpRes.StatusCode
		_ = httpRes.Body.Close()
	}
	if err != nil {
		if name := utils.CreatedPromotionName(statusCode, err); name != "" {
			return name, nil
		}
		return "", err
	}
	if res.Metadata.Name == nil {
		return "", errors.New("promotion name is missing")
	}
	return *res.Metadata.Name, nil
}

// markVerified sets status.verifiedIn of the Freight via the Kubernetes API,
// as the controller of the old version does after a verification.
func (w *freightWriter) markVerified(ctx context.Context, project, name, stage string) error {
	freight := &kargoapi.Freight{}
	if err := w.k8sClient.Get(ctx, client.ObjectKey{Namespace: project, Name: name}, freight); err != nil {
		return err
	}
	patch := client.MergeFrom(freight.DeepCopy())
	if freight.Status.VerifiedIn == nil {
		freight.Status.VerifiedIn = map[string]kargoapi.VerifiedStage{}
	}
	freight.Status.VerifiedIn[stage] = kargoapi.VerifiedStage{VerifiedAt: new(metav1.Now())}
	return w.k8sClient.Status().Patch(ctx, freight, patch)
}

// createdPromotions returns the Promotions created, in order of creation.
func (w *freightWriter) createdPromotions() []windowPromotion {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.promotions)
}

// results returns the expected state of all Freight created, sorted by
// project and name, and the stats of each write kind.
func (w *freightWriter) results() ([]expectedFreight, map[writeKind]writeStats) {
	w.mu.Lock()
	defer w.mu.Unlock()
	freight := make([]expectedFreight, 0, len(w.freight))
	for _, key := range slices.Sorted(maps.Keys(w.freight)) {
		freight = append(freight, *w.freight[key])
	}
	stats := map[writeKind]writeStats{}
	for kind, s := range w.stats {
		copied := *s
		copied.Errors = maps.Clone(s.Errors)
		stats[kind] = copied
	}
	return freight, stats
}

// errorMessage returns the message of the error, with the body of the
// response for errors of the Kargo API: its error is only the HTTP status,
// while the body holds the cause, e.g. the error of an admission webhook.
func errorMessage(err error) string {
	message := err.Error()
	var apiErr *generated.GenericOpenAPIError
	if errors.As(err, &apiErr) {
		if body := strings.TrimSpace(string(apiErr.Body())); body != "" {
			message += ": " + body
		}
	}
	if len(message) > maxErrorLength {
		message = message[:maxErrorLength] + "..."
	}
	return message
}

// logStats logs the counts of the writes of each kind, and of their errors by
// message.
func logStats(t *testing.T, title string, stats map[writeKind]writeStats) {
	t.Helper()
	for _, kind := range writeKinds {
		s := stats[kind]
		t.Logf("%s: %s: succeeded %d, failed %d", title, kind, s.Succeeded, s.Failed)
		for _, message := range slices.Sorted(maps.Keys(s.Errors)) {
			t.Logf("%s: %s: %d x %s", title, kind, s.Errors[message], message)
		}
	}
}

// succeeded returns the number of successful writes of all kinds.
func succeeded(stats map[writeKind]writeStats) int {
	total := 0
	for _, s := range stats {
		total += s.Succeeded
	}
	return total
}

func freightKey(project, name string) string {
	return project + "/" + name
}

package promotion

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	gocache "github.com/patrickmn/go-cache"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/apiserver"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/telemetry"
)

// tracer is the instrumentation scope under which this package's spans are
// recorded.
var tracer = otel.Tracer("github.com/akuity/kargo/pkg/promotion")

// ReservedStepAliasRegex is a regular expression that matches step aliases that
// are reserved for internal use.
var ReservedStepAliasRegex = regexp.MustCompile(`^(step|task)-\d+$`)

// ExprDataCacheFn is a function that returns a new cache to use in expression
// functions that consult the Kubernetes API.
//
// A new cache is created for each step execution, so that the cache is
// shared between all expression functions that are executed in the same step.
// This is important for performance, as our Kubernetes API client does not
// cache Secrets and ConfigMaps, but also for correctness, as the data may
// change between calls.
//
// It is allowed for the cache to be nil, in which case the expression functions
// will not cache their results.
type ExprDataCacheFn func() *gocache.Cache

// DefaultExprDataCacheFn returns a new gocache.Cache instance with
// default expiration and cleanup intervals. This is used as the default
// ExprDataCacheFn for the Engine.
func DefaultExprDataCacheFn() *gocache.Cache {
	return gocache.New(gocache.NoExpiration, gocache.NoExpiration)
}

// LocalEngine is an implementation of the Engine interface that uses
// built-in StepRunners locally.
type LocalEngine struct {
	orchestator Orchestrator
}

// NewLocalEngine returns an implementation of the Engine interface that
// uses built-in StepRunners locally.
func NewLocalEngine(
	kargoClient client.Client,
	argocdClient client.Client,
	credsDB credentials.Database,
	gitUserResolver GitUserResolver,
	cacheFunc ExprDataCacheFn,
	apiClient *apiserver.Client,
) *LocalEngine {
	return &LocalEngine{
		orchestator: NewLocalOrchestrator(
			DefaultStepRunnerRegistry,
			kargoClient,
			argocdClient,
			credsDB,
			gitUserResolver,
			cacheFunc,
			apiClient,
		),
	}
}

// Promote implements the Engine interface.
func (e *LocalEngine) Promote(
	ctx context.Context,
	promoCtx Context,
	steps []Step,
) (_ Result, err error) {
	ctx, span := telemetry.StartSpan(
		ctx,
		tracer,
		"Promote",
		trace.WithAttributes(
			telemetry.ProjectKey.String(promoCtx.Project),
			telemetry.StageKey.String(promoCtx.Stage),
			telemetry.PromotionKey.String(promoCtx.Promotion),
		),
	)
	defer func() {
		telemetry.RecordErrorCtx(ctx, span, err)
		span.End()
	}()

	if promoCtx.WorkDir == "" {
		// If no working directory is provided, we create a temporary one.
		if promoCtx.WorkDir, err = e.setupWorkDir(promoCtx.WorkDir); err != nil {
			return Result{Status: kargoapi.PromotionPhaseErrored}, err
		}
		defer os.RemoveAll(filepath.Dir(promoCtx.WorkDir))
	}

	return e.orchestator.ExecuteSteps(ctx, promoCtx, steps)
}

// setupWorkDir creates a temporary working directory if one is not provided.
// The working directory, named WorkDirName, lives inside a new temporary parent
// directory, which also holds a directory named GitStorageDirName beside it for
// storage that is not part of the working directory.
func (e *LocalEngine) setupWorkDir(existingDir string) (string, error) {
	if existingDir != "" {
		return existingDir, nil
	}

	parentDir, err := os.MkdirTemp("", "run-")
	if err != nil {
		return "", fmt.Errorf("temporary working directory creation failed: %w", err)
	}
	workDir := filepath.Join(parentDir, WorkDirName)
	for _, dir := range []string{
		workDir,
		filepath.Join(parentDir, GitStorageDirName),
	} {
		if err = os.Mkdir(dir, 0o700); err != nil {
			_ = os.RemoveAll(parentDir)
			return "", fmt.Errorf(
				"temporary working directory creation failed: %w", err,
			)
		}
	}
	return workDir, nil
}

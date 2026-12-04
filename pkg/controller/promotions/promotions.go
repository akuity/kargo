package promotions

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	cloudevents "github.com/cloudevents/sdk-go/v2/event"
	"github.com/kelseyhightower/envconfig"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/source"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/client/apiserver"
	"github.com/akuity/kargo/pkg/controller"
	argocd "github.com/akuity/kargo/pkg/controller/argocd/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/metrics"
	"github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/kargo"
	"github.com/akuity/kargo/pkg/kubeclient"
	"github.com/akuity/kargo/pkg/logging"
	intpredicate "github.com/akuity/kargo/pkg/predicate"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/telemetry"
)

// ReconcilerConfig represents configuration for the promotion reconciler.
type ReconcilerConfig struct {
	IsDefaultController     bool   `envconfig:"IS_DEFAULT_CONTROLLER"`
	ShardName               string `envconfig:"SHARD_NAME"`
	APIServerBaseURL        string `envconfig:"API_SERVER_BASE_URL"`
	MaxConcurrentReconciles int    `envconfig:"MAX_CONCURRENT_PROMOTION_RECONCILES" default:"4"`
}

func (c ReconcilerConfig) Name() string {
	name := "promotion-controller"
	if c.ShardName != "" {
		return name + "-" + c.ShardName
	}
	return name
}

func ReconcilerConfigFromEnv() ReconcilerConfig {
	var cfg ReconcilerConfig
	envconfig.MustProcess("", &cfg)
	return cfg
}

// reconciler reconciles Promotion resources.
type reconciler struct {
	kargoClient    client.Client
	promoEngine    promotion.Engine
	apiReader      client.Reader
	shardPredicate controller.ResponsibleFor[kargoapi.Promotion]
	// targets resolves the Target a Promotion promotes to, through the API
	// server. It is nil when the controller has no API server to read from,
	// which is usual for a shard installed without one; a Promotion that
	// names a Target then fails, saying so.
	targets promotion.TargetGetter
	// rollouts reads the FreightCollection a PromotionRollout recorded when
	// it started, through the API server, for the rollout's children. It is
	// nil when targets is: a rollout's child names a Target, so it fails for
	// want of one before its collection matters.
	rollouts api.RolloutFreightGetter

	cfg ReconcilerConfig

	sender event.Sender

	promoMetrics *metrics.PromotionMetrics

	// The following behaviors are overridable for testing purposes:

	getStageFn func(
		context.Context,
		client.Client,
		types.NamespacedName,
	) (*kargoapi.Stage, error)

	promoteFn func(
		context.Context,
		kargoapi.Promotion,
		*kargoapi.Stage,
		*kargoapi.Freight,
	) (*kargoapi.PromotionStatus, *time.Duration, error)

	terminatePromotionFn func(
		context.Context,
		*kargoapi.AbortPromotionRequest,
		*kargoapi.Promotion,
		*kargoapi.Freight,
	) error

	cleanupWorkDirFn func(ctx context.Context, promoUID types.UID)
}

// SetupReconcilerWithManager initializes a reconciler for Promotion resources
// and registers it with the provided Manager.
func SetupReconcilerWithManager(
	ctx context.Context,
	kargoMgr manager.Manager,
	argocdMgr manager.Manager,
	promoEngine promotion.Engine,
	cfg ReconcilerConfig,
	targets promotion.TargetGetter,
	rollouts api.RolloutFreightGetter,
	sender event.Sender,
) error {
	// Index running Promotions by Argo CD Applications
	if err := kargoMgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.RunningPromotionsByArgoCDApplicationsField,
		indexer.RunningPromotionsByArgoCDApplications(
			ctx,
			kargoMgr.GetClient(),
			cfg.ShardName,
			cfg.IsDefaultController,
		),
	); err != nil {
		return fmt.Errorf("index running Promotions by Argo CD Applications: %w", err)
	}

	// Index running Promotions that target Argo CD Applications by label
	// selector. This coarsely narrows the candidate set when an Application
	// changes, so the watch handler can evaluate each selector forward against
	// the changed Application rather than scanning every running Promotion.
	if err := kargoMgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.RunningPromotionsByArgoCDSelectorsField,
		indexer.RunningPromotionsByArgoCDSelectors(
			cfg.ShardName,
			cfg.IsDefaultController,
		),
	); err != nil {
		return fmt.Errorf("index running Promotions by Argo CD selectors: %w", err)
	}

	// Index non-terminal Promotions for use by prometheus metrics. This allows the metrics to be
	// calculated without scanning all Promotions.
	if err := kargoMgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.PromotionsByNonTerminalField,
		indexer.PromotionsByNonTerminal,
	); err != nil {
		return fmt.Errorf("index non-terminal Promotions: %w", err)
	}

	reconciler := newReconciler(
		kargoMgr.GetClient(),
		kargoMgr.GetAPIReader(),
		sender,
		promoEngine,
		cfg,
		targets,
		rollouts,
	)

	c, err := ctrl.NewControllerManagedBy(kargoMgr).
		For(&kargoapi.Promotion{}).
		WithEventFilter(controller.ResponsibleFor[client.Object]{
			IsDefaultController: cfg.IsDefaultController,
			ShardName:           cfg.ShardName,
		}).
		WithEventFilter(intpredicate.IgnoreDelete[client.Object]{}).
		WithEventFilter(predicate.Or(
			predicate.GenerationChangedPredicate{},
			kargo.RefreshRequested{},
			kargo.PromotionAbortRequested{},
		)).
		WithOptions(controller.CommonOptions(cfg.MaxConcurrentReconciles)).
		Build(reconciler)
	if err != nil {
		return fmt.Errorf("error building Promotion controller: %w", err)
	}

	// Best-effort cleanup of Promotion working directories on delete events.
	// This runs outside the reconcile loop because deleted objects (without our
	// own finalizer) are gone before Reconcile sees them.
	if err = setupDeleteCleanup(ctx, kargoMgr, reconciler.shardPredicate, reconciler.cleanupWorkDir); err != nil {
		return fmt.Errorf("error setting up delete cleanup: %w", err)
	}

	logger := logging.LoggerFromContext(ctx)

	// Watch Stages that acknowledge their next Promotion and enqueue it.
	if err = c.Watch(
		source.Kind(
			kargoMgr.GetCache(),
			&kargoapi.Stage{},
			&PromotionAcknowledgedByStageHandler[*kargoapi.Stage]{
				kargoClient: kargoMgr.GetClient(),
				shardPredicate: controller.ResponsibleFor[kargoapi.Stage]{
					IsDefaultController: cfg.IsDefaultController,
					ShardName:           cfg.ShardName,
				},
			},
		),
	); err != nil {
		return fmt.Errorf("unable to watch Stages: %w", err)
	}

	// If Argo CD integration is disabled, this manager will be nil, and we won't
	// care about this watch anyway.
	if argocdMgr != nil {
		if err = c.Watch(
			source.Kind(
				argocdMgr.GetCache(),
				&argocd.Application{},
				&UpdatedArgoCDAppHandler[*argocd.Application]{
					kargoClient: kargoMgr.GetClient(),
					shardPredicate: controller.ResponsibleFor[kargoapi.Promotion]{
						IsDefaultController: cfg.IsDefaultController,
						ShardName:           cfg.ShardName,
					},
				},
				predicate.Or(
					ArgoCDAppOperationCompleted[*argocd.Application]{
						logger: logger,
					},
					ArgoCDAppHealthChanged[*argocd.Application]{
						logger: logger,
					},
					ArgoCDAppSyncChanged[*argocd.Application]{
						logger: logger,
					},
					ArgoCDAppReconciledAfterOperation[*argocd.Application]{
						logger: logger,
					},
					ArgoCDAppLabelsChanged[*argocd.Application]{
						logger: logger,
					},
					ArgoCDAppCreatedOrDeleted[*argocd.Application]{},
				),
			),
		); err != nil {
			return fmt.Errorf("unable to watch Applications: %w", err)
		}
	}

	logging.LoggerFromContext(ctx).Info(
		"Initialized Promotion reconciler",
		"maxConcurrentReconciles", cfg.MaxConcurrentReconciles,
	)

	return nil
}

func newReconciler(
	kargoClient client.Client,
	apiReader client.Reader,
	sender event.Sender,
	promoEngine promotion.Engine,
	cfg ReconcilerConfig,
	targets promotion.TargetGetter,
	rollouts api.RolloutFreightGetter,
) *reconciler {
	r := &reconciler{
		kargoClient:  kargoClient,
		apiReader:    apiReader,
		promoEngine:  promoEngine,
		sender:       sender,
		promoMetrics: metrics.NewPromotionMetrics(kargoClient),
		cfg:          cfg,
		targets:      targets,
		rollouts:     rollouts,
		shardPredicate: controller.ResponsibleFor[kargoapi.Promotion]{
			IsDefaultController: cfg.IsDefaultController,
			ShardName:           cfg.ShardName,
		},
	}
	r.getStageFn = api.GetStage
	r.promoteFn = r.promote
	r.terminatePromotionFn = r.terminatePromotion
	r.cleanupWorkDirFn = r.cleanupWorkDir
	return r
}

// tracer is the instrumentation scope under which this package's spans are
// recorded.
var tracer = otel.Tracer("github.com/akuity/kargo/pkg/controller/promotions")

// Reconcile is part of the main Kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *reconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (_ ctrl.Result, err error) {
	ctx = telemetry.ContextWithAttributes(
		ctx,
		telemetry.ProjectKey.String(req.Namespace),
		telemetry.PromotionKey.String(req.Name),
	)
	ctx, span := telemetry.StartSpan(ctx, tracer, "Reconcile Promotion")
	defer func() {
		telemetry.RecordError(span, err)
		span.End()
	}()
	ctx = telemetry.ContextWithLogValues(ctx)

	logger := logging.LoggerFromContext(ctx).WithValues(
		"namespace", req.Namespace,
		"promotion", req.Name,
	)
	ctx = logging.ContextWithLogger(ctx, logger)
	logger.Debug("reconciling Promotion")

	// Use the cache for cheap early exits — no API server call needed for
	// promotions that are already finished or not assigned to this shard.
	cachedPromo, err := api.GetPromotion(ctx, r.kargoClient, req.NamespacedName)
	if err != nil {
		return ctrl.Result{}, err
	}
	if cachedPromo != nil && telemetry.Enabled() {
		// Spans under this one carry the Promotion's Stage and Freight.
		attrs := []attribute.KeyValue{
			telemetry.StageKey.String(cachedPromo.Spec.Stage),
			telemetry.FreightKey.String(cachedPromo.Spec.Freight),
		}
		span.SetAttributes(attrs...)
		ctx = telemetry.ContextWithAttributes(ctx, attrs...)
	}
	if cachedPromo == nil || cachedPromo.Status.Phase.IsTerminal() {
		// Ignore if not found or already finished. cachedPromo might be nil if
		// the Promotion was deleted after the reconciliation request was issued.
		return ctrl.Result{}, nil
	}
	if !r.shardPredicate.IsResponsible(cachedPromo) {
		logger.Debug("ignoring Promotion because it is not assigned to this shard")
		return ctrl.Result{}, nil
	}

	// Use a direct API read (bypassing the cache) to ensure we see the latest
	// status. This avoids a race condition where the informer cache hasn't yet
	// reflected a recently-patched status, which would cause the reconciler to
	// re-execute already-completed steps.
	promo := &kargoapi.Promotion{}
	if err = r.apiReader.Get(ctx, req.NamespacedName, promo); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if promo.Status.Phase.IsTerminal() {
		// The Promotion reached a terminal state between the cache read above
		// and the direct API read. Nothing left to do.
		return ctrl.Result{}, nil
	}

	// Best-effort cleanup if the Promotion is being deleted (e.g. another
	// controller's finalizer is keeping the object alive).
	if !promo.DeletionTimestamp.IsZero() {
		r.cleanupWorkDirFn(ctx, promo.UID)
		return ctrl.Result{}, nil
	}

	// Find the Freight
	freight, err := api.GetFreight(ctx, r.kargoClient, types.NamespacedName{
		Namespace: promo.Namespace,
		Name:      promo.Spec.Freight,
	})
	if err != nil {
		return ctrl.Result{}, fmt.Errorf(
			"error finding Freight %q in namespace %q: %w",
			promo.Spec.Freight,
			promo.Namespace,
			err,
		)
	}

	logger = logger.WithValues(
		"namespace", req.Namespace,
		"promotion", req.Name,
		"stage", promo.Spec.Stage,
		"freight", promo.Spec.Freight,
	)
	if freight != nil && telemetry.Enabled() {
		// The Freight's name is already on the span.
		attrs := telemetry.FreightDetailAttributes(freight)
		span.SetAttributes(attrs...)
		ctx = telemetry.ContextWithAttributes(ctx, attrs...)
	}

	// Terminate the Promotion if requested by the user.
	if req, ok := api.AbortPromotionAnnotationValue(
		promo.GetAnnotations(),
	); ok && req.Action == kargoapi.AbortActionTerminate {
		if err = r.terminatePromotionFn(ctx, req, promo, freight); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// If the Promotion does not have a Phase, it must be new and (initially)
	// pending. Mark it as such.
	if promo.Status.Phase == "" {
		if err = kubeclient.PatchStatus(ctx, r.kargoClient, promo, func(status *kargoapi.PromotionStatus) {
			status.Phase = kargoapi.PromotionPhasePending
		}); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Retrieve the Stage associated with the Promotion.
	stage, err := r.getStageFn(
		ctx,
		r.kargoClient,
		types.NamespacedName{
			Namespace: promo.Namespace,
			Name:      promo.Spec.Stage,
		},
	)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf(
			"error finding Stage %q in namespace %q: %w",
			promo.Spec.Stage, promo.Namespace, err,
		)
	}
	if stage == nil {
		return ctrl.Result{}, fmt.Errorf(
			"could not find Stage %q in namespace %q",
			promo.Spec.Stage, promo.Namespace,
		)
	}

	// Confirm that the Stage is awaiting this Promotion.
	// This effectively prevents the Promotion from running until the Stage
	// decides it is the next Promotion to run. A Promotion to one of the
	// Stage's Targets is admitted by the Stage's current PromotionRequest
	// instead, so all of one request's children -- at most one per Target --
	// run in parallel while consecutive requests remain serialized. A
	// PromotionRollout's child is admitted outright: rollouts are serialized
	// by the database and the reconciler that progresses them.
	if !api.StageAwaitsPromotion(stage, promo) {
		// The watch on the Stage will requeue the Promotion if the Stage
		// acknowledges it.
		logger.Debug("Stage is not awaiting Promotion", "stage", stage.Name, "promotion", promo.Name)
		return ctrl.Result{}, nil
	}

	// Update promo status as Running to give visibility in UI. Also, a promo which
	// has already entered Running status will be allowed to continue to reconcile.
	if promo.Status.Phase != kargoapi.PromotionPhaseRunning {
		startedAt := metav1.Now()
		if err = kubeclient.PatchStatus(ctx, r.kargoClient, promo, func(status *kargoapi.PromotionStatus) {
			status.Phase = kargoapi.PromotionPhaseRunning
			status.StartedAt = &startedAt
		}); err != nil {
			return ctrl.Result{}, err
		}
		logger.Info("began promotion")
		r.recordStartMetrics(promo, startedAt.Time)
	} else {
		logger.Debug("continuing Promotion")
	}

	promoCtx := logging.ContextWithLogger(ctx, logger)

	newStatus := promo.Status.DeepCopy()

	var suggestedRequeueInterval *time.Duration
	var promoteErr error

	// Wrap the promoteFn() call in an anonymous function to recover() any panics, so
	// we can update the promo's phase with Error if it does. This breaks an infinite
	// cycle of a bad promo continuously failing to reconcile, and surfaces the error.
	func() {
		defer func() {
			if err := recover(); err != nil {
				if theErr, ok := err.(error); ok {
					logger.Error(theErr, "Promotion panic")
				} else {
					logger.Error(nil, "Promotion panic")
				}
				newStatus.Phase = kargoapi.PromotionPhaseErrored
				newStatus.Message = fmt.Sprintf("%v", err)
			}
		}()
		var otherStatus *kargoapi.PromotionStatus
		otherStatus, suggestedRequeueInterval, promoteErr = r.promoteFn(
			promoCtx,
			*promo,
			stage,
			freight,
		)
		if otherStatus != nil {
			newStatus = otherStatus
		}
		if promoteErr != nil {
			// Preserve Running status for progressive backoff on retryable errors.
			if newStatus.Phase != kargoapi.PromotionPhaseRunning || otherStatus == nil {
				newStatus.Phase = kargoapi.PromotionPhaseErrored
			}
			newStatus.Message = promoteErr.Error()
			logger.Error(promoteErr, "error executing Promotion")
		}
	}()

	if newStatus.Phase.IsTerminal() {
		newStatus.FinishedAt = &metav1.Time{Time: time.Now()}
		logger.Info("promotion", "phase", newStatus.Phase)
		r.recordTerminalMetrics(promo.Namespace, newStatus)
	}

	// Record the current refresh token as having been handled.
	if token, ok := api.RefreshAnnotationValue(promo.GetAnnotations()); ok {
		newStatus.LastHandledRefresh = token
	}

	if err = kubeclient.PatchStatus(ctx, r.kargoClient, promo, func(status *kargoapi.PromotionStatus) {
		*status = *newStatus
	}); err != nil {
		logger.Error(err, "error updating Promotion status")

		if apierrors.IsInvalid(err) {
			// If the error is due to an invalid status update, we should mark
			// the Promotion as errored to prevent it from being requeued.
			//
			// NB: This should be a rare occurrence, and is either due to the
			// CustomResourceDefinition being out of sync with the controller
			// version, or us inventing non-backwards-compatible changes.
			err = kubeclient.PatchStatus(ctx, r.kargoClient, promo, func(status *kargoapi.PromotionStatus) {
				status.Phase = kargoapi.PromotionPhaseErrored
				status.Message = fmt.Sprintf("error updating status: %v", err)
			})
		}
	}

	// Best-effort cleanup of working directory on terminal state.
	if newStatus.Phase.IsTerminal() {
		r.cleanupWorkDirFn(ctx, promo.UID)
	}

	// Record event after patching status if new phase is terminal
	if newStatus.Phase.IsTerminal() {
		stage, getStageErr := r.getStageFn(
			ctx,
			r.kargoClient,
			types.NamespacedName{
				Namespace: promo.Namespace,
				Name:      promo.Spec.Stage,
			},
		)
		if getStageErr != nil {
			return ctrl.Result{}, fmt.Errorf("get stage: %w", getStageErr)
		}
		if stage == nil {
			return ctrl.Result{}, fmt.Errorf(
				"stage %q not found in namespace %q",
				promo.Spec.Stage,
				promo.Namespace,
			)
		}

		msg := fmt.Sprintf("Promotion %s", newStatus.Phase)
		if newStatus.Message != "" {
			msg += fmt.Sprintf(": %s", newStatus.Message)
		}

		var evt cloudevents.Event
		var sendErr error
		actor := api.FormatEventControllerActor(r.cfg.Name())
		switch newStatus.Phase {
		case kargoapi.PromotionPhaseSucceeded:
			evt, sendErr = event.NewPromotionSucceeded(
				msg,
				actor,
				promo,
				freight,
				stage.Spec.Verification != nil,
			)
		case kargoapi.PromotionPhaseFailed:
			evt, sendErr = event.NewPromotionFailed(
				msg,
				actor,
				promo,
				freight,
			)

		case kargoapi.PromotionPhaseErrored:
			evt, sendErr = event.NewPromotionErrored(
				msg,
				actor,
				promo,
				freight,
			)
		}

		if sendErr == nil {
			sendErr = r.sender.Send(ctx, evt)
		}
		if sendErr != nil {
			logger.Error(sendErr, "error sending promotion event")
		}
	}

	if err != nil {
		// Controller runtime automatically gives us a progressive backoff if err is
		// not nil
		return ctrl.Result{}, err
	}

	// If the promotion is still running, we'll need to periodically check on it.
	if newStatus.Phase == kargoapi.PromotionPhaseRunning {
		if promoteErr != nil {
			// Retryable error: use progressive backoff.
			return ctrl.Result{}, promoteErr
		}
		// Waiting for external condition: use calculated interval.
		return ctrl.Result{
			RequeueAfter: calculateRequeueInterval(ctx, promo, suggestedRequeueInterval),
		}, nil
	}
	return ctrl.Result{}, nil
}

func (r *reconciler) promote(
	ctx context.Context,
	promo kargoapi.Promotion,
	stage *kargoapi.Stage,
	targetFreight *kargoapi.Freight,
) (*kargoapi.PromotionStatus, *time.Duration, error) {
	logger := logging.LoggerFromContext(ctx)

	// Resolve freight references for this promotion.
	// ResolveFreight returns error if freight doesn't exist or not requested by the stage.
	targetFreightRef, freightCollection, freightErr := api.ResolveFreightRefs(
		ctx,
		r.kargoClient,
		r.rollouts,
		promo,
		stage,
		targetFreight)

	if freightErr != nil {
		// A rollout's child reads the collection its rollout recorded through
		// the API server. As for a Target below, only a failure to reach it
		// leaves the Promotion Running to back off; anything else ends it.
		if !apiserver.IsRetryable(freightErr) {
			return nil, nil, freightErr
		}
		running := promo.Status.DeepCopy()
		running.Phase = kargoapi.PromotionPhaseRunning
		return running, nil, freightErr
	}

	// Make a deep copy of the Promotion to pass to the promotion steps execution
	// engine, which may modify its status.
	workingPromo := promo.DeepCopy()
	workingPromo.Status.Freight = targetFreightRef
	workingPromo.Status.FreightCollection = freightCollection

	// Resolve the Target, if any, that this Promotion promotes Freight to. Its
	// params and labels are exposed to step expressions, which is what allows a
	// single Stage's promotion process to behave differently per destination.
	// Promotions that name no Target promote to the Stage itself and carry no
	// target context, exactly as they did before Targets existed.
	targetCtx, targetErr := promotion.ResolveTargetContext(ctx, r.targets, &promo)
	if targetErr != nil {
		// A Target that does not exist, a controller with no API server to
		// read Targets from, or an answer the API server will keep giving (a
		// credential it refuses, a body that cannot be decoded) ends the
		// Promotion: retrying cannot change the outcome. Only a failure to
		// reach the API server, a timeout or a 5xx say, leaves the Promotion
		// Running so that the error backs off instead of ending it.
		if !apiserver.IsRetryable(targetErr) {
			return nil, nil, targetErr
		}
		running := promo.Status.DeepCopy()
		running.Phase = kargoapi.PromotionPhaseRunning
		return running, nil, targetErr
	}

	// Prepare promotion steps and vars for the promotion execution engine.
	steps := promotion.NewSteps(workingPromo)
	promoCtx := promotion.NewContext(
		workingPromo,
		stage,
		promotion.WithActor(api.CreateActorAnnotationValue(&promo)),
		promotion.WithTargetFreightAlias(targetFreight.Alias),
		promotion.WithTarget(targetCtx),
		promotion.WithUIBaseURL(r.cfg.APIServerBaseURL),
		promotion.WithWorkDir(promotionWorkDir(workingPromo.UID)),
	)
	if err := os.MkdirAll(promotionGitDir(workingPromo.UID), 0o700); err != nil {
		return nil, nil, fmt.Errorf("error creating promotion directory: %w", err)
	}
	if err := os.Mkdir(promoCtx.WorkDir, 0o700); err == nil {
		// If we're working with a fresh directory, we should start the promotion
		// process again from the beginning, but we DON'T clear shared state. This
		// allows individual steps to self-discover that they've run before and
		// examine the results of their own previous execution.
		promoCtx.StartFromStep = 0
		promoCtx.StepExecutionMetadata = nil
		workingPromo.Status.HealthChecks = nil
	} else if !os.IsExist(err) {
		return nil, nil, fmt.Errorf("error creating working directory: %w", err)
	}
	res, err := r.promoEngine.Promote(ctx, promoCtx, steps)
	if err != nil {
		return &workingPromo.Status, nil, err
	}
	workingPromo.Status.Phase = res.Status
	workingPromo.Status.Message = res.Message
	workingPromo.Status.CurrentStep = res.CurrentStep
	workingPromo.Status.StepExecutionMetadata = res.StepExecutionMetadata
	stateJSON, err := res.State.ToJSON()
	if err != nil {
		return &workingPromo.Status, nil, fmt.Errorf("error marshalling state: %w", err)
	}
	workingPromo.Status.State = &apiextensionsv1.JSON{Raw: stateJSON}
	for _, step := range res.HealthChecks {
		inputJSON, err := step.Input.ToJSON()
		if err != nil {
			return &workingPromo.Status, nil, fmt.Errorf("error marshalling health check config: %w", err)
		}
		workingPromo.Status.HealthChecks = append(
			workingPromo.Status.HealthChecks,
			kargoapi.HealthCheckStep{
				Uses:   step.Kind,
				Config: &apiextensionsv1.JSON{Raw: inputJSON},
			},
		)
	}

	logger.Debug("promotion", "phase", workingPromo.Status.Phase)

	if workingPromo.Status.Phase == kargoapi.PromotionPhaseSucceeded {
		// If the stage runs a PromotionRequest, do not trigger reverification for each promotion
		if !stage.IsTargetAware() {
			// Trigger re-verification of the Stage if the promotion succeeded and
			// this is a re-promotion of the same Freight.
			r.maybeTriggerStageReverification(ctx, logger, stage, targetFreight)
		}
	}

	if workingPromo.Status.Phase == kargoapi.PromotionPhaseRunning {
		return &workingPromo.Status, res.RetryAfter, nil
	}

	return &workingPromo.Status, nil, nil
}

func (r *reconciler) maybeTriggerStageReverification(
	ctx context.Context,
	logger *logging.Logger,
	stage *kargoapi.Stage,
	targetFreight *kargoapi.Freight,
) {
	current := stage.Status.FreightHistory.Current()
	if current != nil && current.VerificationHistory.Current() != nil {
		for _, f := range current.Freight {
			if f.Name == targetFreight.Name {
				if err := api.ReverifyStageFreight(
					ctx,
					r.kargoClient,
					types.NamespacedName{
						Namespace: stage.Namespace,
						Name:      stage.Name,
					},
				); err != nil {
					// Log the error, but don't let failure to initiate re-verification
					// prevent the promotion from succeeding.
					logger.Error(err, "error triggering re-verification")
				}
				break
			}
		}
	}
}

// terminatePromotion terminates the given Promotion with a message indicating
// that it was terminated on user request. It does nothing if the Promotion is
// already in a terminal phase.
func (r *reconciler) terminatePromotion(
	ctx context.Context,
	req *kargoapi.AbortPromotionRequest,
	promo *kargoapi.Promotion,
	freight *kargoapi.Freight,
) error {
	logger := logging.LoggerFromContext(ctx)

	if promo.Status.Phase.IsTerminal() {
		logger.Debug("can not terminate Promotion in terminal phase", "phase", promo.Status.Phase)
		return nil
	}

	logger.Info("terminating Promotion")

	// Normally, the actor is inherited from the creator of the Promotion for
	// events. For an abort request, however, we do not want to inherit this
	// as the abort request is not necessarily made by the creator of the
	// Promotion.
	actor := api.FormatEventControllerActor(r.cfg.Name())
	if req.Actor != "" {
		actor = req.Actor
	}

	newStatus := promo.Status.DeepCopy()

	now := &metav1.Time{Time: time.Now()}

	// If a step was running, mark the step as aborted.
	if api.IsCurrentStepRunning(promo) {
		newStatus.StepExecutionMetadata[promo.Status.CurrentStep].Status = kargoapi.PromotionStepStatusAborted
		newStatus.StepExecutionMetadata[promo.Status.CurrentStep].FinishedAt = now
	}

	newStatus.Phase = kargoapi.PromotionPhaseAborted
	if actor != "" {
		newStatus.Message = fmt.Sprintf("Promotion terminated by %s", actor)
	} else {
		newStatus.Message = "Promotion terminated per user request"
	}
	newStatus.FinishedAt = now

	if err := kubeclient.PatchStatus(ctx, r.kargoClient, promo, func(status *kargoapi.PromotionStatus) {
		*status = *newStatus
	}); err != nil {
		return err
	}

	r.recordTerminalMetrics(promo.Namespace, newStatus)

	// Best-effort cleanup of working directory.
	r.cleanupWorkDirFn(ctx, promo.UID)

	evt, err := event.NewPromotionAborted(newStatus.Message, actor, promo, freight)
	if err == nil {
		err = r.sender.Send(ctx, evt)
	}
	if err != nil {
		logger.Error(err, "error sending Promotion aborted event")
	}

	return nil
}

// recordStartMetrics observes how long promo waited before starting at
// startedAt.
func (r *reconciler) recordStartMetrics(promo *kargoapi.Promotion, startedAt time.Time) {
	r.promoMetrics.PendingDuration.WithLabelValues(promo.Namespace).Observe(
		startedAt.Sub(promo.CreationTimestamp.Time).Seconds(),
	)
}

// recordTerminalMetrics counts the Promotion described by the given terminal
// status as completed and observes how long it spent running, both labeled by
// the Project it belongs to and by the phase it finished in. A Promotion that
// reached a terminal phase without ever having started -- one aborted while
// still Pending, for instance -- still counts as completed, but has no running
// time to report.
func (r *reconciler) recordTerminalMetrics(
	project string,
	status *kargoapi.PromotionStatus,
) {
	r.promoMetrics.Completed.WithLabelValues(project, string(status.Phase)).Inc()
	if status.StartedAt == nil || status.FinishedAt == nil {
		return
	}
	r.promoMetrics.Duration.WithLabelValues(
		project,
		string(status.Phase),
	).Observe(status.FinishedAt.Sub(status.StartedAt.Time).Seconds())
}

// setupDeleteCleanup registers an informer event handler that performs
// best-effort working directory cleanup when a Promotion is deleted. This runs
// outside the reconcile loop because deleted objects (without our own finalizer)
// are gone before Reconcile sees them.
func setupDeleteCleanup(
	ctx context.Context,
	mgr manager.Manager,
	shardPredicate controller.ResponsibleFor[kargoapi.Promotion],
	cleanupFn func(ctx context.Context, promoUID types.UID),
) error {
	informer, err := mgr.GetCache().GetInformer(ctx, &kargoapi.Promotion{})
	if err != nil {
		return fmt.Errorf("getting Promotion informer: %w", err)
	}

	logger := logging.LoggerFromContext(ctx)

	_, err = informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		DeleteFunc: func(obj any) {
			meta, extractErr := extractDeletedObject(obj)
			if extractErr != nil {
				logger.Error(extractErr, "failed to extract deleted Promotion object")
				return
			}
			if !shardPredicate.IsResponsible(meta) {
				return
			}
			cleanupCtx := logging.ContextWithLogger(ctx, logger.WithValues(
				"namespace", meta.GetNamespace(),
				"promotion", meta.GetName(),
			))
			cleanupFn(cleanupCtx, meta.GetUID())
		},
	})
	if err != nil {
		return fmt.Errorf("adding Promotion delete event handler: %w", err)
	}

	return nil
}

// extractDeletedObject extracts a client.Object from a delete event payload,
// handling tombstones from missed deletes during watch reconnection.
func extractDeletedObject(obj any) (client.Object, error) {
	if o, ok := obj.(client.Object); ok {
		return o, nil
	}
	tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown)
	if !ok {
		return nil, fmt.Errorf("unexpected object type: %T", obj)
	}
	o, ok := tombstone.Obj.(client.Object)
	if !ok {
		return nil, fmt.Errorf("tombstone contained unexpected type: %T", tombstone.Obj)
	}
	return o, nil
}

// promotionDir returns the path to the temporary directory that holds all of a
// Promotion's on-disk state, based on its UID. It contains the working
// directory that promotion steps operate in and a sibling directory for
// storage that is managed by Kargo itself.
func promotionDir(promoUID types.UID) string {
	return filepath.Join(os.TempDir(), "promotion-"+string(promoUID))
}

// promotionGitDir returns the path to the directory, beside a Promotion's
// working directory, in which Kargo stores Git repositories.
func promotionGitDir(promoUID types.UID) string {
	return filepath.Join(promotionDir(promoUID), promotion.GitStorageDirName)
}

// promotionWorkDir returns the path to the temporary working directory for a
// Promotion, based on its UID.
func promotionWorkDir(promoUID types.UID) string {
	return filepath.Join(promotionDir(promoUID), promotion.WorkDirName)
}

// cleanupWorkDir removes the temporary directory for a Promotion, including its
// working directory. This is safe to call even if the directory does not exist.
func (r *reconciler) cleanupWorkDir(ctx context.Context, promoUID types.UID) {
	dir := promotionDir(promoUID)
	logger := logging.LoggerFromContext(ctx)
	logger.Debug("removing promotion directory", "path", dir)
	if err := os.RemoveAll(dir); err != nil {
		logger.Error(err, "could not remove promotion directory", "path", dir)
	}
}

var defaultRequeueInterval = 5 * time.Minute

// minSuggestedRequeueInterval is the lower bound enforced on a poll interval
// suggested by a step (via StepResult.RetryAfter). Reconciling a Promotion too
// frequently raises CPU usage sharply and, with enough concurrent Promotions,
// reduces overall throughput. Enforcing the floor centrally guarantees no step
// -- now or in the future -- can drive a pathologically short interval.
var minSuggestedRequeueInterval = 10 * time.Second

// minTimeoutRequeueInterval is the shortest interval used to requeue a
// Promotion so that a step's timeout deadline is checked promptly. It
// guarantees the interval is always positive.
const minTimeoutRequeueInterval = time.Second

func calculateRequeueInterval(
	ctx context.Context,
	p *kargoapi.Promotion,
	suggestedRequeueInterval *time.Duration,
) time.Duration {
	requeueInterval := defaultRequeueInterval
	if suggestedRequeueInterval != nil {
		requeueInterval = *suggestedRequeueInterval
		// A step's suggested interval is only a suggestion; clamp it to the floor.
		if requeueInterval < minSuggestedRequeueInterval {
			logging.LoggerFromContext(ctx).Debug(
				"clamping suggested requeue interval to minimum",
				"suggested", requeueInterval.String(),
				"minimum", minSuggestedRequeueInterval.String(),
			)
			requeueInterval = minSuggestedRequeueInterval
		}
	}

	// Ensure we have a step for the current step index.
	if int(p.Status.CurrentStep) >= len(p.Spec.Steps) {
		return requeueInterval
	}

	step := p.Spec.Steps[p.Status.CurrentStep]
	reg, err := promotion.DefaultStepRunnerRegistry.Get(step.Uses)
	if err != nil {
		logging.LoggerFromContext(ctx).Error(err, err.Error())
		return requeueInterval
	}
	timeout := step.Retry.GetTimeout(reg.Metadata.DefaultTimeout)

	// If the timeout is 0 (no timeout), we should requeue at the full interval.
	if timeout == 0 {
		return requeueInterval
	}

	// Ensure we have an execution metadata entry for the current step.
	if int(p.Status.CurrentStep) >= len(p.Status.StepExecutionMetadata) {
		return requeueInterval
	}

	md := p.Status.StepExecutionMetadata[p.Status.CurrentStep]
	targetTimeout := md.StartedAt.Add(timeout)
	if targetTimeout.Before(time.Now().Add(requeueInterval)) {
		// controller-runtime only requeues when RequeueAfter is positive, so
		// never return a non-positive interval if the deadline has just passed.
		return max(time.Until(targetTimeout), minTimeoutRequeueInterval)
	}
	return requeueInterval
}

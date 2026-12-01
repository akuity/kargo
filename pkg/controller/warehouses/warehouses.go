package warehouses

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/expr-lang/expr"
	"github.com/kelseyhightower/envconfig"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/conditions"
	"github.com/akuity/kargo/pkg/controller"
	"github.com/akuity/kargo/pkg/controller/metrics"
	"github.com/akuity/kargo/pkg/credentials"
	kargoEvent "github.com/akuity/kargo/pkg/event"
	"github.com/akuity/kargo/pkg/expressions/function"
	"github.com/akuity/kargo/pkg/kargo"
	"github.com/akuity/kargo/pkg/kubeclient"
	"github.com/akuity/kargo/pkg/logging"
	intpredicate "github.com/akuity/kargo/pkg/predicate"
	"github.com/akuity/kargo/pkg/subscription"
	"github.com/akuity/kargo/pkg/telemetry"
)

type ReconcilerConfig struct {
	IsDefaultController       bool          `envconfig:"IS_DEFAULT_CONTROLLER"`
	ShardName                 string        `envconfig:"SHARD_NAME"`
	MaxConcurrentReconciles   int           `envconfig:"MAX_CONCURRENT_WAREHOUSE_RECONCILES" default:"4"`
	MinReconciliationInterval time.Duration `envconfig:"MIN_WAREHOUSE_RECONCILIATION_INTERVAL"`
}

func ReconcilerConfigFromEnv() ReconcilerConfig {
	cfg := ReconcilerConfig{}
	envconfig.MustProcess("", &cfg)
	return cfg
}

// Name returns the name of the Warehouse controller.
func (c ReconcilerConfig) Name() string {
	const name = "warehouse-controller"
	if c.ShardName != "" {
		return name + "-" + c.ShardName
	}
	return name
}

// reconciler reconciles Warehouse resources.
type reconciler struct {
	client             client.Client
	credentialsDB      credentials.Database
	subscriberRegistry subscription.SubscriberRegistry
	cfg                ReconcilerConfig
	shardPredicate     controller.ResponsibleFor[kargoapi.Warehouse]
	eventSender        kargoEvent.Sender
	// whMetrics is nil without a manager, as in tests; nothing is recorded.
	whMetrics *metrics.WarehouseMetrics

	// The following behaviors are overridable for testing purposes:

	discoverArtifactsFn func(
		ctx context.Context,
		project string,
		subs []kargoapi.RepoSubscription,
		last *kargoapi.DiscoveredArtifacts,
	) (*kargoapi.DiscoveredArtifacts, error)

	buildFreightFromLatestArtifactsFn func(string, *kargoapi.DiscoveredArtifacts) (*kargoapi.Freight, error)

	createFreightFn func(context.Context, client.Object, ...client.CreateOption) error

	patchStatusFn func(context.Context, *kargoapi.Warehouse, func(*kargoapi.WarehouseStatus)) error
}

// SetupReconcilerWithManager initializes a reconciler for Warehouse resources
// and registers it with the provided Manager.
func SetupReconcilerWithManager(
	ctx context.Context,
	mgr manager.Manager,
	credentialsDB credentials.Database,
	subscriberRegistry subscription.SubscriberRegistry,
	cfg ReconcilerConfig,
	eventSender kargoEvent.Sender,
) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&kargoapi.Warehouse{}).
		WithEventFilter(controller.ResponsibleFor[client.Object]{
			IsDefaultController: cfg.IsDefaultController,
			ShardName:           cfg.ShardName,
		}).
		WithEventFilter(intpredicate.IgnoreDelete[client.Object]{}).
		WithEventFilter(
			predicate.Or(
				predicate.GenerationChangedPredicate{},
				kargo.RefreshRequested{},
			),
		).
		WithOptions(controller.CommonOptions(cfg.MaxConcurrentReconciles)).
		Complete(newReconciler(
			mgr.GetClient(),
			credentialsDB,
			subscriberRegistry,
			cfg,
			eventSender,
		)); err != nil {
		return fmt.Errorf("error building Warehouse reconciler: %w", err)
	}

	logging.LoggerFromContext(ctx).Info(
		"Initialized Warehouse reconciler",
		"maxConcurrentReconciles", cfg.MaxConcurrentReconciles,
	)

	return nil
}

func newReconciler(
	kubeClient client.Client,
	credentialsDB credentials.Database,
	subscriberRegistry subscription.SubscriberRegistry,
	cfg ReconcilerConfig,
	eventSender kargoEvent.Sender,
) *reconciler {
	r := &reconciler{
		client:             kubeClient,
		credentialsDB:      credentialsDB,
		subscriberRegistry: subscriberRegistry,
		cfg:                cfg,
		eventSender:        eventSender,
		shardPredicate: controller.ResponsibleFor[kargoapi.Warehouse]{
			IsDefaultController: cfg.IsDefaultController,
			ShardName:           cfg.ShardName,
		},
		whMetrics: metrics.NewWarehouseMetrics(kubeClient),
	}
	r.discoverArtifactsFn = r.discoverArtifacts
	r.buildFreightFromLatestArtifactsFn = r.buildFreightFromLatestArtifacts
	r.patchStatusFn = r.patchStatus
	r.createFreightFn = r.createFreightIfAbsent
	return r
}

// tracer is the instrumentation scope under which this package's spans are
// recorded.
var tracer = otel.Tracer("github.com/akuity/kargo/pkg/controller/warehouses")

// Reconcile is part of the main Kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
func (r *reconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (_ ctrl.Result, err error) {
	ctx = telemetry.ContextWithAttributes(
		ctx,
		telemetry.ProjectKey.String(req.Namespace),
		telemetry.WarehouseKey.String(req.Name),
	)
	ctx, span := telemetry.StartSpan(ctx, tracer, "Reconcile Warehouse")
	defer func() {
		telemetry.RecordErrorCtx(ctx, span, err)
		span.End()
	}()
	ctx = telemetry.ContextWithLogValues(ctx)

	logger := logging.LoggerFromContext(ctx)

	logger = logger.WithValues(
		"namespace", req.Namespace,
		"warehouse", req.Name,
	)
	ctx = logging.ContextWithLogger(ctx, logger)
	logger.Debug("reconciling Warehouse")

	// Find the Warehouse
	warehouse, err := api.GetWarehouse(ctx, r.client, req.NamespacedName)
	if err != nil {
		return ctrl.Result{}, err
	}
	if warehouse == nil {
		// Ignore if not found. This can happen if the Warehouse was deleted after
		// the current reconciliation request was issued.
		return ctrl.Result{}, nil
	}

	if !r.shardPredicate.IsResponsible(warehouse) {
		logger.Debug("ignoring Warehouse because it is not assigned to this shard")
		return ctrl.Result{}, nil
	}

	// Link to the span that requested an unhandled refresh, e.g. a webhook's.
	if token, ok := api.RefreshAnnotationValue(warehouse.GetAnnotations()); ok &&
		token != warehouse.Status.LastHandledRefresh {
		telemetry.LinkRefresh(ctx, warehouse)
	}

	newStatus, err := r.syncWarehouse(ctx, warehouse)
	if err != nil {
		logger.Error(err, "error syncing Warehouse")
	}

	updateErr := r.patchStatusFn(
		ctx,
		warehouse,
		func(status *kargoapi.WarehouseStatus) {
			*status = newStatus
		},
	)
	if updateErr != nil {
		logger.Error(updateErr, "error updating Warehouse status")
	}

	// If we had no error, but couldn't update, then we DO have an error. But we
	// do it this way so that a failure to update is never counted as THE failure
	// when something else more serious occurred first.
	if err == nil {
		err = updateErr
	}
	logger.Debug("done reconciling Warehouse")

	// Controller runtime automatically gives us a progressive backoff if err is
	// not nil
	if err != nil {
		return ctrl.Result{}, err
	}

	// Everything succeeded, look for new changes on the defined interval.
	return ctrl.Result{
		RequeueAfter: warehouse.GetInterval(r.cfg.MinReconciliationInterval),
	}, nil
}

func (r *reconciler) syncWarehouse(
	ctx context.Context,
	warehouse *kargoapi.Warehouse,
) (kargoapi.WarehouseStatus, error) {
	logger := logging.LoggerFromContext(ctx)

	status := *warehouse.Status.DeepCopy()

	// Record the current refresh token as having been handled.
	if token, ok := api.RefreshAnnotationValue(warehouse.GetAnnotations()); ok {
		status.LastHandledRefresh = token
	}

	// Discover the latest artifacts.
	if shouldDiscoverArtifacts(warehouse, status.LastHandledRefresh) {
		// As this is a long-running operation, we need to update the status
		// conditions to reflect that we are currently reconciling.
		conditions.Set(
			&status,
			&metav1.Condition{
				Type:   kargoapi.ConditionTypeReconciling,
				Status: metav1.ConditionTrue,
				Reason: "ScheduledDiscovery",
				Message: fmt.Sprintf(
					"Discovering artifacts for %d subscriptions",
					len(warehouse.Spec.InternalSubscriptions),
				),
				ObservedGeneration: warehouse.GetGeneration(),
			},
			&metav1.Condition{
				Type:               kargoapi.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             "DiscoveryInProgress",
				Message:            "Waiting for discovery to complete",
				ObservedGeneration: warehouse.GetGeneration(),
			},
			&metav1.Condition{
				Type:               kargoapi.ConditionTypeHealthy,
				Status:             metav1.ConditionUnknown,
				Reason:             "Pending",
				Message:            "Health status cannot be determined until artifact discovery is finished",
				ObservedGeneration: warehouse.GetGeneration(),
			},
		)
		conditions.Delete(&status, kargoapi.ConditionTypeFreightCreationCriteriaSatisfied)
		conditions.Delete(&status, kargoapi.ConditionTypeFreightCreated)
		if err := r.patchStatusFn(ctx, warehouse, func(s *kargoapi.WarehouseStatus) {
			s.SetConditions(status.GetConditions())
		}); err != nil {
			logger.Error(err, "error updating Warehouse status")
		}

		// Pass the previously discovered artifacts so subscribers can
		// short-circuit expensive work (e.g. via git ls-remote) when nothing
		// relevant has changed. Only do so when the spec is unchanged since that
		// discovery; otherwise a spec change (e.g. includePaths) would be ignored.
		var lastArtifacts *kargoapi.DiscoveredArtifacts
		if warehouse.Status.ObservedGeneration == warehouse.GetGeneration() {
			lastArtifacts = warehouse.Status.DiscoveredArtifacts
		}
		discoveryStart := time.Now()
		discoverCtx, discoverSpan := telemetry.StartSpanIn(
			ctx,
			telemetry.CategoryDiscovery,
			tracer,
			"Discover artifacts",
		)
		if discoverSpan.IsRecording() {
			discoverSpan.SetAttributes(
				telemetry.SubscriptionsKey.Int(len(warehouse.Spec.InternalSubscriptions)),
			)
		}
		discoveredArtifacts, err := r.discoverArtifactsFn(
			discoverCtx,
			warehouse.Namespace,
			warehouse.Spec.InternalSubscriptions,
			lastArtifacts,
		)
		telemetry.RecordErrorCtx(discoverCtx, discoverSpan, err)
		discoverSpan.End()
		if err == nil {
			r.recordDiscoveryMetrics(warehouse, time.Since(discoveryStart), discoveredArtifacts)
		}
		if err != nil {
			// Mark the Warehouse as unhealthy and not ready if we failed to
			// discover artifacts.
			conditions.Set(
				&status,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionFalse,
					Reason:             "DiscoveryFailed",
					Message:            fmt.Sprintf("Unable to discover artifacts: %s", err.Error()),
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "DiscoveryFailure",
					Message:            fmt.Sprintf("Artifact discovery failed: %s", err.Error()),
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
			return status, fmt.Errorf("error discovering artifacts: %w", err)
		}
		logger.Debug("discovered latest artifacts")

		// Update the status with the discovered artifacts, and mark the
		// Warehouse as healthy.
		status.DiscoveredArtifacts = discoveredArtifacts
	}

	// At this point, we have successfully discovered the latest artifacts
	// for the Warehouse using the current subscriptions.
	status.ObservedGeneration = warehouse.GetGeneration()

	// Validate the discovered artifacts.
	if !validateDiscoveredArtifacts(warehouse, &status) {
		// If validation returned false, the Healthy and Ready conditions will
		// already have been updated appropriately.

		// Remove the reconciling condition and return early if the validation
		// failed. We do not return an error here, to prevent a requeue loop
		// which would cause unnecessary pressure on the upstream sources.
		conditions.Delete(&status, kargoapi.ConditionTypeReconciling)
		return status, nil
	}

	// Automatically create a Freight from the latest discovered artifacts
	// if the Warehouse is configured to do so.
	if pol := warehouse.Spec.FreightCreationPolicy; pol == kargoapi.FreightCreationPolicyAutomatic || pol == "" {
		criteriaSatisfied, err := freightCreationCriteriaSatisfied(ctx,
			warehouse.Spec.FreightCreationCriteria,
			status.DiscoveredArtifacts,
		)
		if err != nil {
			logger.Error(err, "error evaluating freight creation criteria")
			msg := fmt.Sprintf(
				"Evaluation of Freight creation criteria failed: %s", err.Error(),
			)
			conditions.Set(
				&status,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionFalse,
					Reason:             "CriteriaEvaluationFailed",
					Message:            msg,
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "CriteriaEvaluationFailed",
					Message:            msg,
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
			conditions.Delete(&status, kargoapi.ConditionTypeReconciling)
			// return a nil error to avoid a requeue loop since subsequent
			// retries are not going to make the expression any more valid.
			return status, nil
		}
		if !criteriaSatisfied {
			logger.Debug("freight creation criteria not satisfied; skipping freight creation")
			conditions.Set(
				&status,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeFreightCreationCriteriaSatisfied,
					Status:             metav1.ConditionFalse,
					Reason:             "CriteriaNotSatisfied",
					Message:            "Freight creation criteria were not satisfied",
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
		} else {
			logger.Debug("freight creation criteria satisfied")
			// Mark the Warehouse as reconciling while we create the Freight.
			//
			// As this should be a quick operation, we do not issue an immediate
			// patch to the Warehouse status. However, we do update the conditions
			// to reflect current state to ensure they're correct if we run into
			// an error, after which the status will be patched.
			conditions.Set(
				&status,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReconciling,
					Status:             metav1.ConditionTrue,
					Reason:             "FreightCreationInProgress",
					Message:            "Creating Freight from latest artifacts",
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "AwaitingFreightCreation",
					Message:            "Freight creation from latest artifacts is in progress",
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionUnknown,
					Reason:             "Pending",
					Message:            "Health status cannot be determined until Freight creation is finished",
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeFreightCreationCriteriaSatisfied,
					Status:             metav1.ConditionTrue,
					Reason:             "CriteriaSatisfied",
					Message:            "Freight creation criteria satisfied",
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)

			// Build Freight from the latest discovered artifacts.
			freight, err := r.buildFreightFromLatestArtifactsFn(warehouse.Namespace, status.DiscoveredArtifacts)
			if err != nil {
				// Make the error visible in the status and mark the Warehouse as
				// not ready.
				msg := fmt.Sprintf(
					"Error building Freight from latest artifacts: %s",
					err.Error(),
				)
				conditions.Set(
					&status,
					&metav1.Condition{
						Type:               kargoapi.ConditionTypeHealthy,
						Status:             metav1.ConditionFalse,
						Reason:             "FreightBuildFailure",
						Message:            msg,
						ObservedGeneration: warehouse.GetGeneration(),
					},
					&metav1.Condition{
						Type:               kargoapi.ConditionTypeReady,
						Status:             metav1.ConditionFalse,
						Reason:             "FreightBuildFailure",
						Message:            msg,
						ObservedGeneration: warehouse.GetGeneration(),
					},
				)
				return status, fmt.Errorf("failed to build Freight from latest artifacts: %w", err)
			}

			freight.Origin = kargoapi.FreightOrigin{
				Kind: kargoapi.FreightOriginKindWarehouse,
				Name: warehouse.Name,
			}
			// The ID includes the Origin; it must match the webhook's.
			freight.Name = api.GenerateFreightID(freight)

			// Attempt to create the Freight, in a span the Freight records. Its
			// attributes on the reconcile span are part of that span's work.
			var createOpts []trace.SpanStartOption
			if span := trace.SpanFromContext(ctx); span.IsRecording() &&
				telemetry.CategoryEnabled(telemetry.CategoryDiscovery) {
				freightAttrs := append(
					[]attribute.KeyValue{telemetry.FreightKey.String(freight.Name)},
					telemetry.FreightDetailAttributes(freight)...,
				)
				span.SetAttributes(freightAttrs...)
				createOpts = append(createOpts, trace.WithAttributes(freightAttrs...))
			}
			createCtx, createSpan := telemetry.StartSpanIn(
				ctx,
				telemetry.CategoryDiscovery,
				tracer,
				"Create Freight",
				createOpts...,
			)
			telemetry.SetTraceParentAnnotation(createCtx, freight)
			err = r.createFreightFn(createCtx, freight)
			createSpan.SetAttributes(telemetry.FreightCreatedKey.Bool(err == nil))
			if !apierrors.IsAlreadyExists(err) {
				telemetry.RecordErrorCtx(createCtx, createSpan, err)
			}
			createSpan.End()
			if err != nil {
				if !apierrors.IsAlreadyExists(err) {
					// Make the error visible in the status and mark the Warehouse as
					// not ready.
					msg := fmt.Sprintf(
						"Error creating Freight %q in namespace %q: %s",
						freight.Name,
						freight.Namespace,
						err.Error(),
					)
					conditions.Set(
						&status,
						&metav1.Condition{
							Type:               kargoapi.ConditionTypeHealthy,
							Status:             metav1.ConditionFalse,
							Reason:             "FreightBuildFailure",
							Message:            msg,
							ObservedGeneration: warehouse.GetGeneration(),
						},
						&metav1.Condition{
							Type:               kargoapi.ConditionTypeReady,
							Status:             metav1.ConditionFalse,
							Reason:             "FreightCreationFailure",
							Message:            msg,
							ObservedGeneration: warehouse.GetGeneration(),
						},
					)
					return status, fmt.Errorf(
						"error creating Freight %q in namespace %q: %w",
						freight.Name,
						freight.Namespace,
						err,
					)
				}
				conditions.Set(
					&status,
					&metav1.Condition{
						Type:               kargoapi.ConditionTypeFreightCreated,
						Status:             metav1.ConditionFalse,
						Reason:             "AlreadyExists",
						Message:            "Freight composed of the newest artifacts already exists",
						ObservedGeneration: warehouse.GetGeneration(),
					},
				)
			} else {
				if r.whMetrics != nil {
					r.whMetrics.FreightCreated.WithLabelValues(warehouse.Namespace).Inc()
				}
				logger.Debug(
					"created Freight",
					"freight", freight.Name,
					"namespace", freight.Namespace,
				)
				conditions.Set(
					&status,
					&metav1.Condition{
						Type:               kargoapi.ConditionTypeFreightCreated,
						Status:             metav1.ConditionTrue,
						Reason:             "NewFreight",
						Message:            "No Freight composed of the newest artifacts already existed",
						ObservedGeneration: warehouse.GetGeneration(),
					},
				)
				if r.eventSender != nil {
					evt, err := kargoEvent.NewFreightCreated(
						"Freight created from discovered artifacts",
						api.FormatEventControllerActor(r.cfg.Name()),
						freight,
					)
					if err == nil {
						err = r.eventSender.Send(ctx, evt)
					}
					if err != nil {
						logger.Error(err, "failed to send FreightCreated event",
							"freight", freight.Name)
					}
				}
			}

			status.LastFreightID = freight.Name
		}
	}

	// Make all conditions reflect success
	msg := fmt.Sprintf(
		"Successfully discovered artifacts from %d subscriptions",
		len(warehouse.Spec.InternalSubscriptions),
	)
	conditions.Set(
		&status,
		&metav1.Condition{
			Type:               kargoapi.ConditionTypeHealthy,
			Status:             metav1.ConditionTrue,
			Reason:             "ReconciliationSucceeded",
			ObservedGeneration: warehouse.GetGeneration(),
		},
	)
	conditions.Set(
		&status,
		&metav1.Condition{
			Type:               kargoapi.ConditionTypeReady,
			Status:             metav1.ConditionTrue,
			Reason:             "ArtifactsDiscovered",
			Message:            msg,
			ObservedGeneration: warehouse.GetGeneration(),
		},
	)
	conditions.Delete(&status, kargoapi.ConditionTypeReconciling)

	return status, nil
}

func (r *reconciler) discoverArtifacts(
	ctx context.Context,
	project string,
	subs []kargoapi.RepoSubscription,
	last *kargoapi.DiscoveredArtifacts,
) (*kargoapi.DiscoveredArtifacts, error) {
	discovered := &kargoapi.DiscoveredArtifacts{
		Charts:  []kargoapi.ChartDiscoveryResult{},
		Git:     []kargoapi.GitDiscoveryResult{},
		Images:  []kargoapi.ImageDiscoveryResult{},
		Results: []kargoapi.DiscoveryResult{},
	}
	// Pair each subscription with its prior result positionally within a type:
	// the Nth Git subscription pairs with the Nth prior GitDiscoveryResult. This
	// assumes subs and last are from the same generation, which the caller
	// guarantees. The range index can't serve as the position because subs mixes
	// subscription types while prevGit holds only Git results.
	var prevGit []kargoapi.GitDiscoveryResult
	if last != nil {
		prevGit = last.Git
	}
	var gitIdx int
	for _, sub := range subs {
		subReg, err := r.subscriberRegistry.Get(ctx, sub)
		if err != nil {
			r.recordDiscoveryFailure(project, sub)
			return nil,
				fmt.Errorf("error finding subscriber for subscription: %w", err)
		}
		// The registration's value is a factory function
		subscriber, err := subReg.Value(ctx, r.credentialsDB)
		if err != nil {
			r.recordDiscoveryFailure(project, sub)
			return nil, fmt.Errorf("error instantiating subscriber: %w", err)
		}
		// Pair the subscription with its prior result, if any. Only Git
		// subscriptions currently make use of it.
		var lastResult any
		if sub.Git != nil {
			if gitIdx < len(prevGit) {
				lastResult = prevGit[gitIdx]
			}
			gitIdx++
		}
		// TODO(krancour): Discovery relies on stall detection in the underlying
		// implementations (git's low-speed abort; ResponseHeaderTimeout on
		// registry/repository HTTP transports) to keep a dead connection from
		// hanging a reconcile indefinitely. Those measures bound "no progress," not
		// total duration, so a healthy-but-slow transfer is never cut off. If they
		// should ever prove insufficient, setting a per-subscription deadline from
		// ctx here is the natural next step.
		subCtx, span := startDiscoverySpan(ctx, sub)
		res, err := subscriber.DiscoverArtifacts(subCtx, project, sub, lastResult)
		endDiscoverySpan(subCtx, span, res, err)
		if err != nil {
			r.recordDiscoveryFailure(project, sub)
			return nil, fmt.Errorf("error discovering artifacts: %w", err)
		}
		switch typedRes := res.(type) {
		case kargoapi.ChartDiscoveryResult:
			discovered.Charts = append(discovered.Charts, typedRes)
		case kargoapi.GitDiscoveryResult:
			discovered.Git = append(discovered.Git, typedRes)
		case kargoapi.ImageDiscoveryResult:
			discovered.Images = append(discovered.Images, typedRes)
		case kargoapi.DiscoveryResult:
			discovered.Results = append(discovered.Results, typedRes)
		default:
			r.recordDiscoveryFailure(project, sub)
			return nil, fmt.Errorf(
				"subscriber returned unrecognized result type %T", typedRes,
			)
		}
	}
	discovered.DiscoveredAt = metav1.Now()
	return discovered, nil
}

// recordDiscoveryMetrics observes a successful discovery's duration and the
// time since the previous one, if any.
func (r *reconciler) recordDiscoveryMetrics(
	warehouse *kargoapi.Warehouse,
	took time.Duration,
	discovered *kargoapi.DiscoveredArtifacts,
) {
	if r.whMetrics == nil {
		return
	}
	project := warehouse.Namespace
	r.whMetrics.DiscoveryDuration.WithLabelValues(project).Observe(took.Seconds())
	prev := warehouse.Status.DiscoveredArtifacts
	if prev == nil || prev.DiscoveredAt.IsZero() || discovered == nil || discovered.DiscoveredAt.IsZero() {
		return
	}
	r.whMetrics.DiscoveryInterval.WithLabelValues(project).Observe(
		discovered.DiscoveredAt.Sub(prev.DiscoveredAt.Time).Seconds(),
	)
}

// recordDiscoveryFailure counts a failed discovery of sub.
func (r *reconciler) recordDiscoveryFailure(project string, sub kargoapi.RepoSubscription) {
	if r.whMetrics == nil {
		return
	}
	subType := "other"
	switch {
	case sub.Git != nil:
		subType = "git"
	case sub.Image != nil:
		subType = "image"
	case sub.Chart != nil:
		subType = "chart"
	}
	r.whMetrics.DiscoveryFailures.WithLabelValues(project, subType).Inc()
}

// startDiscoverySpan starts the span for one subscription's discovery.
func startDiscoverySpan(
	ctx context.Context,
	sub kargoapi.RepoSubscription,
) (context.Context, trace.Span) {
	if !telemetry.CategoryEnabled(telemetry.CategoryDiscovery) {
		return ctx, noop.Span{}
	}
	kind, repo := "other", ""
	switch {
	case sub.Git != nil:
		kind, repo = "git", sub.Git.RepoURL
	case sub.Image != nil:
		kind, repo = "image", sub.Image.RepoURL
	case sub.Chart != nil:
		kind, repo = "chart", sub.Chart.RepoURL
	}
	return telemetry.StartSpan(
		ctx,
		tracer,
		"Discover "+kind,
		trace.WithAttributes(
			telemetry.SubscriptionKindKey.String(kind),
			telemetry.SubscriptionRepoKey.String(telemetry.SanitizeURL(repo)),
		),
	)
}

// endDiscoverySpan records what a subscription discovered, newest first, and
// ends its span.
func endDiscoverySpan(
	ctx context.Context,
	span trace.Span,
	res any,
	err error,
) {
	defer span.End()
	if err != nil {
		telemetry.RecordErrorCtx(ctx, span, err)
		return
	}
	if !span.IsRecording() {
		return
	}
	switch r := res.(type) {
	case kargoapi.GitDiscoveryResult:
		span.SetAttributes(telemetry.DiscoveredKey.Int(len(r.Commits)))
		if len(r.Commits) > 0 {
			span.SetAttributes(
				telemetry.VCSCommitKey.String(r.Commits[0].ID),
				telemetry.DiscoveredNewestKey.String(r.Commits[0].ID),
			)
		}
	case kargoapi.ImageDiscoveryResult:
		span.SetAttributes(telemetry.DiscoveredKey.Int(len(r.References)))
		if len(r.References) > 0 {
			span.SetAttributes(telemetry.DiscoveredNewestKey.String(r.References[0].Tag))
		}
	case kargoapi.ChartDiscoveryResult:
		span.SetAttributes(telemetry.DiscoveredKey.Int(len(r.Versions)))
		if len(r.Versions) > 0 {
			span.SetAttributes(telemetry.DiscoveredNewestKey.String(r.Versions[0]))
		}
	case kargoapi.DiscoveryResult:
		span.SetAttributes(telemetry.DiscoveredKey.Int(len(r.ArtifactReferences)))
	}
}

func (r *reconciler) buildFreightFromLatestArtifacts(
	namespace string,
	artifacts *kargoapi.DiscoveredArtifacts,
) (*kargoapi.Freight, error) {
	if artifacts == nil {
		return nil, fmt.Errorf("no artifacts discovered")
	}

	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
		},
	}

	for _, result := range artifacts.Git {
		if len(result.Commits) == 0 {
			return nil, fmt.Errorf("no commits discovered for repository %q", result.RepoURL)
		}
		latestCommit := result.Commits[0]
		freight.Commits = append(freight.Commits, kargoapi.GitCommit{
			RepoURL:          result.RepoURL,
			ID:               latestCommit.ID,
			Branch:           latestCommit.Branch,
			Tag:              latestCommit.Tag,
			Message:          latestCommit.Subject,
			Author:           latestCommit.Author,
			Committer:        latestCommit.Committer,
			SubscriptionName: result.SubscriptionName,
		})
	}

	for _, result := range artifacts.Images {
		if len(result.References) == 0 {
			return nil, fmt.Errorf("no images discovered for repository %q", result.RepoURL)
		}
		latestImage := result.References[0]
		freight.Images = append(freight.Images, kargoapi.Image{
			RepoURL:          result.RepoURL,
			Tag:              latestImage.Tag,
			Digest:           latestImage.Digest,
			Annotations:      latestImage.Annotations,
			SubscriptionName: result.SubscriptionName,
		})
	}

	for _, result := range artifacts.Charts {
		if len(result.Versions) == 0 {
			return nil, fmt.Errorf(
				"no versions discovered for chart %q from repository %q",
				result.RepoURL,
				result.Name,
			)
		}
		latestChart := result.Versions[0]
		freight.Charts = append(freight.Charts, kargoapi.Chart{
			RepoURL:          result.RepoURL,
			Name:             result.Name,
			Version:          latestChart,
			SubscriptionName: result.SubscriptionName,
		})
	}

	for _, result := range artifacts.Results {
		if len(result.ArtifactReferences) == 0 {
			return nil, errors.New("no versions discovered for subscription")
		}
		freight.Artifacts = append(
			freight.Artifacts,
			result.ArtifactReferences[0],
		)
	}

	return freight, nil
}

// createFreightIfAbsent returns AlreadyExists without an API call when the
// cache holds the Freight; otherwise it creates it.
// Freight deleted but still cached is re-created on the next poll.
func (r *reconciler) createFreightIfAbsent(
	ctx context.Context,
	obj client.Object,
	opts ...client.CreateOption,
) error {
	err := r.client.Get(ctx, client.ObjectKeyFromObject(obj), &kargoapi.Freight{})
	if err == nil {
		return apierrors.NewAlreadyExists(
			kargoapi.GroupVersion.WithResource("freights").GroupResource(),
			obj.GetName(),
		)
	}
	if !apierrors.IsNotFound(err) {
		logging.LoggerFromContext(ctx).Error(
			err, "error checking cache for Freight; creating it",
			"freight", obj.GetName(),
		)
	}
	return r.client.Create(ctx, obj, opts...)
}

func (r *reconciler) patchStatus(
	ctx context.Context,
	warehouse *kargoapi.Warehouse,
	update func(*kargoapi.WarehouseStatus),
) error {
	return kubeclient.PatchStatus(ctx, r.client, warehouse, update)
}

// validateDiscoveredArtifacts validates the discovered artifacts and updates
// the Warehouse status with the results. Returns true if the artifacts are
// valid, false otherwise.
func validateDiscoveredArtifacts(
	warehouse *kargoapi.Warehouse,
	newStatus *kargoapi.WarehouseStatus,
) bool {
	artifacts := newStatus.DiscoveredArtifacts

	if artifacts == nil ||
		len(artifacts.Git)+
			len(artifacts.Images)+
			len(artifacts.Charts)+
			len(artifacts.Results) == 0 {
		message := "No artifacts discovered"
		conditions.Set(
			newStatus,
			&metav1.Condition{
				Type:               kargoapi.ConditionTypeHealthy,
				Status:             metav1.ConditionFalse,
				Reason:             "MissingArtifacts",
				Message:            message,
				ObservedGeneration: warehouse.GetGeneration(),
			},
			&metav1.Condition{
				Type:               kargoapi.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             "MissingArtifacts",
				Message:            message,
				ObservedGeneration: warehouse.GetGeneration(),
			},
		)
		return false
	}

	var subscriptions int
	var commits int
	for _, artifact := range artifacts.Git {
		count := len(artifact.Commits)

		if count == 0 {
			message := fmt.Sprintf("No commits discovered for Git repository %q", artifact.RepoURL)
			conditions.Set(
				newStatus,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionFalse,
					Reason:             "NoCommitsDiscovered",
					Message:            message,
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "MissingCommits",
					Message:            message,
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
			return false
		}

		subscriptions++
		commits += count
	}

	var images int
	for _, artifact := range artifacts.Images {
		count := len(artifact.References)

		if count == 0 {
			message := fmt.Sprintf("No references discovered for image repository %q", artifact.RepoURL)
			conditions.Set(
				newStatus,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionFalse,
					Reason:             "NoImageReferencesDiscovered",
					Message:            message,
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "MissingImageReferences",
					Message:            message,
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
			return false
		}

		subscriptions++
		images += count
	}

	var charts int
	for _, artifact := range artifacts.Charts {
		count := len(artifact.Versions)
		if count == 0 {
			var sb strings.Builder
			_, _ = sb.WriteString("No versions discovered for chart ")
			if artifact.Name != "" {
				_, _ = fmt.Fprintf(&sb, "%q", artifact.Name)
			}
			_, _ = sb.WriteString(" from repository ")
			_, _ = fmt.Fprintf(&sb, "%q", artifact.RepoURL)

			conditions.Set(
				newStatus,
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeHealthy,
					Status:             metav1.ConditionFalse,
					Reason:             "NoChartVersionsDiscovered",
					Message:            sb.String(),
					ObservedGeneration: warehouse.GetGeneration(),
				},
				&metav1.Condition{
					Type:               kargoapi.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "MissingChartVersions",
					Message:            sb.String(),
					ObservedGeneration: warehouse.GetGeneration(),
				},
			)
			return false
		}
		subscriptions++
		charts += count
	}

	return true
}

// freightCreationCriteriaSatisfied evaluates the freight creation criteria
// expression, if defined, and returns true if the expression is satisfied,
// no expression is defined, or no discovered artifacts are present.
// A non-nil error is returned if there was an error evaluating the expression.
func freightCreationCriteriaSatisfied(
	ctx context.Context,
	fcc *kargoapi.FreightCreationCriteria,
	artifacts *kargoapi.DiscoveredArtifacts,
) (bool, error) {
	logger := logging.LoggerFromContext(ctx)

	if fcc == nil {
		logger.Trace("no freight creation criteria")
		return true, nil
	}

	expression := strings.TrimSpace(fcc.Expression)
	if expression == "" {
		logger.Trace("no freight creation criteria expression")
		return true, nil
	}

	if artifacts == nil || (len(artifacts.Git) == 0 && len(artifacts.Images) == 0 && len(artifacts.Charts) == 0) {
		logger.Trace("no artifacts discovered")
		return true, nil
	}

	program, err := expr.Compile(expression, function.DiscoveredArtifactsOperations(artifacts)...)
	if err != nil {
		return false, fmt.Errorf("error compiling expression: %w", err)
	}

	result, err := expr.Run(program, nil)
	if err != nil {
		return false, fmt.Errorf("error running expression: %w", err)
	}

	logger.WithValues(
		"criteriaExpression", expression,
		"result", result,
	).Trace("evaluated freight creation criteria expression")

	switch result := result.(type) {
	case bool:
		return result, nil
	default:
		parsedBool, err := strconv.ParseBool(fmt.Sprintf("%v", result))
		if err != nil {
			return false, fmt.Errorf(
				"failed to parse freight creation criteria expression result %q as bool: %w", result, err,
			)
		}
		return parsedBool, nil
	}
}

// shouldDiscoverArtifacts returns true if the Warehouse should attempt to
// discover new artifacts. This is determined by the following conditions:
//
//   - The Warehouse has not yet discovered any artifacts.
//   - The Warehouse has been updated since the last time we discovered artifacts.
//   - The interval has passed since the last time we discovered artifacts.
//   - A manual refresh was requested.
func shouldDiscoverArtifacts(
	warehouse *kargoapi.Warehouse,
	refreshToken string,
) bool {
	switch {
	// We have not yet discovered any artifacts.
	case warehouse.Status.DiscoveredArtifacts == nil:
		return true
	// We have discovered artifacts, but before we started tracking the
	// last time we did so.
	case warehouse.Status.DiscoveredArtifacts.DiscoveredAt.IsZero():
		return true
	// The Warehouse has been updated since the last time we discovered
	// artifacts.
	case warehouse.Generation > warehouse.Status.ObservedGeneration:
		return true
	// A manual refresh was requested.
	case warehouse.Status.LastHandledRefresh != refreshToken:
		return true
	// We have discovered artifacts, but it's been longer than the interval
	// since we last did so.
	case warehouse.Status.DiscoveredArtifacts.DiscoveredAt.Add(
		warehouse.Spec.Interval.Duration,
	).Before(metav1.Now().Time):
		return true
	default:
		return false
	}
}

package stages

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	kerrors "k8s.io/apimachinery/pkg/util/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/source"

	rollouts "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/conditions"
	"github.com/akuity/kargo/pkg/controller"
	"github.com/akuity/kargo/pkg/event"
	k8sevent "github.com/akuity/kargo/pkg/event/kubernetes"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/kargo"
	"github.com/akuity/kargo/pkg/kubeclient"
	"github.com/akuity/kargo/pkg/kubernetes"
	libEvent "github.com/akuity/kargo/pkg/kubernetes/event"
	"github.com/akuity/kargo/pkg/logging"
	intpredicate "github.com/akuity/kargo/pkg/predicate"
)

type ControlFlowStageReconciler struct {
	cfg            ReconcilerConfig
	client         client.Client
	eventSender    event.Sender
	shardPredicate controller.ResponsibleFor[kargoapi.Stage]
}

// NewControlFlowStageReconciler returns a new control flow Stage reconciler.
// After creating the reconciler, call SetupWithManager to register it with a
// controller manager.
func NewControlFlowStageReconciler(
	cfg ReconcilerConfig,
) *ControlFlowStageReconciler {
	return &ControlFlowStageReconciler{
		cfg: cfg,
		shardPredicate: controller.ResponsibleFor[kargoapi.Stage]{
			IsDefaultController: cfg.IsDefaultController,
			ShardName:           cfg.ShardName,
		},
	}
}

// SetupWithManager sets up the control flow Stage reconciler with the given
// controller manager. It registers the reconciler with the manager and sets up
// watches on the required objects.
func (r *ControlFlowStageReconciler) SetupWithManager(
	ctx context.Context,
	mgr ctrl.Manager,
	sharedIndexer client.FieldIndexer,
) error {
	// Configure client and event sender using manager.
	r.client = mgr.GetClient()
	r.eventSender = k8sevent.NewEventSender(
		libEvent.NewRecorder(ctx, mgr.GetScheme(), mgr.GetClient(), r.cfg.Name()),
	)

	// This index is used to find all Freight that are directly available from
	// a Warehouse. It is used to find Freight that can be sourced directly from
	// the Warehouse for the control flow Stage.
	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByWarehouseField,
		indexer.FreightByWarehouse,
	); err != nil {
		return fmt.Errorf("error setting up index for Freight by Warehouse: %w", err)
	}

	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByCurrentStagesField,
		indexer.FreightByCurrentStages,
	); err != nil {
		return fmt.Errorf("error setting up index for Freight by current Stages: %w", err)
	}

	// This index is used to find and watch all Freight that have been verified
	// in a specific Stage (upstream) to which the control flow Stage is the
	// downstream consumer.
	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByVerifiedStagesField,
		indexer.FreightByVerifiedStages,
	); err != nil {
		return fmt.Errorf("error setting up index for Freight by verified Stages: %w", err)
	}

	// This index is solely used to garbage collect any Freight that was
	// to a Stage before it became a control flow Stage. It is not used for
	// the actual reconciliation process beyond facilitating the garbage
	// collection of related objects when the Stage is deleted.
	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightApprovedForStagesField,
		indexer.FreightApprovedForStages,
	); err != nil {
		return fmt.Errorf("error setting up index for Freight approved for Stages: %w", err)
	}

	// This index is used by a watch on Stages to find all Stages that have a
	// specific Stage as an upstream Stage.
	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Stage{},
		indexer.StagesByUpstreamStagesField,
		indexer.StagesByUpstreamStages,
	); err != nil {
		return fmt.Errorf("error setting up index for Stages by upstream Stages: %w", err)
	}

	// This index is used by a watch on Stages to find all Stages that have a
	// specific Warehouse as an upstream Warehouse.
	if err := sharedIndexer.IndexField(
		ctx,
		&kargoapi.Stage{},
		indexer.StagesByWarehouseField,
		indexer.StagesByWarehouse,
	); err != nil {
		return fmt.Errorf("error setting up index for Stages by Warehouse: %w", err)
	}

	// Build the controller with the reconciler.
	c, err := ctrl.NewControllerManagedBy(mgr).
		For(&kargoapi.Stage{}).
		Named("control_flow_stage").
		WithEventFilter(controller.ResponsibleFor[client.Object]{
			IsDefaultController: r.cfg.IsDefaultController,
			ShardName:           r.cfg.ShardName,
		}).
		WithEventFilter(intpredicate.IgnoreDelete[client.Object]{}).
		WithEventFilter(
			predicate.And(
				IsControlFlowStage(true),
				predicate.Or(
					predicate.GenerationChangedPredicate{},
					kargo.RefreshRequested{},
				),
			),
		).
		WithOptions(controller.CommonOptions(r.cfg.MaxConcurrentControlFlowReconciles)).
		Build(r)
	if err != nil {
		return fmt.Errorf("error building control flow Stage reconciler: %w", err)
	}

	// Configure the watches.
	// Changes to these objects that match the constraints from the predicates
	// will enqueue a reconciliation for the related Stage(s).

	// Watch for Freight that are directly available from a Warehouse.
	if err := c.Watch(
		source.Kind(
			mgr.GetCache(),
			&kargoapi.Freight{},
			&warehouseStageEnqueuer[*kargoapi.Freight]{
				kargoClient:          mgr.GetClient(),
				forControlFlowStages: true,
			},
		),
	); err != nil {
		return fmt.Errorf("unable to watch Freight produced by Warehouse: %w", err)
	}

	// Watch for Freight that have been verified in upstream Stages.
	if err := c.Watch(
		source.Kind(
			mgr.GetCache(),
			&kargoapi.Freight{},
			&downstreamStageEnqueuer[*kargoapi.Freight]{
				kargoClient:          mgr.GetClient(),
				forControlFlowStages: true,
			},
		),
	); err != nil {
		return fmt.Errorf("unable to watch Freight verified in upstream Stages: %w", err)
	}

	logging.LoggerFromContext(ctx).Info(
		"Initialized control flow Stage reconciler",
		"maxConcurrentReconciles", r.cfg.MaxConcurrentControlFlowReconciles,
	)

	return nil
}

// Reconcile reconciles the given control flow Stage.
func (r *ControlFlowStageReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := logging.LoggerFromContext(ctx).WithValues(
		"namespace", req.Namespace,
		"stage", req.Name,
		"controlFlow", true,
	)
	ctx = logging.ContextWithLogger(ctx, logger)

	// Find the Stage.
	stage := &kargoapi.Stage{}
	if err := r.client.Get(ctx, req.NamespacedName, stage); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !r.shardPredicate.IsResponsible(stage) {
		logger.Debug("ignoring Control Flow Stage because it is not assigned to this shard")
		return ctrl.Result{}, nil
	}

	// Safety check: do not reconcile Stages that are not control flow Stages.
	if !stage.IsControlFlow() {
		return ctrl.Result{}, nil
	}

	// Handle deletion of the Stage.
	if !stage.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.handleDelete(ctx, stage)
	}

	// Ensure the Stage has a finalizer and requeue if it was added.
	// The reason to requeue is to ensure that a possible deletion of the Stage
	// directly after the finalizer was added is handled without delay.
	if ok, err := api.EnsureFinalizer(ctx, r.client, stage); ok || err != nil {
		return ctrl.Result{RequeueAfter: 100 * time.Millisecond}, err
	}

	// Remove any stale annotations from the Stage which are not relevant to
	// a control flow Stage.
	if stage.GetAnnotations()[kargoapi.AnnotationKeyArgoCDContext] != "" {
		if err := api.AnnotateStageWithArgoCDContext(
			ctx,
			r.client,
			nil,
			client.ObjectKeyFromObject(stage),
		); err != nil {
			logger.Error(err, "failed to remove Argo CD context annotation from Stage")
		}
	}

	// Reconcile the Stage.
	logger.Debug("reconciling Stage")
	newStatus, reconcileErr := r.reconcile(ctx, stage, time.Now())
	logger.Debug("done reconciling Stage")

	// Patch the status of the Stage.
	if err := kubeclient.PatchStatus(ctx, r.client, stage, func(status *kargoapi.StageStatus) {
		*status = newStatus
	}); err != nil {
		// Prioritize the reconcile error if it exists.
		if reconcileErr != nil {
			logger.Error(err, "failed to update Stage status after reconciliation error")
			return ctrl.Result{}, reconcileErr
		}
		return ctrl.Result{}, fmt.Errorf("failed to update Stage status: %w", err)
	}
	return ctrl.Result{}, reconcileErr
}

// reconcile reconciles the given control flow Stage. It verifies the (newly)
// available Freight for the Stage, recording the verification results in the
// Freight objects and emitting events for the successful verifications.
//
// It returns the updated status of the Stage. The caller is responsible for
// updating the Stage with the returned status.
//
// In case of an error, the Stage status is updated with the error message.
func (r *ControlFlowStageReconciler) reconcile(
	ctx context.Context,
	stage *kargoapi.Stage,
	startTime time.Time,
) (kargoapi.StageStatus, error) {
	logger := logging.LoggerFromContext(ctx)

	// Always initialize the status of the Stage.
	newStatus := r.initializeStatus(stage)

	// Get the available Freight for the Stage.
	logger.Debug("getting available Freight")
	freight, err := api.ListFreightAvailableToStage(ctx, r.client, stage)
	if err != nil {
		conditions.Set(
			&newStatus,
			&metav1.Condition{
				Type:    kargoapi.ConditionTypeReconciling,
				Status:  metav1.ConditionTrue,
				Reason:  "RetryAfterFreightRetrievalFailed",
				Message: err.Error(),
			},
			&metav1.Condition{
				Type:    kargoapi.ConditionTypeReady,
				Status:  metav1.ConditionFalse,
				Reason:  "FreightRetrievalFailed",
				Message: err.Error(),
			},
		)
		return newStatus, err
	}

	// If there is new Freight to verify, do so.
	if len(freight) > 0 {
		newlyVerified, err := r.markFreightVerifiedForStage(ctx, stage, freight, startTime, time.Now())
		if newlyVerified > 0 {
			logger.Debug("verified Freight", "count", newlyVerified)
		}
		if err != nil {
			conditions.Set(
				&newStatus,
				&metav1.Condition{
					Type:    kargoapi.ConditionTypeReconciling,
					Status:  metav1.ConditionTrue,
					Reason:  "RetryAfterVerificationFailed",
					Message: err.Error(),
				},
				&metav1.Condition{
					Type:    kargoapi.ConditionTypeReady,
					Status:  metav1.ConditionFalse,
					Reason:  "FreightVerificationFailed",
					Message: err.Error(),
				},
			)
			return newStatus, err
		}
	}

	// Record the newest available Freight for each origin as currently in the
	// Stage and unmark any Freight that is no longer current. This keeps the
	// currentlyIn status limited to a single Freight per origin, matching a
	// regular Stage.
	if err := r.syncCurrentFreight(ctx, stage, freight, time.Now()); err != nil {
		conditions.Set(
			&newStatus,
			&metav1.Condition{
				Type:    kargoapi.ConditionTypeReconciling,
				Status:  metav1.ConditionTrue,
				Reason:  "RetryAfterCurrentFreightSyncFailed",
				Message: err.Error(),
			},
			&metav1.Condition{
				Type:    kargoapi.ConditionTypeReady,
				Status:  metav1.ConditionFalse,
				Reason:  "CurrentFreightSyncFailed",
				Message: err.Error(),
			},
		)
		return newStatus, err
	}

	// Mark the Stage as Ready and remove any reconciling condition.
	conditions.Set(&newStatus, &metav1.Condition{
		Type:   kargoapi.ConditionTypeReady,
		Status: metav1.ConditionTrue,
		Reason: kargoapi.ConditionTypeReady,
	})
	conditions.Delete(&newStatus, kargoapi.ConditionTypeReconciling)

	return newStatus, nil
}

// initializeStatus initializes the status of the given Stage with the values
// that are common to all control flow Stages. It resets the status to a clean
// state, recording the current refresh token as having been handled.
func (r *ControlFlowStageReconciler) initializeStatus(stage *kargoapi.Stage) kargoapi.StageStatus {
	newStatus := stage.Status.DeepCopy()

	// Update the status with the new observed generation and phase.
	if stage.Generation > stage.Status.ObservedGeneration {
		newStatus.ObservedGeneration = stage.Generation
	}

	// Record the current refresh token as having been handled.
	if token, ok := api.RefreshAnnotationValue(stage.GetAnnotations()); ok {
		newStatus.LastHandledRefresh = token
	}

	// Only keep the conditions that are relevant to this Stage type.
	var condCopy []metav1.Condition
	for _, c := range []string{kargoapi.ConditionTypeReady, kargoapi.ConditionTypeReconciling} {
		if cond := conditions.Get(newStatus, c); cond != nil {
			condCopy = append(condCopy, *cond)
		}
	}
	newStatus.Conditions = condCopy

	// Clear all the fields that are not relevant to this Stage type.
	newStatus.FreightHistory = nil
	newStatus.Health = nil
	newStatus.CurrentPromotion = nil
	newStatus.LastPromotion = nil
	newStatus.FreightSummary = "N/A"
	newStatus.AutoPromotionEnabled = false
	// Holds left behind by a regular Stage converted to control flow would
	// otherwise be orphaned: only the regular Stage reconciler transitions or
	// removes them.
	newStatus.AutoPromotionHolds = nil

	return *newStatus
}

// markFreightVerifiedForStage marks the given Freight as verified in the given
// Stage, unless it already has been. It records an event for each Freight newly
// marked as verified and returns the total number of Freight that were
// marked as verified.
func (r *ControlFlowStageReconciler) markFreightVerifiedForStage(
	ctx context.Context,
	stage *kargoapi.Stage,
	freight []kargoapi.Freight,
	startTime, finishTime time.Time,
) (int, error) {
	logger := logging.LoggerFromContext(ctx)

	var newlyVerified int
	var failures int
	for _, f := range freight {
		// Skip Freight that has already been verified in this Stage.
		//
		// TODO(hidde + krancour): It would be better to filter out Freight that has
		// already been verified in this Stage at retrieval time, but the fake
		// client does not support != field selectors, so we would need a "real"
		// Kubernetes API server to test it. Until we (finally) make use of testenv,
		// this will have to do.
		if f.IsVerifiedIn(stage.Name) {
			continue
		}

		// Verify the Freight.
		newStatus := f.Status.DeepCopy()
		if newStatus.VerifiedIn == nil {
			newStatus.VerifiedIn = make(map[string]kargoapi.VerifiedStage)
		}
		newStatus.AddVerifiedStage(stage.Name, finishTime)
		if err := kubeclient.PatchStatus(ctx, r.client, &f, func(status *kargoapi.FreightStatus) {
			*status = *newStatus
		}); err != nil {
			if client.IgnoreNotFound(err) != nil {
				logger.Error(
					err,
					"failed to mark Freight as verified in Stage",
					"freight", f.Name,
				)
				failures++
			}
			continue
		}

		newlyVerified++

		common, fr := event.NewFreightCommon(
			"Freight verification succeeded",
			api.FormatEventControllerActor(r.cfg.Name()),
			stage.Name,
			&f,
		)
		evt := &event.FreightVerificationSucceeded{
			Common:  common,
			Freight: fr,
			FreightVerification: event.FreightVerification{
				StartTime:  &startTime,
				FinishTime: &finishTime,
			},
		}

		if err := r.eventSender.Send(ctx, evt); err != nil {
			logger.Error(
				err,
				"failed to send Freight verification succeeded event",
			)
		}
	}

	if failures > 0 {
		// Return an error if any of the verifications failed.
		// This will cause the Stage to be requeued.
		return newlyVerified, fmt.Errorf("failed to verify %d Freight", failures)
	}
	return newlyVerified, nil
}

// syncCurrentFreight records that the newest available Freight for each origin
// is currently in the given Stage and removes the Stage from the currentlyIn
// status of any other Freight that still reports being in it.
//
// Restricting the currentlyIn status to a single Freight per origin mirrors a
// regular Stage, whose current FreightCollection holds one Freight per origin,
// and is what lets a control flow Stage serve as the upstream of a downstream
// Stage that auto-promotes by matching its upstream Stage: that matching selects
// the single Freight currently in the upstream Stage, so a control flow Stage
// must not report many at once.
func (r *ControlFlowStageReconciler) syncCurrentFreight(
	ctx context.Context,
	stage *kargoapi.Stage,
	available []kargoapi.Freight,
	now time.Time,
) error {
	// Select the newest available Freight for each origin. This uses the same
	// ordering as the upstream matching in SelectAutoPromotionCandidates, so both
	// agree on which Freight is "current" for an origin.
	availableByOrigin := make(map[string][]kargoapi.Freight)
	for _, f := range available {
		origin := f.Origin.String()
		availableByOrigin[origin] = append(availableByOrigin[origin], f)
	}

	currentNames := make(map[string]struct{}, len(availableByOrigin))
	var errs []error
	for _, freight := range availableByOrigin {
		slices.SortFunc(freight, func(lhs, rhs kargoapi.Freight) int {
			if cmp := rhs.EffectiveDiscoveredAt().Compare(lhs.EffectiveDiscoveredAt()); cmp != 0 {
				return cmp
			}
			return strings.Compare(rhs.Name, lhs.Name)
		})
		current := freight[0]
		currentNames[current.Name] = struct{}{}

		// AddCurrentStage leaves an existing entry alone, and PatchStatus sends
		// nothing when the entry is not new, so re-processing already-current
		// Freight is a no-op.
		newStatus := current.Status.DeepCopy()
		newStatus.AddCurrentStage(stage.Name, now)
		if err := kubeclient.PatchStatus(ctx, r.client, &current, func(status *kargoapi.FreightStatus) {
			*status = *newStatus
		}); client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf(
				"error adding Stage %q to currentlyIn status of Freight %q in namespace %q: %w",
				stage.Name, current.Name, current.Namespace, err,
			))
		}
	}

	// Find all Freight that think they're currently in use by this Stage and
	// remove the Stage from any that is no longer the current Freight for its
	// origin. This mirrors the regular Stage reconciler, which unmarks Freight it
	// is no longer using.
	inStage, err := api.ListFreightByCurrentStage(ctx, r.client, stage)
	if err != nil {
		return kerrors.NewAggregate(append(errs, err))
	}
	for _, f := range inStage {
		if _, ok := currentNames[f.Name]; ok {
			continue
		}

		newStatus := f.Status.DeepCopy()
		newStatus.RemoveCurrentStage(stage.Name)
		if err := kubeclient.PatchStatus(ctx, r.client, &f, func(status *kargoapi.FreightStatus) {
			*status = *newStatus
		}); client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf(
				"error removing Stage %q from currentlyIn status of Freight %q in namespace %q: %w",
				stage.Name, f.Name, f.Namespace, err,
			))
		}
	}
	return kerrors.NewAggregate(errs)
}

// handleDelete handles the deletion of the given control flow Stage. It clears
// the verification status of all Freight that have been verified in the Stage,
// the approval status of all Freight that have been approved for the Stage, and
// deletes all AnalysisRuns that are associated with the Stage.
//
// It returns an error aggregate of all errors that occurred during the deletion
// process.
func (r *ControlFlowStageReconciler) handleDelete(ctx context.Context, stage *kargoapi.Stage) error {
	// If the Stage does not have the finalizer, there is nothing to do.
	if !controllerutil.ContainsFinalizer(stage, kargoapi.FinalizerName) {
		return nil
	}

	// Clear the verification and approval status of all Freight that have been
	// verified or approved for the Stage, and delete all AnalysisRuns.
	toClear := []func(context.Context, *kargoapi.Stage) error{
		r.clearVerifications,
		r.clearApprovals,
		r.clearAnalysisRuns,
	}
	var errs []error
	for _, c := range toClear {
		if err := c(ctx, stage); err != nil {
			errs = append(errs, err)
		}
	}
	if err := kerrors.Flatten(kerrors.NewAggregate(errs)); err != nil {
		// We ran into an error, return it before proceeding with removing the
		// finalizer.
		return fmt.Errorf("error handling deletion of Stage: %w", err)
	}

	// Remove the finalizer from the Stage.
	if err := api.RemoveFinalizer(ctx, r.client, stage); err != nil {
		return fmt.Errorf("error removing finalizer from Stage: %w", err)
	}

	return nil
}

// clearVerifications clears the verification status of all Freight that have
// been verified in the given Stage. It removes the Stage from the VerifiedIn
// map of each Freight.
func (r *ControlFlowStageReconciler) clearVerifications(ctx context.Context, stage *kargoapi.Stage) error {
	verified := kargoapi.FreightList{}
	if err := r.client.List(
		ctx,
		&verified,
		client.InNamespace(stage.Namespace),
		client.MatchingFieldsSelector{
			Selector: fields.OneTermEqualSelector(
				indexer.FreightByVerifiedStagesField,
				stage.Name,
			),
		},
	); err != nil {
		return fmt.Errorf(
			"error listing Freight verified in Stage %q in namespace %q: %w",
			stage.Name,
			stage.Namespace,
			err,
		)
	}

	var errs []error
	for _, f := range verified.Items {
		newStatus := *f.Status.DeepCopy()
		if newStatus.VerifiedIn == nil {
			continue
		}
		delete(newStatus.VerifiedIn, stage.Name)

		if err := kubeclient.PatchStatus(ctx, r.client, &f, func(status *kargoapi.FreightStatus) {
			*status = newStatus
		}); client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf(
				"error clearing verification status of Freight %q in namespace %q: %w",
				f.Name, f.Namespace, err,
			))
		}
	}
	return kerrors.NewAggregate(errs)
}

// clearApprovals clears the approval status of all Freight that have been
// approved for the given Stage. It removes the Stage from the ApprovedFor map
// of each Freight.
func (r *ControlFlowStageReconciler) clearApprovals(ctx context.Context, stage *kargoapi.Stage) error {
	approved := kargoapi.FreightList{}
	if err := r.client.List(
		ctx,
		&approved,
		client.InNamespace(stage.Namespace),
		client.MatchingFieldsSelector{
			Selector: fields.OneTermEqualSelector(
				indexer.FreightApprovedForStagesField,
				stage.Name,
			),
		},
	); err != nil {
		return fmt.Errorf("error listing Freight approved for Stage %q in namespace %q: %w",
			stage.Name,
			stage.Namespace,
			err,
		)
	}

	var errs []error
	for _, f := range approved.Items {
		newStatus := *f.Status.DeepCopy()
		if newStatus.ApprovedFor == nil {
			continue
		}
		delete(newStatus.ApprovedFor, stage.Name)

		if err := kubeclient.PatchStatus(ctx, r.client, &f, func(status *kargoapi.FreightStatus) {
			*status = newStatus
		}); client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf(
				"error clearing approval status of Freight %q in namespace %q: %w",
				f.Name, f.Namespace, err,
			))
		}
	}
	return kerrors.NewAggregate(errs)
}

// clearAnalysisRuns clears all AnalysisRuns that are associated with the given
// Stage. This is only done if the Rollouts integration is enabled.
func (r *ControlFlowStageReconciler) clearAnalysisRuns(ctx context.Context, stage *kargoapi.Stage) error {
	if !r.cfg.RolloutsIntegrationEnabled {
		return nil
	}

	if err := r.client.DeleteAllOf(
		ctx,
		&rollouts.AnalysisRun{},
		client.InNamespace(stage.Namespace),
		client.MatchingLabels(map[string]string{
			kargoapi.LabelKeyStage: kubernetes.ShortenLabelValue(stage.Name),
		}),
	); err != nil {
		return fmt.Errorf("error deleting AnalysisRuns for Stage %q in namespace %q: %w",
			stage.Name,
			stage.Namespace,
			err,
		)
	}
	return nil
}

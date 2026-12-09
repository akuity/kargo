package stage

import (
	"context"
	"errors"
	"fmt"

	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

var (
	stageGroupKind = schema.GroupKind{
		Group: kargoapi.GroupVersion.Group,
		Kind:  "Stage",
	}
)

type webhook struct {
	client  client.Client
	decoder admission.Decoder

	// The following behaviors are overridable for testing purposes:

	admissionRequestFromContextFn func(context.Context) (admission.Request, error)

	validateProjectFn func(
		context.Context,
		client.Client,
		client.Object,
	) error

	validateSpecFn                  func(*field.Path, kargoapi.StageSpec) field.ErrorList
	validatePromotionStepTaskRefsFn func(
		*field.Path,
		[]kargoapi.PromotionStep,
	) field.ErrorList

	validatePromotionTemplateFn func(*field.Path, *kargoapi.PromotionTemplate) field.ErrorList
	validateTargetsFn           func(*field.Path, *kargoapi.StageTargets) field.ErrorList

	isRequestFromKargoControlplaneFn libWebhook.IsRequestFromKargoControlplaneFn
}

type Option func(*webhook)

func WithTargetStages(w *webhook) {
	w.validateTargetsFn = w.validateTargets
}

func SetupWebhookWithManager(
	cfg libWebhook.Config,
	mgr ctrl.Manager,
	options ...Option,
) error {
	w := newWebhook(
		cfg,
		mgr.GetClient(),
		admission.NewDecoder(mgr.GetScheme()),
	)
	for _, option := range options {
		option(w)
	}
	return libWebhook.SetupValidatingAndDefaultingWebhook(mgr, &kargoapi.Stage{}, w)
}

func newWebhook(
	cfg libWebhook.Config,
	kubeClient client.Client,
	decoder admission.Decoder,
) *webhook {
	w := &webhook{
		client:  kubeClient,
		decoder: decoder,
	}
	w.admissionRequestFromContextFn = admission.RequestFromContext
	w.validateProjectFn = libWebhook.ValidateProject
	w.validateSpecFn = w.validateSpec
	w.validatePromotionStepTaskRefsFn = w.validatePromotionStepTaskRefs
	w.isRequestFromKargoControlplaneFn =
		libWebhook.IsRequestFromKargoControlplane(cfg.ControlplaneUserRegex)
	w.validateTargetsFn = w.validateNoTargets
	w.validatePromotionTemplateFn = w.validatePromotionTemplate
	return w
}

func (w *webhook) Default(ctx context.Context, stage *kargoapi.Stage) error {
	// Sync the shard label to the convenience shard field
	if stage.Spec.Shard != "" {
		if stage.Labels == nil {
			stage.Labels = make(map[string]string, 1)
		}
		stage.Labels[kargoapi.LabelKeyShard] = stage.Spec.Shard
	} else {
		delete(stage.Labels, kargoapi.LabelKeyShard)
	}

	req, err := w.admissionRequestFromContextFn(ctx)
	if err != nil {
		return fmt.Errorf("get admission request from context: %w", err)
	}

	var oldStage *kargoapi.Stage
	// We need to decode old object manually since controller-runtime doesn't decode it for us.
	if req.Operation == admissionv1.Update {
		oldStage = &kargoapi.Stage{}
		if err := w.decoder.DecodeRaw(req.OldObject, oldStage); err != nil {
			return fmt.Errorf("decode old object: %w", err)
		}
	}

	if req.Operation == admissionv1.Create || req.Operation == admissionv1.Update {
		if stage.IsTargetAware() {
			w.targetAwareDefaults(stage)
		}
		if verReq, ok := api.ReverifyAnnotationValue(stage.Annotations); ok {
			var oldVerReq *kargoapi.VerificationRequest
			if oldStage != nil {
				oldVerReq, _ = api.ReverifyAnnotationValue(oldStage.Annotations)
			}
			// If the re-verification request has changed, enrich the annotation
			// with the actor and control plane information.
			if oldStage == nil || oldVerReq == nil || !verReq.Equals(oldVerReq) {
				verReq.ControlPlane = w.isRequestFromKargoControlplaneFn(req)
				if !verReq.ControlPlane {
					// If the re-verification request is not from the control plane, then
					// it's from a specific Kubernetes user. Without this check we would
					// overwrite the actor field set by the control plane.
					verReq.Actor = api.FormatEventKubernetesUserActor(req.UserInfo)
				}
				stage.Annotations[kargoapi.AnnotationKeyReverify] = verReq.String()
			}
		}

		if verReq, ok := api.AbortVerificationAnnotationValue(stage.Annotations); ok {
			var oldVerReq *kargoapi.VerificationRequest
			if oldStage != nil {
				oldVerReq, _ = api.AbortVerificationAnnotationValue(oldStage.Annotations)
			}
			// If the abort request has changed, enrich the annotation with the
			// actor and control plane information.
			if oldStage == nil || oldVerReq == nil || !verReq.Equals(oldVerReq) {
				verReq.ControlPlane = w.isRequestFromKargoControlplaneFn(req)
				if !verReq.ControlPlane {
					// If the abort request is not from the control plane, then
					// it's from a specific Kubernetes user. Without this check we would
					// overwrite the actor field set by the control plane.
					verReq.Actor = api.FormatEventKubernetesUserActor(req.UserInfo)
				}
				stage.Annotations[kargoapi.AnnotationKeyAbort] = verReq.String()
			}
		}
	}
	return nil
}

func (w *webhook) targetAwareDefaults(stage *kargoapi.Stage) {
	// A target-aware Stage verifies its Freight per Target unless it says
	// otherwise; see Stage.VerifiesPerTarget, which reads a Stage with no
	// verification block the same way.
	if stage.Spec.Targets.Verification != nil && stage.Spec.Targets.Verification.VerificationRunMode == "" {
		stage.Spec.Targets.Verification.VerificationRunMode = kargoapi.VerificationRunModePerTarget
	}
}

func (w *webhook) ValidateCreate(
	ctx context.Context,
	stage *kargoapi.Stage,
) (admission.Warnings, error) {
	var errs field.ErrorList
	if err := w.validateProjectFn(ctx, w.client, stage); err != nil {
		var statusErr *apierrors.StatusError
		if ok := errors.As(err, &statusErr); ok {
			return nil, statusErr
		}
		var fieldErr *field.Error
		if ok := errors.As(err, &fieldErr); !ok {
			return nil, apierrors.NewInternalError(err)
		}
		errs = append(errs, fieldErr)
	}
	if errs = append(
		errs,
		w.validateSpecFn(field.NewPath("spec"), stage.Spec)...,
	); len(errs) > 0 {
		return nil, apierrors.NewInvalid(stageGroupKind, stage.Name, errs)
	}
	return nil, nil
}

func (w *webhook) ValidateUpdate(
	_ context.Context,
	_ *kargoapi.Stage,
	stage *kargoapi.Stage,
) (admission.Warnings, error) {
	if errs := w.validateSpecFn(field.NewPath("spec"), stage.Spec); len(errs) > 0 {
		return nil, apierrors.NewInvalid(stageGroupKind, stage.Name, errs)
	}
	return nil, nil
}

func (w *webhook) ValidateDelete(
	context.Context,
	*kargoapi.Stage,
) (admission.Warnings, error) {
	// No-op
	return nil, nil
}

func (w *webhook) validateSpec(
	f *field.Path,
	spec kargoapi.StageSpec,
) field.ErrorList {
	errs := w.validateRequestedFreight(f.Child("requestedFreight"), spec.RequestedFreight)

	errs = append(
		errs,
		w.validatePromotionTemplate(f.Child("promotionTemplate"),
			spec.PromotionTemplate,
		)...,
	)

	errs = append(
		errs,
		w.validateTargetsFn(f.Child("targets"),
			spec.Targets,
		)...,
	)

	return errs
}

func (w *webhook) validatePromotionTemplate(
	path *field.Path,
	promotionTemplate *kargoapi.PromotionTemplate,
) field.ErrorList {
	errs := field.ErrorList{}

	if promotionTemplate == nil {
		return errs
	}

	errs = append(
		errs,
		libWebhook.ValidatePromotionSteps(
			path.Child("spec").Child("steps"),
			promotionTemplate.Spec.Steps,
		)...,
	)

	errs = append(
		errs,
		w.validatePromotionStepTaskRefsFn(
			path.Child("spec").Child("steps"),
			promotionTemplate.Spec.Steps,
		)...,
	)
	return errs
}

func (w *webhook) validateNoTargets(path *field.Path, targets *kargoapi.StageTargets) field.ErrorList {
	errs := field.ErrorList{}
	if targets == nil {
		return errs
	}
	errs = append(errs, field.Invalid(
		path,
		targets,
		"per-target stages are not supported, targets should not be set",
	))
	return errs
}

func (w *webhook) validateTargets(path *field.Path, targets *kargoapi.StageTargets) field.ErrorList {
	errs := field.ErrorList{}
	if targets == nil {
		return errs
	}
	errs = append(errs, w.validateUpdateStrategy(path.Child("updateStrategy"), targets.UpdateStrategy)...)
	if targets.Verification != nil {
		// Nothing reads the verification updateStrategy, so it is not
		// validated here.
		if err := w.validateVerificationRunMode(
			path.Child("verification", "runMode"),
			targets.Verification.VerificationRunMode,
		); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// validateVerificationRunMode rejects any run mode other than the known ones.
// An empty run mode is valid and means the default.
func (w *webhook) validateVerificationRunMode(
	path *field.Path,
	runMode kargoapi.VerificationRunMode,
) *field.Error {
	switch runMode {
	case "",
		kargoapi.VerificationRunModePerStage,
		kargoapi.VerificationRunModePerTarget:
		return nil
	default:
		return field.NotSupported(
			path,
			runMode,
			[]kargoapi.VerificationRunMode{
				kargoapi.VerificationRunModePerStage,
				kargoapi.VerificationRunModePerTarget,
			},
		)
	}
}

func (w *webhook) validateUpdateStrategy(
	path *field.Path,
	updateStrategy kargoapi.TargetUpdateStrategy,
) field.ErrorList {
	errs := field.ErrorList{}
	if updateStrategy.MaxConcurrent != nil {
		// maxConcurrent cannot be below 1 or 1%
		err := w.validateUpdateStrategyValue(
			path.Child("maxConcurrent"),
			updateStrategy.MaxConcurrent, 1)
		if err != nil {
			errs = append(errs, err)
		}
	}
	if updateStrategy.MaxFailures != nil {
		err := w.validateUpdateStrategyValue(
			path.Child("maxFailures"),
			updateStrategy.MaxFailures, 0)
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (w *webhook) validateUpdateStrategyValue(
	valuePath *field.Path,
	intOrStrValue *intstr.IntOrString,
	allowedValueMin int,
) *field.Error {
	numberValue, err := intstr.GetScaledValueFromIntOrPercent(intOrStrValue, 100, true)
	if err != nil {
		return field.Invalid(
			valuePath,
			intOrStrValue,
			err.Error(),
		)
	}

	if numberValue < allowedValueMin {
		return field.Invalid(
			valuePath,
			intOrStrValue,
			fmt.Sprintf("value cannot be below %v", allowedValueMin),
		)
	}
	return nil
}

func (w *webhook) validateRequestedFreight(
	f *field.Path,
	reqs []kargoapi.FreightRequest,
) field.ErrorList {
	errs := field.ErrorList{}
	// Make sure the same origin is not requested multiple times
	seenOrigins := map[string]struct{}{}
	erroredOrigins := map[string]struct{}{}
	for i, req := range reqs {
		if _, seen := seenOrigins[req.Origin.String()]; seen {
			if _, alreadyErrored := erroredOrigins[req.Origin.String()]; !alreadyErrored {
				errs = append(errs, field.Invalid(
					f,
					reqs,
					fmt.Sprintf(
						"freight with origin %s requested multiple times in %s",
						req.Origin.String(),
						f.String(),
					),
				))
				erroredOrigins[req.Origin.String()] = struct{}{}
			}
		}
		errs = append(
			errs,
			w.validateFreightSources(f.Index(i).Child("sources"), req.Sources)...,
		)
		seenOrigins[req.Origin.String()] = struct{}{}
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

func (w *webhook) validateFreightSources(
	f *field.Path,
	sources kargoapi.FreightSources,
) field.ErrorList {
	errs := field.ErrorList{}
	if sources.AutoPromotionOptions != nil &&
		sources.AutoPromotionOptions.SelectionPolicy == kargoapi.AutoPromotionSelectionPolicyMatchUpstream {
		if sources.Direct {
			errs = append(errs, field.Invalid(
				f.Child("autoPromotionOptions").Child("selectionPolicy"),
				sources.AutoPromotionOptions.SelectionPolicy,
				"selection policy 'MatchUpstream' cannot be used when accepting "+
					"Freight directly from its origin",
			))
		}
		if len(sources.Stages) != 1 {
			errs = append(errs, field.Invalid(
				f.Child("autoPromotionOptions").Child("selectionPolicy"),
				sources.AutoPromotionOptions.SelectionPolicy,
				"selection policy 'MatchUpstream' requires exactly one upstream "+
					"Stage to be specified",
			))
		}
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// validatePromotionStepTaskRefs validates that PromotionTemplate steps that
// reference a task do not have an 'if' condition or a config field set.
//
// Note that this validation is specific to Stages, as other resources (e.g.
// Promotions and PromotionTasks) do not allow steps that reference a task
// at all.
func (w *webhook) validatePromotionStepTaskRefs(
	f *field.Path,
	steps []kargoapi.PromotionStep,
) field.ErrorList {
	errs := field.ErrorList{}
	for i, step := range steps {
		if step.Task == nil {
			continue
		}

		// TODO(hidde): 'if' is a reserved CEL keyword, and because of this,
		// validation rules at CRD level are not allowed on Kubernetes versions
		// below 1.31.x. Once the minimum supported Kubernetes version is 1.31.x,
		// this can be changed to a validation rule at CRD level.
		//
		// xref: https://github.com/akuity/kargo/pull/4732
		// xref: https://github.com/kubernetes/kubernetes/pull/126977
		if step.If != "" {
			errs = append(
				errs,
				field.Forbidden(
					f.Index(i).Child("if"),
					"PromotionTemplate step referencing a task cannot have an 'if' condition",
				),
			)
		}

		// NB(hidde): This validation did not appear to be possible using CEL
		// expressions, even on Kubernetes 1.31.x and above. This is either
		// because the CEL expression language does not support checking
		// the raw JSON type of the field, or because there is a bug in the
		// CEL expression validation logic in the Kubernetes API server.
		if step.Config != nil {
			errs = append(
				errs,
				field.Forbidden(
					f.Index(i).Child("config"),
					"PromotionTemplate step referencing a task cannot have a config",
				),
			)
		}
	}
	return errs
}

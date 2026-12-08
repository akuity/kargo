package verification

import (
	"context"
	"fmt"
	"slices"

	gocache "github.com/patrickmn/go-cache"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/credentials"
	exprfn "github.com/akuity/kargo/pkg/expressions/function"
	"github.com/akuity/kargo/pkg/kubernetes"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/rollouts"
)

type analysisRunnerRollouts struct {
	rolloutsControllerInstanceID string
	backoffCfg                   wait.Backoff
	client                       client.Client
	credentialsDB                credentials.Database
	// If rollouts integration is disabled, this runner is invalid and would return error in Validate()
	// We still create an instance in order to encapsulate the error in the runner.
	rolloutsIntegrationEnabled bool
}

func rolloutsRunToVerifierRun(ar rolloutsapi.AnalysisRun) AnalysisRun {
	return AnalysisRun{
		Name:              ar.Name,
		Namespace:         ar.Namespace,
		CreationTimestamp: ar.CreationTimestamp,
		Status:            rolloutsStatusToVerifierStatus(ar.Status),
		Kind:              kargoapi.AnalysisRunKindRun,
	}
}

func rolloutsStatusToVerifierStatus(arStatus rolloutsapi.AnalysisRunStatus) AnalysisRunStatus {
	return AnalysisRunStatus{
		CompletedAt: arStatus.CompletedAt,
		Phase:       string(arStatus.Phase),
		Message:     arStatus.Message,
	}
}

func NewAnalysisRunnerRollouts(
	rolloutsControllerInstanceID string,
	backoffCfg wait.Backoff,
	cl client.Client,
	credentialsDB credentials.Database,
	rolloutsIntegrationEnabled bool,
) AnalysisRunner {
	return &analysisRunnerRollouts{
		rolloutsControllerInstanceID: rolloutsControllerInstanceID,
		backoffCfg:                   backoffCfg,
		client:                       cl,
		credentialsDB:                credentialsDB,
		rolloutsIntegrationEnabled:   rolloutsIntegrationEnabled,
	}
}

func (runner *analysisRunnerRollouts) Validate(action string) error {
	if !runner.rolloutsIntegrationEnabled {
		//nolint:staticcheck,ST1005
		return fmt.Errorf("Rollouts integration is disabled on this controller: cannot %s. %w", action, ErrInvalid)
	}
	return nil
}

func (runner *analysisRunnerRollouts) ClearAnalysisRunsForStage(ctx context.Context, stage *kargoapi.Stage) error {
	if err := runner.client.DeleteAllOf(
		ctx,
		&rolloutsapi.AnalysisRun{},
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

func (runner *analysisRunnerRollouts) GetAnalysisRunStatus(
	ctx context.Context,
	runRef kargoapi.AnalysisRunReference,
) (*AnalysisRunStatus, error) {
	// TODO(hidde): This retry logic has been put in place because we have
	// observed the cache not being up-to-date with the API server in some
	// edge case scenarios. While this is not a long-term solution, it cures
	// the symptoms for now. We should investigate the root cause of this
	// issue and remove this retry logic when the root cause has been resolved.
	ar := rolloutsapi.AnalysisRun{}
	err := retry.OnError(runner.backoffCfg, func(err error) bool {
		return apierrors.IsNotFound(err)
	}, func() error {
		return runner.client.Get(ctx, types.NamespacedName{
			Namespace: runRef.Namespace,
			Name:      runRef.Name,
		}, &ar)
	})

	if err != nil {
		return nil, err
	}

	return new(rolloutsStatusToVerifierStatus(ar.Status)), nil
}

func (runner *analysisRunnerRollouts) AbortAnalysisRun(
	ctx context.Context,
	runRef kargoapi.AnalysisRunReference,
) error {
	// Patch the AnalysisRun to request the abort.
	ar := &rolloutsapi.AnalysisRun{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: runRef.Namespace,
			Name:      runRef.Name,
		},
	}
	return runner.client.Patch(
		ctx,
		ar,
		client.RawPatch(types.MergePatchType, []byte(`{"spec":{"terminate":true}}`)),
	)
}

func (runner *analysisRunnerRollouts) FindExistingAnalysisRun(
	ctx context.Context,
	stage types.NamespacedName,
	freightColID string,
) (*AnalysisRun, error) {
	analysisRuns := &rolloutsapi.AnalysisRunList{}

	reqNotTarget, errLabelNoTarget := labels.NewRequirement(
		kargoapi.LabelKeyAnalysisRunTarget,
		selection.DoesNotExist,
		[]string{})

	if errLabelNoTarget != nil {
		return nil, fmt.Errorf("invalid label selectors %w", errLabelNoTarget)
	}

	if err := runner.client.List(
		ctx,
		analysisRuns,
		client.InNamespace(stage.Namespace),
		client.MatchingLabelsSelector{
			Selector: labels.SelectorFromSet(map[string]string{
				kargoapi.LabelKeyStage:             kubernetes.ShortenLabelValue(stage.Name),
				kargoapi.LabelKeyFreightCollection: freightColID,
			}).Add(*reqNotTarget),
		},
	); err != nil {
		return nil, fmt.Errorf(
			"error listing AnalysisRuns for Stage %q and Freight collection %q in namespace %q: %w",
			stage.Name, freightColID, stage.Namespace, err,
		)
	}

	if len(analysisRuns.Items) == 0 {
		return nil, nil
	}

	// Sort the AnalysisRuns by creation timestamp, so that the most recent
	// one is first.
	mostRecent := slices.MinFunc(analysisRuns.Items, func(lhs, rhs rolloutsapi.AnalysisRun) int {
		return rhs.CreationTimestamp.Compare(lhs.CreationTimestamp.Time)
	})
	return new(rolloutsRunToVerifierRun(mostRecent)), nil
}

func (runner *analysisRunnerRollouts) CreateAnalysisRun(
	ctx context.Context,
	stage kargoapi.Stage,
	freightCollection kargoapi.FreightCollection,
	lastPromoName string,
) (*AnalysisRun, string, error) {
	builder := rollouts.NewAnalysisRunBuilder(runner.client, rollouts.Config{
		ControllerInstanceID: runner.rolloutsControllerInstanceID,
	})
	builderOpts := AnalysisRunOptions(
		ctx,
		runner.client,
		runner.credentialsDB,
		stage,
		freightCollection,
		lastPromoName,
		nil,
	)

	ar, err := builder.Build(ctx, stage.Namespace, stage.Spec.Verification, builderOpts...)
	if err != nil {
		return nil, fmt.Errorf(
			"error building AnalysisRun for Stage %q and Freight collection %q in namespace %q: %w",
			stage.Name,
			freightCollection.ID,
			stage.Namespace,
			err,
		).Error(), nil
	}
	if err = runner.client.Create(ctx, ar); err != nil {
		return nil, fmt.Errorf(
			"error creating AnalysisRun %q in namespace %q: %w",
			ar.Name,
			ar.Namespace,
			err,
		).Error(), err
	}
	return new(rolloutsRunToVerifierRun(*ar)), "", nil
}

// AnalysisRunOptions returns the options with which to build the AnalysisRun
// that verifies a Stage's FreightCollection, so that every AnalysisRunner
// builds one the same way: named and labeled after the Stage and the
// FreightCollection, owned by the Freight, and with the Stage's verification
// arguments evaluated against the same variables and functions.
//
// target is optional. When the AnalysisRun verifies the FreightCollection on
// one Target, its arguments can also refer to that Target as the `target`
// variable, as a Promotion to the Target can, and the AnalysisRun is labeled
// with the Target's name. FindExistingAnalysisRun of the runner returned by
// NewAnalysisRunnerRollouts leaves AnalysisRuns with that label alone.
//
// Options that a caller passes to the builder after these take precedence.
func AnalysisRunOptions(
	ctx context.Context,
	c client.Client,
	credentialsDB credentials.Database,
	stage kargoapi.Stage,
	freightCollection kargoapi.FreightCollection,
	lastPromoName string,
	target *promotion.TargetContext,
) []rollouts.AnalysisRunOption {
	shortStageName := kubernetes.ShortenLabelValue(stage.Name)
	env := map[string]any{
		"ctx": map[string]any{
			"project": stage.Namespace,
			"stage":   stage.Name,
		},
	}
	extraLabels := map[string]string{
		kargoapi.LabelKeyStage:             shortStageName,
		kargoapi.LabelKeyFreightCollection: freightCollection.ID,
	}
	if target != nil {
		env["target"] = map[string]any{
			"name":   target.Name,
			"params": target.Params,
			"labels": target.Labels,
		}
		extraLabels[kargoapi.LabelKeyAnalysisRunTarget] =
			kubernetes.ShortenLabelValue(target.Name)
	}

	builderOpts := []rollouts.AnalysisRunOption{
		rollouts.WithNamePrefix(stage.Name),
		rollouts.WithNameSuffix(freightCollection.ID),
		rollouts.WithExtraLabels(extraLabels),
		rollouts.WithArgumentEvaluationConfig{
			Env: env,
			Options: slices.Concat(
				exprfn.DataOperations(
					ctx,
					c,
					credentialsDB,
					gocache.New(gocache.NoExpiration, gocache.NoExpiration),
					stage.Namespace,
				),
				exprfn.FreightOperations(
					ctx,
					c,
					stage.Namespace,
					stage.Spec.RequestedFreight,
					freightCollection.References(),
				),
				exprfn.UtilityOperations(),
			),
			Vars: stage.Spec.Vars,
		},
	}

	if stage.Name != shortStageName {
		builderOpts = append(builderOpts, rollouts.WithExtraAnnotations(map[string]string{
			kargoapi.AnnotationKeyStage: stage.Name,
		}))
	}

	for _, freightRef := range freightCollection.Freight {
		builderOpts = append(builderOpts, rollouts.WithOwner{
			APIVersion: kargoapi.GroupVersion.String(),
			Kind:       "Freight",
			Reference:  types.NamespacedName{Namespace: stage.Namespace, Name: freightRef.Name},
		})
	}

	if lastPromoName != "" {
		builderOpts = append(builderOpts, rollouts.WithExtraAnnotations{
			kargoapi.AnnotationKeyPromotion: lastPromoName,
		})
	}

	return builderOpts
}

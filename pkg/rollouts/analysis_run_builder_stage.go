package rollouts

import (
	"context"
	"slices"

	gocache "github.com/patrickmn/go-cache"
	"k8s.io/apimachinery/pkg/types"

	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/credentials"
	exprfn "github.com/akuity/kargo/pkg/expressions/function"
	"github.com/akuity/kargo/pkg/kubernetes"
	"github.com/akuity/kargo/pkg/promotion"
)

// BuildForStage creates a new AnalysisRun that verifies a Stage's
// FreightCollection, so that every caller builds one the same way: named and
// labeled after the Stage and the FreightCollection, owned by the Freight, and
// with the Stage's verification arguments evaluated against the same variables
// and functions.
//
// credentialsDB is optional. Without it, the arguments cannot look up
// repository credentials.
//
// lastPromoName is optional. When set, the AnalysisRun is annotated with it.
//
// target is optional. When the AnalysisRun verifies the FreightCollection on
// one Target, its arguments can also refer to that Target as the `target`
// variable, as a Promotion to the Target can, and the AnalysisRun is labeled
// with the Target's name.
//
// Any opt takes precedence over what is derived from the Stage.
func (b *AnalysisRunBuilder) BuildForStage(
	ctx context.Context,
	credentialsDB credentials.Database,
	stage kargoapi.Stage,
	freightCollection kargoapi.FreightCollection,
	lastPromoName string,
	target *promotion.TargetContext,
	opt ...AnalysisRunOption,
) (*rolloutsapi.AnalysisRun, error) {
	return b.Build(
		ctx,
		stage.Namespace,
		stage.Spec.Verification,
		append(
			b.stageOptions(
				ctx,
				credentialsDB,
				stage,
				freightCollection,
				lastPromoName,
				target,
			),
			opt...,
		)...,
	)
}

// stageOptions returns the options with which BuildForStage builds an
// AnalysisRun.
func (b *AnalysisRunBuilder) stageOptions(
	ctx context.Context,
	credentialsDB credentials.Database,
	stage kargoapi.Stage,
	freightCollection kargoapi.FreightCollection,
	lastPromoName string,
	target *promotion.TargetContext,
) []AnalysisRunOption {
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

	opts := []AnalysisRunOption{
		WithNamePrefix(stage.Name),
		WithNameSuffix(freightCollection.ID),
		WithExtraLabels(extraLabels),
		WithArgumentEvaluationConfig{
			Env: env,
			Options: slices.Concat(
				exprfn.DataOperations(
					ctx,
					b.client,
					b.freightClient,
					credentialsDB,
					gocache.New(gocache.NoExpiration, gocache.NoExpiration),
					stage.Namespace,
				),
				exprfn.FreightOperations(
					ctx,
					b.client,
					b.freightClient,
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
		opts = append(opts, WithExtraAnnotations{
			kargoapi.AnnotationKeyStage: stage.Name,
		})
	}

	for _, freightRef := range freightCollection.Freight {
		opts = append(opts, WithOwner{
			APIVersion: kargoapi.GroupVersion.String(),
			Kind:       "Freight",
			Reference: types.NamespacedName{
				Namespace: stage.Namespace,
				Name:      freightRef.Name,
			},
		})
	}

	if lastPromoName != "" {
		opts = append(opts, WithExtraAnnotations{
			kargoapi.AnnotationKeyPromotion: lastPromoName,
		})
	}

	return opts
}

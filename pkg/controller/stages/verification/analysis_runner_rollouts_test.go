package verification

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/rollouts"
)

func TestAnalysisRunnerRollouts_ClearAnalysisRunsForStage(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rolloutsapi.AddToScheme(scheme))

	tests := []struct {
		name        string
		stage       *kargoapi.Stage
		objects     []client.Object
		interceptor interceptor.Funcs
		assertions  func(*testing.T, client.Client, error)
	}{
		{
			name: "deletes only AnalysisRuns for the Stage",
			stage: &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "fake-project",
					Name:      "test-stage",
				},
			},
			objects: []client.Object{
				&rolloutsapi.AnalysisRun{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "stage-analysis",
						Namespace: "fake-project",
						Labels: map[string]string{
							kargoapi.LabelKeyStage: "test-stage",
						},
					},
				},
				&rolloutsapi.AnalysisRun{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "other-stage-analysis",
						Namespace: "fake-project",
						Labels: map[string]string{
							kargoapi.LabelKeyStage: "other-stage",
						},
					},
				},
			},
			assertions: func(t *testing.T, c client.Client, err error) {
				require.NoError(t, err)

				list := &rolloutsapi.AnalysisRunList{}
				require.NoError(t, c.List(context.Background(), list))
				require.Len(t, list.Items, 1)
				assert.Equal(t, "other-stage-analysis", list.Items[0].Name)
			},
		},
		{
			name: "does not delete AnalysisRuns in other namespaces",
			stage: &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "fake-project",
					Name:      "test-stage",
				},
			},
			objects: []client.Object{
				&rolloutsapi.AnalysisRun{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "other-namespace-analysis",
						Namespace: "other-project",
						Labels: map[string]string{
							kargoapi.LabelKeyStage: "test-stage",
						},
					},
				},
			},
			assertions: func(t *testing.T, c client.Client, err error) {
				require.NoError(t, err)

				list := &rolloutsapi.AnalysisRunList{}
				require.NoError(t, c.List(context.Background(), list))
				require.Len(t, list.Items, 1)
			},
		},
		{
			name: "handles delete error",
			stage: &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "fake-project",
					Name:      "test-stage",
				},
			},
			interceptor: interceptor.Funcs{
				DeleteAllOf: func(
					context.Context,
					client.WithWatch,
					client.Object,
					...client.DeleteAllOfOption,
				) error {
					return fmt.Errorf("delete error")
				},
			},
			assertions: func(t *testing.T, _ client.Client, err error) {
				require.ErrorContains(t, err, "error deleting AnalysisRuns for Stage")
				require.ErrorContains(t, err, "delete error")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.objects...)

			if tt.interceptor.DeleteAllOf != nil {
				builder = builder.WithInterceptorFuncs(tt.interceptor)
			}

			c := builder.Build()

			runner := &analysisRunnerRollouts{
				client:                     c,
				rolloutsIntegrationEnabled: true,
			}

			err := runner.ClearAnalysisRunsForStage(t.Context(), tt.stage)
			tt.assertions(t, c, err)
		})
	}
}

func TestAnalysisRunOptions(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	require.NoError(t, rolloutsapi.AddToScheme(scheme))

	const (
		testProject = "fake-project"
		testStage   = "test-stage"
	)
	longName := strings.Repeat("a", 70)

	tests := []struct {
		name          string
		args          []kargoapi.AnalysisRunArgument
		lastPromoName string
		target        *promotion.TargetContext
		extraOptions  []rollouts.AnalysisRunOption
		assertions    func(*testing.T, *rolloutsapi.AnalysisRun, error)
	}{
		{
			name: "no Target",
			args: []kargoapi.AnalysisRunArgument{
				{Name: "stage", Value: "${{ ctx.stage }}"},
			},
			lastPromoName: "fake-promotion",
			assertions: func(t *testing.T, ar *rolloutsapi.AnalysisRun, err error) {
				require.NoError(t, err)
				require.True(t, strings.HasPrefix(ar.Name, testStage+"."))
				require.True(t, strings.HasSuffix(ar.Name, ".fake-id"))
				require.Equal(t, testStage, ar.Labels[kargoapi.LabelKeyStage])
				require.Equal(t, "fake-id", ar.Labels[kargoapi.LabelKeyFreightCollection])
				require.NotContains(t, ar.Labels, kargoapi.LabelKeyAnalysisRunTarget)
				require.Equal(
					t,
					"fake-promotion",
					ar.Annotations[kargoapi.AnnotationKeyPromotion],
				)
				require.Len(t, ar.Spec.Args, 1)
				require.Equal(t, testStage, *ar.Spec.Args[0].Value)
			},
		},
		{
			name: "no Target: target variable is undefined",
			args: []kargoapi.AnalysisRunArgument{
				{Name: "cluster", Value: "${{ target.name }}"},
			},
			assertions: func(t *testing.T, _ *rolloutsapi.AnalysisRun, err error) {
				require.Error(t, err)
			},
		},
		{
			name: "Target is available to arguments and labels the AnalysisRun",
			args: []kargoapi.AnalysisRunArgument{
				{Name: "cluster", Value: "${{ target.name }}"},
				{Name: "url", Value: "https://${{ target.params.domain }}/healthz"},
				{Name: "region", Value: "${{ target.labels.region }}"},
				{Name: "stage", Value: "${{ ctx.stage }}"},
			},
			target: &promotion.TargetContext{
				Name:   "us-east",
				Params: map[string]any{"domain": "us-east.example.com"},
				Labels: map[string]string{"region": "us"},
			},
			assertions: func(t *testing.T, ar *rolloutsapi.AnalysisRun, err error) {
				require.NoError(t, err)
				require.Equal(t, "us-east", ar.Labels[kargoapi.LabelKeyAnalysisRunTarget])
				require.Equal(t, testStage, ar.Labels[kargoapi.LabelKeyStage])
				require.Len(t, ar.Spec.Args, 4)
				require.Equal(t, "us-east", *ar.Spec.Args[0].Value)
				require.Equal(
					t,
					"https://us-east.example.com/healthz",
					*ar.Spec.Args[1].Value,
				)
				require.Equal(t, "us", *ar.Spec.Args[2].Value)
				require.Equal(t, testStage, *ar.Spec.Args[3].Value)
			},
		},
		{
			name:   "long Target name is shortened in the label",
			target: &promotion.TargetContext{Name: longName},
			assertions: func(t *testing.T, ar *rolloutsapi.AnalysisRun, err error) {
				require.NoError(t, err)
				label := ar.Labels[kargoapi.LabelKeyAnalysisRunTarget]
				require.NotEmpty(t, label)
				require.LessOrEqual(t, len(label), 63)
			},
		},
		{
			name:         "options passed after these take precedence",
			target:       &promotion.TargetContext{Name: "us-east"},
			extraOptions: []rollouts.AnalysisRunOption{rollouts.WithName("chosen-name")},
			assertions: func(t *testing.T, ar *rolloutsapi.AnalysisRun, err error) {
				require.NoError(t, err)
				require.Equal(t, "chosen-name", ar.Name)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			templateArgs := make([]rolloutsapi.Argument, len(tt.args))
			for i, arg := range tt.args {
				templateArgs[i] = rolloutsapi.Argument{Name: arg.Name}
			}
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(&rolloutsapi.AnalysisTemplate{
					ObjectMeta: metav1.ObjectMeta{
						Namespace: testProject,
						Name:      "fake-template",
					},
					Spec: rolloutsapi.AnalysisTemplateSpec{
						Metrics: []rolloutsapi.Metric{{Name: "fake-metric"}},
						Args:    templateArgs,
					},
				}).
				Build()
			stage := kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject,
					Name:      testStage,
				},
				Spec: kargoapi.StageSpec{
					Verification: &kargoapi.Verification{
						AnalysisTemplates: []kargoapi.AnalysisTemplateReference{
							{Name: "fake-template"},
						},
						Args: tt.args,
					},
				},
			}

			opts := AnalysisRunOptions(
				t.Context(),
				c,
				nil,
				stage,
				kargoapi.FreightCollection{ID: "fake-id"},
				tt.lastPromoName,
				tt.target,
			)
			ar, err := rollouts.NewAnalysisRunBuilder(c, rollouts.Config{}).Build(
				t.Context(),
				testProject,
				stage.Spec.Verification,
				append(opts, tt.extraOptions...)...,
			)
			tt.assertions(t, ar, err)
		})
	}
}

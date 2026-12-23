package freightstore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/indexer"
)

// Copied from pkg/webhook/kubernetes/freight along with validateFreightArtifacts.
func TestValidateFreightArtifacts(t *testing.T) {
	testCases := []struct {
		name       string
		freight    *kargoapi.Freight
		warehouse  *kargoapi.Warehouse
		assertions func(*testing.T, field.ErrorList)
	}{
		{
			name: "Freight missing artifact",
			freight: &kargoapi.Freight{
				Commits: []kargoapi.GitCommit{},
			},
			warehouse: &kargoapi.Warehouse{
				Spec: kargoapi.WarehouseSpec{
					InternalSubscriptions: []kargoapi.RepoSubscription{
						{
							Git: &kargoapi.GitSubscription{
								RepoURL: "fake-repo-url",
							},
						},
					},
				},
			},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(t, errs[0], "no artifact found for subscription")
			},
		},
		{
			name: "Freight with duplicate Git artifact for Warehouse subscription",
			freight: &kargoapi.Freight{
				Commits: []kargoapi.GitCommit{
					{
						RepoURL: "fake-repo-url",
					},
					{
						RepoURL: "fake-repo-url",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{
				Spec: kargoapi.WarehouseSpec{
					InternalSubscriptions: []kargoapi.RepoSubscription{
						{
							Git: &kargoapi.GitSubscription{
								RepoURL: "fake-repo-url",
							},
						},
					},
				},
			},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"multiple artifacts found for subscription",
				)
			},
		},
		{
			name: "Freight with duplicate image artifact for Warehouse subscription",
			freight: &kargoapi.Freight{
				Images: []kargoapi.Image{
					{
						RepoURL: "fake-repo-url",
					},
					{
						RepoURL: "fake-repo-url",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{
				Spec: kargoapi.WarehouseSpec{
					InternalSubscriptions: []kargoapi.RepoSubscription{
						{
							Image: &kargoapi.ImageSubscription{
								RepoURL: "fake-repo-url",
							},
						},
					},
				},
			},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"multiple artifacts found for subscription",
				)
			},
		},
		{
			name: "Freight with multiple chart artifacts for Warehouse subscription",
			freight: &kargoapi.Freight{
				Charts: []kargoapi.Chart{
					{
						RepoURL: "fake-repo-url",
						Name:    "fake-name",
					},
					{
						RepoURL: "fake-repo-url",
						Name:    "fake-name",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{
				Spec: kargoapi.WarehouseSpec{
					InternalSubscriptions: []kargoapi.RepoSubscription{
						{
							Chart: &kargoapi.ChartSubscription{
								RepoURL: "fake-repo-url",
								Name:    "fake-name",
							},
						},
					},
				},
			},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"multiple artifacts found for subscription",
				)
			},
		},
		{
			name: "Freight with Git commit not matching Warehouse subscription",
			freight: &kargoapi.Freight{
				Commits: []kargoapi.GitCommit{
					{
						RepoURL: "fake-repo-url",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"no subscription found for Git repository in Warehouse",
				)
			},
		},
		{
			name: "Freight with image repository not matching Warehouse subscription",
			freight: &kargoapi.Freight{
				Images: []kargoapi.Image{
					{
						RepoURL: "fake-repo-url",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"no subscription found for image repository in Warehouse",
				)
			},
		},
		{
			name: "Freight with Helm chart not matching Warehouse subscription",
			freight: &kargoapi.Freight{
				Charts: []kargoapi.Chart{
					{
						RepoURL: "fake-repo-url",
						Name:    "fake-name",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Len(t, errs, 1)
				require.ErrorContains(
					t,
					errs[0],
					"no subscription found for Helm chart in Warehouse",
				)
			},
		},
		{
			name: "success",
			freight: &kargoapi.Freight{
				Commits: []kargoapi.GitCommit{
					{
						RepoURL: "fake-git-repo-url",
					},
					{
						RepoURL: "fake-another-git-repo-url",
					},
				},
				Images: []kargoapi.Image{
					{
						RepoURL: "fake-image-repo-url",
					},
					{
						RepoURL: "fake-another-image-repo-url",
					},
				},
				Charts: []kargoapi.Chart{
					{
						RepoURL: "fake-chart-repo-url",
						Name:    "fake-chart-name",
					},
					{
						RepoURL: "fake-chart-repo-url",
						Name:    "fake-another-chart-name",
					},
					{
						RepoURL: "fake-another-chart-repo-url",
					},
				},
			},
			warehouse: &kargoapi.Warehouse{
				Spec: kargoapi.WarehouseSpec{
					InternalSubscriptions: []kargoapi.RepoSubscription{
						{
							Git: &kargoapi.GitSubscription{
								RepoURL: "fake-git-repo-url",
							},
						},
						{
							Git: &kargoapi.GitSubscription{
								RepoURL: "fake-another-git-repo-url",
							},
						},
						{
							Image: &kargoapi.ImageSubscription{
								RepoURL: "fake-image-repo-url",
							},
						},
						{
							Image: &kargoapi.ImageSubscription{
								RepoURL: "fake-another-image-repo-url",
							},
						},
						{
							Chart: &kargoapi.ChartSubscription{
								RepoURL: "fake-chart-repo-url",
								Name:    "fake-chart-name",
							},
						},
						{
							Chart: &kargoapi.ChartSubscription{
								RepoURL: "fake-chart-repo-url",
								Name:    "fake-another-chart-name",
							},
						},
						{
							Chart: &kargoapi.ChartSubscription{
								RepoURL: "fake-another-chart-repo-url",
							},
						},
					},
				},
			},
			assertions: func(t *testing.T, errs field.ErrorList) {
				require.Empty(t, errs)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			errs := validateFreightArtifacts(testCase.freight, testCase.warehouse)
			testCase.assertions(t, errs)
		})
	}
}

func TestValidateDelete(t *testing.T) {
	const (
		testProject = "fake-project"
		freightName = "fake-freight"
	)
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))

	freight := database.FreightRow{
		ProjectName: testProject,
		Name:        freightName,
	}
	// newStage returns a Stage whose current Freight is the named piece.
	newStage := func(namespace, name, currentFreight string) *kargoapi.Stage {
		return &kargoapi.Stage{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Status: kargoapi.StageStatus{
				FreightHistory: kargoapi.FreightHistory{{
					Freight: map[string]kargoapi.FreightReference{
						"fake-warehouse": {Name: currentFreight},
					},
				}},
			},
		}
	}
	// newIndexedClient returns a client holding the given objects, with
	// Stages indexed by their current Freight.
	newIndexedClient := func(objects ...client.Object) client.Client {
		return fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objects...).
			WithIndex(&kargoapi.Stage{}, indexer.StagesByFreightField, indexer.StagesByFreight).
			Build()
	}

	testCases := []struct {
		name      string
		k8sClient client.Client
		assert    func(*testing.T, error)
	}{
		{
			name:      "error listing Stages",
			k8sClient: fake.NewClientBuilder().WithScheme(scheme).Build(),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "list stages")
			},
		},
		{
			name:      "no Stages",
			k8sClient: newIndexedClient(),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "Freight is not current in any Stage",
			k8sClient: newIndexedClient(
				newStage(testProject, "fake-stage", "other-freight"),
				// Stages in other Projects are not considered.
				newStage("other-project", "fake-stage", freightName),
			),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "Freight is current in Stages",
			k8sClient: newIndexedClient(
				newStage(testProject, "fake-stage-a", freightName),
				newStage(testProject, "fake-stage-b", freightName),
				newStage(testProject, "fake-stage-c", "other-freight"),
			),
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err), err)
				require.ErrorContains(t, err, `"fake-stage-a"`)
				require.ErrorContains(t, err, `"fake-stage-b"`)
				require.NotContains(t, err.Error(), `"fake-stage-c"`)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			s := &store{k8sClient: testCase.k8sClient}
			testCase.assert(t, s.validateDelete(context.Background(), freight))
		})
	}
}

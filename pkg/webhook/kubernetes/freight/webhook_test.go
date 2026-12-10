package freight

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient/testutil"
)

func TestNewWebhook(t *testing.T) {
	kubeClient := fake.NewClientBuilder().Build()
	w := newWebhook(
		kubeClient,
		&testutil.MockFreightClient{},
	)
	// Assert that all overridable behaviors were initialized to a default:
	require.NotNil(t, w.listStagesFn)
}

func Test_webhook_ValidateCreate(t *testing.T) {
	testCases := []struct {
		name       string
		webhook    *webhook
		freight    kargoapi.Freight
		assertions func(*testing.T, error)
	}{
		{
			name:    "create is forbidden",
			webhook: &webhook{},
			freight: kargoapi.Freight{
				Commits: []kargoapi.GitCommit{{}},
			},
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.True(t, apierrors.IsForbidden(err))
				require.Contains(t, err.Error(), "freight creation via k8s api is disabled")
			},
		},
	}
	for _, testCase := range testCases {
		tc := testCase // Avoid implicit memory aliasing
		t.Run(testCase.name, func(t *testing.T) {
			_, err := tc.webhook.ValidateCreate(t.Context(), &tc.freight)
			tc.assertions(t, err)
		})
	}
}

func Test_webhook_ValidateUpdate(t *testing.T) {
	testCases := []struct {
		name       string
		webhook    *webhook
		setup      func() (*kargoapi.Freight, *kargoapi.Freight)
		assertions func(*testing.T, error)
	}{
		{
			name: "update is forbidden",
			setup: func() (*kargoapi.Freight, *kargoapi.Freight) {
				oldFreight := &kargoapi.Freight{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-name",
						Namespace: "fake-namespace",
					},
					Commits: []kargoapi.GitCommit{
						{
							RepoURL: "fake-repo-url",
							ID:      "fake-commit-id",
						},
					},
					Status: kargoapi.FreightStatus{},
				}
				oldFreight.Name = api.GenerateFreightID(oldFreight)
				newFreight := oldFreight.DeepCopy()
				newFreight.Status.ApprovedFor = map[string]kargoapi.ApprovedStage{
					"fake-stage": {},
				}
				return oldFreight, newFreight
			},
			webhook: &webhook{},
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.True(t, apierrors.IsForbidden(err))
				require.Contains(t, err.Error(), "freight update via k8s api is disabled")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			oldFreight, newFreight := testCase.setup()
			_, err := testCase.webhook.ValidateUpdate(
				t.Context(),
				oldFreight,
				newFreight,
			)
			testCase.assertions(t, err)
		})
	}
}

func Test_webhook_ValidateDelete(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))

	testCases := map[string]struct {
		input     *kargoapi.Freight
		webhook   *webhook
		shouldErr bool
	}{
		"idle freight": {
			input: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Name: "fake-freight",
				},
			},
			webhook: &webhook{
				listStagesFn: func(
					context.Context,
					client.ObjectList,
					...client.ListOption,
				) error {
					return nil
				},
			},
			shouldErr: false,
		},
		"in-use freight without DB freight is forbidden": {
			input: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Name: "fake-freight",
				},
			},
			webhook: &webhook{
				freightClient: &testutil.MockFreightClient{
					GetFreightFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
						return nil, nil
					},
				},
				listStagesFn: func(
					_ context.Context,
					objList client.ObjectList,
					_ ...client.ListOption,
				) error {
					stages, ok := objList.(*kargoapi.StageList)
					require.True(t, ok)
					stages.Items = []kargoapi.Stage{
						{
							ObjectMeta: metav1.ObjectMeta{
								Name: "fake-stage",
							},
							Status: kargoapi.StageStatus{
								FreightHistory: kargoapi.FreightHistory{{
									ID: "fake-id",
								}},
							},
						},
					}
					return nil
				},
			},
			shouldErr: true,
		},
		"in-use freight with DB freight is allowed": {
			input: &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{
					Name: "fake-freight",
				},
			},
			webhook: &webhook{
				freightClient: &testutil.MockFreightClient{
					GetFreightFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
						return &kargoapi.Freight{
							ObjectMeta: metav1.ObjectMeta{
								Name: "fake-freight",
							},
						}, nil
					},
				},
				listStagesFn: func(
					_ context.Context,
					objList client.ObjectList,
					_ ...client.ListOption,
				) error {
					stages, ok := objList.(*kargoapi.StageList)
					require.True(t, ok)
					stages.Items = []kargoapi.Stage{
						{
							ObjectMeta: metav1.ObjectMeta{
								Name: "fake-stage",
							},
							Status: kargoapi.StageStatus{
								FreightHistory: kargoapi.FreightHistory{{
									ID: "fake-id",
								}},
							},
						},
					}
					return nil
				},
			},
			shouldErr: false,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := tc.webhook.ValidateDelete(t.Context(), tc.input)
			if tc.shouldErr {
				require.Error(t, err)
				require.True(t, apierrors.IsForbidden(err))
				return
			}
			require.NoError(t, err)
		})
	}
}

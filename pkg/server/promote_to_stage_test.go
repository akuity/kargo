package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/event"
	fakeevent "github.com/akuity/kargo/pkg/event/fake"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/config"
)

// promotedFreightStorage returns a mockFreightStorage that serves the given
// Freight (which may be nil, meaning not found) for every lookup a promotion
// performs, whatever name or alias is asked for. Tests verify the lookup
// arguments through the mock's recorded calls.
func promotedFreightStorage(freight *kargoapi.Freight) *mockFreightStorage {
	get := func(context.Context, string, string) (*kargoapi.Freight, error) {
		if freight == nil {
			return nil, nil
		}
		return freight.DeepCopy(), nil
	}
	return &mockFreightStorage{
		GetFreightFun:        get,
		GetFreightByAliasFun: get,
	}
}

func authorizeStagesPromoteFn(t *testing.T) func(
	context.Context,
	string,
	schema.GroupVersionResource,
	string,
	client.ObjectKey,
) error {
	return func(
		_ context.Context,
		verb string,
		gvr schema.GroupVersionResource,
		_ string,
		_ client.ObjectKey,
	) error {
		switch verb {
		case "promote":
			require.Equal(t, kargoapi.GroupVersion.WithResource("stages"), gvr)
		case "create":
			require.Equal(t, kargoapi.GroupVersion.WithResource("promotions"), gvr)
		default:
			require.Failf(t, "unexpected authorization", "verb %q", verb)
		}
		return nil
	}
}

// authorizeAllStagesPromote grants the promote/create checks used by successful
// promotion creation paths.
func authorizeAllStagesPromote(t *testing.T, s *server) {
	s.authorizeFn = authorizeStagesPromoteFn(t)
}

func Test_server_promoteToStage(t *testing.T) {
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testWarehouse := &kargoapi.Warehouse{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-warehouse",
			Namespace: testProject.Name,
		},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testProject.Name,
			Labels: map[string]string{
				kargoapi.LabelKeyAlias: "fake-alias",
			},
		},
		Alias: "fake-alias",
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: testWarehouse.Name,
		},
	}
	testStage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-stage",
			Namespace: testProject.Name,
		},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{
				{
					Origin: kargoapi.FreightOrigin{
						Kind: kargoapi.FreightOriginKindWarehouse,
						Name: testWarehouse.Name,
					},
					Sources: kargoapi.FreightSources{
						Direct: true,
					},
				},
			},
			PromotionTemplate: &kargoapi.PromotionTemplate{
				Spec: kargoapi.PromotionTemplateSpec{
					Steps: []kargoapi.PromotionStep{
						{Uses: "fake-step"},
					},
				},
			},
		},
	}

	// Same name as testStage, so that it can stand in for it at the endpoint
	// under test, but governing Targets rather than promoting to itself.
	testTargetAwareStage := testStage.DeepCopy()
	testTargetAwareStage.Spec.Targets = &kargoapi.StageTargets{
		Selectors: []metav1.LabelSelector{{
			MatchLabels: map[string]string{"region": "us"},
		}},
	}
	// Targets live in the database. One matches the Stage's selector; the
	// other is present in the Project but must not appear in the resolved list.
	promoteWithTargets := func(t *testing.T, s *server) {
		authorizeAllStagesPromote(t, s)
		s.listTargetsFn = func(context.Context, string) ([]kargoapi.Target, error) {
			return []kargoapi.Target{
				{ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject.Name,
					Name:      "us-east",
					Labels:    map[string]string{"region": "us"},
				}},
				{ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject.Name,
					Name:      "eu-west",
					Labels:    map[string]string{"region": "eu"},
				}},
			}, nil
		}
	}
	// Two Targets match the Stage's selector, so a request may name a proper
	// subset of them.
	promoteWithTwoMatchingTargets := func(t *testing.T, s *server) {
		authorizeAllStagesPromote(t, s)
		s.listTargetsFn = func(context.Context, string) ([]kargoapi.Target, error) {
			return []kargoapi.Target{
				{ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject.Name,
					Name:      "us-east",
					Labels:    map[string]string{"region": "us"},
				}},
				{ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject.Name,
					Name:      "us-west",
					Labels:    map[string]string{"region": "us"},
				}},
			}, nil
		}
	}

	// A server that creates PromotionRollouts promotes to a target-aware
	// Stage through one, in place of a PromotionRequest.
	rolloutsEnabled := &config.ServerConfig{PromotionRolloutsEnabled: true}
	promoteWithRollouts := func(creator *fakeRolloutCreator) func(*testing.T, *server) {
		return func(t *testing.T, s *server) {
			authorizeAllStagesPromote(t, s)
			s.rolloutCreator = creator
		}
	}
	happyCreator := &fakeRolloutCreator{}
	forwardingCreator := &fakeRolloutCreator{}
	untouchedCreator := &fakeRolloutCreator{}
	classicCreator := &fakeRolloutCreator{}
	disabledCreator := &fakeRolloutCreator{}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost, "/v1beta1/projects/"+testProject.Name+"/stages/"+testStage.Name+"/promotions",
		[]restTestCase{
			{
				name:           "Target-aware Stage without a database",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusNotImplemented, w.Code)
					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "rollouts enabled: Target-aware Stage without a database",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup:  authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusNotImplemented, w.Code)
					require.Contains(t, w.Body.String(), "database is not configured")
					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "rollouts enabled: Target-aware Stage yields a PromotionRollout",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup:  promoteWithRollouts(happyCreator),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)
					// The response is the rollout, not a Promotion or a
					// PromotionRequest, and neither of those was created.
					rollout := &kargoapi.PromotionRollout{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
					require.Equal(t, testStage.Name, rollout.Spec.Stage)
					require.Equal(t, testFreight.Name, rollout.Spec.Freight)
					require.Equal(t, kargoapi.PromotionRolloutPhasePending, rollout.Status.Phase)
					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Empty(t, promos.Items)
					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
					// Nothing narrowed the rollout: every Target the Stage
					// governs, at the Stage's pace.
					require.Equal(t, []rolloutCreation{{
						stage:   testStage.Name,
						freight: testFreight.Name,
					}}, happyCreator.creations)
				},
			},
			{
				name:           "rollouts enabled: the Targets and pace asked for are forwarded",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup:  promoteWithRollouts(forwardingCreator),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"us-east"},
					UpdateStrategy: &kargoapi.TargetUpdateStrategy{
						MaxConcurrent: new(intstr.FromInt32(1)),
						MaxFailures:   new(intstr.FromString("50%")),
					},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)
					rollout := &kargoapi.PromotionRollout{}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
					require.Equal(t, []kargoapi.PromotionRolloutTarget{{Name: "us-east"}}, rollout.Spec.Targets)
					require.Equal(t, []rolloutCreation{{
						stage:   testStage.Name,
						freight: testFreight.Name,
						targets: []string{"us-east"},
						updateStrategy: &kargoapi.TargetUpdateStrategy{
							MaxConcurrent: new(intstr.FromInt32(1)),
							MaxFailures:   new(intstr.FromString("50%")),
						},
					}}, forwardingCreator.creations)
				},
			},
			{
				name:           "rollouts enabled: an empty target list is refused",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup:  promoteWithRollouts(untouchedCreator),
				// An explicitly empty list; omitempty would drop it from a
				// marshaled request.
				body: strings.NewReader(`{"freight": "` + testFreight.Name + `", "targets": []}`),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "target list cannot be empty")
					require.Empty(t, untouchedCreator.creations)
				},
			},
			{
				name:           "rollouts enabled: a rollout that cannot be created is reported",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup: promoteWithRollouts(&fakeRolloutCreator{
					errs: map[string]error{
						testStage.Name: libhttp.ErrorStr("does not govern Targets eu-west", http.StatusBadRequest),
					},
				}),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"eu-west"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "does not govern Targets eu-west")
				},
			},
			{
				// The Creator's refusal of a Stage that governs no Targets
				// reaches the caller with the status it carries.
				name:           "rollouts enabled: a Stage governing no Targets is a conflict",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup: promoteWithRollouts(&fakeRolloutCreator{
					errs: map[string]error{testStage.Name: errNoTargets},
				}),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusConflict, w.Code)
					require.Contains(t, w.Body.String(), "governs no Targets right now")
					// Nothing was created in the rollout's place.
					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Empty(t, promos.Items)
					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "rollouts enabled: a Stage that does not select Targets still yields a Promotion",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testStage,
				),
				serverConfig: rolloutsEnabled,
				serverSetup:  promoteWithRollouts(classicCreator),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)
					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Len(t, promos.Items, 1)
					require.Equal(t, testStage.Name, promos.Items[0].Spec.Stage)
					require.Empty(t, classicCreator.creations)
				},
			},
			{
				name:           "rollouts disabled: Target-aware Stage yields a PromotionRequest even with a creator",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: func(t *testing.T, s *server) {
					promoteWithTargets(t, s)
					s.rolloutCreator = disabledCreator
				},
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)
					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Empty(t, disabledCreator.creations)
				},
			},
			{
				name:           "Target-aware Stage yields a PromotionRequest",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Empty(t, promos.Items)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(t, testStage.Name, reqs.Items[0].Spec.Stage)
					require.Equal(t, testFreight.Name, reqs.Items[0].Spec.Freight)
					// The Stage's selectors are resolved to Targets at creation.
					require.Equal(
						t,
						[]kargoapi.PromotionRequestTarget{{Name: "us-east"}},
						reqs.Items[0].Spec.Targets,
					)
					require.Len(t, reqs.Items[0].OwnerReferences, 1)
					require.Equal(t, testStage.Name, reqs.Items[0].OwnerReferences[0].Name)
				},
			},
			{
				// Taylor's question on #6805: re-promoting the same Freight --
				// rolling back to it, say -- must still produce a request. The
				// stand-down guard exists only in the Stage controller's
				// auto-promotion loop; this path creates unconditionally.
				name:           "re-promoting the same Freight yields a second PromotionRequest",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
					&kargoapi.PromotionRequest{
						ObjectMeta: metav1.ObjectMeta{
							Namespace: testProject.Name,
							Name:      testStage.Name + ".existing.01jexam",
							Labels: map[string]string{
								kargoapi.LabelKeyStage: testStage.Name,
							},
						},
						Spec: kargoapi.PromotionRequestSpec{
							Stage:   testStage.Name,
							Freight: testFreight.Name,
							Targets: []kargoapi.PromotionRequestTarget{{Name: "us-east"}},
						},
						Status: kargoapi.PromotionRequestStatus{
							Phase: kargoapi.PromotionRequestPhaseSucceeded,
						},
					},
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 2)
					// Distinct objects: names embed a ULID, so a repeat
					// promotion of the same Stage and Freight cannot collide.
					require.NotEqual(t, reqs.Items[0].Name, reqs.Items[1].Name)
				},
			},
			{
				name:           "Target-aware Stage with a target subset yields a scoped PromotionRequest",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"us-east"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(
						t,
						[]kargoapi.PromotionRequestTarget{{Name: "us-east"}},
						reqs.Items[0].Spec.Targets,
					)
				},
			},
			{
				name:           "Target-aware Stage with multiple named targets preserves order",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTwoMatchingTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"us-west", "us-east"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(
						t,
						[]kargoapi.PromotionRequestTarget{
							{Name: "us-west"},
							{Name: "us-east"},
						},
						reqs.Items[0].Spec.Targets,
					)
				},
			},
			{
				name:           "Target-aware Stage with an empty target list is rejected",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: strings.NewReader(
					`{"freight":"` + testFreight.Name + `","targets":[]}`,
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "target list cannot be empty")

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "Target-aware Stage rejects a target it does not select",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"eu-west"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "is not selected by stage")

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "Target-aware Stage rejects a mix of selected and unselected targets",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"us-east", "eu-west"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "Targets are ignored for a Stage that does not select Targets",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testStage,
				),
				serverSetup: authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Targets: []string{"us-east"},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Len(t, promos.Items, 1)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:           "Target-aware Stage honors an explicit updateStrategy",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					UpdateStrategy: &kargoapi.TargetUpdateStrategy{
						MaxConcurrent: new(intstr.FromInt(1)),
						MaxFailures:   new(intstr.FromInt(2)),
					},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(
						t,
						kargoapi.PromotionRequestUpdateStrategy{
							MaxConcurrent: 1,
							MaxFailures:   2,
						},
						reqs.Items[0].Spec.UpdateStrategy,
					)
				},
			},
			{
				name:           "Target-aware Stage calculates updateStrategy from percentages",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTwoMatchingTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					UpdateStrategy: &kargoapi.TargetUpdateStrategy{
						MaxConcurrent: new(intstr.FromString("50%")),
						MaxFailures:   new(intstr.FromString("100%")),
					},
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(
						t,
						kargoapi.PromotionRequestUpdateStrategy{
							MaxConcurrent: 1,
							MaxFailures:   2,
						},
						reqs.Items[0].Spec.UpdateStrategy,
					)
				},
			},
			{
				name:           "Target-aware Stage derives updateStrategy when none is provided",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: promoteWithTargets,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Len(t, reqs.Items, 1)
					require.Equal(
						t,
						kargoapi.PromotionRequestUpdateStrategy{},
						reqs.Items[0].Spec.UpdateStrategy,
					)
				},
			},
			{
				name:           "Promotion by origin is refused for a target-aware Stage",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					testTargetAwareStage,
				),
				serverSetup: authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Origin: testFreight.Origin.String(),
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					// Nothing resolves an origin for a PromotionRequest, so this
					// must fail loudly rather than fall back to a Promotion
					// that would bypass the Stage's Targets.
					require.Equal(t, http.StatusBadRequest, w.Code)

					promos := &kargoapi.PromotionList{}
					require.NoError(t, c.List(t.Context(), promos, client.InNamespace(testProject.Name)))
					require.Empty(t, promos.Items)

					reqs := &kargoapi.PromotionRequestList{}
					require.NoError(t, c.List(t.Context(), reqs, client.InNamespace(testProject.Name)))
					require.Empty(t, reqs.Items)
				},
			},
			{
				name:          "Project not found",
				clientBuilder: fake.NewClientBuilder(),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:          "Stage not found",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "Freight not found by name",
				freightStorage: promotedFreightStorage(nil),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					Freight: "nonexistent-freight",
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "Freight not found by alias",
				freightStorage: promotedFreightStorage(nil),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					FreightAlias: "nonexistent-alias",
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name: "error looking up Freight by alias is returned",
				freightStorage: &mockFreightStorage{
					GetFreightByAliasFun: func(context.Context, string, string) (*kargoapi.Freight, error) {
						return nil, apierrors.NewConflict(
							kargoapi.GroupVersion.WithResource("freights").GroupResource(),
							"fake-alias",
							errors.New("something went wrong"),
						)
					},
				},
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					FreightAlias: "fake-alias",
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusConflict, w.Code)
				},
			},
			{
				name:          "Neither freight nor freightAlias provided",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				body:          mustJSONBody(promoteToStageRequest{}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:          "Both freight and freightAlias provided",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					Freight:      testFreight.Name,
					FreightAlias: "fake-alias",
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:          "Both freight and origin provided",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
					Origin:  testFreight.Origin.String(),
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:          "Invalid origin",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				body: mustJSONBody(promoteToStageRequest{
					Origin: "Warehouse/",
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			{
				name:           "promoting not authorized",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = func(
						context.Context,
						string,
						schema.GroupVersionResource,
						string,
						client.ObjectKey,
					) error {
						return apierrors.NewForbidden(
							kargoapi.GroupVersion.WithResource("stages").GroupResource(),
							testStage.Name,
							errors.New("not authorized"),
						)
					}
				},
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
				},
			},
			{
				name:           "Freight not available to Stage",
				freightStorage: promotedFreightStorage(testFreight),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProject,
					func() *kargoapi.Stage {
						s := testStage.DeepCopy()
						s.Spec.RequestedFreight[0].Sources = kargoapi.FreightSources{
							Stages: []string{"some-other-stage"},
						}
						return s
					}(),
				),
				serverSetup: authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Freight: testFreight.Name,
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
				},
			},
			func() restTestCase {
				storage := promotedFreightStorage(testFreight)
				return restTestCase{
					name:           "Successfully promote by freight name",
					freightStorage: storage,
					clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
					serverSetup:    authorizeAllStagesPromote,
					body: mustJSONBody(promoteToStageRequest{
						Freight: testFreight.Name,
					}),
					assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
						require.Equal(t, http.StatusCreated, w.Code)

						promos := &kargoapi.PromotionList{}
						err := c.List(t.Context(), promos, client.InNamespace(testProject.Name))
						require.NoError(t, err)
						require.Len(t, promos.Items, 1)
						require.Equal(t, testStage.Name, promos.Items[0].Spec.Stage)
						require.Equal(t, testFreight.Name, promos.Items[0].Spec.Freight)
						require.NotContains(
							t,
							promos.Items[0].Annotations,
							kargoapi.AnnotationKeyRollback,
						)
						require.Equal(
							t,
							[][]any{{testProject.Name, testFreight.Name}},
							storage.CallsTo("GetFreight"),
						)
						require.Empty(t, storage.CallsTo("GetFreightByAlias"))
					},
				}
			}(),
			func() restTestCase {
				storage := promotedFreightStorage(testFreight)
				return restTestCase{
					name:           "Successfully promote by freight alias",
					freightStorage: storage,
					clientBuilder:  fake.NewClientBuilder().WithObjects(testProject, testStage),
					serverSetup:    authorizeAllStagesPromote,
					body: mustJSONBody(promoteToStageRequest{
						FreightAlias: "fake-alias",
					}),
					assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
						require.Equal(t, http.StatusCreated, w.Code)

						promos := &kargoapi.PromotionList{}
						err := c.List(t.Context(), promos, client.InNamespace(testProject.Name))
						require.NoError(t, err)
						require.Len(t, promos.Items, 1)
						require.Equal(t, testStage.Name, promos.Items[0].Spec.Stage)
						require.Equal(t, testFreight.Name, promos.Items[0].Spec.Freight)
						require.Equal(
							t,
							[][]any{{testProject.Name, "fake-alias"}},
							storage.CallsTo("GetFreightByAlias"),
						)
						require.Empty(t, storage.CallsTo("GetFreight"))
					},
				}
			}(),
			{
				name:          "Successfully promote by origin",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject, testStage),
				serverSetup:   authorizeAllStagesPromote,
				body: mustJSONBody(promoteToStageRequest{
					Origin: testFreight.Origin.String(),
				}),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)

					promos := &kargoapi.PromotionList{}
					err := c.List(t.Context(), promos, client.InNamespace(testProject.Name))
					require.NoError(t, err)
					require.Len(t, promos.Items, 1)
					require.Equal(t, testStage.Name, promos.Items[0].Spec.Stage)
					require.Empty(t, promos.Items[0].Spec.Freight)
					require.Equal(t, testFreight.Origin, *promos.Items[0].Spec.Origin)
				},
			},
			func() restTestCase {
				sender := &fakeevent.Sender{}
				return restTestCase{
					name:           "Successfully promote by origin records created event after resolution",
					freightStorage: promotedFreightStorage(testFreight),
					clientBuilder: fake.NewClientBuilder().WithObjects(
						testProject,
						testStage,
					),
					serverSetup: func(t *testing.T, s *server) {
						authorizeAllStagesPromote(t, s)
						s.sender = sender
						s.createPromotionFn = func(
							ctx context.Context,
							obj client.Object,
							opts ...client.CreateOption,
						) error {
							promo, ok := obj.(*kargoapi.Promotion)
							require.True(t, ok)
							// Simulate the mutating webhook. REST only supplies origin;
							// admission resolves it before the created object is returned.
							promo.Spec.Freight = testFreight.Name
							promo.Spec.Origin = nil
							return s.client.Create(ctx, obj, opts...)
						}
					},
					body: mustJSONBody(promoteToStageRequest{
						Origin: testFreight.Origin.String(),
					}),
					assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
						require.Equal(t, http.StatusCreated, w.Code)
						sent := sender.Sent()
						require.Len(t, sent, 1)
						require.Equal(
							t,
							string(kargoapi.EventTypePromotionCreated),
							sent[0].Type(),
						)
						require.Equal(
							t,
							"akuity.kargo.events.promotion.created",
							sent[0].Subject(),
						)
						evt := &event.PromotionCreated{}
						require.NoError(t, sent[0].DataAs(evt))
						// The event reflects the Freight that admission resolved
						require.NotNil(t, evt.Freight)
						require.Equal(t, testFreight.Name, evt.Freight.Name)
					},
				}
			}(),
		},
	)
}

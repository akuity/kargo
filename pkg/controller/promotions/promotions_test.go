package promotions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/client/apiserver"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient/testutil"
	"github.com/akuity/kargo/pkg/controller/metrics"
	"github.com/akuity/kargo/pkg/event"
	fakeevent "github.com/akuity/kargo/pkg/event/fake"
	"github.com/akuity/kargo/pkg/promotion"
)

var (
	now    = metav1.Now()
	before = metav1.Time{Time: now.Add(time.Second * -1)}
)

func TestNewPromotionReconciler(t *testing.T) {
	kubeClient := fake.NewClientBuilder().Build()
	r := newReconciler(
		kubeClient,
		kubeClient,
		&fakeevent.Sender{},
		&promotion.MockEngine{},
		ReconcilerConfig{},
		nil,
		nil,
		&testutil.MockFreightClient{},
	)
	require.NotNil(t, r.kargoClient)
	require.Nil(t, r.targets)
	require.NotNil(t, r.sender)
	require.NotNil(t, r.promoEngine)
	require.NotNil(t, r.getStageFn)
	require.NotNil(t, r.promoteFn)
	require.NotNil(t, r.cleanupWorkDirFn)
}

func newFakeReconciler(
	t *testing.T,
	sender *fakeevent.Sender,
	freightClient freightclient.FreightClient,
	objects ...client.Object,
) *reconciler {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))
	kargoClient := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objects...).WithStatusSubresource(objects...).Build()
	return newReconciler(
		kargoClient,
		kargoClient,
		sender,
		&promotion.MockEngine{},
		ReconcilerConfig{},
		nil,
		nil,
		freightClient,
	)
}

func TestPromotionReconcilerReconcile(t *testing.T) {
	testCases := []struct {
		name    string
		objects []client.Object
		// apiReader, if set, overrides the reconciler's direct API reader. Use
		// this to simulate cache/API divergence or to assert the reader is not
		// called (e.g. wrap with an interceptor that calls t.Error on Get).
		apiReader client.Reader
		promoteFn func(
			context.Context,
			kargoapi.Promotion,
			*kargoapi.Freight,
		) (*kargoapi.PromotionStatus, *time.Duration, error)
		terminateFn             func(context.Context, *kargoapi.Promotion) error
		promoToReconcile        *types.NamespacedName // if nil, uses the first of the promos
		configure               func(*testing.T, *reconciler)
		expectPromoteFnCalled   bool
		expectTerminateFnCalled bool
		expectedErr             string
		expectedPhase           kargoapi.PromotionPhase
		expectedEventRecorded   bool
		expectedEventType       kargoapi.EventType
	}{
		{
			name:                  "normal reconcile",
			expectPromoteFnCalled: true,
			expectedPhase:         kargoapi.PromotionPhaseSucceeded,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionSucceeded,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhasePending, now),
			},
			promoToReconcile: &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
		},
		{
			name:                  "promo doesn't exist",
			promoToReconcile:      &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			apiReader:             assertNotCalledReader(t),
			expectPromoteFnCalled: false,
		},
		{
			name:                  "promo already completed",
			expectPromoteFnCalled: false,
			expectedPhase:         kargoapi.PromotionPhaseErrored,
			expectedEventRecorded: false,
			expectedEventType:     kargoapi.EventTypePromotionErrored,
			objects: []client.Object{
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseErrored, now),
			},
			apiReader: assertNotCalledReader(t),
		},
		{
			name:                  "Promotion doesn't belong to shard",
			expectPromoteFnCalled: false,
			expectedPhase:         kargoapi.PromotionPhasePending,
			expectedEventRecorded: false,
			objects: []client.Object{
				&kargoapi.Promotion{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-promo",
						Namespace: "fake-namespace",
						Labels: map[string]string{
							kargoapi.LabelKeyShard: "wrong-shard",
						},
					},
					Status: kargoapi.PromotionStatus{
						Phase: kargoapi.PromotionPhasePending,
					},
				},
			},
			apiReader: assertNotCalledReader(t),
		},
		{
			name:                  "promo already running",
			expectPromoteFnCalled: true,
			expectedPhase:         kargoapi.PromotionPhaseSucceeded,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionSucceeded,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now),
			},
			promoToReconcile: &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
		},
		{
			name:                  "promo does not have highest priority",
			expectPromoteFnCalled: false,
			promoToReconcile:      &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo2"},
			expectedPhase:         kargoapi.PromotionPhasePending,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "other-fake-promo1",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo1", "fake-stage", kargoapi.PromotionPhasePending, before),
				newPromo("fake-namespace", "fake-promo2", "fake-stage", "", now), // intentionally empty string phase
			},
		},
		{
			name:                  "promo has highest priority",
			expectPromoteFnCalled: true,
			promoToReconcile:      &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo1"},
			expectedPhase:         kargoapi.PromotionPhaseSucceeded,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionSucceeded,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo1",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo1", "fake-stage", kargoapi.PromotionPhasePending, before),
				newPromo("fake-namespace", "fake-promo2", "fake-stage", kargoapi.PromotionPhasePending, now),
			},
		},
		{
			name:                  "stage not awaiting promo",
			expectPromoteFnCalled: false,
			promoToReconcile:      &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			expectedPhase:         kargoapi.PromotionPhasePending,
			expectedEventRecorded: false,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "previous-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhasePending, now),
			},
		},
		{
			name:                  "terminal promotion event stage lookup returns real error",
			expectPromoteFnCalled: true,
			promoToReconcile:      &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			expectedErr:           "get stage: expected stage lookup error",
			expectedPhase:         kargoapi.PromotionPhaseSucceeded,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhasePending, now),
			},
			configure: func(_ *testing.T, r *reconciler) {
				calls := 0
				r.getStageFn = func(
					context.Context,
					client.Client,
					types.NamespacedName,
				) (*kargoapi.Stage, error) {
					calls++
					if calls > 1 {
						return nil, errors.New("expected stage lookup error")
					}
					return &kargoapi.Stage{
						ObjectMeta: metav1.ObjectMeta{
							Name:      "fake-stage",
							Namespace: "fake-namespace",
						},
						Status: kargoapi.StageStatus{
							CurrentPromotion: &kargoapi.PromotionReference{
								Name: "fake-promo",
							},
						},
					}, nil
				}
			},
		},
		{
			name:                  "promoteFn panics",
			expectPromoteFnCalled: true,
			expectedPhase:         kargoapi.PromotionPhaseErrored,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionErrored,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhasePending, before),
			},
			promoToReconcile: &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			promoteFn: func(
				context.Context,
				kargoapi.Promotion,
				*kargoapi.Freight,
			) (*kargoapi.PromotionStatus, *time.Duration, error) {
				panic("expected panic")
			},
		},
		{
			name:                  "promoteFn errors",
			expectPromoteFnCalled: true,
			expectedPhase:         kargoapi.PromotionPhaseErrored,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionErrored,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhasePending, before),
			},
			promoToReconcile: &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			promoteFn: func(
				context.Context,
				kargoapi.Promotion,
				*kargoapi.Freight,
			) (*kargoapi.PromotionStatus, *time.Duration, error) {
				return nil, nil, errors.New("expected error")
			},
		},
		{
			// issue-5282: the cache holds a stale Running promotion with no step
			// metadata (as it was just before any steps ran), while the API has
			// the authoritative state reflecting steps already completed. The
			// reconciler must use the API data so it resumes from the correct
			// step rather than re-executing from step 0.
			name:                  "stale cache: cache has no step metadata, API has current state",
			expectPromoteFnCalled: true,
			expectedPhase:         kargoapi.PromotionPhaseSucceeded,
			expectedEventRecorded: true,
			expectedEventType:     kargoapi.EventTypePromotionSucceeded,
			objects: []client.Object{
				&kargoapi.Stage{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "fake-stage",
						Namespace: "fake-namespace",
					},
					Status: kargoapi.StageStatus{
						CurrentPromotion: &kargoapi.PromotionReference{
							Name: "fake-promo",
						},
					},
				},
				// Stale cached copy: Running but no step metadata.
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now),
			},
			apiReader: fakeReaderWithObjects(t, func() *kargoapi.Promotion {
				// Fresh API copy: Running with step metadata showing progress.
				p := newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now)
				p.Status.CurrentStep = 1
				p.Status.StepExecutionMetadata = kargoapi.StepExecutionMetadataList{{
					Alias:  "step-0",
					Status: kargoapi.PromotionStepStatusSucceeded,
				}}
				return p
			}()),
			promoToReconcile: &types.NamespacedName{Namespace: "fake-namespace", Name: "fake-promo"},
			promoteFn: func(
				_ context.Context,
				p kargoapi.Promotion,
				_ *kargoapi.Freight,
			) (*kargoapi.PromotionStatus, *time.Duration, error) {
				// Assert the reconciler is using the API's authoritative state,
				// not the stale cached copy.
				if len(p.Status.StepExecutionMetadata) == 0 {
					return nil, nil, fmt.Errorf(
						"expected step execution metadata from API reader, got none (stale cache used)",
					)
				}
				return &kargoapi.PromotionStatus{Phase: kargoapi.PromotionPhaseSucceeded}, nil, nil
			},
		},
		{
			// The cache shows the Promotion as active, but the direct API read
			// (apiReader) returns a terminal state — the Promotion completed
			// between the two reads. The reconciler must not proceed.
			name:                  "promo terminal in API but active in cache",
			expectPromoteFnCalled: false,
			objects: []client.Object{
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now),
			},
			apiReader: fakeReaderWithObjects(t,
				newPromo("fake-namespace", "fake-promo", "fake-stage", kargoapi.PromotionPhaseSucceeded, now),
			),
		},
		{
			name: "terminates promotion on request",
			objects: []client.Object{
				func() *kargoapi.Promotion {
					p := newPromo(
						"fake-namespace",
						"fake-promo",
						"fake-stage",
						kargoapi.PromotionPhasePending,
						now,
					)
					p.Annotations = map[string]string{
						kargoapi.AnnotationKeyAbort: string(kargoapi.AbortActionTerminate),
					}
					return p
				}(),
			},
			expectPromoteFnCalled:   false,
			expectTerminateFnCalled: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			sender := &fakeevent.Sender{}
			r := newFakeReconciler(t, sender, &testutil.MockFreightClient{
				GetFreightFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
					return nil, nil
				},
			}, tc.objects...)
			if tc.apiReader != nil {
				r.apiReader = tc.apiReader
			}
			if tc.configure != nil {
				tc.configure(t, r)
			}

			promoteWasCalled := false
			r.promoteFn = func(
				ctx context.Context,
				p kargoapi.Promotion,
				_ *kargoapi.Stage,
				f *kargoapi.Freight,
			) (*kargoapi.PromotionStatus, *time.Duration, error) {
				promoteWasCalled = true
				if tc.promoteFn != nil {
					return tc.promoteFn(ctx, p, f)
				}
				return &kargoapi.PromotionStatus{
					Phase: kargoapi.PromotionPhaseSucceeded,
				}, nil, nil
			}

			terminateWasCalled := false
			r.terminatePromotionFn = func(
				_ context.Context,
				_ *kargoapi.AbortPromotionRequest,
				promotion *kargoapi.Promotion,
				_ *kargoapi.Freight,
			) error {
				terminateWasCalled = true
				if tc.terminateFn != nil {
					return tc.terminateFn(ctx, promotion)
				}
				promotion.Status.Phase = kargoapi.PromotionPhaseAborted
				promotion.Status.Message = "terminated"
				promotion.Status.FinishedAt = &metav1.Time{Time: now.Time}
				return nil
			}

			var req ctrl.Request
			if tc.promoToReconcile != nil {
				req = ctrl.Request{NamespacedName: *tc.promoToReconcile}
			} else {
				req = ctrl.Request{NamespacedName: types.NamespacedName{
					Namespace: tc.objects[0].GetNamespace(),
					Name:      tc.objects[0].GetName(),
				}}
			}

			_, err := r.Reconcile(ctx, req)
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.expectPromoteFnCalled, promoteWasCalled,
				"promoteFn called: %t, expected %t", promoteWasCalled, tc.expectPromoteFnCalled)
			require.Equal(t, tc.expectTerminateFnCalled, terminateWasCalled,
				"terminateFn called: %t, expected %t", terminateWasCalled, tc.expectTerminateFnCalled)

			if tc.expectedPhase != "" {
				var updatedPromo kargoapi.Promotion
				err = r.kargoClient.Get(ctx, req.NamespacedName, &updatedPromo)
				require.NoError(t, err)
				require.Equal(t, tc.expectedPhase, updatedPromo.Status.Phase)
				sent := sender.Sent()
				if tc.expectedEventRecorded {
					require.Len(t, sent, 1)
					expectedSubject, subjectErr := event.NewEventSubject(string(tc.expectedEventType))
					require.NoError(t, subjectErr)
					require.Equal(t, string(tc.expectedEventType), sent[0].Type())
					require.Equal(t, "Promotion", event.KindOf(sent[0]))
					require.Equal(t, expectedSubject, sent[0].Subject())
				} else {
					require.Empty(t, sent)
				}
			}
		})
	}
}

func Test_reconciler_terminatePromotion(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	tests := []struct {
		name        string
		req         kargoapi.AbortPromotionRequest
		promo       *kargoapi.Promotion
		freight     *kargoapi.Freight
		interceptor interceptor.Funcs
		assertions  func(*testing.T, *fakeevent.Sender, *kargoapi.Promotion, error)
	}{
		{
			name: "terminates pending promotion",
			promo: newPromo(
				"fake-namespace",
				"fake-promo",
				"fake-stage",
				kargoapi.PromotionPhasePending,
				now,
			),
			assertions: func(t *testing.T, sender *fakeevent.Sender, promo *kargoapi.Promotion, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionPhaseAborted, promo.Status.Phase)
				require.Contains(t, promo.Status.Message, "terminated")
				require.NotNil(t, promo.Status.FinishedAt)

				sent := sender.Sent()
				require.Len(t, sent, 1)
				require.Equal(t, string(kargoapi.EventTypePromotionAborted), sent[0].Type())
				require.Equal(t, "Promotion", event.KindOf(sent[0]))
				require.Equal(
					t,
					"akuity.kargo.events.promotion.aborted",
					sent[0].Subject(),
				)
			},
		},
		{
			name: "terminates running promotion",
			promo: &kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{
					CreationTimestamp: now,
					Name:              "fake-promo",
					Namespace:         "fake-namespace",
				},
				Spec: kargoapi.PromotionSpec{
					Stage: "fake-stage",
				},
				Status: kargoapi.PromotionStatus{
					Phase:       kargoapi.PromotionPhaseRunning,
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &now,
						Status:    kargoapi.PromotionStepStatusRunning,
					}},
				},
			},
			assertions: func(t *testing.T, sender *fakeevent.Sender, promo *kargoapi.Promotion, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionPhaseAborted, promo.Status.Phase)
				require.Contains(t, promo.Status.Message, "terminated")
				require.NotNil(t, promo.Status.FinishedAt)

				require.Equal(t, kargoapi.PromotionStepStatusAborted, promo.Status.StepExecutionMetadata[0].Status)
				require.NotNil(t, promo.Status.StepExecutionMetadata[0].FinishedAt)

				sent := sender.Sent()
				require.Len(t, sent, 1)
				require.Equal(t, string(kargoapi.EventTypePromotionAborted), sent[0].Type())
				require.Equal(t, "Promotion", event.KindOf(sent[0]))
				require.Equal(
					t,
					"akuity.kargo.events.promotion.aborted",
					sent[0].Subject(),
				)
			},
		},
		{
			name: "emits event with actor",
			req: kargoapi.AbortPromotionRequest{
				Actor: "fake-actor",
			},
			promo: newPromo(
				"fake-namespace",
				"fake-promo",
				"fake-stage",
				kargoapi.PromotionPhasePending,
				now,
			),
			assertions: func(t *testing.T, sender *fakeevent.Sender, promo *kargoapi.Promotion, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionPhaseAborted, promo.Status.Phase)
				require.Contains(t, promo.Status.Message, "terminated")
				require.NotNil(t, promo.Status.FinishedAt)

				sent := sender.Sent()
				require.Len(t, sent, 1)
				require.Equal(t, string(kargoapi.EventTypePromotionAborted), sent[0].Type())
				require.Equal(t, "Promotion", event.KindOf(sent[0]))
				require.Equal(
					t,
					"akuity.kargo.events.promotion.aborted",
					sent[0].Subject(),
				)
				var data event.PromotionAborted
				require.NoError(t, sent[0].DataAs(&data))
				require.Equal(t, ptr.To("fake-actor"), data.Actor)
				require.Equal(t, "fake-namespace", data.Project)
			},
		},
		{
			name: "promotion is already terminated",
			promo: func() *kargoapi.Promotion {
				p := newPromo(
					"fake-namespace",
					"fake-promo",
					"fake-stage",
					kargoapi.PromotionPhaseSucceeded,
					now,
				)
				p.Status.Message = "an existing message"
				return p
			}(),
			assertions: func(t *testing.T, sender *fakeevent.Sender, promo *kargoapi.Promotion, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionPhaseSucceeded, promo.Status.Phase)
				require.Equal(t, "an existing message", promo.Status.Message)
				require.Empty(t, sender.Sent())
			},
		},
		{
			name: "status patch error",
			promo: newPromo(
				"fake-namespace",
				"fake-promo",
				"fake-stage",
				kargoapi.PromotionPhasePending,
				now,
			),
			interceptor: interceptor.Funcs{
				SubResourcePatch: func(
					context.Context,
					client.Client,
					string,
					client.Object,
					client.Patch,
					...client.SubResourcePatchOption,
				) error {
					return errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, sender *fakeevent.Sender, promo *kargoapi.Promotion, err error) {
				require.ErrorContains(t, err, "something went wrong")
				require.Equal(t, kargoapi.PromotionPhasePending, promo.Status.Phase)
				require.Empty(t, sender.Sent())
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.promo).
				WithStatusSubresource(&kargoapi.Promotion{}).
				WithInterceptorFuncs(tt.interceptor).
				Build()
			sender := &fakeevent.Sender{}

			r := &reconciler{
				kargoClient:  c,
				apiReader:    c,
				sender:       sender,
				promoMetrics: metrics.NewPromotionMetrics(c),
				cleanupWorkDirFn: func(context.Context, types.UID) {
					// no-op for tests
				},
			}

			req := tt.req
			err := r.terminatePromotion(t.Context(), &req, tt.promo, tt.freight)
			tt.assertions(t, sender, tt.promo, err)
		})
	}
}

func Test_reconciler_handleDeletion(t *testing.T) {
	testCases := []struct {
		name       string
		objects    []client.Object
		reconcile  types.NamespacedName
		assertions func(
			*testing.T, *reconciler, *fakeevent.Sender,
			bool, ctrl.Result, error,
		)
	}{
		{
			name:      "deleted promotion not found is a no-op",
			reconcile: types.NamespacedName{Namespace: "fake-ns", Name: "deleted-promo"},
			objects:   []client.Object{},
			assertions: func(
				t *testing.T, _ *reconciler, sender *fakeevent.Sender,
				cleanupCalled bool, result ctrl.Result, err error,
			) {
				require.NoError(t, err)
				require.Equal(t, ctrl.Result{}, result)
				require.False(t, cleanupCalled)
				require.Empty(t, sender.Sent())
			},
		},
		{
			name:      "terminal promotion returns early without cleanup",
			reconcile: types.NamespacedName{Namespace: "fake-ns", Name: "fake-promo"},
			objects: []client.Object{
				newPromo("fake-ns", "fake-promo", "fake-stage", kargoapi.PromotionPhaseSucceeded, now),
			},
			assertions: func(
				t *testing.T, _ *reconciler, _ *fakeevent.Sender,
				cleanupCalled bool, result ctrl.Result, err error,
			) {
				require.NoError(t, err)
				require.Equal(t, ctrl.Result{}, result)
				require.False(t, cleanupCalled)
			},
		},
		{
			name:      "promotion with DeletionTimestamp cleans up workdir and returns",
			reconcile: types.NamespacedName{Namespace: "fake-ns", Name: "fake-promo"},
			objects: []client.Object{
				func() *kargoapi.Promotion {
					p := newPromo("fake-ns", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now)
					// A finalizer from another controller keeps the object alive.
					p.Finalizers = []string{"some-other-controller/finalizer"}
					deletionTime := metav1.Now()
					p.DeletionTimestamp = &deletionTime
					return p
				}(),
			},
			assertions: func(
				t *testing.T, _ *reconciler, sender *fakeevent.Sender,
				cleanupCalled bool, result ctrl.Result, err error,
			) {
				require.NoError(t, err)
				require.Equal(t, ctrl.Result{}, result)
				require.True(t, cleanupCalled)
				require.Empty(t, sender.Sent())
			},
		},
		{
			name:      "deleted promotion with wrong shard is ignored",
			reconcile: types.NamespacedName{Namespace: "fake-ns", Name: "fake-promo"},
			objects: []client.Object{
				func() *kargoapi.Promotion {
					p := newPromo("fake-ns", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now)
					p.Labels = map[string]string{
						kargoapi.LabelKeyShard: "wrong-shard",
					}
					p.Finalizers = []string{"some-other-controller/finalizer"}
					deletionTime := metav1.Now()
					p.DeletionTimestamp = &deletionTime
					return p
				}(),
			},
			assertions: func(
				t *testing.T, _ *reconciler, sender *fakeevent.Sender,
				cleanupCalled bool, result ctrl.Result, err error,
			) {
				require.NoError(t, err)
				require.Equal(t, ctrl.Result{}, result)
				require.False(t, cleanupCalled)
				require.Empty(t, sender.Sent())
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			sender := &fakeevent.Sender{}
			r := newFakeReconciler(t, sender, &testutil.MockFreightClient{
				GetFreightFun: func(_ context.Context, _, _ string) (*kargoapi.Freight, error) {
					return nil, nil
				},
			}, tc.objects...)

			cleanupCalled := false
			r.cleanupWorkDirFn = func(context.Context, types.UID) {
				cleanupCalled = true
			}

			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: tc.reconcile})
			tc.assertions(t, r, sender, cleanupCalled, result, err)
		})
	}
}

func Test_reconciler_terminatePromotion_cleansUpWorkDir(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	promo := newPromo("fake-ns", "fake-promo", "fake-stage", kargoapi.PromotionPhaseRunning, now)

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(promo).
		WithStatusSubresource(&kargoapi.Promotion{}).
		Build()
	sender := &fakeevent.Sender{}

	cleanupCalled := false
	r := &reconciler{
		kargoClient:  c,
		apiReader:    c,
		sender:       sender,
		promoMetrics: metrics.NewPromotionMetrics(c),
		cleanupWorkDirFn: func(context.Context, types.UID) {
			cleanupCalled = true
		},
	}

	req := kargoapi.AbortPromotionRequest{Action: kargoapi.AbortActionTerminate}
	err := r.terminatePromotion(t.Context(), &req, promo, nil)
	require.NoError(t, err)

	require.True(t, cleanupCalled)

	var updated kargoapi.Promotion
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{
		Namespace: "fake-ns",
		Name:      "fake-promo",
	}, &updated))
	require.Equal(t, kargoapi.PromotionPhaseAborted, updated.Status.Phase)
}

func Test_extractDeletedObject(t *testing.T) {
	t.Run("direct object", func(t *testing.T) {
		obj := &kargoapi.Promotion{
			ObjectMeta: metav1.ObjectMeta{
				UID:  "test-uid-123",
				Name: "test-promo",
			},
		}
		result, err := extractDeletedObject(obj)
		require.NoError(t, err)
		require.Equal(t, types.UID("test-uid-123"), result.GetUID())
	})

	t.Run("tombstone", func(t *testing.T) {
		obj := &kargoapi.Promotion{
			ObjectMeta: metav1.ObjectMeta{
				UID:  "test-uid-456",
				Name: "tombstoned-promo",
			},
		}
		tombstone := toolscache.DeletedFinalStateUnknown{
			Key: "fake-ns/tombstoned-promo",
			Obj: obj,
		}
		result, err := extractDeletedObject(tombstone)
		require.NoError(t, err)
		require.Equal(t, types.UID("test-uid-456"), result.GetUID())
	})

	t.Run("unexpected type", func(t *testing.T) {
		_, err := extractDeletedObject("not-an-object")
		require.ErrorContains(t, err, "unexpected object type")
	})

	t.Run("tombstone with unexpected inner type", func(t *testing.T) {
		tombstone := toolscache.DeletedFinalStateUnknown{
			Key: "fake-key",
			Obj: "not-an-object",
		}
		_, err := extractDeletedObject(tombstone)
		require.ErrorContains(t, err, "tombstone contained unexpected type")
	})
}

func Test_calculateRequeueInterval(t *testing.T) {
	testStepKindWithoutTimeout := "fake-step-without-timeout"
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name: testStepKindWithoutTimeout,
			Value: func(promotion.StepRunnerCapabilities) promotion.StepRunner {
				return &promotion.MockStepRunner{}
			},
		},
	)

	testStepKindWithTimeout := "fake-step-with-timeout"
	testTimeout := 10 * time.Minute
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:     testStepKindWithTimeout,
			Metadata: promotion.StepRunnerMetadata{DefaultTimeout: testTimeout},
			Value: func(promotion.StepRunnerCapabilities) promotion.StepRunner {
				return &promotion.MockStepRunner{}
			},
		},
	)

	// The test cases are crafted with the assumption that the default requeue
	// interval is greater than one minute, so we need to assert that this is the
	// case.
	require.Greater(t, defaultRequeueInterval, time.Minute)

	// The test cases are crafted with the assumption that the step's timeout is
	// greater than the default requeue interval, so we need to assert that this
	// is the case.
	require.Greater(t, testTimeout, defaultRequeueInterval)

	testCases := []struct {
		name                     string
		promo                    *kargoapi.Promotion
		suggestedRequeueInterval *time.Duration
		assertions               func(*testing.T, time.Duration)
	}{
		{
			name: "current step out of bounds",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithoutTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 1,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				require.Equal(t, defaultRequeueInterval, requeueInterval)
			},
		},
		{
			name: "nil step execution metadata",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithoutTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep:           0,
					StepExecutionMetadata: nil,
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				require.Equal(t, defaultRequeueInterval, requeueInterval)
			},
		},
		{
			name: "step execution metadata out of bounds",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithoutTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep:           0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				require.Equal(t, defaultRequeueInterval, requeueInterval)
			},
		},
		{
			name: "no timeout",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithoutTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// The request should be requeued according to the default.
				require.Equal(t, defaultRequeueInterval, requeueInterval)
			},
		},
		{
			name:                     "timeout would occur after suggested interval elapses",
			suggestedRequeueInterval: ptr.To(time.Minute),
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						// If the step started now and times out after an interval greater
						// than the default requeue interval, then the wall clock time of
						// the timeout will be AFTER the wall clock time of the next
						// reconciliation.
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// The request should be requeued according to the suggestion.
				require.Equal(t, time.Minute, requeueInterval)
				// Sanity check that the requeue interval is always greater than 0.
				require.Greater(t, requeueInterval, time.Duration(0))
			},
		},
		{
			name:                     "timeout would occur before suggested interval elapses",
			suggestedRequeueInterval: ptr.To(time.Minute),
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						// If the step has only a minute to go before timeout, then the wall
						// clock time of the timeout will be BEFORE the wall clock time of
						// the next reconciliation.
						StartedAt: &metav1.Time{
							Time: metav1.Now().Add(-testTimeout).Add(time.Minute),
						},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// The interval to the next reconciliation should be shortened.
				require.Less(t, requeueInterval, time.Minute)
				// Sanity check that the requeue interval is always greater than 0.
				require.Greater(t, requeueInterval, time.Duration(0))
			},
		},
		{
			name: "timeout would occur after default interval elapses",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						// If the step started now and times out after an interval greater
						// than the default requeue interval, then the wall clock time of
						// the timeout will be AFTER the wall clock time of the next
						// reconciliation.
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// The request should be requeued according to the default.
				require.Equal(t, defaultRequeueInterval, requeueInterval)
				// Sanity check that the requeue interval is always greater than 0.
				require.Greater(t, requeueInterval, time.Duration(0))
			},
		},
		{
			name:                     "suggested interval below the floor is clamped",
			suggestedRequeueInterval: ptr.To(time.Second),
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// A sub-floor suggestion is raised to the floor.
				require.Equal(t, minSuggestedRequeueInterval, requeueInterval)
			},
		},
		{
			name:                     "suggested interval at or above the floor is honored",
			suggestedRequeueInterval: ptr.To(20 * time.Second),
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &metav1.Time{Time: time.Now()},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				require.Equal(t, 20*time.Second, requeueInterval)
			},
		},
		{
			name: "timeout deadline already passed",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						StartedAt: &metav1.Time{
							Time: time.Now().Add(-testTimeout).Add(-time.Minute),
						},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// controller-runtime drops non-positive RequeueAfter values.
				require.Equal(t, minTimeoutRequeueInterval, requeueInterval)
			},
		},
		{
			name: "timeout would occur before next default interval elapses",
			promo: &kargoapi.Promotion{
				Spec: kargoapi.PromotionSpec{
					Steps: []kargoapi.PromotionStep{{
						Uses: testStepKindWithTimeout,
					}},
				},
				Status: kargoapi.PromotionStatus{
					CurrentStep: 0,
					StepExecutionMetadata: []kargoapi.StepExecutionMetadata{{
						// If the step has only a minute to go before timeout, then the wall
						// clock time of the timeout will be BEFORE the wall clock time of
						// the next reconciliation.
						StartedAt: &metav1.Time{
							Time: metav1.Now().Add(-testTimeout).Add(time.Minute),
						},
					}},
				},
			},
			assertions: func(t *testing.T, requeueInterval time.Duration) {
				// The interval to the next reconciliation should be shortened.
				require.Less(t, requeueInterval, defaultRequeueInterval)
				// Sanity check that the requeue interval is always greater than 0.
				require.Greater(t, requeueInterval, time.Duration(0))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assertions(
				t,
				calculateRequeueInterval(
					t.Context(),
					testCase.promo,
					testCase.suggestedRequeueInterval,
				),
			)
		})
	}
}

// nolint: unparam
func newPromo(namespace, name, stage string,
	phase kargoapi.PromotionPhase,
	creationTimestamp metav1.Time,
) *kargoapi.Promotion {
	return &kargoapi.Promotion{
		ObjectMeta: metav1.ObjectMeta{
			CreationTimestamp: creationTimestamp,
			Name:              name,
			Namespace:         namespace,
		},
		Spec: kargoapi.PromotionSpec{
			Stage: stage,
		},
		Status: kargoapi.PromotionStatus{
			Phase: phase,
		},
	}
}

func Test_reconciler_recordTerminalMetrics(t *testing.T) {
	started := metav1.Time{Time: now.Add(-90 * time.Second)}

	phases := []string{"Succeeded", "Errored", "Aborted"}

	testCases := []struct {
		name   string
		status kargoapi.PromotionStatus
		// expectedCompletions and expectedObservations map a phase
		// label value to the counter increments and histogram observations
		// expected under it.
		expectedCompletions  map[string]float64
		expectedObservations map[string]uint64
	}{
		{
			name: "succeeded Promotion",
			status: kargoapi.PromotionStatus{
				Phase:      kargoapi.PromotionPhaseSucceeded,
				StartedAt:  &started,
				FinishedAt: &now,
			},
			expectedCompletions:  map[string]float64{"Succeeded": 1, "Errored": 0, "Aborted": 0},
			expectedObservations: map[string]uint64{"Succeeded": 1, "Errored": 0, "Aborted": 0},
		},
		{
			name: "errored Promotion",
			status: kargoapi.PromotionStatus{
				Phase:      kargoapi.PromotionPhaseErrored,
				StartedAt:  &started,
				FinishedAt: &now,
			},
			expectedCompletions:  map[string]float64{"Succeeded": 0, "Errored": 1, "Aborted": 0},
			expectedObservations: map[string]uint64{"Succeeded": 0, "Errored": 1, "Aborted": 0},
		},
		{
			name: "aborted Promotion",
			status: kargoapi.PromotionStatus{
				Phase:      kargoapi.PromotionPhaseAborted,
				StartedAt:  &started,
				FinishedAt: &now,
			},
			expectedCompletions:  map[string]float64{"Succeeded": 0, "Errored": 0, "Aborted": 1},
			expectedObservations: map[string]uint64{"Succeeded": 0, "Errored": 0, "Aborted": 1},
		},
		{
			name: "Promotion that never started counts, but has no duration",
			status: kargoapi.PromotionStatus{
				Phase:      kargoapi.PromotionPhaseAborted,
				FinishedAt: &now,
			},
			expectedCompletions:  map[string]float64{"Succeeded": 0, "Errored": 0, "Aborted": 1},
			expectedObservations: map[string]uint64{"Succeeded": 0, "Errored": 0, "Aborted": 0},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Each case needs its own collectors, but PromotionMetrics is a
			// process-wide singleton, so swap in standalone ones.
			completed := prometheus.NewCounterVec(
				prometheus.CounterOpts{Name: "test_completed_total"},
				[]string{"project", "phase"},
			)
			duration := prometheus.NewHistogramVec(
				prometheus.HistogramOpts{Name: "test_duration_seconds"},
				[]string{"project", "phase"},
			)
			r := &reconciler{
				promoMetrics: &metrics.PromotionMetrics{
					Completed: completed,
					Duration:  duration,
				},
			}

			r.recordTerminalMetrics("fake-project", &testCase.status)

			for _, phase := range phases {
				var m dto.Metric

				counter := completed.WithLabelValues("fake-project", phase)
				require.NoError(t, counter.Write(&m))
				require.Equal(
					t,
					testCase.expectedCompletions[phase],
					m.GetCounter().GetValue(),
					"phase %q", phase,
				)

				observer, ok := duration.
					WithLabelValues("fake-project", phase).(prometheus.Metric)
				require.True(t, ok)

				m = dto.Metric{}
				require.NoError(t, observer.Write(&m))
				expected := testCase.expectedObservations[phase]
				require.Equal(
					t, expected, m.GetHistogram().GetSampleCount(), "phase %q", phase,
				)
				if expected > 0 {
					require.Equal(t, 90.0, m.GetHistogram().GetSampleSum())
				}
			}
		})
	}
}

func Test_reconciler_recordStartMetrics(t *testing.T) {
	pending := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{Name: "test_pending_duration_seconds"},
		[]string{"project"},
	)
	r := &reconciler{
		promoMetrics: &metrics.PromotionMetrics{PendingDuration: pending},
	}
	promo := &kargoapi.Promotion{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "fake-project",
			CreationTimestamp: metav1.Time{Time: now.Add(-42 * time.Second)},
		},
	}

	r.recordStartMetrics(promo, now.Time)

	observer, ok := pending.WithLabelValues("fake-project").(prometheus.Metric)
	require.True(t, ok)
	var m dto.Metric
	require.NoError(t, observer.Write(&m))
	require.Equal(t, uint64(1), m.GetHistogram().GetSampleCount())
	require.Equal(t, 42.0, m.GetHistogram().GetSampleSum())
}

// assertNotCalledReader returns a client.Reader that fails the test if Get is
// called. Use it to verify that a code path exits before reaching the direct
// API read.
func assertNotCalledReader(t *testing.T) client.Reader {
	t.Helper()
	return interceptor.NewClient(
		fake.NewClientBuilder().Build(),
		interceptor.Funcs{
			Get: func(
				_ context.Context,
				_ client.WithWatch,
				_ client.ObjectKey,
				_ client.Object,
				_ ...client.GetOption,
			) error {
				t.Error("apiReader.Get was called but should not have been")
				return nil
			},
		},
	)
}

// fakeReaderWithObjects returns a client.Reader backed by a fake client
// pre-populated with the given objects. Use it to simulate a direct API read
// returning data that differs from the informer cache.
func fakeReaderWithObjects(t *testing.T, objs ...client.Object) client.Reader {
	t.Helper()
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(objs...).WithStatusSubresource(objs...).Build()
}

func Test_reconciler_promote_targetContext(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	const testNamespace = "fake-namespace"

	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testNamespace,
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "fake-warehouse",
		},
	}

	testStage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-stage",
			Namespace: testNamespace,
		},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin:  testFreight.Origin,
				Sources: kargoapi.FreightSources{Direct: true},
			}},
		},
	}

	testCases := []struct {
		name   string
		target string
		assert func(*testing.T, *promotion.TargetContext)
	}{
		{
			name:   "Promotion without a Target carries no target context",
			target: "",
			assert: func(t *testing.T, targetCtx *promotion.TargetContext) {
				require.Nil(t, targetCtx)
			},
		},
		{
			name:   "Promotion with a Target carries its params and labels",
			target: "fake-target",
			assert: func(t *testing.T, targetCtx *promotion.TargetContext) {
				require.NotNil(t, targetCtx)
				require.Equal(
					t,
					map[string]any{"branch": "env/prod-use1"},
					targetCtx.Params,
				)
				require.Equal(
					t,
					map[string]string{"region": "us-east-1"},
					targetCtx.Labels,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			promo := kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fake-promotion",
					Namespace: testNamespace,
					UID:       types.UID(fmt.Sprintf("promote-target-%d", len(testCase.target))),
				},
				Spec: kargoapi.PromotionSpec{
					Stage:   testStage.Name,
					Freight: testFreight.Name,
					Target:  testCase.target,
					Steps:   []kargoapi.PromotionStep{{Uses: "fake-step"}},
				},
			}
			t.Cleanup(func() {
				require.NoError(t, os.RemoveAll(promotionDir(promo.UID)))
			})

			// The fake client's tracker mutates the objects it is built with,
			// so each subtest gets its own copies.
			stage, freight := testStage.DeepCopy(), testFreight.DeepCopy()

			var capturedCtx promotion.Context
			engine := &promotion.MockEngine{
				PromoteFn: func(
					_ context.Context,
					promoCtx promotion.Context,
					_ []promotion.Step,
				) (promotion.Result, error) {
					capturedCtx = promoCtx
					require.DirExists(
						t,
						filepath.Join(
							filepath.Dir(promoCtx.WorkDir),
							promotion.GitStorageDirName,
						),
					)
					return promotion.Result{
						Status: kargoapi.PromotionPhaseSucceeded,
					}, nil
				},
			}
			r := &reconciler{
				kargoClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(
					stage,
					freight,
				).Build(),
				promoEngine: engine,
				targets: fakeTargetGetter{
					"fake-target": {
						ObjectMeta: metav1.ObjectMeta{
							Name:      "fake-target",
							Namespace: testNamespace,
							Labels:    map[string]string{"region": "us-east-1"},
						},
						Spec: kargoapi.TargetSpec{
							Params: map[string]apiextensionsv1.JSON{
								"branch": {Raw: []byte(`"env/prod-use1"`)},
							},
						},
					},
				},
			}

			status, _, err := r.promote(
				context.Background(),
				promo,
				stage,
				freight,
			)
			require.NoError(t, err)
			require.Equal(t, kargoapi.PromotionPhaseSucceeded, status.Phase)
			testCase.assert(t, capturedCtx.Target)
		})
	}
}

// Test_reconciler_promote_rolloutChild verifies that a Promotion created by a
// PromotionRollout for its target-aware Stage resolves its Freight.
func Test_reconciler_promote_rolloutChild(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	const testNamespace = "fake-namespace"

	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testNamespace,
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "fake-warehouse",
		},
	}
	stage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-stage",
			Namespace: testNamespace,
			UID:       types.UID("fake-stage-uid"),
		},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin:  freight.Origin,
				Sources: kargoapi.FreightSources{Direct: true},
			}},
			Targets: &kargoapi.StageTargets{},
		},
	}
	promo := kargoapi.Promotion{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-promotion",
			Namespace: testNamespace,
			UID:       types.UID("promote-rollout-child"),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(
					stage,
					kargoapi.GroupVersion.WithKind("Stage"),
				),
			},
		},
		Spec: kargoapi.PromotionSpec{
			Stage:            stage.Name,
			Freight:          freight.Name,
			Target:           "fake-target",
			PromotionRollout: "0193a6b0-0000-7000-8000-000000000001",
			Steps:            []kargoapi.PromotionStep{{Uses: "fake-step"}},
		},
	}
	t.Cleanup(func() {
		require.NoError(t, os.RemoveAll(promotionDir(promo.UID)))
	})

	r := &reconciler{
		kargoClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			stage,
			freight,
		).Build(),
		promoEngine: &promotion.MockEngine{
			PromoteFn: func(
				context.Context,
				promotion.Context,
				[]promotion.Step,
			) (promotion.Result, error) {
				return promotion.Result{
					Status: kargoapi.PromotionPhaseSucceeded,
				}, nil
			},
		},
		targets: fakeTargetGetter{
			"fake-target": {
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fake-target",
					Namespace: testNamespace,
				},
			},
		},
	}

	status, _, err := r.promote(context.Background(), promo, stage, freight)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionPhaseSucceeded, status.Phase)
	require.NotNil(t, status.Freight)
	require.Equal(t, freight.Name, status.Freight.Name)
	require.NotNil(t, status.FreightCollection)
	require.True(t, status.FreightCollection.Includes(freight.Name))
}

// fakeTargetGetter is a promotion.TargetGetter over a fixed set of Targets,
// keyed by name.
type fakeTargetGetter map[string]*kargoapi.Target

func (f fakeTargetGetter) GetTarget(_ context.Context, _, name string) (*kargoapi.Target, error) {
	return f[name], nil
}

// failingTargetGetter is a promotion.TargetGetter that cannot read any Target.
type failingTargetGetter struct{ err error }

func (f failingTargetGetter) GetTarget(context.Context, string, string) (*kargoapi.Target, error) {
	return nil, f.err
}

func Test_reconciler_promote_targetErrors(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	const testNamespace = "fake-namespace"

	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testNamespace,
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "fake-warehouse",
		},
	}

	testStage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-stage",
			Namespace: testNamespace,
		},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin:  testFreight.Origin,
				Sources: kargoapi.FreightSources{Direct: true},
			}},
		},
	}

	testCases := []struct {
		name    string
		targets promotion.TargetGetter
		assert  func(*testing.T, *kargoapi.PromotionStatus, error)
	}{
		{
			name: "no API server to read Targets from ends the Promotion",
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorIs(t, err, promotion.ErrTargetsUnavailable)
				require.ErrorContains(t, err, "no API server to read them from")
				require.Nil(t, status)
			},
		},
		{
			name:    "a Target that does not exist ends the Promotion",
			targets: fakeTargetGetter{},
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorIs(t, err, promotion.ErrTargetNotFound)
				require.Nil(t, status)
			},
		},
		{
			name: "a refused credential ends the Promotion",
			targets: failingTargetGetter{
				err: &apiserver.APIError{StatusCode: 403, Message: "forbidden"},
			},
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorContains(t, err, "forbidden")
				require.Nil(t, status)
			},
		},
		{
			name:    "an undecodable answer ends the Promotion",
			targets: failingTargetGetter{err: errors.New("error decoding Target")},
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorContains(t, err, "error decoding Target")
				require.Nil(t, status)
			},
		},
		{
			name: "an API server that could not answer leaves the Promotion Running",
			targets: failingTargetGetter{
				err: &apiserver.APIError{StatusCode: 503},
			},
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorContains(t, err, "API server responded 503")
				require.NotNil(t, status)
				require.Equal(t, kargoapi.PromotionPhaseRunning, status.Phase)
			},
		},
		{
			name:    "an API server that could not be reached leaves the Promotion Running",
			targets: failingTargetGetter{err: context.DeadlineExceeded},
			assert: func(t *testing.T, status *kargoapi.PromotionStatus, err error) {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotNil(t, status)
				require.Equal(t, kargoapi.PromotionPhaseRunning, status.Phase)
			},
		},
	}
	for i, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			promo := kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fake-promotion",
					Namespace: testNamespace,
					UID:       types.UID(fmt.Sprintf("promote-target-error-%d", i)),
				},
				Spec: kargoapi.PromotionSpec{
					Stage:   testStage.Name,
					Freight: testFreight.Name,
					Target:  "fake-target",
					Steps:   []kargoapi.PromotionStep{{Uses: "fake-step"}},
				},
			}
			t.Cleanup(func() {
				require.NoError(t, os.RemoveAll(promotionDir(promo.UID)))
			})

			stage, freight := testStage.DeepCopy(), testFreight.DeepCopy()

			r := &reconciler{
				kargoClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(
					stage,
					freight,
				).Build(),
				promoEngine: &promotion.MockEngine{
					PromoteFn: func(
						context.Context,
						promotion.Context,
						[]promotion.Step,
					) (promotion.Result, error) {
						t.Fatal("no steps should run for a Promotion whose Target cannot be resolved")
						return promotion.Result{}, nil
					},
				},
				targets: testCase.targets,
			}

			status, _, err := r.promote(
				context.Background(),
				promo,
				stage,
				freight,
			)
			testCase.assert(t, status, err)
		})
	}
}

// fakeRolloutFreight is an api.RolloutFreightGetter that answers for every
// rollout with the same collection or error.
type fakeRolloutFreight struct {
	collection *kargoapi.FreightCollection
	err        error
}

func (f fakeRolloutFreight) GetPromotionRolloutFreightCollection(
	context.Context,
	string,
	string,
) (*kargoapi.FreightCollection, error) {
	return f.collection, f.err
}

func Test_reconciler_promote_rolloutFreight(t *testing.T) {
	scheme := k8sruntime.NewScheme()
	require.NoError(t, kargoapi.SchemeBuilder.AddToScheme(scheme))

	const testNamespace = "fake-namespace"

	origin := func(name string) kargoapi.FreightOrigin {
		return kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: name}
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Name: "images-2", Namespace: testNamespace},
		Origin:     origin("images"),
		Images:     []kargoapi.Image{{RepoURL: "example.com/app", Tag: "v2"}},
	}
	testStage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-stage", Namespace: testNamespace},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{
				{Origin: origin("images"), Sources: kargoapi.FreightSources{Direct: true}},
				{Origin: origin("config"), Sources: kargoapi.FreightSources{Direct: true}},
			},
		},
	}
	recorded := &kargoapi.FreightCollection{}
	recorded.UpdateOrPush(
		kargoapi.FreightReference{Name: "images-2", Origin: origin("images"), Images: testFreight.Images},
		kargoapi.FreightReference{Name: "config-1", Origin: origin("config")},
	)

	testCases := []struct {
		name     string
		rollouts api.RolloutFreightGetter
		assert   func(*testing.T, *kargoapi.PromotionStatus, *kargoapi.FreightCollection, error)
	}{
		{
			name:     "the steps see the collection the rollout recorded",
			rollouts: fakeRolloutFreight{collection: recorded},
			assert: func(
				t *testing.T,
				status *kargoapi.PromotionStatus,
				seen *kargoapi.FreightCollection,
				err error,
			) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionPhaseSucceeded, status.Phase)
				require.Equal(t, recorded.ID, status.FreightCollection.ID)
				require.True(t, status.FreightCollection.Includes("config-1"))
				require.Equal(t, recorded.ID, seen.ID)
			},
		},
		{
			name: "an API server that could not answer leaves the Promotion Running",
			rollouts: fakeRolloutFreight{
				err: &apiserver.APIError{StatusCode: 503},
			},
			assert: func(
				t *testing.T,
				status *kargoapi.PromotionStatus,
				seen *kargoapi.FreightCollection,
				err error,
			) {
				require.ErrorContains(t, err, "API server responded 503")
				require.NotNil(t, status)
				require.Equal(t, kargoapi.PromotionPhaseRunning, status.Phase)
				require.Nil(t, seen)
			},
		},
		{
			name: "a rollout the API server does not know ends the Promotion",
			rollouts: fakeRolloutFreight{
				err: &apiserver.APIError{StatusCode: 404, Message: "not found"},
			},
			assert: func(
				t *testing.T,
				status *kargoapi.PromotionStatus,
				seen *kargoapi.FreightCollection,
				err error,
			) {
				require.ErrorContains(t, err, "not found")
				require.Nil(t, status)
				require.Nil(t, seen)
			},
		},
	}
	for i, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			promo := kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "fake-promotion",
					Namespace: testNamespace,
					UID:       types.UID(fmt.Sprintf("promote-rollout-freight-%d", i)),
				},
				Spec: kargoapi.PromotionSpec{
					Stage:            testStage.Name,
					Freight:          testFreight.Name,
					Target:           "fake-target",
					PromotionRollout: "0193a6b0-0000-7000-8000-000000000001",
					Steps:            []kargoapi.PromotionStep{{Uses: "fake-step"}},
				},
			}
			t.Cleanup(func() {
				require.NoError(t, os.RemoveAll(promotionWorkDir(promo.UID)))
			})

			stage, freight := testStage.DeepCopy(), testFreight.DeepCopy()
			var seen *kargoapi.FreightCollection
			r := &reconciler{
				kargoClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(
					stage,
					freight,
				).Build(),
				promoEngine: &promotion.MockEngine{
					PromoteFn: func(
						_ context.Context,
						promoCtx promotion.Context,
						_ []promotion.Step,
					) (promotion.Result, error) {
						seen = promoCtx.Freight.DeepCopy()
						return promotion.Result{Status: kargoapi.PromotionPhaseSucceeded}, nil
					},
				},
				targets: fakeTargetGetter{
					"fake-target": {
						ObjectMeta: metav1.ObjectMeta{Name: "fake-target", Namespace: testNamespace},
					},
				},
				rollouts: testCase.rollouts,
			}

			status, _, err := r.promote(context.Background(), promo, stage, freight)
			testCase.assert(t, status, seen, err)
		})
	}
}

func Test_promotionWorkDir(t *testing.T) {
	require.Equal(
		t,
		filepath.Join(promotionDir("abc"), promotion.WorkDirName),
		promotionWorkDir("abc"),
	)
}

func Test_reconciler_cleanupWorkDir(t *testing.T) {
	uid := types.UID("cleanup-" + t.Name())
	require.NoError(t, os.MkdirAll(promotionWorkDir(uid), 0o700))
	require.NoError(t, os.MkdirAll(
		filepath.Join(promotionGitDir(uid), "repo-1"),
		0o700,
	))
	(&reconciler{}).cleanupWorkDir(t.Context(), uid)
	require.NoDirExists(t, promotionDir(uid))
}

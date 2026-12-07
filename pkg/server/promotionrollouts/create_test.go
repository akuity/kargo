package promotionrollouts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	authnv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	freightclienttestutil "github.com/akuity/kargo/pkg/client/dataplane/freightclient/testutil"
	"github.com/akuity/kargo/pkg/database"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/user"
)

func TestCreate(t *testing.T) {
	t.Parallel()

	// bodyOf encodes a request to create a rollout as the API takes it.
	bodyOf := func(req createPromotionRolloutRequest) *bytes.Buffer {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		return bytes.NewBuffer(raw)
	}
	// body encodes a request to promote the Freight to the named Targets or,
	// with none, to every one the Stage governs, at the Stage's pace.
	body := func(freight string, targets ...string) *bytes.Buffer {
		return bodyOf(createPromotionRolloutRequest{Freight: freight, Targets: targets})
	}

	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject,
			Name:      "fake-freight",
		},
		Origin: kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "fake-warehouse"},
	}
	// The Stage accepts Freight directly from the Warehouse, so the Freight
	// above is available to it, and governs Targets in region us: two of the
	// Project's three. It tolerates half of them failing.
	targetAware := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "prod"},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin:  freight.Origin,
				Sources: kargoapi.FreightSources{Direct: true},
			}},
			Targets: &kargoapi.StageTargets{
				Selectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"region": "us"}}},
				UpdateStrategy: kargoapi.TargetUpdateStrategy{
					MaxConcurrent: new(intstr.FromInt32(2)),
					MaxFailures:   new(intstr.FromString("50%")),
				},
			},
		},
	}
	classic := targetAware.DeepCopy()
	classic.Name = "classic"
	classic.Spec.Targets = nil
	unrelated := targetAware.DeepCopy()
	unrelated.Name = "unrelated"
	unrelated.Spec.RequestedFreight = []kargoapi.FreightRequest{{
		Origin:  kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "other"},
		Sources: kargoapi.FreightSources{Direct: true},
	}}

	// A selector no Target can be matched against.
	broken := targetAware.DeepCopy()
	broken.Name = "broken"
	broken.Spec.Targets.Selectors = []metav1.LabelSelector{{
		MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "region", Operator: "Bogus"}},
	}}

	objects := []client.Object{targetAware, classic, unrelated, broken}
	usEast := targetRow("us-east", map[string]string{"region": "us"})
	usWest := targetRow("us-west", map[string]string{"region": "us"})
	fleet := fakeTargets{rows: []database.TargetRow{
		usWest,
		targetRow("eu-west", map[string]string{"region": "eu"}),
		usEast,
	}}

	// A third Target in region us, for a case that promotes to one of three.
	wideFleet := fakeTargets{rows: append(
		slices.Clone(fleet.rows), targetRow("us-central", map[string]string{"region": "us"}),
	)}

	forbiddenStore := &fakeStore{}
	// refuse is a server's check that holds every promotion back, and
	// checkedStages the Stages it was asked about.
	var checkedStages []string
	refuse := func(err error) func(context.Context, *kargoapi.Stage) error {
		return func(_ context.Context, stage *kargoapi.Stage) error {
			checkedStages = append(checkedStages, stage.Name)
			return err
		}
	}
	heldBackStore := &fakeStore{targets: fleet.rows}
	uncheckedStore := &fakeStore{}
	disabledStore := &fakeStore{targets: fleet.rows}
	var disabledAuthorizations []can.Access
	var authorizations []can.Access
	recordingStore := &fakeStore{targets: fleet.rows}
	noTargetsStore := &fakeStore{}
	// A Project whose only Target is one the Stage does not govern.
	euOnly := fakeTargets{rows: []database.TargetRow{
		targetRow("eu-west", map[string]string{"region": "eu"}),
	}}
	noneGovernedStore := &fakeStore{targets: euOnly.rows}
	happyStore := &fakeStore{targets: fleet.rows}

	// missingFreightLookups records the Freight looked up by the case where
	// the Freight does not exist.
	var missingFreightLookups []string

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodPost,
			url:    stageURL("prod"),
			body:   body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
			},
		},
		{
			name:           "creating is not supported by this server",
			store:          disabledStore,
			targets:        fleet,
			authorize:      recordAuthorizations(&disabledAuthorizations),
			createDisabled: true,
			objects:        objects,
			freight:        freight,
			method:         http.MethodPost,
			url:            stageURL("prod"),
			body:           body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
				require.Contains(t, w.Body.String(), "not supported by this server")
				// Refused before anything is read or authorized.
				require.Zero(t, disabledStore.calls)
				require.Empty(t, disabledAuthorizations)
			},
		},
		{
			name:   "malformed body",
			store:  &fakeStore{},
			method: http.MethodPost,
			url:    stageURL("prod"),
			body:   strings.NewReader("{"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:   "Freight is required",
			store:  &fakeStore{},
			method: http.MethodPost,
			url:    stageURL("prod"),
			body:   body(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code)
				require.Contains(t, w.Body.String(), "freight")
			},
		},
		{
			name:    "Stage not found",
			store:   &fakeStore{},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("missing"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
			},
		},
		{
			name:      "not authorized to promote",
			store:     forbiddenStore,
			authorize: forbidEverything,
			objects:   objects,
			freight:   freight,
			method:    http.MethodPost,
			url:       stageURL("prod"),
			body:      body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			// Whether a Stage may be promoted to right now is not something
			// to tell a caller who may not promote to it at all.
			name:      "the server's check is not asked for a caller who may not promote",
			store:     uncheckedStore,
			authorize: forbidEverything,
			check: func(context.Context, *kargoapi.Stage) error {
				return errors.New("the check must not be asked")
			},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.NotContains(t, w.Body.String(), "must not be asked")
			},
		},
		{
			name:    "the server's check refuses with an HTTP status",
			store:   heldBackStore,
			targets: fleet,
			check: refuse(libhttp.Error(
				errors.New("promotion of Stage \"prod\" is not permitted at this time"),
				http.StatusForbidden,
			)),
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.JSONEq(
					t,
					`{"error":"promotion of Stage \"prod\" is not permitted at this time"}`,
					w.Body.String(),
				)
				require.Equal(t, []string{"prod"}, checkedStages)
				// Nothing was read or written for a rollout that was refused.
				require.Zero(t, heldBackStore.calls)
			},
		},
		{
			name:    "the server's check refuses with a Kubernetes status error",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			check: refuse(apierrors.NewForbidden(
				schema.GroupResource{Group: kargoapi.GroupVersion.Group, Resource: "stages"},
				"prod",
				errors.New("not permitted at this time"),
			)),
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Contains(t, w.Body.String(), "not permitted at this time")
			},
		},
		{
			name:    "the server's check fails",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			check:   refuse(errors.New("could not read the schedule")),
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				// An error with no status is nobody's answer to the caller.
				require.Equal(t, http.StatusInternalServerError, w.Code)
				require.NotContains(t, w.Body.String(), "schedule")
			},
		},
		{
			name:    "the server's check allows",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			check:   refuse(nil),
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
			},
		},
		{
			name:      "the promote verb on the Stage is what is checked",
			store:     recordingStore,
			targets:   fleet,
			authorize: recordAuthorizations(&authorizations),
			objects:   objects,
			freight:   freight,
			method:    http.MethodPost,
			url:       stageURL("prod"),
			body:      body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				require.Equal(t, []can.Access{can.Promote().Stage(testProject, "prod")}, authorizations)
			},
		},
		{
			name:    "Stage does not select Targets",
			store:   &fakeStore{},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("classic"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "does not select Targets")
			},
		},
		{
			name:    "Freight not found by name",
			store:   &fakeStore{},
			objects: objects,
			freightClient: &freightclienttestutil.MockFreightClient{
				GetFreightFun: func(
					_ context.Context,
					project string,
					name string,
				) (*kargoapi.Freight, error) {
					missingFreightLookups = append(missingFreightLookups, project+"/"+name)
					return nil, nil
				},
			},
			method: http.MethodPost,
			url:    stageURL("prod"),
			body:   body("missing"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotFound, w.Code)
				require.Equal(t, []string{testProject + "/missing"}, missingFreightLookups)
			},
		},
		{
			name:    "Freight not available to the Stage",
			store:   &fakeStore{},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("unrelated"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "not available")
			},
		},
		{
			name:    "created, promoting to the Targets the Stage governs",
			store:   happyStore,
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				rollout := &kargoapi.PromotionRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.True(t, strings.HasPrefix(rollout.Name, "prod."))
				require.Equal(t, testProject, rollout.Namespace)
				require.NotEmpty(t, rollout.UID)
				require.EqualValues(t, 1, rollout.Number)
				require.Equal(t, "prod", rollout.Spec.Stage)
				require.Equal(t, "fake-freight", rollout.Spec.Freight)
				// The Stage's selectors are resolved once, as the rollout is
				// created, and the strategy against how many Targets matched.
				require.Equal(
					t,
					[]kargoapi.PromotionRolloutTarget{{Name: "us-east"}, {Name: "us-west"}},
					rollout.Spec.Targets,
				)
				require.Equal(
					t,
					kargoapi.PromotionRolloutUpdateStrategy{MaxConcurrent: 2, MaxFailures: 1},
					rollout.Spec.UpdateStrategy,
				)
				require.Equal(t, kargoapi.PromotionRolloutPhasePending, rollout.Status.Phase)
				require.Nil(t, rollout.Status.Targets)
				// No identity is bound to the request, so no creator is
				// recorded.
				require.NotContains(t, rollout.Annotations, kargoapi.AnnotationKeyCreateActor)
				stored, err := happyStore.Get(t.Context(), testProject, rollout.Name)
				require.NoError(t, err)
				ids := make([]uuid.UUID, len(stored.Targets))
				for i, target := range stored.Targets {
					ids[i] = target.TargetID
				}
				require.ElementsMatch(t, []uuid.UUID{usEast.ID, usWest.ID}, ids)
			},
		},
		{
			name:     "the caller is recorded as the rollout's creator",
			store:    &fakeStore{targets: fleet.rows},
			targets:  fleet,
			identity: user.KubernetesUser{UserInfo: authnv1.UserInfo{Username: "alice"}},
			objects:  objects,
			freight:  freight,
			method:   http.MethodPost,
			url:      stageURL("prod"),
			body:     body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				rollout := &kargoapi.PromotionRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.Equal(
					t,
					kargoapi.EventActorKubernetesUserPrefix+"alice",
					rollout.Annotations[kargoapi.AnnotationKeyCreateActor],
				)
			},
		},
		{
			name:    "created for some of the Targets the Stage governs",
			store:   &fakeStore{targets: wideFleet.rows},
			targets: wideFleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight", "us-west"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				rollout := &kargoapi.PromotionRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.Equal(t, []kargoapi.PromotionRolloutTarget{{Name: "us-west"}}, rollout.Spec.Targets)
				// The strategy is resolved against the stage Targets,
				// rounding up: 50% of the three the Stage governs is 2.
				require.Equal(
					t,
					kargoapi.PromotionRolloutUpdateStrategy{MaxConcurrent: 2, MaxFailures: 2},
					rollout.Spec.UpdateStrategy,
				)
			},
		},
		{
			name:    "created at the caller's pace in place of the Stage's",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body: bodyOf(createPromotionRolloutRequest{
				Freight: "fake-freight",
				UpdateStrategy: &kargoapi.TargetUpdateStrategy{
					MaxConcurrent: new(intstr.FromInt32(1)),
					MaxFailures:   new(intstr.FromInt32(0)),
				},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				rollout := &kargoapi.PromotionRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				// The Stage says two at a time and tolerates half failing; the
				// caller said one at a time and none, and the rollout records
				// the caller's numbers.
				require.Equal(
					t,
					kargoapi.PromotionRolloutUpdateStrategy{MaxConcurrent: 1, MaxFailures: 0},
					rollout.Spec.UpdateStrategy,
				)
			},
		},
		{
			name:    "the caller's percentages are resolved against the stage Targets",
			store:   &fakeStore{targets: wideFleet.rows},
			targets: wideFleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body: bodyOf(createPromotionRolloutRequest{
				Freight: "fake-freight",
				Targets: []string{"us-east", "us-west"},
				UpdateStrategy: &kargoapi.TargetUpdateStrategy{
					MaxConcurrent: new(intstr.FromString("50%")),
					MaxFailures:   new(intstr.FromString("50%")),
				},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code)
				rollout := &kargoapi.PromotionRollout{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), rollout))
				require.Equal(
					t,
					kargoapi.PromotionRolloutUpdateStrategy{MaxConcurrent: 2, MaxFailures: 2},
					rollout.Spec.UpdateStrategy,
				)
			},
		},
		{
			name:    "a pace a Stage could not have is refused",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body: bodyOf(createPromotionRolloutRequest{
				Freight:        "fake-freight",
				UpdateStrategy: &kargoapi.TargetUpdateStrategy{MaxConcurrent: new(intstr.FromInt32(0))},
			}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code)
				require.Contains(t, w.Body.String(), "updateStrategy.maxConcurrent")
			},
		},
		{
			name:    "a Target the Stage does not govern is refused",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight", "us-east", "eu-west", "nowhere"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), `target is not selected`)
			},
		},
		{
			name:    "a Stage governing no Targets is refused",
			store:   noTargetsStore,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				// Nothing is wrong with the request: it is at odds with the
				// state of the Stage, and succeeds once the Stage governs a
				// Target.
				require.Equal(t, http.StatusConflict, w.Code)
				require.Contains(t, w.Body.String(), `Stage \"prod\" governs no Targets right now`)
				// No rollout was recorded.
				require.Zero(t, noTargetsStore.calls)
			},
		},
		{
			name:    "a Stage governing none of the Project's Targets is refused",
			store:   noneGovernedStore,
			targets: euOnly,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
				require.Contains(t, w.Body.String(), "governs no Targets right now")
				require.Zero(t, noneGovernedStore.calls)
			},
		},
		{
			// A name is checked against the Targets the Stage governs before
			// how many there are, so the caller is told which name is wrong.
			name:    "a Target named for a Stage governing none is a bad request",
			store:   &fakeStore{},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight", "us-east"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), `target is not selected`)
			},
		},
		{
			name:    "a Stage whose selectors cannot be resolved",
			store:   &fakeStore{targets: fleet.rows},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("broken"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:    "listing the Targets fails",
			store:   &fakeStore{},
			targets: fakeTargets{err: errors.New("database is down")},
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			// The Target was listed, then deleted before the rollout was
			// recorded; the store refuses the whole create.
			name:    "a Target deleted while the rollout is created",
			store:   &fakeStore{targets: []database.TargetRow{usEast}},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
			},
		},
		{
			name:    "the store fails",
			store:   &fakeStore{err: errors.New("database is down")},
			targets: fleet,
			objects: objects,
			freight: freight,
			method:  http.MethodPost,
			url:     stageURL("prod"),
			body:    body("fake-freight"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
	})
}

package verificationrollouts

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/user"
)

func TestCreate(t *testing.T) {
	t.Parallel()

	body := func(req createVerificationRolloutRequest) *bytes.Buffer {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		return bytes.NewBuffer(raw)
	}
	// request asks to verify the collection the Stage below holds.
	request := func(stage string) *bytes.Buffer {
		return body(createVerificationRolloutRequest{
			Stage:                        stage,
			FreightCollection:            "abc1234def",
			Promotion:                    "prod.01A.fff",
			RolloutsControllerInstanceID: "shard-a",
		})
	}

	// The Stage verifies per Target, governs the Targets in region us -- two
	// of the Project's three -- and holds FreightCollection abc1234def.
	perTarget := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "prod", UID: "prod-uid"},
		Spec: kargoapi.StageSpec{
			Targets: &kargoapi.StageTargets{
				Selectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"region": "us"}}},
				UpdateStrategy: kargoapi.TargetUpdateStrategy{
					MaxConcurrent: new(intstr.FromInt32(1)),
					MaxFailures:   new(intstr.FromString("50%")),
				},
				Verification: &kargoapi.TargetVerificaitonSpec{
					VerificationRunMode: kargoapi.VerificationRunModePerTarget,
				},
			},
			Verification: &kargoapi.Verification{
				AnalysisTemplates: []kargoapi.AnalysisTemplateReference{{Name: "smoke-test"}},
			},
		},
		Status: kargoapi.StageStatus{
			FreightHistory: kargoapi.FreightHistory{
				{ID: "abc1234def"},
				{ID: "older"},
			},
		},
	}
	variant := func(name string, change func(*kargoapi.Stage)) *kargoapi.Stage {
		stage := perTarget.DeepCopy()
		stage.Name = name
		change(stage)
		return stage
	}
	objects := []client.Object{
		perTarget,
		variant("classic", func(s *kargoapi.Stage) { s.Spec.Targets = nil }),
		variant("unverified", func(s *kargoapi.Stage) { s.Spec.Verification = nil }),
		variant("per-stage", func(s *kargoapi.Stage) {
			s.Spec.Targets.Verification.VerificationRunMode = kargoapi.VerificationRunModePerStage
		}),
		variant("unset", func(s *kargoapi.Stage) { s.Spec.Targets.Verification = nil }),
		variant("empty", func(s *kargoapi.Stage) { s.Status.FreightHistory = nil }),
		variant("nowhere", func(s *kargoapi.Stage) {
			s.Spec.Targets.Selectors = []metav1.LabelSelector{{
				MatchLabels: map[string]string{"region": "mars"},
			}}
		}),
		variant("bad-selector", func(s *kargoapi.Stage) {
			s.Spec.Targets.Selectors = []metav1.LabelSelector{{
				MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key:      "region",
					Operator: "Sometimes",
				}},
			}}
		}),
		variant("bad-strategy", func(s *kargoapi.Stage) {
			s.Spec.Targets.UpdateStrategy.MaxConcurrent = new(intstr.FromString("half"))
		}),
	}
	rows := []database.TargetRow{
		targetRow("us-west", map[string]string{"region": "us"}),
		targetRow("eu-west", map[string]string{"region": "eu"}),
		targetRow("us-east", map[string]string{"region": "us"}),
	}
	projectTargets := fakeTargets{rows: rows}
	newStore := func() *fakeStore { return &fakeStore{known: rows} }

	forbiddenStore := newStore()
	refusedStore := newStore()
	createdStore := newStore()
	createdStore.stageUIDs = map[string]string{"prod": "prod-uid"}
	staleStore := newStore()
	staleStore.stageUIDs = map[string]string{"prod": "an-earlier-prod-uid"}
	var calls []can.Access

	// refused is a request for the named Stage that is answered with the
	// status and a message containing the text, and writes nothing.
	refused := func(name, stage string, status int, text string) testCase {
		store := newStore()
		return testCase{
			name:    name,
			store:   store,
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request(stage),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, status, w.Code, w.Body.String())
				require.Contains(t, errorMessage(t, w), text)
				require.Zero(t, store.calls)
			},
		}
	}

	runTestCases(t, []testCase{
		{
			name:   "database is not configured",
			method: http.MethodPost,
			url:    collectionURL(""),
			body:   request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
				require.Contains(t, w.Body.String(), "database is not configured")
			},
		},
		{
			name:           "the server does not create VerificationRollouts",
			store:          refusedStore,
			targets:        projectTargets,
			createDisabled: true,
			authorize:      recordAuthorizations(&calls),
			objects:        objects,
			method:         http.MethodPost,
			url:            collectionURL(""),
			body:           request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusNotImplemented, w.Code)
				require.Contains(t, w.Body.String(), "not supported by this server")
				// It is refused before anyone is asked whether the caller
				// may.
				require.Empty(t, calls)
				require.Zero(t, refusedStore.calls)
			},
		},
		{
			name:      "not authorized",
			store:     forbiddenStore,
			targets:   projectTargets,
			authorize: forbidEverything,
			objects:   objects,
			method:    http.MethodPost,
			url:       collectionURL(""),
			body:      request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusForbidden, w.Code)
				require.Zero(t, forbiddenStore.calls)
			},
		},
		{
			name:    "the body is not JSON",
			store:   newStore(),
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    strings.NewReader("{"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusBadRequest, w.Code)
			},
		},
		{
			name:    "the body names no Stage or FreightCollection",
			store:   newStore(),
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    body(createVerificationRolloutRequest{}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code)
				require.Contains(t, w.Body.String(), "stage")
				require.Contains(t, w.Body.String(), "freightCollection")
			},
		},
		refused(
			"the Stage does not exist",
			"missing", http.StatusNotFound, `Stage "missing" not found`,
		),
		refused(
			"the Stage selects no Targets",
			"classic", http.StatusBadRequest, "does not select Targets",
		),
		refused(
			"the Stage defines no verification",
			"unverified", http.StatusBadRequest, "defines no verification",
		),
		refused(
			"the Stage verifies per Stage",
			"per-stage", http.StatusBadRequest, "its spec.targets.verification.runMode is PerStage",
		),
		refused(
			"the Stage holds no Freight",
			"empty", http.StatusConflict, "is not the one Stage",
		),
		refused(
			"the Stage governs no Targets",
			"nowhere", http.StatusConflict, "governs no Targets right now",
		),
		refused(
			"the Stage's selectors are invalid",
			"bad-selector", http.StatusBadRequest, "Sometimes",
		),
		refused(
			"the Stage's update strategy is invalid",
			"bad-strategy", http.StatusBadRequest, "not a percentage",
		),
		{
			name:    "the FreightCollection is one the Stage no longer holds",
			store:   newStore(),
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    body(createVerificationRolloutRequest{Stage: "prod", FreightCollection: "older"}),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
				require.Contains(
					t,
					errorMessage(t, w),
					`FreightCollection "older" is not the one Stage "prod" holds`,
				)
			},
		},
		{
			name:    "the Targets cannot be listed",
			store:   newStore(),
			targets: fakeTargets{err: errors.New("connection reset")},
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusInternalServerError, w.Code)
			},
		},
		{
			name:    "a Target is deleted as the VerificationRollout is created",
			store:   &fakeStore{known: rows[:1]},
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusConflict, w.Code)
			},
		},
		{
			name:    "the Stage has no mirrored row yet",
			store:   &fakeStore{err: database.ErrNotMirrored},
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusServiceUnavailable, w.Code)
			},
		},
		{
			name:    "a Stage that says nothing of how it verifies does so per Target",
			store:   newStore(),
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request("unset"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), `"unset.`)
			},
		},
		{
			name:    "the mirrored row is still an earlier Stage of the same name",
			store:   staleStore,
			targets: projectTargets,
			objects: objects,
			method:  http.MethodPost,
			url:     collectionURL(""),
			body:    request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				// The mirror catches up on its own, so the caller retries.
				require.Equal(t, http.StatusServiceUnavailable, w.Code)
				require.Empty(t, staleStore.rollouts[testProject])
			},
		},
		{
			name:      "created for the Targets the Stage governs, at the Stage's pace",
			store:     createdStore,
			targets:   projectTargets,
			authorize: recordAuthorizations(&calls),
			identity:  user.Admin{},
			objects:   objects,
			method:    http.MethodPost,
			url:       collectionURL(""),
			body:      request("prod"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
				// Creating one is authorized on the Project's collection:
				// its name is the server's to choose.
				require.Equal(
					t,
					[]can.Access{can.Create().VerificationRollout(testProject, "")},
					calls,
				)
				row := database.VerificationRolloutRow{}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &row))
				require.Equal(t, testProject, row.ProjectName)
				require.True(t, strings.HasPrefix(row.Name, "prod."))
				require.True(t, strings.HasSuffix(row.Name, ".abc1234"))
				// Created for the Stage that was read, by its UID.
				require.Equal(t, "prod-uid", row.StageID)
				require.Equal(t, "prod", row.StageName)
				require.Equal(t, "abc1234def", row.FreightCollectionID)
				require.Equal(t, "prod.01A.fff", row.PromotionName)
				require.Equal(t, "shard-a", row.RolloutsControllerInstanceID)
				require.Equal(t, int64(1), row.MaxConcurrent)
				// Half of the two Targets the Stage governs.
				require.Equal(t, int64(1), row.MaxFailures)
				require.Equal(t, string(kargoapi.VerificationPhasePending), row.StatusPhase)
				require.Equal(t, kargoapi.EventActorAdmin, row.CreatedBy)

				// The Targets recorded are the two the Stage governs.
				stored := createdStore.rollouts[testProject][row.Name]
				recorded := createdStore.targets[stored.ID]
				require.Len(t, recorded, 2)
				require.Equal(t, "us-east", recorded[0].TargetName)
				require.Equal(t, "us-west", recorded[1].TargetName)
			},
		},
	})
}

// errorMessage returns the message of an error response.
func errorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	body := struct {
		Error string `json:"error"`
	}{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Error
}

func TestValidateCreateRequest(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name   string
		req    createVerificationRolloutRequest
		fields []string
	}{
		{
			name: "a Stage and a FreightCollection",
			req:  createVerificationRolloutRequest{Stage: "prod", FreightCollection: "abc"},
		},
		{
			name:   "nothing",
			fields: []string{"stage", "freightCollection"},
		},
		{
			name:   "a Stage name no Stage could have",
			req:    createVerificationRolloutRequest{Stage: "Prod!", FreightCollection: "abc"},
			fields: []string{"stage"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var fields []string
			for _, err := range validateCreateRequest(testCase.req) {
				fields = append(fields, err.Field)
			}
			require.Equal(t, testCase.fields, fields)
		})
	}
}

func TestCheckStage(t *testing.T) {
	t.Parallel()
	// The handler's tests cover every refusal; this pins the statuses, which
	// tell a Stage that never verifies this way from one that does not hold
	// the collection.
	stage := &kargoapi.Stage{ObjectMeta: metav1.ObjectMeta{Name: "prod"}}
	var httpErr *libhttp.HTTPError
	require.ErrorAs(t, checkStage(stage, "abc"), &httpErr)
	require.Equal(t, http.StatusBadRequest, httpErr.Code())

	// A Stage that says nothing of how it verifies does so per Target.
	stage.Spec.Targets = &kargoapi.StageTargets{}
	stage.Spec.Verification = &kargoapi.Verification{}
	require.ErrorAs(t, checkStage(stage, "abc"), &httpErr)
	require.Equal(t, http.StatusConflict, httpErr.Code())

	stage.Spec.Targets.Verification = &kargoapi.TargetVerificaitonSpec{
		VerificationRunMode: kargoapi.VerificationRunModePerStage,
	}
	require.ErrorAs(t, checkStage(stage, "abc"), &httpErr)
	require.Equal(t, http.StatusBadRequest, httpErr.Code())
	stage.Spec.Targets.Verification.VerificationRunMode = kargoapi.VerificationRunModePerTarget

	stage.Status.FreightHistory = kargoapi.FreightHistory{{ID: "abc"}}
	require.NoError(t, checkStage(stage, "abc"))
}

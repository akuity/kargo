package verificationrollouts

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/verificationrolloutstore"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/middleware"
	"github.com/akuity/kargo/pkg/server/targets"
	"github.com/akuity/kargo/pkg/server/user"
)

const testProject = "fake-project"

// fakeStore is an in-memory verificationrolloutstore.Store with the real
// store's error semantics.
type fakeStore struct {
	mu    sync.Mutex
	clock int64
	// rollouts holds every VerificationRollout by Project and then by name.
	rollouts map[string]map[string]database.VerificationRolloutRow
	// targets holds the Target rows of each, by its id, in name order.
	targets map[uuid.UUID][]database.VerificationRolloutTargetRow
	// err, when set, fails every call.
	err error
	// calls counts store reads and writes, so tests can prove that a refused
	// request never touched the store.
	calls int
	// known are the Targets that exist, which Create checks the ids it is
	// given against, as the database does, and takes their names from.
	known []database.TargetRow
	// stageUIDs, when it names a Stage, is the UID of the Stage the mirror
	// holds a row for under that name. Create refuses any other.
	stageUIDs map[string]string
}

var _ verificationrolloutstore.Store = (*fakeStore)(nil)

func (s *fakeStore) tick() time.Time {
	s.clock++
	return time.Unix(1700000000+s.clock, 0).UTC()
}

func (s *fakeStore) project(project string) map[string]database.VerificationRolloutRow {
	if s.rollouts == nil {
		s.rollouts = map[string]map[string]database.VerificationRolloutRow{}
	}
	if s.rollouts[project] == nil {
		s.rollouts[project] = map[string]database.VerificationRolloutRow{}
	}
	return s.rollouts[project]
}

// add seeds a VerificationRollout of the Stage's FreightCollection that
// verifies the named Targets, and returns the store.
func (s *fakeStore) add(
	name string,
	stage string,
	freightCollection string,
	phase kargoapi.VerificationPhase,
	targetNames ...string,
) *fakeStore {
	now := s.tick()
	row := database.VerificationRolloutRow{
		ID:                  uuid.NewSHA1(uuid.NameSpaceURL, []byte(testProject+"/"+name)),
		ProjectName:         testProject,
		Name:                name,
		StageID:             testProject + "/" + stage,
		StageName:           stage,
		FreightCollectionID: freightCollection,
		CreatedAt:           now,
		UpdatedAt:           now,
		StatusPhase:         string(phase),
	}
	s.project(testProject)[name] = row
	if s.targets == nil {
		s.targets = map[uuid.UUID][]database.VerificationRolloutTargetRow{}
	}
	slices.Sort(targetNames)
	for _, targetName := range targetNames {
		s.targets[row.ID] = append(s.targets[row.ID], database.VerificationRolloutTargetRow{
			VerificationRolloutID: row.ID,
			TargetName:            targetName,
		})
	}
	return s
}

// withTarget records what has become of one Target of the named
// VerificationRollout, and returns the store.
func (s *fakeStore) withTarget(name, target, analysisRun, phase string) *fakeStore {
	id := s.project(testProject)[name].ID
	for i := range s.targets[id] {
		if s.targets[id][i].TargetName == target {
			s.targets[id][i].AnalysisRunName = analysisRun
			s.targets[id][i].Phase = phase
		}
	}
	return s
}

func (s *fakeStore) Create(
	_ context.Context,
	project string,
	rollout database.VerificationRolloutRow,
	targetIDs []uuid.UUID,
) (database.VerificationRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.VerificationRolloutRow{}, s.err
	}
	if _, exists := s.project(project)[rollout.Name]; exists {
		return database.VerificationRolloutRow{}, database.ErrAlreadyExists
	}
	now := s.tick()
	rollout.ID = uuid.New()
	rollout.ProjectName = project
	// As the store does, a Stage UID the caller gives must be the mirrored
	// row's; s.stageUIDs holds the rows' where a test says what they are.
	if mirrored, ok := s.stageUIDs[rollout.StageName]; ok && rollout.StageID != mirrored {
		return database.VerificationRolloutRow{}, database.ErrNotMirrored
	}
	if rollout.StageID == "" {
		rollout.StageID = project + "/" + rollout.StageName
	}
	rollout.CreatedAt = now
	rollout.UpdatedAt = now
	rollout.StatusPhase = string(kargoapi.VerificationPhasePending)
	var rows []database.VerificationRolloutTargetRow
	for _, id := range targetIDs {
		i := slices.IndexFunc(s.known, func(t database.TargetRow) bool { return t.ID == id })
		if i < 0 {
			return database.VerificationRolloutRow{}, database.ErrConflict
		}
		rows = append(rows, database.VerificationRolloutTargetRow{
			VerificationRolloutID: rollout.ID,
			TargetName:            s.known[i].Name,
			TargetID:              &s.known[i].ID,
		})
	}
	slices.SortFunc(rows, func(a, b database.VerificationRolloutTargetRow) int {
		return cmp.Compare(a.TargetName, b.TargetName)
	})
	s.project(project)[rollout.Name] = rollout
	if s.targets == nil {
		s.targets = map[uuid.UUID][]database.VerificationRolloutTargetRow{}
	}
	s.targets[rollout.ID] = rows
	return rollout, nil
}

func (s *fakeStore) Get(
	_ context.Context,
	project string,
	name string,
) (database.VerificationRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.VerificationRolloutRow{}, s.err
	}
	row, ok := s.project(project)[name]
	if !ok {
		return database.VerificationRolloutRow{}, fmt.Errorf(
			"VerificationRollout %q: %w", name, database.ErrNotFound,
		)
	}
	return row, nil
}

func (s *fakeStore) List(
	_ context.Context,
	project string,
	opts verificationrolloutstore.ListOptions,
) ([]database.VerificationRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	rows := []database.VerificationRolloutRow{}
	for _, row := range s.project(project) {
		switch {
		case opts.Stage != "" && row.StageName != opts.Stage:
		case opts.FreightCollection != "" && row.FreightCollectionID != opts.FreightCollection:
		case opts.Before != nil && !row.CreatedAt.Before(opts.Before.CreatedAt):
		default:
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b database.VerificationRolloutRow) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	if int(opts.Limit) < len(rows) {
		rows = rows[:opts.Limit]
	}
	return rows, nil
}

func (s *fakeStore) ListOpen(context.Context) ([]verificationrolloutstore.Key, error) {
	return nil, errors.New("not used by the handlers")
}

func (s *fakeStore) ListTargets(
	_ context.Context,
	project string,
	name string,
) ([]database.VerificationRolloutTargetRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.targets[s.project(project)[name].ID], nil
}

func (s *fakeStore) UpdateStatus(
	context.Context,
	string,
	database.VerificationRolloutRow,
	[]verificationrolloutstore.TargetStatus,
) (database.VerificationRolloutRow, error) {
	return database.VerificationRolloutRow{}, errors.New("not used by the handlers")
}

func (s *fakeStore) Abort(
	_ context.Context,
	project string,
	name string,
	requestedBy string,
) (database.VerificationRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.VerificationRolloutRow{}, s.err
	}
	row, ok := s.project(project)[name]
	if !ok {
		return database.VerificationRolloutRow{}, fmt.Errorf(
			"VerificationRollout %q: %w", name, database.ErrNotFound,
		)
	}
	switch kargoapi.VerificationPhase(row.StatusPhase) {
	case kargoapi.VerificationPhasePending:
		now := s.tick()
		row.StatusPhase = string(kargoapi.VerificationPhaseAborted)
		row.StatusFinishedAt = &now
	case kargoapi.VerificationPhaseRunning:
	default:
		return database.VerificationRolloutRow{}, fmt.Errorf(
			"%w: the VerificationRollout has already finished as %s",
			database.ErrConflict, row.StatusPhase,
		)
	}
	if row.AbortRequestedAt == nil {
		now := s.tick()
		row.AbortRequestedAt = &now
		row.AbortRequestedBy = requestedBy
	}
	row.UpdatedAt = s.tick()
	s.project(project)[name] = row
	return row, nil
}

// recordAuthorizations returns an authorize function that records every
// access it is asked about and grants it.
func recordAuthorizations(calls *[]can.Access) func(context.Context, can.Access) error {
	return func(_ context.Context, access can.Access) error {
		*calls = append(*calls, access)
		return nil
	}
}

// forbidEverything refuses every access.
func forbidEverything(_ context.Context, access can.Access) error {
	return apierrors.NewForbidden(
		access.Resource.GroupResource(),
		access.Key.Name,
		errors.New("not authorized"),
	)
}

// forbidAnalysisRuns grants everything but access to AnalysisRuns.
func forbidAnalysisRuns(ctx context.Context, access can.Access) error {
	if access.Resource.Resource == "analysisruns" {
		return forbidEverything(ctx, access)
	}
	return nil
}

// fakeTargets lists a fixed set of Targets, or fails.
type fakeTargets struct {
	rows []database.TargetRow
	err  error
}

func (f fakeTargets) List(context.Context, string) ([]database.TargetRow, error) {
	return f.rows, f.err
}

// targetRow builds a Target of the Project with the given labels and an id
// derived from its name.
func targetRow(name string, labels map[string]string) database.TargetRow {
	return database.TargetRow{
		ID:            uuid.NewSHA1(uuid.NameSpaceURL, []byte("target/"+name)),
		ProjectName:   testProject,
		Name:          name,
		TargetSetName: "fleet",
		Labels:        labels,
		Params:        []byte("{}"),
	}
}

// testCase drives one request through a Handler mounted the way the API
// server mounts it, under /v1beta1/projects/:project.
type testCase struct {
	name string
	// store is nil for a server without a database. A *fakeStore that is nil
	// must not be passed; use the field's zero value.
	store *fakeStore
	// targets are the Project's Targets, which VerificationRollouts are
	// created to verify.
	targets   fakeTargets
	authorize func(context.Context, can.Access) error
	// createDisabled mounts the handler on a server that does not create
	// VerificationRollouts.
	createDisabled bool
	// identity, if set, is bound to the request's context, as the API
	// server's authentication middleware binds the caller's.
	identity   user.Identity
	objects    []client.Object
	method     string
	url        string
	body       io.Reader
	assertions func(*testing.T, *httptest.ResponseRecorder)
}

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = io.Discard
	gin.DefaultErrorWriter = io.Discard
	os.Exit(m.Run())
}

// newRouter mounts a Handler the way the API server mounts it, under
// /v1beta1/projects/:project, behind the same error handling: an error with
// an HTTP status is reported with it, anything else is a 500.
func newRouter(
	store verificationrolloutstore.Store,
	targetLister targets.Lister,
	authorize func(context.Context, can.Access) error,
	kube client.Client,
) *gin.Engine {
	router := gin.New()
	router.Use(middleware.HandleErrors(), middleware.Recover())
	New(store, targetLister, authorize, kube).Register(router.Group("/v1beta1/projects/:project"))
	return router
}

func runTestCases(t *testing.T, cases []testCase) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var store verificationrolloutstore.Store
			if tc.store != nil {
				store = tc.store
			}
			// A server that does not create VerificationRollouts has nowhere
			// to read their Targets from.
			var targetLister targets.Lister
			if !tc.createDisabled {
				targetLister = tc.targets
			}
			authorize := tc.authorize
			if authorize == nil {
				authorize = recordAuthorizations(&[]can.Access{})
			}
			// The fake client keeps the objects it is given, so each case
			// gets copies of its own.
			objects := make([]client.Object, len(tc.objects))
			for i, object := range tc.objects {
				objects[i] = object.DeepCopyObject().(client.Object) // nolint: forcetypeassert
			}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			req := httptest.NewRequest(tc.method, tc.url, tc.body)
			if tc.identity != nil {
				req = req.WithContext(user.ContextWithIdentity(req.Context(), tc.identity))
			}
			w := httptest.NewRecorder()
			newRouter(store, targetLister, authorize, kube).ServeHTTP(w, req)
			tc.assertions(t, w)
		})
	}
}

// collectionURL returns the URL of the test Project's VerificationRollouts,
// with the given suffix: a query, or a name.
func collectionURL(suffix string) string {
	return "/v1beta1/projects/" + testProject + "/verification-rollouts" + suffix
}

func TestNew(t *testing.T) {
	t.Parallel()
	// A nil store leaves the handler without one, which RequireFeature turns
	// into 501 for every request.
	h := New(nil, nil, nil, nil)
	require.Nil(t, h.store)
	require.Nil(t, h.targets)
	h = New(&fakeStore{}, fakeTargets{}, nil, nil)
	require.NotNil(t, h.store)
	require.NotNil(t, h.targets)
}

func TestRequire(t *testing.T) {
	t.Parallel()
	var calls []can.Access
	runTestCases(t, []testCase{
		{
			// A read is also a read of the Project's AnalysisRuns, whose
			// results it serves.
			name:      "one read by name is authorized by name",
			store:     (&fakeStore{}).add("prod.01A.abc", "prod", "abc", kargoapi.VerificationPhaseRunning),
			authorize: recordAuthorizations(&calls),
			method:    http.MethodGet,
			url:       collectionURL("/prod.01A.abc"),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(
					t,
					[]can.Access{
						can.Get().VerificationRollout(testProject, "prod.01A.abc"),
						listAnalysisRuns(testProject),
					},
					calls,
				)
			},
		},
		{
			name:      "the collection has no name",
			store:     &fakeStore{},
			authorize: recordAuthorizations(&calls),
			method:    http.MethodGet,
			url:       collectionURL(""),
			assertions: func(t *testing.T, w *httptest.ResponseRecorder) {
				require.Equal(t, http.StatusOK, w.Code)
				require.Equal(
					t,
					[]can.Access{
						can.List().VerificationRollout(testProject, ""),
						listAnalysisRuns(testProject),
					},
					calls[len(calls)-2:],
				)
			},
		},
	})

	t.Run("no authorizer fails closed", func(t *testing.T) {
		t.Parallel()
		w := httptest.NewRecorder()
		newRouter(&fakeStore{}, fakeTargets{}, nil, nil).ServeHTTP(
			w, httptest.NewRequest(http.MethodGet, collectionURL(""), nil),
		)
		require.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestListAnalysisRuns(t *testing.T) {
	t.Parallel()
	access := listAnalysisRuns(testProject)
	require.Equal(t, "list", access.Verb)
	require.Equal(t, "argoproj.io", access.Resource.Group)
	require.Equal(t, "analysisruns", access.Resource.Resource)
	require.Equal(t, testProject, access.Key.Namespace)
	require.Empty(t, access.Key.Name)
}

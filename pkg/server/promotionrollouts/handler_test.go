package promotionrollouts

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
	"strings"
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
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	freightclienttestutil "github.com/akuity/kargo/pkg/client/dataplane/freightclient/testutil"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/promotionrolloutstore"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/middleware"
	"github.com/akuity/kargo/pkg/server/user"
)

const testProject = "fake-project"

// fakeStore is an in-memory promotionrolloutstore.Store with the real
// store's error semantics.
type fakeStore struct {
	mu    sync.Mutex
	clock int64
	// rollouts holds every rollout by Project and then by name.
	rollouts map[string]map[string]promotionrolloutstore.Rollout
	// numbers counts rollouts per Project and Stage.
	numbers map[string]int64
	// err, when set, fails every call.
	err error
	// calls counts store reads and writes, so tests can prove that a refused
	// request never touched the store.
	calls int
	// targets are the Targets that exist, which Create checks the ids it is
	// given against as the database's foreign key does.
	targets []database.TargetRow
	// promotions are the mirrored Promotions that ListTargetStatuses reads.
	promotions []mirroredPromotion
	// collections are the FreightCollections rollouts recorded, by id.
	collections map[uuid.UUID]*kargoapi.FreightCollection
}

// mirroredPromotion is a Promotion as the mirror records it: linked to the
// rollout that created it by the rollout's id.
type mirroredPromotion struct {
	rolloutID uuid.UUID
	name      string
	target    string
	phase     kargoapi.PromotionPhase
}

// withPromotions records mirrored Promotions in the store and returns it.
func (s *fakeStore) withPromotions(promotions ...mirroredPromotion) *fakeStore {
	s.promotions = append(s.promotions, promotions...)
	return s
}

// ListTargetStatuses answers as the query does: for each of the rollouts
// that has any, the newest of its Promotions to each Target, by name, in
// Target name order, with no phase read as Pending. A Promotion naming no
// Target does not count.
func (s *fakeStore) ListTargetStatuses(
	_ context.Context,
	rollouts []promotionrolloutstore.Rollout,
) (map[uuid.UUID][]database.ListPromotionRolloutTargetStatusesRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	wanted := make(map[uuid.UUID]struct{}, len(rollouts))
	for _, rollout := range rollouts {
		wanted[rollout.ID] = struct{}{}
	}
	type key struct {
		rollout uuid.UUID
		target  string
	}
	newest := map[key]mirroredPromotion{}
	for _, promo := range s.promotions {
		if _, ok := wanted[promo.rolloutID]; !ok || promo.target == "" {
			continue
		}
		k := key{rollout: promo.rolloutID, target: promo.target}
		if current, ok := newest[k]; !ok || promo.name > current.name {
			newest[k] = promo
		}
	}
	byID := map[uuid.UUID][]database.ListPromotionRolloutTargetStatusesRow{}
	for k, promo := range newest {
		phase := string(promo.phase)
		if phase == "" {
			phase = string(kargoapi.PromotionPhasePending)
		}
		byID[k.rollout] = append(byID[k.rollout], database.ListPromotionRolloutTargetStatusesRow{
			PromotionRolloutID: k.rollout,
			TargetName:         k.target,
			PromotionName:      promo.name,
			Phase:              phase,
		})
	}
	for _, rows := range byID {
		slices.SortFunc(rows, func(a, b database.ListPromotionRolloutTargetStatusesRow) int {
			return strings.Compare(a.TargetName, b.TargetName)
		})
	}
	return byID, nil
}

var _ promotionrolloutstore.Store = (*fakeStore)(nil)

func (s *fakeStore) tick() time.Time {
	s.clock++
	return time.UnixMicro(s.clock)
}

func (s *fakeStore) project(project string) map[string]promotionrolloutstore.Rollout {
	if s.rollouts == nil {
		s.rollouts = map[string]map[string]promotionrolloutstore.Rollout{}
	}
	if s.rollouts[project] == nil {
		s.rollouts[project] = map[string]promotionrolloutstore.Rollout{}
	}
	return s.rollouts[project]
}

// add stores a rollout directly, bypassing the store's checks, promoting to
// Targets of the given names.
func (s *fakeStore) add(
	project, name, stage string,
	phase kargoapi.PromotionRolloutPhase,
	targets ...string,
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.tick()
	if s.numbers == nil {
		s.numbers = map[string]int64{}
	}
	s.numbers[project+"/"+stage]++
	rollout := promotionrolloutstore.Rollout{
		PromotionRolloutRow: database.PromotionRolloutRow{
			ID:          rolloutID(project, name),
			ProjectName: project,
			Name:        name,
			StageName:   stage,
			Number:      s.numbers[project+"/"+stage],
			FreightName: "fake-freight",
			CreatedAt:   now,
			UpdatedAt:   now,
			StatusPhase: string(phase),
		},
		Targets: []database.ListPromotionRolloutTargetsRow{},
	}
	for _, target := range targets {
		rollout.Targets = append(rollout.Targets, database.ListPromotionRolloutTargetsRow{
			PromotionRolloutID: rollout.ID,
			TargetID:           uuid.New(),
			TargetName:         target,
		})
	}
	s.project(project)[name] = rollout
}

func (s *fakeStore) Create(
	_ context.Context,
	project string,
	row database.PromotionRolloutRow,
	targetIDs []uuid.UUID,
) (promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return promotionrolloutstore.Rollout{}, s.err
	}
	if _, ok := s.project(project)[row.Name]; ok {
		return promotionrolloutstore.Rollout{}, fmt.Errorf("PromotionRollout %q: %w", row.Name, database.ErrAlreadyExists)
	}
	targets := []database.ListPromotionRolloutTargetsRow{}
	for _, id := range targetIDs {
		i := slices.IndexFunc(s.targets, func(t database.TargetRow) bool { return t.ID == id })
		if i < 0 {
			return promotionrolloutstore.Rollout{}, fmt.Errorf("Target %s: %w", id, database.ErrConflict)
		}
		targets = append(targets, database.ListPromotionRolloutTargetsRow{
			PromotionRolloutID: rolloutID(project, row.Name),
			TargetID:           id,
			TargetName:         s.targets[i].Name,
		})
	}
	if s.numbers == nil {
		s.numbers = map[string]int64{}
	}
	s.numbers[project+"/"+row.StageName]++
	now := s.tick()
	rollout := promotionrolloutstore.Rollout{
		PromotionRolloutRow: database.PromotionRolloutRow{
			ID:            rolloutID(project, row.Name),
			ProjectName:   project,
			Name:          row.Name,
			StageName:     row.StageName,
			Number:        s.numbers[project+"/"+row.StageName],
			FreightName:   row.FreightName,
			MaxConcurrent: row.MaxConcurrent,
			MaxFailures:   row.MaxFailures,
			CreatedBy:     row.CreatedBy,
			CreatedAt:     now,
			UpdatedAt:     now,
			StatusPhase:   "Pending",
		},
		Targets: targets,
	}
	s.project(project)[row.Name] = rollout
	return rollout, nil
}

func (s *fakeStore) Get(_ context.Context, project, name string) (promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return promotionrolloutstore.Rollout{}, s.err
	}
	rollout, ok := s.project(project)[name]
	if !ok {
		return promotionrolloutstore.Rollout{}, fmt.Errorf("PromotionRollout %q: %w", name, database.ErrNotFound)
	}
	return rollout, nil
}

func (s *fakeStore) GetByNumber(
	_ context.Context,
	project string,
	stage string,
	number int64,
) (promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return promotionrolloutstore.Rollout{}, s.err
	}
	for _, rollout := range s.project(project) {
		if rollout.StageName == stage && rollout.Number == number {
			return rollout, nil
		}
	}
	return promotionrolloutstore.Rollout{}, fmt.Errorf("PromotionRollout %s #%d: %w", stage, number, database.ErrNotFound)
}

func (s *fakeStore) GetMany(
	_ context.Context,
	project string,
	names []string,
) ([]promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	var found []promotionrolloutstore.Rollout
	for _, name := range names {
		if rollout, ok := s.project(project)[name]; ok {
			found = append(found, rollout)
		}
	}
	return found, nil
}

// List serves a page as the store would: newest first, or oldest first
// after a cursor, bounded by the limit. A Stage's rollouts are ordered by
// number and a Project's by creation time, as in the database.
func (s *fakeStore) List(
	_ context.Context,
	project string,
	opts promotionrolloutstore.ListOptions,
) ([]promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	limit := int(opts.Limit)
	if limit <= 0 {
		limit = promotionrolloutstore.DefaultPageSize
	}
	var rollouts []promotionrolloutstore.Rollout
	for _, rollout := range s.project(project) {
		if opts.Stage != "" && rollout.StageName != opts.Stage {
			continue
		}
		if opts.Freight != "" && rollout.FreightName != opts.Freight {
			continue
		}
		switch {
		case opts.After != nil && rollout.Number <= opts.After.Number:
			continue
		case opts.Before != nil && opts.Stage != "" && rollout.Number >= opts.Before.Number:
			continue
		case opts.Before != nil && opts.Stage == "" && !rollout.CreatedAt.Before(opts.Before.CreatedAt):
			continue
		}
		rollouts = append(rollouts, rollout)
	}
	slices.SortFunc(rollouts, func(a, b promotionrolloutstore.Rollout) int {
		if opts.Stage != "" {
			return cmp.Compare(a.Number, b.Number)
		}
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	if opts.After == nil {
		slices.Reverse(rollouts)
	}
	if len(rollouts) > limit {
		rollouts = rollouts[:limit]
	}
	return rollouts, nil
}

// ListLatest serves, for each Stage of the Project or the one named, its
// open rollout -- Running, else the oldest Pending -- and its newest
// finished one.
func (s *fakeStore) ListLatest(
	_ context.Context,
	project string,
	stage string,
) ([]promotionrolloutstore.Rollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	open := map[string]promotionrolloutstore.Rollout{}
	finished := map[string]promotionrolloutstore.Rollout{}
	for _, rollout := range s.project(project) {
		if stage != "" && rollout.StageName != stage {
			continue
		}
		phase := kargoapi.PromotionRolloutPhase(rollout.StatusPhase)
		if phase.IsTerminal() {
			if current, ok := finished[rollout.StageName]; !ok || rollout.Number > current.Number {
				finished[rollout.StageName] = rollout
			}
			continue
		}
		current, ok := open[rollout.StageName]
		running := phase == kargoapi.PromotionRolloutPhaseRunning
		currentRunning := kargoapi.PromotionRolloutPhase(current.StatusPhase) == kargoapi.PromotionRolloutPhaseRunning
		if !ok || (running && !currentRunning) || (running == currentRunning && rollout.Number < current.Number) {
			open[rollout.StageName] = rollout
		}
	}
	var rollouts []promotionrolloutstore.Rollout
	for _, byStage := range []map[string]promotionrolloutstore.Rollout{open, finished} {
		for _, rollout := range byStage {
			rollouts = append(rollouts, rollout)
		}
	}
	slices.SortFunc(rollouts, func(a, b promotionrolloutstore.Rollout) int {
		return cmp.Or(strings.Compare(a.StageName, b.StageName), cmp.Compare(a.Number, b.Number))
	})
	return rollouts, nil
}

func (s *fakeStore) ListOpen(context.Context) ([]promotionrolloutstore.Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	var keys []promotionrolloutstore.Key
	for project, rollouts := range s.rollouts {
		for name, rollout := range rollouts {
			if !kargoapi.PromotionRolloutPhase(rollout.StatusPhase).IsTerminal() {
				keys = append(keys, promotionrolloutstore.Key{Project: project, Name: name})
			}
		}
	}
	return keys, nil
}

// Start admits the rollout as the store would: only if it is Pending and
// promotes the Freight given, and only while no other rollout of its Stage
// is Running. It records no FreightCollection.
func (s *fakeStore) Start(
	_ context.Context,
	project string,
	row database.PromotionRolloutRow,
	freight kargoapi.FreightReference,
	_ []kargoapi.FreightOrigin,
) (database.PromotionRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.PromotionRolloutRow{}, s.err
	}
	current, ok := s.project(project)[row.Name]
	if !ok {
		return database.PromotionRolloutRow{}, fmt.Errorf("PromotionRollout %q: %w", row.Name, database.ErrNotFound)
	}
	if current.StatusPhase != string(kargoapi.PromotionRolloutPhasePending) {
		return database.PromotionRolloutRow{}, database.ErrConflict
	}
	if current.FreightName != freight.Name {
		return database.PromotionRolloutRow{}, database.ErrInvalid
	}
	for _, other := range s.project(project) {
		if other.StageName == current.StageName &&
			other.StatusPhase == string(kargoapi.PromotionRolloutPhaseRunning) {
			return database.PromotionRolloutRow{}, database.ErrConflict
		}
	}
	current.StatusPhase = string(kargoapi.PromotionRolloutPhaseRunning)
	current.StatusReason = row.StatusReason
	current.StatusMessage = row.StatusMessage
	current.UpdatedAt = s.tick()
	s.project(project)[row.Name] = current
	return current.PromotionRolloutRow, nil
}

// GetFreightCollection returns the collection recorded for the Project's
// rollout with the id, or an empty one if it recorded none. As in the store,
// an id that is not one of the Project's rollouts is not found.
func (s *fakeStore) GetFreightCollection(
	_ context.Context,
	project string,
	id uuid.UUID,
) (*kargoapi.FreightCollection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	for _, rollout := range s.project(project) {
		if rollout.ID != id {
			continue
		}
		if collection, ok := s.collections[id]; ok {
			return collection, nil
		}
		return &kargoapi.FreightCollection{}, nil
	}
	return nil, fmt.Errorf("PromotionRollout %q: %w", id, database.ErrNotFound)
}

// withCollection records the collection for the named rollout and returns
// the store.
func (s *fakeStore) withCollection(
	project, name string,
	collection *kargoapi.FreightCollection,
) *fakeStore {
	if s.collections == nil {
		s.collections = map[uuid.UUID]*kargoapi.FreightCollection{}
	}
	s.collections[rolloutID(project, name)] = collection
	return s
}

func (s *fakeStore) UpdateStatus(
	_ context.Context,
	project string,
	row database.PromotionRolloutRow,
) (database.PromotionRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.PromotionRolloutRow{}, s.err
	}
	current, ok := s.project(project)[row.Name]
	if !ok {
		return database.PromotionRolloutRow{}, fmt.Errorf("PromotionRollout %q: %w", row.Name, database.ErrNotFound)
	}
	current.StatusPhase = row.StatusPhase
	current.StatusReason = row.StatusReason
	current.StatusMessage = row.StatusMessage
	current.UpdatedAt = s.tick()
	s.project(project)[row.Name] = current
	return current.PromotionRolloutRow, nil
}

// Abort answers as the store does: a Pending rollout ends as Aborted, a
// Running one records the first request only, and a finished one is a
// conflict.
func (s *fakeStore) Abort(
	_ context.Context,
	project string,
	stage string,
	number int64,
	requestedBy string,
) (database.PromotionRolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return database.PromotionRolloutRow{}, s.err
	}
	for name, rollout := range s.project(project) {
		if rollout.StageName != stage || rollout.Number != number {
			continue
		}
		phase := kargoapi.PromotionRolloutPhase(rollout.StatusPhase)
		if phase.IsTerminal() {
			return database.PromotionRolloutRow{}, fmt.Errorf(
				"PromotionRollout %q: %w: already finished", name, database.ErrConflict,
			)
		}
		if rollout.AbortRequestedAt == nil {
			now := s.tick()
			rollout.AbortRequestedAt = &now
			rollout.AbortRequestedBy = requestedBy
		}
		if phase == kargoapi.PromotionRolloutPhasePending {
			rollout.StatusPhase = string(kargoapi.PromotionRolloutPhaseAborted)
			rollout.StatusReason = promotionrolloutstore.ReasonAborted
			rollout.StatusFinishedAt = rollout.AbortRequestedAt
		}
		rollout.UpdatedAt = s.tick()
		s.project(project)[name] = rollout
		return rollout.PromotionRolloutRow, nil
	}
	return database.PromotionRolloutRow{}, fmt.Errorf("PromotionRollout %s #%d: %w", stage, number, database.ErrNotFound)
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

// testCase drives one request through a Handler mounted the way the API
// server mounts it, under /v1beta1/projects/:project.
type testCase struct {
	name string
	// store is nil for a server without a database. A *fakeStore that is nil
	// must not be passed; use the field's zero value.
	store *fakeStore
	// targets are the Project's Targets, which rollouts are created to
	// promote to.
	targets   fakeTargets
	authorize func(context.Context, can.Access) error
	// createDisabled mounts the handler on a server that does not create
	// rollouts.
	createDisabled bool
	// check, if set, is what the server asks before it creates a rollout.
	check func(context.Context, *kargoapi.Stage) error
	// identity, if set, is bound to the request's context, as the API
	// server's authentication middleware binds the caller's.
	identity user.Identity
	objects  []client.Object
	// freight is what the Handler's FreightClient returns from GetFreight;
	// nil stands for Freight that does not exist.
	freight *kargoapi.Freight
	// freightClient, if set, replaces the FreightClient built from freight.
	freightClient freightclient.FreightClient
	method        string
	url           string
	body          io.Reader
	assertions    func(*testing.T, *httptest.ResponseRecorder)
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
	store promotionrolloutstore.Store,
	targets fakeTargets,
	authorize func(context.Context, can.Access) error,
	kube client.Client,
	freightClient freightclient.FreightClient,
	createEnabled bool,
	check func(context.Context, *kargoapi.Stage) error,
) *gin.Engine {
	router := gin.New()
	router.Use(middleware.HandleErrors(), middleware.Recover())
	// A server that does not create rollouts has no Creator.
	var creator Creator
	if createEnabled {
		creator = NewCreator(store, targets, check)
	}
	New(store, creator, authorize, kube, freightClient).Register(router.Group("/v1beta1/projects/:project"))
	return router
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

// newFreightClient returns a FreightClient that serves the given Freight by
// name. The Handler gets Freight by name only; any other call panics.
func newFreightClient(freight *kargoapi.Freight) freightclient.FreightClient {
	return &freightclienttestutil.MockFreightClient{
		GetFreightFun: func(context.Context, string, string) (*kargoapi.Freight, error) {
			return freight.DeepCopy(), nil
		},
	}
}

func runTestCases(t *testing.T, cases []testCase) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var store promotionrolloutstore.Store
			if tc.store != nil {
				store = tc.store
			}
			authorize := tc.authorize
			if authorize == nil {
				authorize = recordAuthorizations(&[]can.Access{})
			}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objects...).Build()
			req := httptest.NewRequest(tc.method, tc.url, tc.body)
			if tc.identity != nil {
				req = req.WithContext(user.ContextWithIdentity(req.Context(), tc.identity))
			}
			freightClient := tc.freightClient
			if freightClient == nil {
				freightClient = newFreightClient(tc.freight)
			}
			w := httptest.NewRecorder()
			newRouter(
				store,
				tc.targets,
				authorize,
				kube,
				freightClient,
				!tc.createDisabled,
				tc.check,
			).ServeHTTP(w, req)
			tc.assertions(t, w)
		})
	}
}

func projectURL(path string) string {
	return "/v1beta1/projects/" + testProject + "/promotion-rollouts" + path
}

// stageURL is where rollouts to the Stage are created.
func stageURL(stage string) string {
	return "/v1beta1/projects/" + testProject + "/stages/" + stage + "/promotion-rollouts"
}

// rolloutID is the id the fake store gives the named rollout, so that a
// rollout's children can name it before it is stored.
func rolloutID(project, name string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(project+"/"+name))
}

// child builds a mirrored Promotion created by the named rollout to promote
// to the Target, in the given phase.
func child(name, rollout, target string, phase kargoapi.PromotionPhase) mirroredPromotion {
	return mirroredPromotion{
		rolloutID: rolloutID(testProject, rollout),
		name:      name,
		target:    target,
		phase:     phase,
	}
}

// forbidPromotions refuses access to Promotions and allows everything else.
func forbidPromotions(ctx context.Context, access can.Access) error {
	if access.Resource.Resource == "promotions" {
		return forbidEverything(ctx, access)
	}
	return nil
}

func TestNew(t *testing.T) {
	t.Parallel()
	// A nil store leaves the handler without one, which RequireFeature turns
	// into 501 for every request.
	h := New(nil, nil, nil, nil, nil)
	require.Nil(t, h.store)
	require.Nil(t, h.creator)
	store := &fakeStore{}
	h = New(store, NewCreator(store, fakeTargets{}, nil), nil, nil, nil)
	require.NotNil(t, h.store)
	require.NotNil(t, h.creator)
}

func TestRequireAccess(t *testing.T) {
	t.Parallel()
	var calls []can.Access
	runTestCases(t, []testCase{
		{
			// A read is also a read of the Project's Promotions, which say what
			// has become of the rollout's Targets.
			name:      "a rollout read by number is authorized as the Project's",
			store:     &fakeStore{},
			authorize: recordAuthorizations(&calls),
			method:    http.MethodGet,
			url:       stageURL("prod") + "/1",
			assertions: func(t *testing.T, _ *httptest.ResponseRecorder) {
				require.Equal(t, []can.Access{
					can.Get().PromotionRollout(testProject, ""),
					can.List().Promotion(testProject, ""),
				}, calls)
			},
		},
		{
			name:      "the collection has no name",
			store:     &fakeStore{},
			authorize: recordAuthorizations(&calls),
			method:    http.MethodGet,
			url:       projectURL(""),
			assertions: func(t *testing.T, _ *httptest.ResponseRecorder) {
				require.Equal(t, []can.Access{
					can.List().PromotionRollout(testProject, ""),
					can.List().Promotion(testProject, ""),
				}, calls[len(calls)-2:])
			},
		},
	})

	t.Run("no authorizer fails closed", func(t *testing.T) {
		t.Parallel()
		w := httptest.NewRecorder()
		newRouter(&fakeStore{}, fakeTargets{}, nil, nil, nil, true, nil).ServeHTTP(
			w, httptest.NewRequest(http.MethodGet, projectURL(""), nil),
		)
		require.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

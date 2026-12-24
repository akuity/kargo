package testutil

import (
	"context"
	"sync"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database/freightstore"
)

var _ freightstore.Store = &MockFreightStorage{}

// MockFreightStorageCall records a single call made to a MockFreightStorage.
// Args holds every argument after the context, in declaration order.
type MockFreightStorageCall struct {
	Method string
	Args   []any
}

// MockFreightStorage is a freightstore.Store for tests. Every call is recorded and
// then delegated to the matching *Fun field.
type MockFreightStorage struct {
	GetFreightFun              func(ctx context.Context, project, name string) (*kargoapi.Freight, error)
	GetFreightByAliasFun       func(ctx context.Context, project, alias string) (*kargoapi.Freight, error)
	GetFreightByNameOrAliasFun func(ctx context.Context, project, nameOrAlias string) (*kargoapi.Freight, error)
	CreateFreightFun           func(
		ctx context.Context,
		freight *kargoapi.Freight,
	) (*kargoapi.Freight, bool, error)
	PatchFreightAliasFun    func(ctx context.Context, project, nameOrAlias, newAlias string) error
	PatchFreightMetadataFun func(
		ctx context.Context,
		project, freightName string,
		metadata map[string]apiextensionsv1.JSON,
	) error
	ListFreightFromOriginFun func(
		ctx context.Context,
		project string,
		origin kargoapi.FreightOrigin,
		opts *freightclient.ListFreightFromOriginOptions,
	) ([]kargoapi.Freight, error)
	MarkFreightsCurrentlyInStageFun func(
		ctx context.Context,
		project, stage string,
		freights []string,
		syncTime time.Time,
	) error
	MarkFreightsVerifiedInStageFun func(
		ctx context.Context,
		project, stage string,
		freights []string,
		verifiedAt time.Time,
	) error
	ClearStageFreightsFun func(ctx context.Context, project, stage string) error
	DeleteFreightFun      func(ctx context.Context, project, nameOrAlias string) error
	ApproveFreightFun     func(
		ctx context.Context,
		project, stageName, nameOrAlias string,
		approveTime time.Time,
	) error

	ListFreightForWatchSeedFun func(ctx context.Context, project string) ([]kargoapi.Freight, string, error)
	ListFreightWatchFun        func(
		ctx context.Context,
		project string,
		continueToken string,
	) ([]freightstore.FreightDBWatchEvent, string, error)

	mu    sync.Mutex
	calls []MockFreightStorageCall
}

// Calls returns every call recorded so far, in order.
func (m *MockFreightStorage) Calls() []MockFreightStorageCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]MockFreightStorageCall(nil), m.calls...)
}

// CallsTo returns the arguments of every recorded call to the named method,
// in order.
func (m *MockFreightStorage) CallsTo(method string) [][]any {
	var args [][]any
	for _, c := range m.Calls() {
		if c.Method == method {
			args = append(args, c.Args)
		}
	}
	return args
}

func (m *MockFreightStorage) record(method string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, MockFreightStorageCall{Method: method, Args: args})
}

func (m *MockFreightStorage) GetFreight(ctx context.Context, project, name string) (*kargoapi.Freight, error) {
	m.record("GetFreight", project, name)
	return m.GetFreightFun(ctx, project, name)
}

func (m *MockFreightStorage) GetFreightByAlias(
	ctx context.Context,
	project, alias string,
) (*kargoapi.Freight, error) {
	m.record("GetFreightByAlias", project, alias)
	return m.GetFreightByAliasFun(ctx, project, alias)
}

func (m *MockFreightStorage) GetFreightByNameOrAlias(
	ctx context.Context,
	project, nameOrAlias string,
) (*kargoapi.Freight, error) {
	m.record("GetFreightByNameOrAlias", project, nameOrAlias)
	return m.GetFreightByNameOrAliasFun(ctx, project, nameOrAlias)
}

func (m *MockFreightStorage) CreateFreight(
	ctx context.Context,
	freight *kargoapi.Freight,
) (*kargoapi.Freight, bool, error) {
	m.record("CreateFreight", freight)
	return m.CreateFreightFun(ctx, freight)
}

func (m *MockFreightStorage) PatchFreightAlias(
	ctx context.Context,
	project, nameOrAlias, newAlias string,
) error {
	m.record("PatchFreightAlias", project, nameOrAlias, newAlias)
	return m.PatchFreightAliasFun(ctx, project, nameOrAlias, newAlias)
}

func (m *MockFreightStorage) PatchFreightMetadata(
	ctx context.Context,
	project, freightName string,
	metadata map[string]apiextensionsv1.JSON,
) error {
	m.record("PatchFreightMetadata", project, freightName, metadata)
	return m.PatchFreightMetadataFun(ctx, project, freightName, metadata)
}

func (m *MockFreightStorage) ListFreightFromOrigin(
	ctx context.Context,
	project string,
	origin kargoapi.FreightOrigin,
	opts *freightclient.ListFreightFromOriginOptions,
) ([]kargoapi.Freight, error) {
	m.record("ListFreightFromOrigin", project, origin, opts)
	return m.ListFreightFromOriginFun(ctx, project, origin, opts)
}

func (m *MockFreightStorage) MarkFreightsCurrentlyInStage(
	ctx context.Context,
	project, stage string,
	freights []string,
	syncTime time.Time,
) error {
	m.record("MarkFreightsCurrentlyInStage", project, stage, freights, syncTime)
	return m.MarkFreightsCurrentlyInStageFun(ctx, project, stage, freights, syncTime)
}

func (m *MockFreightStorage) MarkFreightsVerifiedInStage(
	ctx context.Context,
	project, stage string,
	freights []string,
	verifiedAt time.Time,
) error {
	m.record("MarkFreightsVerifiedInStage", project, stage, freights, verifiedAt)
	return m.MarkFreightsVerifiedInStageFun(ctx, project, stage, freights, verifiedAt)
}

func (m *MockFreightStorage) ClearStageFreights(ctx context.Context, project, stage string) error {
	m.record("ClearStageFreights", project, stage)
	return m.ClearStageFreightsFun(ctx, project, stage)
}

func (m *MockFreightStorage) DeleteFreight(ctx context.Context, project, nameOrAlias string) error {
	m.record("DeleteFreight", project, nameOrAlias)
	return m.DeleteFreightFun(ctx, project, nameOrAlias)
}

func (m *MockFreightStorage) ApproveFreight(
	ctx context.Context,
	project, stageName, nameOrAlias string,
	approveTime time.Time,
) error {
	m.record("ApproveFreight", project, stageName, nameOrAlias, approveTime)
	return m.ApproveFreightFun(ctx, project, stageName, nameOrAlias, approveTime)
}

func (m *MockFreightStorage) ListFreightForWatchSeed(
	ctx context.Context,
	project string,
) ([]kargoapi.Freight, string, error) {
	m.record("ListFreightForWatchSeed", project)
	return m.ListFreightForWatchSeedFun(ctx, project)
}

func (m *MockFreightStorage) ListFreightWatch(
	ctx context.Context,
	project string,
	continueToken string,
) ([]freightstore.FreightDBWatchEvent, string, error) {
	m.record("ListFreightWatch", project, continueToken)
	return m.ListFreightWatchFun(ctx, project, continueToken)
}

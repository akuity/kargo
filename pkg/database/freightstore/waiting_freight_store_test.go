package freightstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/database/freightstore/testutil"
)

func TestWaitingStore(t *testing.T) {
	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Name: "freight"},
	}
	freightList := []kargoapi.Freight{*freight}
	freightNames := []string{"freight"}
	events := []freightstore.FreightDBWatchEvent{{
		Type:   watch.Added,
		Object: freight,
	}}
	metadata := map[string]apiextensionsv1.JSON{
		"key": {Raw: []byte(`"value"`)},
	}
	origin := kargoapi.FreightOrigin{
		Kind: kargoapi.FreightOriginKindWarehouse,
		Name: "warehouse",
	}
	opts := &freightclient.ListFreightFromOriginOptions{}
	verifiedAt := time.Now()

	// Returned by every backing store method, alongside its non-error results,
	// to verify that both are passed through when the store is ready.
	errBacking := errors.New("backing store error")

	// Every Store method, invoked through the waitingStore. mock configures the
	// backing store method, call invokes the method and returns its non-error
	// results, and want holds the results expected from the backing store.
	methods := []struct {
		name string
		args []any
		mock func(*testutil.MockFreightStorage)
		call func(context.Context, freightstore.Store) ([]any, error)
		want []any
	}{
		{
			name: "CreateFreight",
			args: []any{freight},
			mock: func(m *testutil.MockFreightStorage) {
				m.CreateFreightFun = func(
					context.Context,
					*kargoapi.Freight,
				) (*kargoapi.Freight, bool, error) {
					return freight, true, errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				f, created, err := s.CreateFreight(ctx, freight)
				return []any{f, created}, err
			},
			want: []any{freight, true},
		},
		{
			name: "DeleteFreight",
			args: []any{"project", "freight"},
			mock: func(m *testutil.MockFreightStorage) {
				m.DeleteFreightFun = func(context.Context, string, string) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.DeleteFreight(ctx, "project", "freight")
			},
		},
		{
			name: "GetFreight",
			args: []any{"project", "freight"},
			mock: func(m *testutil.MockFreightStorage) {
				m.GetFreightFun = func(
					context.Context,
					string,
					string,
				) (*kargoapi.Freight, error) {
					return freight, errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				f, err := s.GetFreight(ctx, "project", "freight")
				return []any{f}, err
			},
			want: []any{freight},
		},
		{
			name: "GetFreightByAlias",
			args: []any{"project", "alias"},
			mock: func(m *testutil.MockFreightStorage) {
				m.GetFreightByAliasFun = func(
					context.Context,
					string,
					string,
				) (*kargoapi.Freight, error) {
					return freight, errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				f, err := s.GetFreightByAlias(ctx, "project", "alias")
				return []any{f}, err
			},
			want: []any{freight},
		},
		{
			name: "GetFreightByNameOrAlias",
			args: []any{"project", "freight"},
			mock: func(m *testutil.MockFreightStorage) {
				m.GetFreightByNameOrAliasFun = func(
					context.Context,
					string,
					string,
				) (*kargoapi.Freight, error) {
					return freight, errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				f, err := s.GetFreightByNameOrAlias(ctx, "project", "freight")
				return []any{f}, err
			},
			want: []any{freight},
		},
		{
			name: "PatchFreightAlias",
			args: []any{"project", "freight", "alias"},
			mock: func(m *testutil.MockFreightStorage) {
				m.PatchFreightAliasFun = func(
					context.Context,
					string,
					string,
					string,
				) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.PatchFreightAlias(ctx, "project", "freight", "alias")
			},
		},
		{
			name: "PatchFreightMetadata",
			args: []any{"project", "freight", metadata},
			mock: func(m *testutil.MockFreightStorage) {
				m.PatchFreightMetadataFun = func(
					context.Context,
					string,
					string,
					map[string]apiextensionsv1.JSON,
				) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.PatchFreightMetadata(ctx, "project", "freight", metadata)
			},
		},
		{
			name: "ApproveFreight",
			args: []any{"project", "stage", "freight"},
			mock: func(m *testutil.MockFreightStorage) {
				m.ApproveFreightFun = func(
					context.Context,
					string,
					string,
					string,
					time.Time,
				) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.ApproveFreight(ctx, "project", "stage", "freight", time.Now())
			},
		},
		{
			name: "ListFreightFromOrigin",
			args: []any{"project", origin, opts},
			mock: func(m *testutil.MockFreightStorage) {
				m.ListFreightFromOriginFun = func(
					context.Context,
					string,
					kargoapi.FreightOrigin,
					*freightclient.ListFreightFromOriginOptions,
				) ([]kargoapi.Freight, error) {
					return freightList, errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				list, err := s.ListFreightFromOrigin(ctx, "project", origin, opts)
				return []any{list}, err
			},
			want: []any{freightList},
		},
		{
			name: "ClearStageFreights",
			args: []any{"project", "stage"},
			mock: func(m *testutil.MockFreightStorage) {
				m.ClearStageFreightsFun = func(context.Context, string, string) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.ClearStageFreights(ctx, "project", "stage")
			},
		},
		{
			name: "MarkFreightsCurrentlyInStage",
			args: []any{"project", "stage", freightNames},
			mock: func(m *testutil.MockFreightStorage) {
				m.MarkFreightsCurrentlyInStageFun = func(
					context.Context,
					string,
					string,
					[]string,
					time.Time,
				) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.MarkFreightsCurrentlyInStage(
					ctx,
					"project",
					"stage",
					freightNames,
					time.Now(),
				)
			},
		},
		{
			name: "MarkFreightsVerifiedInStage",
			args: []any{"project", "stage", freightNames, verifiedAt},
			mock: func(m *testutil.MockFreightStorage) {
				m.MarkFreightsVerifiedInStageFun = func(
					context.Context,
					string,
					string,
					[]string,
					time.Time,
				) error {
					return errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				return nil, s.MarkFreightsVerifiedInStage(
					ctx,
					"project",
					"stage",
					freightNames,
					verifiedAt,
				)
			},
		},
		{
			name: "ListFreightForWatchSeed",
			args: []any{"project"},
			mock: func(m *testutil.MockFreightStorage) {
				m.ListFreightForWatchSeedFun = func(
					context.Context,
					string,
				) ([]kargoapi.Freight, string, error) {
					return freightList, "token", errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				list, token, err := s.ListFreightForWatchSeed(ctx, "project")
				return []any{list, token}, err
			},
			want: []any{freightList, "token"},
		},
		{
			name: "ListFreightWatch",
			args: []any{"project", "continue"},
			mock: func(m *testutil.MockFreightStorage) {
				m.ListFreightWatchFun = func(
					context.Context,
					string,
					string,
				) ([]freightstore.FreightDBWatchEvent, string, error) {
					return events, "token", errBacking
				}
			},
			call: func(ctx context.Context, s freightstore.Store) ([]any, error) {
				evts, token, err := s.ListFreightWatch(ctx, "project", "continue")
				return []any{evts, token}, err
			},
			want: []any{events, "token"},
		},
	}

	errReadyCheck := errors.New("ready check error")

	// Each method is called twice, to verify whether readiness is cached.
	const numCalls = 2

	testCases := []struct {
		name     string
		ready    bool
		readyErr error
		assert   func(
			t *testing.T,
			want []any,
			got []any,
			err error,
		)
		// assertCalls verifies the calls made to readyFun and the backing store
		assertCalls func(
			t *testing.T,
			readyCalls int,
			wantBackingCall testutil.MockFreightStorageCall,
			backingCalls []testutil.MockFreightStorageCall,
		)
	}{
		{
			name: "not ready",
			assert: func(t *testing.T, _ []any, got []any, err error) {
				require.ErrorIs(t, err, freightstore.ErrStoreNotReady)
				for _, v := range got {
					require.Empty(t, v)
				}
			},
			assertCalls: func(
				t *testing.T,
				readyCalls int,
				_ testutil.MockFreightStorageCall,
				backingCalls []testutil.MockFreightStorageCall,
			) {
				require.Equal(t, numCalls, readyCalls)
				require.Empty(t, backingCalls)
			},
		},
		{
			name:     "error checking readiness",
			readyErr: errReadyCheck,
			assert: func(t *testing.T, _ []any, got []any, err error) {
				require.ErrorIs(t, err, errReadyCheck)
				require.ErrorContains(t, err, "error checking if store is ready")
				for _, v := range got {
					require.Empty(t, v)
				}
			},
			assertCalls: func(
				t *testing.T,
				readyCalls int,
				_ testutil.MockFreightStorageCall,
				backingCalls []testutil.MockFreightStorageCall,
			) {
				require.Equal(t, numCalls, readyCalls)
				require.Empty(t, backingCalls)
			},
		},
		{
			name:     "error checking readiness with ready result",
			ready:    true,
			readyErr: errReadyCheck,
			assert: func(t *testing.T, _ []any, got []any, err error) {
				require.ErrorIs(t, err, errReadyCheck)
				for _, v := range got {
					require.Empty(t, v)
				}
			},
			assertCalls: func(
				t *testing.T,
				readyCalls int,
				_ testutil.MockFreightStorageCall,
				backingCalls []testutil.MockFreightStorageCall,
			) {
				require.Equal(t, numCalls, readyCalls)
				require.Empty(t, backingCalls)
			},
		},
		{
			name:  "ready",
			ready: true,
			assert: func(t *testing.T, want []any, got []any, err error) {
				require.ErrorIs(t, err, errBacking)
				require.Equal(t, want, got)
			},
			assertCalls: func(
				t *testing.T,
				readyCalls int,
				wantBackingCall testutil.MockFreightStorageCall,
				backingCalls []testutil.MockFreightStorageCall,
			) {
				// Readiness is cached after the first successful check
				require.Equal(t, 1, readyCalls)
				require.Equal(
					t,
					[]testutil.MockFreightStorageCall{
						wantBackingCall,
						wantBackingCall,
					},
					backingCalls,
				)
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			for _, method := range methods {
				t.Run(method.name, func(t *testing.T) {
					backingStore := &testutil.MockFreightStorage{}
					method.mock(backingStore)
					var readyCalls int
					s := freightstore.NewTestWaitingStore(
						backingStore,
						func(context.Context) (bool, error) {
							readyCalls++
							return testCase.ready, testCase.readyErr
						},
					)
					for range numCalls {
						got, err := method.call(t.Context(), s)
						testCase.assert(t, method.want, got, err)
					}
					testCase.assertCalls(
						t,
						readyCalls,
						testutil.MockFreightStorageCall{
							Method: method.name,
							Args:   method.args,
						},
						backingStore.Calls(),
					)
				})
			}
		})
	}
}

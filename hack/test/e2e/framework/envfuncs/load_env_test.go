package envfuncs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func requireTestFailures(ctx context.Context, t *testing.T) *TestFailures {
	t.Helper()
	failures, ok := ctx.Value(TestFailuresKey).(*TestFailures)
	require.True(t, ok)
	return failures
}

func TestTeardownTempDir(t *testing.T) {
	testCases := []struct {
		name   string
		setup  func(*testing.T, context.Context) context.Context
		assert func(*testing.T, string, error)
	}{
		{
			name: "no mode",
			assert: func(t *testing.T, tempDir string, err error) {
				require.NoError(t, err)
				require.NoDirExists(t, tempDir)
			},
		},
		{
			name: "always",
			setup: func(_ *testing.T, ctx context.Context) context.Context {
				return context.WithValue(ctx, KeepTempDirKey, KeepTempDirAlways)
			},
			assert: func(t *testing.T, tempDir string, err error) {
				require.NoError(t, err)
				require.DirExists(t, tempDir)
			},
		},
		{
			name: "on_failure without TestFailures",
			setup: func(_ *testing.T, ctx context.Context) context.Context {
				return context.WithValue(ctx, KeepTempDirKey, KeepTempDirOnFailure)
			},
			assert: func(t *testing.T, tempDir string, err error) {
				require.NoError(t, err)
				require.NoDirExists(t, tempDir)
			},
		},
		{
			name: "on_failure without failures",
			setup: func(t *testing.T, ctx context.Context) context.Context {
				ctx, err := SetupTestFailures(ctx, nil)
				require.NoError(t, err)
				return context.WithValue(ctx, KeepTempDirKey, KeepTempDirOnFailure)
			},
			assert: func(t *testing.T, tempDir string, err error) {
				require.NoError(t, err)
				require.NoDirExists(t, tempDir)
			},
		},
		{
			name: "on_failure with a failure",
			setup: func(t *testing.T, ctx context.Context) context.Context {
				ctx, err := SetupTestFailures(ctx, nil)
				require.NoError(t, err)
				requireTestFailures(ctx, t).Record(t)
				return context.WithValue(ctx, KeepTempDirKey, KeepTempDirOnFailure)
			},
			assert: func(t *testing.T, tempDir string, err error) {
				require.NoError(t, err)
				require.DirExists(t, tempDir)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			tempDir := filepath.Join(t.TempDir(), "e2e")
			require.NoError(t, os.Mkdir(tempDir, 0o700))
			ctx := context.WithValue(context.Background(), TmpDirKey, tempDir)
			if testCase.setup != nil {
				ctx = testCase.setup(t, ctx)
			}
			_, err := TeardownTempDir(ctx, nil)
			testCase.assert(t, tempDir, err)
		})
	}
}

func TestTestFailures(t *testing.T) {
	ctx, err := SetupTestFailures(context.Background(), nil)
	require.NoError(t, err)
	failures := requireTestFailures(ctx, t)
	require.Empty(t, failures.Tests())

	t.Run("b", func(t *testing.T) {
		failures.Record(t)
		failures.Record(t)
	})
	t.Run("a", func(t *testing.T) {
		failures.Record(t)
	})

	tests := failures.Tests()
	require.Len(t, tests, 2)
	require.Equal(t, "TestTestFailures/a", tests[0].Name())
	require.Equal(t, "TestTestFailures/b", tests[1].Name())
}

func TestRecordTestFailure(t *testing.T) {
	testCases := []struct {
		name   string
		setup  bool
		assert func(*testing.T, context.Context, error)
	}{
		{
			name:  "passing test",
			setup: true,
			assert: func(t *testing.T, ctx context.Context, err error) {
				require.NoError(t, err)
				require.Empty(t, requireTestFailures(ctx, t).Tests())
			},
		},
		{
			name: "no TestFailures",
			assert: func(t *testing.T, ctx context.Context, err error) {
				require.NoError(t, err)
				require.Nil(t, ctx.Value(TestFailuresKey))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.Background()
			if testCase.setup {
				var err error
				ctx, err = SetupTestFailures(ctx, nil)
				require.NoError(t, err)
			}
			ctx, err := RecordTestFailure(ctx, nil, t)
			testCase.assert(t, ctx, err)
		})
	}
}

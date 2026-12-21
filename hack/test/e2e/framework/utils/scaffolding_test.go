package utils

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/e2e-framework/pkg/env"
	"sigs.k8s.io/e2e-framework/pkg/envconf"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/hack/test/e2e/framework/funcsloader"
)

func TestEnvBuilderEnvFuncs(t *testing.T) {
	defaultSetup, defaultFinish := funcsloader.GetFuncs()
	noopHook := func(ctx context.Context, _ *envconf.Config, _ *testing.T) (context.Context, error) {
		return ctx, nil
	}
	// runExtra runs the setup functions added in front of the default ones
	runExtra := func(t *testing.T, setup []env.Func) context.Context {
		ctx := context.Background()
		for _, fn := range setup[:len(setup)-len(defaultSetup)] {
			var err error
			ctx, err = fn(ctx, nil)
			require.NoError(t, err)
		}
		return ctx
	}
	testCases := []struct {
		name    string
		builder *EnvBuilder
		assert  func(*testing.T, []env.Func, []env.Func)
	}{
		{
			name:    "default",
			builder: NewEnvBuilder(),
			assert: func(t *testing.T, setup, finish []env.Func) {
				require.Len(t, setup, len(defaultSetup))
				require.Len(t, finish, len(defaultFinish))
			},
		},
		{
			name:    "with AfterEachTest",
			builder: NewEnvBuilder().WithAfterEachTest(noopHook),
			assert: func(t *testing.T, setup, finish []env.Func) {
				require.Len(t, setup, len(defaultSetup)+1)
				require.Len(t, finish, len(defaultFinish))
				ctx := runExtra(t, setup)
				require.IsType(t, &envfuncs.TestFailures{}, ctx.Value(envfuncs.TestFailuresKey))
				require.Nil(t, ctx.Value(envfuncs.KeepTempDirKey))
			},
		},
		{
			name:    "with KeepTempDir",
			builder: NewEnvBuilder().KeepTempDir(envfuncs.KeepTempDirAlways),
			assert: func(t *testing.T, setup, finish []env.Func) {
				require.Len(t, setup, len(defaultSetup)+1)
				require.Len(t, finish, len(defaultFinish))
				ctx := runExtra(t, setup)
				require.Equal(t, envfuncs.KeepTempDirAlways, ctx.Value(envfuncs.KeepTempDirKey))
				require.Nil(t, ctx.Value(envfuncs.TestFailuresKey))
			},
		},
		{
			name: "with both",
			builder: NewEnvBuilder().
				KeepTempDir(envfuncs.KeepTempDirOnFailure).
				WithAfterEachTest(noopHook),
			assert: func(t *testing.T, setup, _ []env.Func) {
				require.Len(t, setup, len(defaultSetup)+2)
				ctx := runExtra(t, setup)
				require.Equal(t, envfuncs.KeepTempDirOnFailure, ctx.Value(envfuncs.KeepTempDirKey))
				require.IsType(t, &envfuncs.TestFailures{}, ctx.Value(envfuncs.TestFailuresKey))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			setup, finish := testCase.builder.envFuncs()
			testCase.assert(t, setup, finish)
		})
	}
}

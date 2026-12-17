package envfuncs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/cli/config"
)

func TestProcessLoginConfig(t *testing.T) {
	const tempDir = "/tmp/kargo-e2e-test"
	testCases := []struct {
		name        string
		loginConfig any
		assert      func(*testing.T, context.Context, func(), error)
	}{
		{
			name:        "use_tmp_config_home absent",
			loginConfig: map[string]any{},
			assert: func(t *testing.T, ctx context.Context, cleanup func(), err error) {
				require.NoError(t, err)
				require.Nil(t, cleanup)
				require.Nil(t, ctx.Value(KargoConfigKey))
			},
		},
		{
			name:        "use_tmp_config_home is not a boolean",
			loginConfig: map[string]any{"use_tmp_config_home": "true"},
			assert: func(t *testing.T, _ context.Context, cleanup func(), err error) {
				require.ErrorContains(t, err, "must be a boolean")
				require.Nil(t, cleanup)
			},
		},
		{
			name:        "use_tmp_config_home is false",
			loginConfig: map[string]any{"use_tmp_config_home": false},
			assert: func(t *testing.T, ctx context.Context, cleanup func(), err error) {
				require.NoError(t, err)
				require.Nil(t, cleanup)
				require.Nil(t, ctx.Value(KargoConfigKey))
			},
		},
		{
			name:        "use_tmp_config_home is true",
			loginConfig: map[string]any{"use_tmp_config_home": true},
			assert: func(t *testing.T, ctx context.Context, cleanup func(), err error) {
				require.NoError(t, err)
				require.NotNil(t, cleanup)
				require.Equal(
					t,
					filepath.Join(tempDir, "config", "kargo", "config"),
					ctx.Value(KargoConfigKey),
				)
				require.Equal(
					t,
					filepath.Join(tempDir, "config"),
					os.Getenv(ConfigHomeVar),
				)
				cleanup()
				require.Equal(t, "original", os.Getenv(ConfigHomeVar))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(ConfigHomeVar, "original")
			ctx := context.WithValue(t.Context(), TmpDirKey, tempDir)
			ctx, cleanup, err := processLoginConfig(ctx, testCase.loginConfig)
			testCase.assert(t, ctx, cleanup, err)
		})
	}
}

func TestLoadKargoConfig(t *testing.T) {
	testCases := []struct {
		name   string
		env    map[string]any
		assert func(*testing.T, context.Context, error)
	}{
		{
			name: "skip_load_config is not a boolean",
			env: map[string]any{
				"kargo_cli": map[string]any{"skip_load_config": "true"},
			},
			assert: func(t *testing.T, _ context.Context, err error) {
				require.ErrorContains(t, err, "must be a boolean")
			},
		},
		{
			name: "skip_load_config is true",
			env: map[string]any{
				"kargo_cli": map[string]any{"skip_load_config": true},
			},
			assert: func(t *testing.T, ctx context.Context, err error) {
				require.NoError(t, err)
				require.Nil(t, ctx.Value(KargoConfigKey))
			},
		},
		{
			name: "skip_load_config is false",
			env: map[string]any{
				"kargo_cli": map[string]any{
					"skip_load_config": false,
					"kargo_config":     map[string]any{"apiAddress": "http://localhost:3000"},
				},
			},
			assert: func(t *testing.T, ctx context.Context, err error) {
				require.NoError(t, err)
				cfg, ok := ctx.Value(KargoConfigKey).(config.CLIConfig)
				require.True(t, ok)
				require.Equal(t, "http://localhost:3000", cfg.APIAddress)
			},
		},
		{
			name: "no config in env",
			env:  map[string]any{"kargo_cli": map[string]any{}},
			assert: func(t *testing.T, _ context.Context, err error) {
				require.ErrorContains(t, err, "cannot load kargo_config from env")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), EnvKey, testCase.env)
			ctx, err := LoadKargoConfig(ctx, nil)
			testCase.assert(t, ctx, err)
		})
	}
}

func TestReadKargoConfig(t *testing.T) {
	testCases := []struct {
		name   string
		env    map[string]any
		assert func(*testing.T, context.Context, error)
	}{
		{
			name: "ignores skip_load_config",
			env: map[string]any{
				"kargo_cli": map[string]any{
					"skip_load_config": true,
					"kargo_config":     map[string]any{"apiAddress": "http://localhost:3000"},
				},
			},
			assert: func(t *testing.T, ctx context.Context, err error) {
				require.NoError(t, err)
				cfg, ok := ctx.Value(KargoConfigKey).(config.CLIConfig)
				require.True(t, ok)
				require.Equal(t, "http://localhost:3000", cfg.APIAddress)
			},
		},
		{
			name: "no config in env",
			env: map[string]any{
				"kargo_cli": map[string]any{"skip_load_config": true},
			},
			assert: func(t *testing.T, _ context.Context, err error) {
				require.ErrorContains(t, err, "cannot load kargo_config from env")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.WithValue(t.Context(), EnvKey, testCase.env)
			ctx, err := ReadKargoConfig(ctx)
			testCase.assert(t, ctx, err)
		})
	}
}

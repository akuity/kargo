package envfuncs

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHelmChartUpgradeArgs(t *testing.T) {
	testCases := []struct {
		name   string
		chart  helmChart
		assert func(*testing.T, []string)
	}{
		{
			name: "defaults",
			assert: func(t *testing.T, args []string) {
				require.Equal(t, []string{"--install", "--create-namespace"}, args)
			},
		},
		{
			name: "all options",
			chart: helmChart{
				valuesFiles: []string{"values.yaml"},
				setValues:   []string{"image.tag=dev"},
				serverSide:  "false",
				postRenderer: &HelmPostRenderer{
					Name: "drop-resources",
					Args: []string{"dropped.yaml", "ConfigMap/b"},
				},
			},
			assert: func(t *testing.T, args []string) {
				require.Equal(
					t,
					[]string{
						"--install", "--create-namespace",
						"--values", "values.yaml",
						"--set", "image.tag=dev",
						"--server-side=false",
						"--post-renderer", "drop-resources",
						"--post-renderer-args", "dropped.yaml",
						"--post-renderer-args", "ConfigMap/b",
					},
					args,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assert(t, testCase.chart.upgradeArgs())
		})
	}
}

func TestSetEnv(t *testing.T) {
	const key = "KARGO_E2E_SET_ENV_TEST"
	t.Run("unset before", func(t *testing.T) {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
		restore, err := setEnv(key, "value")
		require.NoError(t, err)
		require.Equal(t, "value", os.Getenv(key))
		restore()
		_, ok := os.LookupEnv(key)
		require.False(t, ok)
	})
	t.Run("set before", func(t *testing.T) {
		t.Setenv(key, "prev")
		restore, err := setEnv(key, "value")
		require.NoError(t, err)
		require.Equal(t, "value", os.Getenv(key))
		restore()
		require.Equal(t, "prev", os.Getenv(key))
	})
}

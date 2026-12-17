package envfuncs

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKargoChartHelmChart(t *testing.T) {
	testCases := []struct {
		name   string
		chart  KargoChart
		assert func(*testing.T, helmChart)
	}{
		{
			name:  "defaults",
			chart: KargoChart{},
			assert: func(t *testing.T, chart helmChart) {
				require.Equal(
					t,
					helmChart{
						releaseName: "kargo",
						chart:       "oci://ghcr.io/akuity/kargo-charts/kargo",
						namespace:   "kargo",
						timeout:     "10m",
						valuesFiles: []string{},
					},
					chart,
				)
			},
		},
		{
			name: "overrides",
			chart: KargoChart{
				ReleaseName:  "my-kargo",
				Chart:        "../../charts/kargo",
				Namespace:    "my-namespace",
				Version:      "1.12.8",
				RepoName:     "repo",
				RepoURL:      "https://example.com/charts",
				Timeout:      "5m",
				Image:        "kargo:dev",
				ValuesFiles:  []string{"~/values.yaml", "values.test.yaml"},
				Set:          []string{"image.tag=dev"},
				ServerSide:   "false",
				NoWait:       true,
				PostRenderer: &HelmPostRenderer{Name: "drop-resources"},
			},
			assert: func(t *testing.T, chart helmChart) {
				require.Equal(
					t,
					helmChart{
						releaseName: "my-kargo",
						chart:       "../../charts/kargo",
						namespace:   "my-namespace",
						version:     "1.12.8",
						repoName:    "repo",
						repoURL:     "https://example.com/charts",
						timeout:     "5m",
						valuesFiles: []string{
							filepath.Join("/home/test", "values.yaml"),
							"values.test.yaml",
						},
						setValues:    []string{"image.tag=dev"},
						serverSide:   "false",
						noWait:       true,
						postRenderer: &HelmPostRenderer{Name: "drop-resources"},
					},
					chart,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("HOME", "/home/test")
			testCase.assert(t, testCase.chart.helmChart())
		})
	}
}

func TestKargoChartHelmRelease(t *testing.T) {
	name, namespace := KargoChart{}.HelmRelease()
	require.Equal(t, "kargo", name)
	require.Equal(t, "kargo", namespace)

	name, namespace = KargoChart{ReleaseName: "r", Namespace: "ns"}.HelmRelease()
	require.Equal(t, "r", name)
	require.Equal(t, "ns", namespace)
}

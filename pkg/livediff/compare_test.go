package livediff

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestCompare(t *testing.T) {
	deployment := func(replicas int64, image string, extraEnv ...map[string]any) map[string]any {
		env := []any{map[string]any{"name": "A", "value": "1"}}
		for _, e := range extraEnv {
			env = append(env, e)
		}
		return map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "app", "namespace": "ns"},
			"spec": map[string]any{
				"replicas": replicas,
				"template": map[string]any{
					"spec": map[string]any{
						"containers": []any{map[string]any{
							"name":  "app",
							"image": image,
							"env":   env,
						}},
					},
				},
			},
		}
	}
	withLiveNoise := func(obj map[string]any) map[string]any {
		obj["status"] = map[string]any{"readyReplicas": int64(1)}
		md := obj["metadata"].(map[string]any) // nolint: forcetypeassert
		md["uid"] = "1234"
		md["resourceVersion"] = "42"
		md["annotations"] = map[string]any{"deployment.kubernetes.io/revision": "3"}
		spec := obj["spec"].(map[string]any) // nolint: forcetypeassert
		spec["revisionHistoryLimit"] = int64(10)
		return obj
	}

	testCases := []struct {
		name    string
		desired map[string]any
		live    map[string]any
		assert  func(*testing.T, ResourceDiff, error)
	}{
		{
			name:    "missing",
			desired: deployment(1, "nginx:1"),
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusMissing, res.Status)
				require.Equal(t, "Deployment", res.Kind)
				require.Equal(t, "apps", res.Group)
				require.Equal(t, "v1", res.Version)
				require.Contains(t, res.Desired, "nginx:1")
				require.Empty(t, res.Live)
			},
		},
		{
			name:    "synced despite fields set by the cluster",
			desired: deployment(1, "nginx:1"),
			live:    withLiveNoise(deployment(1, "nginx:1")),
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusSynced, res.Status)
				require.Equal(t, res.Desired, res.Live)
				require.NotContains(t, res.Live, "readyReplicas")
				require.NotContains(t, res.Live, "resourceVersion")
			},
		},
		{
			name:    "drifted value",
			desired: deployment(1, "nginx:1"),
			live:    withLiveNoise(deployment(3, "nginx:1")),
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.Contains(t, res.Desired, "replicas: 1")
				require.Contains(t, res.Live, "replicas: 3")
			},
		},
		{
			name:    "drifted by an added list element",
			desired: deployment(1, "nginx:1"),
			live: withLiveNoise(deployment(
				1, "nginx:1", map[string]any{"name": "DEBUG", "value": "true"},
			)),
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.Contains(t, res.Live, "DEBUG")
			},
		},
		{
			name: "secret values are redacted",
			desired: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata":   map[string]any{"name": "s"},
				"stringData": map[string]any{"same": "x", "changed": "old"},
			},
			live: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata":   map[string]any{"name": "s"},
				"data": map[string]any{
					"same":    "eA==", // x
					"changed": "bmV3", // new
					"extra":   "eQ==",
				},
			},
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
				for _, s := range []string{"eA==", "bmV3", "eQ==", "b2xk", "old", "new"} {
					require.NotContains(t, res.Desired, s)
					require.NotContains(t, res.Live, s)
				}
				require.Contains(t, res.Desired, "same: <redacted>")
				require.Contains(t, res.Live, "same: <redacted>")
				require.Contains(t, res.Desired, "changed: '<redacted: differs from live>'")
				require.Contains(t, res.Live, "changed: '<redacted: differs from desired>'")
				// Keys only the live Secret has are outside the desired shape.
				require.NotContains(t, res.Desired, "extra")
				require.NotContains(t, res.Live, "extra")
			},
		},
		{
			name: "missing secret does not reveal its data through annotations",
			desired: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata": map[string]any{
					"name": "s",
					"annotations": map[string]any{
						"kubectl.kubernetes.io/last-applied-configuration": `{"stringData":{"k":"s3cr3t"}}`,
					},
				},
				"stringData": map[string]any{"k": "s3cr3t"},
			},
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusMissing, res.Status)
				require.NotContains(t, res.Desired, "s3cr3t")
				require.Contains(t, res.Desired, "kubectl.kubernetes.io/last-applied-configuration")
			},
		},
		{
			name: "existing secret does not reveal its data through metadata",
			desired: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata":   map[string]any{"name": "s"},
				"data":       map[string]any{"k": "eA=="},
			},
			live: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata": map[string]any{
					"name": "s",
					"annotations": map[string]any{
						"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"k":"eA=="}}`,
					},
					"managedFields": []any{map[string]any{
						"manager":    "kubectl-client-side-apply",
						"operation":  "Update",
						"fieldsType": "FieldsV1",
						"fieldsV1": map[string]any{
							"f:metadata": map[string]any{
								"f:annotations": map[string]any{
									".": map[string]any{},
									"f:kubectl.kubernetes.io/last-applied-configuration": map[string]any{},
								},
							},
						},
					}},
				},
				"data": map[string]any{"k": "eA=="},
			},
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.NotContains(t, res.Live, "eA==")
				require.Contains(t, res.Live, "last-applied-configuration: <redacted>")
				require.NotContains(t, res.Live, "managedFields")
			},
		},
		{
			name: "large integers keep their precision",
			desired: map[string]any{
				"apiVersion": "example.com/v1",
				"kind":       "Counter",
				"metadata":   map[string]any{"name": "c"},
				"spec":       map[string]any{"value": int64(9007199254740992), "ratio": 1.0},
			},
			live: map[string]any{
				"apiVersion": "example.com/v1",
				"kind":       "Counter",
				"metadata":   map[string]any{"name": "c"},
				"spec":       map[string]any{"value": int64(9007199254740993), "ratio": int64(1)},
			},
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.Contains(t, res.Desired, "value: 9007199254740992")
				require.Contains(t, res.Live, "value: 9007199254740993")
				// 1.0 and 1 are the same number
				require.Contains(t, res.Live, "ratio: 1\n")
				require.Contains(t, res.Desired, "ratio: 1\n")
			},
		},
		{
			name: "reordered environment variables",
			desired: map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata":   map[string]any{"name": "p"},
				"spec": map[string]any{"containers": []any{map[string]any{
					"name": "app",
					"env": []any{
						map[string]any{"name": "A", "value": "x"},
						map[string]any{"name": "B", "value": "$(A)"},
					},
				}}},
			},
			live: map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata":   map[string]any{"name": "p"},
				"spec": map[string]any{"containers": []any{map[string]any{
					"name": "app",
					"env": []any{
						map[string]any{"name": "B", "value": "$(A)"},
						map[string]any{"name": "A", "value": "x"},
					},
				}}},
			},
			assert: func(t *testing.T, res ResourceDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, ResourceStatusDrifted, res.Status)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var live *unstructured.Unstructured
			if testCase.live != nil {
				live = &unstructured.Unstructured{Object: testCase.live}
			}
			res, err := Compare(&unstructured.Unstructured{Object: testCase.desired}, live)
			testCase.assert(t, res, err)
		})
	}
}

func TestProject(t *testing.T) {
	testCases := []struct {
		name     string
		desired  any
		live     any
		expected any
	}{
		{
			name:     "scalar",
			desired:  "a",
			live:     "b",
			expected: "b",
		},
		{
			name:     "map keeps only desired keys",
			desired:  map[string]any{"a": 1.0},
			live:     map[string]any{"a": 2.0, "b": 3.0},
			expected: map[string]any{"a": 2.0},
		},
		{
			name:     "map key missing from live",
			desired:  map[string]any{"a": 1.0, "b": 1.0},
			live:     map[string]any{"a": 1.0},
			expected: map[string]any{"a": 1.0},
		},
		{
			name:     "type mismatch returns live",
			desired:  map[string]any{"a": 1.0},
			live:     "x",
			expected: "x",
		},
		{
			name:     "unnamed list by index keeps extra live elements",
			desired:  []any{map[string]any{"a": 1.0}},
			live:     []any{map[string]any{"a": 1.0, "z": 0.0}, "extra"},
			expected: []any{map[string]any{"a": 1.0}, "extra"},
		},
		{
			name: "named list matched by name regardless of order",
			desired: []any{
				map[string]any{"name": "x", "v": 1.0},
				map[string]any{"name": "y", "v": 2.0},
			},
			live: []any{
				map[string]any{"name": "z", "v": 9.0},
				map[string]any{"name": "y", "v": 2.0, "d": 0.0},
				map[string]any{"name": "x", "v": 1.0},
			},
			expected: []any{
				map[string]any{"name": "x", "v": 1.0},
				map[string]any{"name": "y", "v": 2.0},
				map[string]any{"name": "z", "v": 9.0},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, project(testCase.desired, testCase.live))
		})
	}
}

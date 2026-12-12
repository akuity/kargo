package livediff

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestCompare_foreignFields(t *testing.T) {
	desired := func() *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "app", "namespace": "ns"},
			"spec": map[string]any{
				"replicas": int64(1),
				"template": map[string]any{
					"spec": map[string]any{
						"containers": []any{map[string]any{
							"name":  "app",
							"image": "nginx:1",
						}},
					},
				},
			},
		}}
	}
	live := func(managed ...metav1.ManagedFieldsEntry) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":        "app",
				"namespace":   "ns",
				"annotations": map[string]any{"team": "sre"},
			},
			"spec": map[string]any{
				"replicas":                int64(1),
				"progressDeadlineSeconds": int64(600),
				"template": map[string]any{
					"spec": map[string]any{
						"containers": []any{map[string]any{
							"name":                   "app",
							"image":                  "nginx:1",
							"imagePullPolicy":        "IfNotPresent",
							"terminationMessagePath": "/dev/termination-log",
							"env": []any{
								map[string]any{"name": "DEBUG", "value": "true"},
							},
						}},
					},
				},
			},
			"status": map[string]any{"replicas": int64(1)},
		}}
		u.SetManagedFields(managed)
		return u
	}
	entry := func(manager, subresource, fields string) metav1.ManagedFieldsEntry {
		return metav1.ManagedFieldsEntry{
			Manager:     manager,
			Operation:   metav1.ManagedFieldsOperationUpdate,
			Subresource: subresource,
			FieldsType:  "FieldsV1",
			FieldsV1:    metav1.NewFieldsV1(fields),
		}
	}
	const envFields = `{"f:spec":{"f:template":{"f:spec":{"f:containers":` +
		`{"k:{\"name\":\"app\"}":{"f:env":{".":{},"k:{\"name\":\"DEBUG\"}":` +
		`{".":{},"f:name":{},"f:value":{}}}}}}}}}`

	testCases := []struct {
		name   string
		live   *unstructured.Unstructured
		assert func(*testing.T, ResourceDiff)
	}{
		{
			name: "fields without a foreign owner are ignored",
			live: live(),
			assert: func(t *testing.T, res ResourceDiff) {
				require.Equal(t, ResourceStatusSynced, res.Status)
			},
		},
		{
			name: "fields owned by the GitOps agent or set via status are ignored",
			live: live(
				entry(
					"argocd-controller", "",
					`{"f:spec":{"f:progressDeadlineSeconds":{}},`+
						`"f:metadata":{"f:annotations":{"f:team":{}}}}`,
				),
				entry("kube-controller-manager", "status", `{"f:status":{"f:replicas":{}}}`),
			),
			assert: func(t *testing.T, res ResourceDiff) {
				require.Equal(t, ResourceStatusSynced, res.Status)
			},
		},
		{
			name: "environment variable added with kubectl",
			live: live(entry("kubectl-set", "", envFields)),
			assert: func(t *testing.T, res ResourceDiff) {
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.Contains(t, res.Live, "name: DEBUG")
				require.NotContains(t, res.Live, "imagePullPolicy")
				require.NotContains(t, res.Live, "terminationMessagePath")
			},
		},
		{
			name: "annotation added with kubectl edit",
			live: live(entry(
				"kubectl-edit", "",
				`{"f:metadata":{"f:annotations":{".":{},"f:team":{}}}}`,
			)),
			assert: func(t *testing.T, res ResourceDiff) {
				require.Equal(t, ResourceStatusDrifted, res.Status)
				require.Contains(t, res.Live, "team: sre")
				require.NotContains(t, res.Live, "progressDeadlineSeconds")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			res, err := Compare(desired(), testCase.live)
			require.NoError(t, err)
			testCase.assert(t, res)
		})
	}
}

func TestCompare_foreignFieldsInListsKeyedByOtherFields(t *testing.T) {
	// A container's ports are keyed by containerPort and protocol, and the
	// port in Git has no name.
	pod := func(port map[string]any) map[string]any {
		return map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata":   map[string]any{"name": "app", "namespace": "ns"},
			"spec": map[string]any{
				"containers": []any{map[string]any{
					"name":  "app",
					"ports": []any{port},
				}},
			},
		}
	}
	desired := &unstructured.Unstructured{Object: pod(map[string]any{
		"containerPort": int64(8080),
	})}
	live := &unstructured.Unstructured{Object: pod(map[string]any{
		"containerPort": int64(8080),
		"protocol":      "TCP",
		"hostPort":      int64(80),
	})}
	live.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:    "kubectl-edit",
		Operation:  metav1.ManagedFieldsOperationUpdate,
		FieldsType: "FieldsV1",
		FieldsV1: metav1.NewFieldsV1(
			`{"f:spec":{"f:containers":{"k:{\"name\":\"app\"}":{"f:ports":` +
				`{"k:{\"containerPort\":8080,\"protocol\":\"TCP\"}":{"f:hostPort":{}}}}}}}`,
		),
	}})

	res, err := Compare(desired, live)
	require.NoError(t, err)
	require.Equal(t, ResourceStatusDrifted, res.Status)
	require.Contains(t, res.Live, "hostPort: 80")
	// Defaulted, not set by anyone
	require.NotContains(t, res.Live, "protocol")
}

func TestCompare_statusOwnedThroughUpdate(t *testing.T) {
	// A custom resource without a status subresource: a controller sets
	// status with a regular update.
	obj := func() map[string]any {
		return map[string]any{
			"apiVersion": "example.com/v1",
			"kind":       "Widget",
			"metadata":   map[string]any{"name": "w", "namespace": "ns"},
			"spec":       map[string]any{"size": int64(1)},
		}
	}
	live := &unstructured.Unstructured{Object: obj()}
	live.Object["status"] = map[string]any{"ready": true}
	live.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:    "widget-controller",
		Operation:  metav1.ManagedFieldsOperationUpdate,
		FieldsType: "FieldsV1",
		FieldsV1:   metav1.NewFieldsV1(`{"f:status":{".":{},"f:ready":{}}}`),
	}})

	res, err := Compare(&unstructured.Unstructured{Object: obj()}, live)
	require.NoError(t, err)
	require.Equal(t, ResourceStatusSynced, res.Status)
	require.NotContains(t, res.Live, "status")
}

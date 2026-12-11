package livediff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestDiffer_Diff(t *testing.T) {
	stage := types.NamespacedName{Namespace: "proj", Name: "test"}
	appKey := types.NamespacedName{Namespace: "argocd", Name: "app"}

	newApp := func(mutate func(map[string]any)) *unstructured.Unstructured {
		obj := map[string]any{
			"apiVersion": "argoproj.io/v1alpha1",
			"kind":       "Application",
			"metadata": map[string]any{
				"name":      appKey.Name,
				"namespace": appKey.Namespace,
				"annotations": map[string]any{
					kargoapi.AnnotationKeyAuthorizedStage: "proj:test",
				},
			},
			"spec": map[string]any{
				"destination": map[string]any{
					"server":    inClusterServer,
					"namespace": "guestbook",
				},
				"source": map[string]any{
					"repoURL":        "https://git.example.com/repo.git",
					"path":           "env/test",
					"targetRevision": "stage/test",
				},
			},
			"status": map[string]any{
				"sync": map[string]any{"revision": "synced-sha"},
			},
		}
		if mutate != nil {
			mutate(obj)
		}
		return &unstructured.Unstructured{Object: obj}
	}

	const manifests = `apiVersion: v1
kind: ConfigMap
metadata:
  name: same
data:
  a: "1"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: drifted
data:
  a: "1"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: missing
data:
  a: "1"
`
	liveObjs := []client.Object{
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "guestbook", Name: "same"},
			Data:       map[string]string{"a": "1"},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "guestbook", Name: "drifted"},
			Data:       map[string]string{"a": "2"},
		},
	}

	var checkedOut []string
	checkout := func(_ context.Context, _, repoURL, revision string) (string, func(), error) {
		checkedOut = append(checkedOut, repoURL+"@"+revision)
		dir := t.TempDir()
		path := filepath.Join(dir, "env", "test")
		if err := os.MkdirAll(path, 0o755); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(path, "all.yaml"), []byte(manifests), 0o600); err != nil {
			return "", nil, err
		}
		return dir, func() {}, nil
	}

	testCases := []struct {
		name     string
		app      *unstructured.Unstructured
		checkout Checkout
		revs     []string
		assert   func(*testing.T, ApplicationDiff, error)
	}{
		{
			name: "application not found",
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, "Argo CD Application not found", res.Error)
			},
		},
		{
			name: "application not annotated",
			app: newApp(func(o map[string]any) {
				unstructured.RemoveNestedField(o, "metadata", "annotations")
			}),
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "does not have the")
				require.Empty(t, res.Resources)
			},
		},
		{
			name: "application authorizes another stage",
			app: newApp(func(o map[string]any) {
				_ = unstructured.SetNestedField(
					o, "proj:prod", "metadata", "annotations", kargoapi.AnnotationKeyAuthorizedStage,
				)
			}),
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "does not authorize Stage")
				require.Empty(t, res.Resources)
			},
		},
		{
			name: "remote destination",
			app: newApp(func(o map[string]any) {
				_ = unstructured.SetNestedField(
					o, "https://remote:6443", "spec", "destination", "server",
				)
			}),
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "is not supported")
			},
		},
		{
			name: "helm chart source",
			app: newApp(func(o map[string]any) {
				_ = unstructured.SetNestedField(o, "nginx", "spec", "source", "chart")
			}),
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "Helm chart")
			},
		},
		{
			name: "checkout fails",
			app:  newApp(nil),
			checkout: func(context.Context, string, string, string) (string, func(), error) {
				return "", nil, errors.New("boom")
			},
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "boom")
				require.Len(t, res.Sources, 1)
			},
		},
		{
			name: "success with desired revision",
			app:  newApp(nil),
			revs: []string{"promoted-sha"},
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Empty(t, res.Error)
				require.Equal(t, []SourceRef{{
					RepoURL:  "https://git.example.com/repo.git",
					Path:     "env/test",
					Revision: "promoted-sha",
				}}, res.Sources)
				require.Len(t, res.Resources, 3)
				statuses := map[string]ResourceStatus{}
				for _, r := range res.Resources {
					require.Equal(t, "guestbook", r.Namespace)
					statuses[r.Name] = r.Status
				}
				require.Equal(t, map[string]ResourceStatus{
					"same":    ResourceStatusSynced,
					"drifted": ResourceStatusDrifted,
					"missing": ResourceStatusMissing,
				}, statuses)
			},
		},
		{
			name: "falls back to synced revision",
			app:  newApp(nil),
			assert: func(t *testing.T, res ApplicationDiff, err error) {
				require.NoError(t, err)
				require.Equal(t, "synced-sha", res.Sources[0].Revision)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			mapper := meta.NewDefaultRESTMapper(nil)
			mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
			mapper.Add(applicationGVK, meta.RESTScopeNamespace)
			scheme.AddKnownTypeWithName(applicationGVK, &unstructured.Unstructured{})
			scheme.AddKnownTypeWithName(
				schema.GroupVersionKind{
					Group:   applicationGVK.Group,
					Version: applicationGVK.Version,
					Kind:    applicationGVK.Kind + "List",
				},
				&unstructured.UnstructuredList{},
			)
			builder := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRESTMapper(mapper).
				WithObjects(liveObjs...)
			if testCase.app != nil {
				builder = builder.WithObjects(testCase.app)
			}
			c := builder.Build()
			co := testCase.checkout
			if co == nil {
				co = checkout
			}
			res, err := NewDiffer(c, c, co).Diff(
				context.Background(),
				Request{
					Stage:            stage,
					Application:      appKey,
					DesiredRevisions: testCase.revs,
				},
			)
			testCase.assert(t, res, err)
		})
	}
	require.NotEmpty(t, checkedOut)
}

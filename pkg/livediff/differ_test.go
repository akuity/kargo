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

const (
	testRepoURL  = "https://git.example.com/repo.git"
	testRepoURL2 = "https://git.example.com/other.git"
	promotedSHA  = "1111111111111111111111111111111111111111"
	promotedSHA2 = "2222222222222222222222222222222222222222"
	syncedSHA    = "3333333333333333333333333333333333333333"
	syncedSHA2   = "4444444444444444444444444444444444444444"
)

const testManifests = `apiVersion: v1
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

// fakeCheckout returns a Checkout that writes manifests to whatever path is
// checked out, and records each checkout as repoURL@revision.
func fakeCheckout(t *testing.T, manifests string, paths ...string) (Checkout, *[]string) {
	var checkedOut []string
	return func(_ context.Context, _, repoURL, revision string) (string, func(), error) {
		checkedOut = append(checkedOut, repoURL+"@"+revision)
		dir := t.TempDir()
		for _, p := range paths {
			path := filepath.Join(dir, filepath.FromSlash(p))
			if err := os.MkdirAll(path, 0o755); err != nil {
				return "", nil, err
			}
			if err := os.WriteFile(
				filepath.Join(path, "all.yaml"), []byte(manifests), 0o600,
			); err != nil {
				return "", nil, err
			}
		}
		return dir, func() {}, nil
	}, &checkedOut
}

func mustSet(t *testing.T, obj map[string]any, value any, fields ...string) {
	t.Helper()
	require.NoError(t, unstructured.SetNestedField(obj, value, fields...))
}

func TestDiffer_Diff(t *testing.T) {
	stage := types.NamespacedName{Namespace: "proj", Name: "test"}
	appKey := types.NamespacedName{Namespace: "argocd", Name: "app"}

	newApp := func(t *testing.T, mutate func(map[string]any)) *unstructured.Unstructured {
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
					"repoURL":        testRepoURL,
					"path":           "env/test",
					"targetRevision": "stage/test",
				},
			},
			"status": map[string]any{
				"sync": map[string]any{"revision": syncedSHA},
			},
		}
		if mutate != nil {
			mutate(obj)
		}
		require.NotNil(t, obj)
		return &unstructured.Unstructured{Object: obj}
	}

	// multiSource gives the Application two sources, repo then other, in
	// that order, and puts its last sync in status the way Argo CD does for
	// multi-source Applications.
	multiSource := func(t *testing.T, o map[string]any) {
		unstructured.RemoveNestedField(o, "spec", "source")
		mustSet(t, o, []any{
			map[string]any{"repoURL": testRepoURL, "path": "env/test"},
			map[string]any{"repoURL": testRepoURL2, "path": "env/test"},
		}, "spec", "sources")
		unstructured.RemoveNestedField(o, "status", "sync", "revision")
		mustSet(t, o, []any{syncedSHA, syncedSHA2}, "status", "sync", "revisions")
	}

	tracked := func(name string) map[string]string {
		return map[string]string{trackingIDAnnotation: "app:/ConfigMap:guestbook/" + name}
	}
	liveObjs := []client.Object{
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:   "guestbook",
				Name:        "same",
				Annotations: tracked("same"),
			},
			Data: map[string]string{"a": "1"},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:   "guestbook",
				Name:        "drifted",
				Annotations: tracked("drifted"),
			},
			Data: map[string]string{"a": "2"},
		},
		// Tracked through the instance label configured in argocd-cm
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "guestbook",
				Name:      "labeled",
				Labels:    map[string]string{"example.com/app": "app"},
			},
			Data: map[string]string{"a": "1"},
		},
		// Not tracked by the Application
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "guestbook", Name: "unmanaged"},
			Data:       map[string]string{"token": "s3cr3t"},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "other-team", Name: "victim"},
			Data:       map[string]string{"token": "s3cr3t"},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "argocd", Name: argocdConfigMapName},
			Data:       map[string]string{instanceLabelKeyConfigKey: "example.com/app"},
		},
	}

	const outOfScopeManifests = testManifests + `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: labeled
data:
  a: "1"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: unmanaged
data:
  token: guess
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: victim
  namespace: other-team
data:
  token: guess
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: absent
  namespace: other-team
---
apiVersion: v1
kind: Namespace
metadata:
  name: other-team
`

	requireNotCheckedOut := func(t *testing.T, checkedOut []string) {
		t.Helper()
		require.Empty(t, checkedOut, "a rejected Application must not be checked out")
	}

	testCases := []struct {
		name      string
		app       func(*testing.T) *unstructured.Unstructured
		manifests string
		revs      []string
		checkout  Checkout
		assert    func(t *testing.T, res ApplicationDiff, err error, checkedOut []string)
	}{
		{
			name: "application not found",
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, "Argo CD Application not found", res.Error)
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "application not annotated",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					unstructured.RemoveNestedField(o, "metadata", "annotations")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "does not have the")
				require.Empty(t, res.Resources)
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "application authorizes another stage",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(
						t, o, "proj:prod",
						"metadata", "annotations", kargoapi.AnnotationKeyAuthorizedStage,
					)
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "does not authorize Stage")
				require.Empty(t, res.Resources)
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "remote destination",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, "https://remote:6443", "spec", "destination", "server")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "is not supported")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "destination sets both server and name",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, "https://remote:6443", "spec", "destination", "server")
					mustSet(t, o, inClusterName, "spec", "destination", "name")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "both a server and a name")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "malformed destination namespace",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, int64(42), "spec", "destination", "namespace")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "spec.destination.namespace is malformed")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "helm chart source",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, "nginx", "spec", "source", "chart")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "Helm chart")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "repository URL with credentials",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(
						t, o, "https://user:s3cr3t@git.example.com/repo.git",
						"spec", "source", "repoURL",
					)
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "contains credentials")
				require.NotContains(t, res.Error, "s3cr3t")
				require.Empty(t, res.Sources)
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "directory options",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, true, "spec", "source", "directory", "recurse")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "directory options")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name: "empty directory defaults are fine",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, map[string]any{
						"recurse": false,
						"jsonnet": map[string]any{"tlas": []any{}},
					}, "spec", "source", "directory")
				})
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, _ []string) {
				require.NoError(t, err)
				require.Empty(t, res.Error)
			},
		},
		{
			name: "checkout fails",
			app:  func(t *testing.T) *unstructured.Unstructured { return newApp(t, nil) },
			checkout: func(context.Context, string, string, string) (string, func(), error) {
				return "", nil, errors.New("boom")
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, _ []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "boom")
				require.Len(t, res.Sources, 1)
			},
		},
		{
			name: "success with desired revision",
			app:  func(t *testing.T) *unstructured.Unstructured { return newApp(t, nil) },
			revs: []string{promotedSHA},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Empty(t, res.Error)
				require.Equal(t, []string{testRepoURL + "@" + promotedSHA}, checkedOut)
				require.Equal(t, []SourceRef{{
					RepoURL:  testRepoURL,
					Path:     "env/test",
					Revision: promotedSHA,
					Promoted: true,
				}}, res.Sources)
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
			app:  func(t *testing.T) *unstructured.Unstructured { return newApp(t, nil) },
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, []string{testRepoURL + "@" + syncedSHA}, checkedOut)
				require.Equal(t, syncedSHA, res.Sources[0].Revision)
				require.False(t, res.Sources[0].Promoted)
			},
		},
		{
			name: "falls back to target revision",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					unstructured.RemoveNestedField(o, "status")
				})
			},
			assert: func(t *testing.T, _ ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, []string{testRepoURL + "@stage/test"}, checkedOut)
			},
		},
		{
			name: "spec.sources takes precedence over spec.source",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					mustSet(t, o, []any{
						map[string]any{"repoURL": testRepoURL2, "path": "env/test"},
					}, "spec", "sources")
				})
			},
			revs: []string{promotedSHA},
			assert: func(t *testing.T, _ ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, []string{testRepoURL2 + "@" + promotedSHA}, checkedOut)
			},
		},
		{
			name: "multi-source falls back to per-source sync revisions",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) { multiSource(t, o) })
			},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, []string{
					testRepoURL + "@" + syncedSHA,
					testRepoURL2 + "@" + syncedSHA2,
				}, checkedOut)
				require.False(t, res.Sources[0].Promoted)
			},
		},
		{
			name: "multi-source with promoted revisions in current order",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					multiSource(t, o)
					mustSet(t, o, []any{promotedSHA, promotedSHA2}, "status", "sync", "revisions")
				})
			},
			revs: []string{promotedSHA, promotedSHA2},
			assert: func(t *testing.T, _ ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Equal(t, []string{
					testRepoURL + "@" + promotedSHA,
					testRepoURL2 + "@" + promotedSHA2,
				}, checkedOut)
			},
		},
		{
			name: "multi-source reordered since the promotion binds through history",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) {
					multiSource(t, o)
					// The Promotion saw [other, repo]; the sources are now
					// [repo, other].
					mustSet(t, o, []any{
						map[string]any{
							"revisions": []any{promotedSHA, promotedSHA2},
							"sources": []any{
								map[string]any{"repoURL": testRepoURL2, "path": "env/test"},
								map[string]any{"repoURL": testRepoURL, "path": "env/test"},
							},
						},
					}, "status", "history")
				})
			},
			revs: []string{promotedSHA, promotedSHA2},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Empty(t, res.Error)
				require.Equal(t, []string{
					testRepoURL + "@" + promotedSHA2,
					testRepoURL2 + "@" + promotedSHA,
				}, checkedOut)
				require.True(t, res.Sources[0].Promoted)
				require.True(t, res.Sources[1].Promoted)
			},
		},
		{
			name: "multi-source reordered without history is not compared",
			app: func(t *testing.T) *unstructured.Unstructured {
				return newApp(t, func(o map[string]any) { multiSource(t, o) })
			},
			revs: []string{promotedSHA, promotedSHA2},
			assert: func(t *testing.T, res ApplicationDiff, err error, checkedOut []string) {
				require.NoError(t, err)
				require.Contains(t, res.Error, "cannot be matched")
				requireNotCheckedOut(t, checkedOut)
			},
		},
		{
			name:      "resources the application does not track are not compared",
			app:       func(t *testing.T) *unstructured.Unstructured { return newApp(t, nil) },
			manifests: outOfScopeManifests,
			revs:      []string{promotedSHA},
			assert: func(t *testing.T, res ApplicationDiff, err error, _ []string) {
				require.NoError(t, err)
				statuses := map[string]ResourceStatus{}
				for _, r := range res.Resources {
					statuses[r.Name] = r.Status
					require.NotContains(t, r.Live, "s3cr3t")
				}
				require.Equal(t, map[string]ResourceStatus{
					"same":    ResourceStatusSynced,
					"drifted": ResourceStatusDrifted,
					"missing": ResourceStatusMissing,
					"labeled": ResourceStatusSynced,
				}, statuses)
				// The same message for objects that exist and for ones that
				// do not, so that it reveals nothing about either.
				require.Contains(
					t, res.Error,
					"ConfigMap guestbook/unmanaged, ConfigMap other-team/victim, "+
						"ConfigMap other-team/absent, Namespace other-team",
				)
				require.NotContains(t, res.Error, "s3cr3t")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			mapper := meta.NewDefaultRESTMapper(nil)
			mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
			mapper.Add(corev1.SchemeGroupVersion.WithKind("Namespace"), meta.RESTScopeRoot)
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
				builder = builder.WithObjects(testCase.app(t))
			}
			c := builder.Build()
			manifests := testCase.manifests
			if manifests == "" {
				manifests = testManifests
			}
			co, checkedOut := fakeCheckout(t, manifests, "env/test")
			if testCase.checkout != nil {
				co = testCase.checkout
			}
			res, err := NewDiffer(c, "argocd", c, co).Diff(
				context.Background(),
				Request{
					Stage:            stage,
					Application:      appKey,
					DesiredRevisions: testCase.revs,
				},
			)
			testCase.assert(t, res, err, *checkedOut)
		})
	}
}

func TestDiffer_Diff_cachesCommits(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("ConfigMap"), meta.RESTScopeNamespace)
	mapper.Add(applicationGVK, meta.RESTScopeNamespace)
	scheme.AddKnownTypeWithName(applicationGVK, &unstructured.Unstructured{})
	app := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Application",
		"metadata": map[string]any{
			"name":      "app",
			"namespace": "argocd",
			"annotations": map[string]any{
				kargoapi.AnnotationKeyAuthorizedStage: "proj:test",
			},
		},
		"spec": map[string]any{
			"destination": map[string]any{"server": inClusterServer, "namespace": "guestbook"},
			"source": map[string]any{
				"repoURL":        testRepoURL,
				"path":           "env/test",
				"targetRevision": "main",
			},
		},
	}}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRESTMapper(mapper).
		WithObjects(app).
		Build()
	co, checkedOut := fakeCheckout(t, testManifests, "env/test")
	d := NewDiffer(c, "argocd", c, co)
	req := Request{
		Stage:            types.NamespacedName{Namespace: "proj", Name: "test"},
		Application:      types.NamespacedName{Namespace: "argocd", Name: "app"},
		DesiredRevisions: []string{promotedSHA},
	}
	for range 2 {
		res, err := d.Diff(context.Background(), req)
		require.NoError(t, err)
		require.Len(t, res.Resources, 3)
		// Cached manifests are copies; defaulting a namespace must not leak
		// into the cache.
		require.Equal(t, "guestbook", res.Resources[0].Namespace)
	}
	require.Len(t, *checkedOut, 1)

	// A branch is not cached, since what it holds can change.
	req.DesiredRevisions = nil
	for range 2 {
		_, err := d.Diff(context.Background(), req)
		require.NoError(t, err)
	}
	require.Len(t, *checkedOut, 3)
}

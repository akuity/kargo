package livediff

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestLoadManifests(t *testing.T) {
	testCases := []struct {
		name   string
		files  map[string]string
		assert func(*testing.T, []*unstructured.Unstructured, error)
	}{
		{
			name: "plain directory",
			files: map[string]string{
				"b.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n" +
					"---\n# just a comment\n---\n" +
					"apiVersion: v1\nkind: Service\nmetadata:\n  name: b\n",
				"a.yml":        "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n",
				"README.md":    "not a manifest",
				"values.yaml":  "replicas: 3\n",
				".hidden.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hidden\n",
				"sub/c.yaml":   "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n",
			},
			assert: func(t *testing.T, objs []*unstructured.Unstructured, err error) {
				require.NoError(t, err)
				require.Len(t, objs, 3)
				require.Equal(t, "a", objs[0].GetName())
				require.Equal(t, "ConfigMap", objs[1].GetKind())
				require.Equal(t, "Service", objs[2].GetKind())
			},
		},
		{
			name: "list kind is flattened",
			files: map[string]string{
				"list.yaml": "apiVersion: v1\nkind: List\nitems:\n" +
					"- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: one\n" +
					"- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: two\n",
			},
			assert: func(t *testing.T, objs []*unstructured.Unstructured, err error) {
				require.NoError(t, err)
				require.Len(t, objs, 2)
				require.Equal(t, "two", objs[1].GetName())
			},
		},
		{
			name: "invalid YAML",
			files: map[string]string{
				"bad.yaml": "kind: [",
			},
			assert: func(t *testing.T, _ []*unstructured.Unstructured, err error) {
				require.ErrorContains(t, err, "bad.yaml")
			},
		},
		{
			name: "kustomization is not supported",
			files: map[string]string{
				"kustomization.yaml": "resources:\n- cm.yaml\n",
				"cm.yaml":            "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n",
			},
			assert: func(t *testing.T, _ []*unstructured.Unstructured, err error) {
				require.ErrorContains(t, err, "Kustomizations are not supported")
			},
		},
		{
			name: "helm chart is not supported",
			files: map[string]string{
				"Chart.yaml":  "apiVersion: v2\nname: app\nversion: 1.0.0\n",
				"values.yaml": "replicas: 1\n",
			},
			assert: func(t *testing.T, _ []*unstructured.Unstructured, err error) {
				require.ErrorContains(t, err, "Helm charts are not supported")
			},
		},
		{
			name: "named resource with items is not flattened",
			files: map[string]string{
				"cr.yaml": "apiVersion: example.com/v1\nkind: Basket\nmetadata:\n" +
					"  name: empty\nitems: []\n",
			},
			assert: func(t *testing.T, objs []*unstructured.Unstructured, err error) {
				require.NoError(t, err)
				require.Len(t, objs, 1)
				require.Equal(t, "empty", objs[0].GetName())
			},
		},
		{
			name: "integers keep their precision",
			files: map[string]string{
				"cr.yaml": "apiVersion: example.com/v1\nkind: Counter\nmetadata:\n" +
					"  name: big\nspec:\n  value: 9007199254740993\n  ratio: 0.5\n",
				"cr.json": `{"apiVersion":"example.com/v1","kind":"Counter",` +
					`"metadata":{"name":"json"},"spec":{"value":9007199254740993}}`,
			},
			assert: func(t *testing.T, objs []*unstructured.Unstructured, err error) {
				require.NoError(t, err)
				require.Len(t, objs, 2)
				for _, obj := range objs {
					v, _, err := unstructured.NestedInt64(obj.Object, "spec", "value")
					require.NoError(t, err)
					require.Equal(t, int64(9007199254740993), v)
				}
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range testCase.files {
				path := filepath.Join(dir, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			}
			objs, err := LoadManifests(dir)
			testCase.assert(t, objs, err)
		})
	}
}

func TestResolvePath(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755))

	testCases := []struct {
		name   string
		path   string
		assert func(*testing.T, string, error)
	}{
		{
			name: "root",
			path: ".",
			assert: func(t *testing.T, p string, err error) {
				require.NoError(t, err)
				root, _ := filepath.EvalSymlinks(dir)
				require.Equal(t, root, p)
			},
		},
		{
			name: "subdirectory",
			path: "a/b",
			assert: func(t *testing.T, p string, err error) {
				require.NoError(t, err)
				require.Equal(t, "b", filepath.Base(p))
			},
		},
		{
			name: "escapes repository",
			path: "../x",
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "outside the repository")
			},
		},
		{
			name: "does not exist",
			path: "nope",
			assert: func(t *testing.T, _ string, err error) {
				require.Error(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			p, err := resolvePath(dir, testCase.path)
			testCase.assert(t, p, err)
		})
	}
}

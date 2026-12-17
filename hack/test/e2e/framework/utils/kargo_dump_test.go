package utils

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestDumpKargo(t *testing.T) {
	logs := func(_ context.Context, namespace, pod, container string) ([]byte, error) {
		if container == "broken" {
			return nil, errors.New("no logs")
		}
		return []byte(namespace + "/" + pod + "/" + container), nil
	}
	readFile := func(t *testing.T, dir string, path ...string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(append([]string{dir}, path...)...))
		require.NoError(t, err)
		return string(data)
	}
	testCases := []struct {
		name    string
		objects []client.Object
		assert  func(*testing.T, string, bool, error)
	}{
		{
			name:    "no Kargo",
			objects: []client.Object{otherCRD},
			assert: func(t *testing.T, dir string, installed bool, err error) {
				require.NoError(t, err)
				require.False(t, installed)
				require.NoDirExists(t, dir)
			},
		},
		{
			name: "Kargo",
			objects: []client.Object{
				kargoCRD("projects", "Project", apiextensionsv1.ClusterScoped),
				kargoCRD("stages", "Stage", apiextensionsv1.NamespaceScoped),
				&kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: "project"}},
				&kargoapi.Stage{ObjectMeta: metav1.ObjectMeta{Namespace: "project", Name: "test"}},
				&corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{
						Name:   "project",
						Labels: map[string]string{kargoapi.LabelKeyProject: "true"},
					},
				},
				&corev1.Event{
					ObjectMeta: metav1.ObjectMeta{Namespace: "project", Name: "event"},
					Message:    "promotion failed",
				},
				&corev1.Event{
					ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "other-event"},
				},
				&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Namespace: "kargo", Name: "controller"},
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{{Name: "init"}},
						Containers:     []corev1.Container{{Name: "main"}, {Name: "broken"}},
					},
				},
			},
			assert: func(t *testing.T, dir string, installed bool, err error) {
				require.NoError(t, err)
				require.True(t, installed)

				require.Contains(t, readFile(t, dir, clusterScopeDir, "Project.yaml"), "name: project")
				stages := readFile(t, dir, "project", "Stage.yaml")
				require.Contains(t, stages, "kind: Stage")
				require.Contains(t, stages, "name: test")
				require.NotContains(t, stages, "managedFields")

				events := readFile(t, dir, "project", "Event.yaml")
				require.Contains(t, events, "kind: Event")
				require.Contains(t, events, "promotion failed")
				require.NoDirExists(t, filepath.Join(dir, "default"))
				require.NoFileExists(t, filepath.Join(dir, "project", "Pod.yaml"))

				require.Equal(t, "kargo/controller/init", readFile(t, dir, "kargo", "logs", "controller_init.log"))
				require.Equal(t, "kargo/controller/main", readFile(t, dir, "kargo", "logs", "controller_main.log"))
				require.Equal(
					t,
					"error getting logs: no logs\n",
					readFile(t, dir, "kargo", "logs", "controller_broken.log"),
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(newDumpTestScheme(t)).
				WithObjects(testCase.objects...).
				Build()
			dir := filepath.Join(t.TempDir(), "dump")
			installed, err := dumpKargo(context.Background(), c, logs, "kargo", dir)
			testCase.assert(t, dir, installed, err)
		})
	}
}

func newDumpTestScheme(t *testing.T) *runtime.Scheme {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))
	return scheme
}

func kargoCRD(
	plural, kind string,
	scope apiextensionsv1.ResourceScope,
) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + "." + kargoGroup},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: kargoGroup,
			Scope: scope,
			Names: apiextensionsv1.CustomResourceDefinitionNames{
				Kind:     kind,
				ListKind: kind + "List",
			},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name:    "v1alpha1",
				Served:  true,
				Storage: true,
			}},
		},
	}
}

var otherCRD = &apiextensionsv1.CustomResourceDefinition{
	ObjectMeta: metav1.ObjectMeta{Name: "certificates.cert-manager.io"},
	Spec:       apiextensionsv1.CustomResourceDefinitionSpec{Group: "cert-manager.io"},
}

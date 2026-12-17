package utils

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/e2e-framework/klient/decoder"
)

func TestMutateProject(t *testing.T) {
	const fixtures = `
apiVersion: kargo.akuity.io/v1alpha1
kind: Project
metadata:
  name: kargo-demo
---
apiVersion: kargo.akuity.io/v1alpha1
kind: ProjectConfig
metadata:
  name: kargo-demo
  namespace: kargo-demo
---
apiVersion: kargo.akuity.io/v1alpha1
kind: Warehouse
metadata:
  name: gits
  namespace: kargo-demo
---
apiVersion: argoproj.io/v1alpha1
kind: AnalysisTemplate
metadata:
  name: wait5
  namespace: kargo-demo
`
	objs, err := decoder.DecodeAll(
		t.Context(),
		strings.NewReader(fixtures),
		MutateProject("freight-test"),
	)
	require.NoError(t, err)
	require.Len(t, objs, 4)

	type nsName struct{ kind, namespace, name string }
	got := make([]nsName, 0, len(objs))
	for _, obj := range objs {
		got = append(got, nsName{
			kind:      obj.GetObjectKind().GroupVersionKind().Kind,
			namespace: obj.GetNamespace(),
			name:      obj.GetName(),
		})
	}
	require.Equal(
		t,
		[]nsName{
			// Cluster-scoped: renamed, no namespace
			{kind: "Project", name: "freight-test"},
			{kind: "ProjectConfig", namespace: "freight-test", name: "freight-test"},
			{kind: "Warehouse", namespace: "freight-test", name: "gits"},
			{kind: "AnalysisTemplate", namespace: "freight-test", name: "wait5"},
		},
		got,
	)
}

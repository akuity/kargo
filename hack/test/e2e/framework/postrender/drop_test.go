package postrender

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseResourceRef(t *testing.T) {
	testCases := []struct {
		name   string
		ref    string
		assert func(*testing.T, ResourceRef, error)
	}{
		{
			name: "valid",
			ref:  "ValidatingAdmissionPolicyBinding/kargo-block-freight-writes",
			assert: func(t *testing.T, ref ResourceRef, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					ResourceRef{Kind: "ValidatingAdmissionPolicyBinding", Name: "kargo-block-freight-writes"},
					ref,
				)
			},
		},
		{
			name: "no name",
			ref:  "ConfigMap/",
			assert: func(t *testing.T, _ ResourceRef, err error) {
				require.ErrorContains(t, err, "expected <Kind>/<name>")
			},
		},
		{
			name: "no separator",
			ref:  "ConfigMap",
			assert: func(t *testing.T, _ ResourceRef, err error) {
				require.ErrorContains(t, err, "expected <Kind>/<name>")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ref, err := ParseResourceRef(testCase.ref)
			testCase.assert(t, ref, err)
		})
	}
}

func TestReplaceResourcesWithoutPrevious(t *testing.T) {
	const manifests = `---
# Source: c/templates/a.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: a
---
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: block
spec:
  policyName: block
---
apiVersion: v1
kind: Secret
metadata:
  name: block
`
	testCases := []struct {
		name   string
		refs   []ResourceRef
		assert func(*testing.T, string, string, error)
	}{
		{
			name: "nothing to drop",
			assert: func(t *testing.T, out, dropped string, err error) {
				require.NoError(t, err)
				require.Empty(t, dropped)
				require.Equal(t, 3, strings.Count(out, "kind:"))
			},
		},
		{
			name: "drop by kind and name",
			refs: []ResourceRef{{Kind: "ValidatingAdmissionPolicyBinding", Name: "block"}},
			assert: func(t *testing.T, out, dropped string, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					"---\napiVersion: admissionregistration.k8s.io/v1\n"+
						"kind: ValidatingAdmissionPolicyBinding\nmetadata:\n  name: block\n"+
						"spec:\n  policyName: block\n",
					dropped,
				)
				require.NotContains(t, out, "ValidatingAdmissionPolicyBinding")
				require.Contains(t, out, "kind: ConfigMap")
				require.Contains(t, out, "kind: Secret")
			},
		},
		{
			name: "missing resource",
			refs: []ResourceRef{
				{Kind: "ConfigMap", Name: "a"},
				{Kind: "ConfigMap", Name: "missing"},
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "resources to drop not found: ConfigMap/missing")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			dropped := &bytes.Buffer{}
			err := ReplaceResources(strings.NewReader(manifests), nil, out, dropped, testCase.refs)
			testCase.assert(t, out.String(), dropped.String(), err)
		})
	}
}

func TestReplaceResources(t *testing.T) {
	const manifests = `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: a
data:
  version: new
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: server
spec:
  replicas: 2
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: block
`
	const previous = `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: a
data:
  version: old
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: server
spec:
  replicas: 1
`
	out := &bytes.Buffer{}
	dropped := &bytes.Buffer{}
	err := ReplaceResources(
		strings.NewReader(manifests),
		strings.NewReader(previous),
		out,
		dropped,
		[]ResourceRef{
			{Kind: "Deployment", Name: "server"},
			{Kind: "ValidatingAdmissionPolicyBinding", Name: "block"},
		},
	)
	require.NoError(t, err)
	// The previous Deployment is kept, the binding not in previous is dropped
	// and other resources are not replaced
	require.Equal(
		t,
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  version: new\n"+
			"---\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: server\nspec:\n  replicas: 1\n",
		out.String(),
	)
	// The new versions of both are saved
	require.Equal(
		t,
		"---\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: server\nspec:\n  replicas: 2\n"+
			"---\napiVersion: admissionregistration.k8s.io/v1\n"+
			"kind: ValidatingAdmissionPolicyBinding\nmetadata:\n  name: block\n",
		dropped.String(),
	)
}

func TestReplaceResourcesInvalidPrevious(t *testing.T) {
	err := ReplaceResources(
		strings.NewReader("kind: ConfigMap\nmetadata:\n  name: a\n"),
		strings.NewReader("kind: [\n"),
		&bytes.Buffer{},
		&bytes.Buffer{},
		[]ResourceRef{{Kind: "ConfigMap", Name: "a"}},
	)
	require.ErrorContains(t, err, "error reading previous manifests")
}

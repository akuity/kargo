package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompare(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name        string
		pkgFiles    map[string]string
		clientFiles map[string]string
		assert      func(*testing.T, []string, error)
	}{
		{
			name: "no types in the package",
			clientFiles: map[string]string{"model_freight.go": `package generated
type Freight struct{}`},
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "no types in")
			},
		},
		{
			name: "malformed client file",
			pkgFiles: map[string]string{"freight_types.go": `package v1alpha1
type Freight struct{}`},
			clientFiles: map[string]string{"model_freight.go": "package generated\ntype"},
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "error parsing")
			},
		},
		{
			name: "shared names compared",
			pkgFiles: map[string]string{
				"freight_types.go": `package v1alpha1
type Freight struct {
	metav1.TypeMeta   ` + "`json:\",inline\"`" + `
	metav1.ObjectMeta ` + "`json:\"metadata,omitempty\"`" + `
	Alias  string ` + "`json:\"alias,omitempty\"`" + `
	Hidden string ` + "`json:\"-\"`" + `
}
type FreightList struct {
	metav1.ListMeta ` + "`json:\"metadata,omitempty\"`" + `
	Items []Freight ` + "`json:\"items\"`" + `
}
type Selector struct {
	*metav1.LabelSelector ` + "`json:\",inline\"`" + `
}
type Phase string`,
				"freight_types_test.go": `package v1alpha1
type Ignored struct{}`,
				"stage_types.go": `package v1alpha1
type Stage struct{}`,
			},
			clientFiles: map[string]string{
				"model_freight.go": `package generated
type Freight struct {
	Alias      *string ` + "`json:\"alias,omitempty\"`" + `
	ApiVersion *string ` + "`json:\"apiVersion,omitempty\"`" + `
	Kind       *string ` + "`json:\"kind,omitempty\"`" + `
	Metadata   *V1ObjectMeta ` + "`json:\"metadata,omitempty\"`" + `
}
type FreightList struct {
	Items    []Freight ` + "`json:\"items,omitempty\"`" + `
	Metadata *V1ListMeta ` + "`json:\"metadata,omitempty\"`" + `
	Continue *string ` + "`json:\"continue,omitempty\"`" + `
}
type Selector struct {
	MatchLabels *map[string]string ` + "`json:\"matchLabels,omitempty\"`" + `
}
type Phase string
type Ignored struct{}`,
				"api_core.go": `package generated
type Stage struct{}`,
			},
			assert: func(t *testing.T, lines []string, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					[]string{
						"SAME Freight",
						"DIFF FreightList only-in-package=[] only-in-client=[continue]",
						"NONSTRUCT Phase package=string client=string",
						"DIFF Selector only-in-package=[<embedded *metav1.LabelSelector>] " +
							"only-in-client=[matchLabels]",
					},
					lines,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			pkgDir := t.TempDir()
			clientDir := t.TempDir()
			writeFiles(t, pkgDir, testCase.pkgFiles)
			writeFiles(t, clientDir, testCase.clientFiles)
			lines, err := compare(pkgDir, clientDir)
			testCase.assert(t, lines, err)
		})
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		require.NoError(
			t,
			os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600),
		)
	}
}

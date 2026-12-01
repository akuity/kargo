package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnusedModels(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name   string
		files  map[string]string
		assert func(*testing.T, []string, error)
	}{
		{
			name: "no Go files",
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "no Go files")
			},
		},
		{
			name:  "malformed file",
			files: map[string]string{"api_core.go": "package generated\nfunc"},
			assert: func(t *testing.T, _ []string, err error) {
				require.ErrorContains(t, err, "error parsing")
			},
		},
		{
			name: "models used by operations or through other models",
			files: map[string]string{
				"api_core.go": `package generated
func GetFreight() (*Freight, error) { return nil, nil }`,
				"model_freight.go": `package generated
type Freight struct{ Origin *FreightOrigin }
type NullableFreight struct{ value *Freight }`,
				"model_freight_origin.go": `package generated
type FreightOrigin struct{ Kind string }`,
			},
			assert: func(t *testing.T, unused []string, err error) {
				require.NoError(t, err)
				require.Empty(t, unused)
			},
		},
		{
			name: "models used only by unused models",
			files: map[string]string{
				"api_core.go": `package generated
func GetStage() (*Stage, error) { return nil, nil }`,
				"model_stage.go": `package generated
type Stage struct{ Name string }`,
				"model_freight.go": `package generated
type Freight struct{ Status []FreightStatus }
type NullableFreight struct{ value *Freight }`,
				"model_freight_status.go": `package generated
type FreightStatus struct{ Freight *Freight }`,
			},
			assert: func(t *testing.T, unused []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"Freight", "FreightStatus"}, unused)
			},
		},
		{
			name: "names of fields, methods and keys aren't references",
			files: map[string]string{
				"api_core.go": `package generated
type VersionInfo struct{ GitCommit *string }
func (v VersionInfo) Image() string { return "" }
func Version(v VersionInfo) map[string]string {
	_ = struct{ Chart string }{Chart: ""}
	return map[string]string{"": *v.GitCommit}
}`,
				"model_git_commit.go": `package generated
type GitCommit struct{ ID string }`,
				"model_image.go": `package generated
type Image struct{ Tag string }`,
				"model_chart.go": `package generated
type Chart struct{ Name string }`,
			},
			assert: func(t *testing.T, unused []string, err error) {
				require.NoError(t, err)
				require.Equal(t, []string{"Chart", "GitCommit", "Image"}, unused)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, content := range testCase.files {
				require.NoError(
					t,
					os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600),
				)
			}
			unused, err := unusedModels(dir)
			testCase.assert(t, unused, err)
		})
	}
}

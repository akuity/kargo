package builtin

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
	"github.com/akuity/kargo/pkg/yaml"
)

// inProcessValuesUpdater applies updates with yaml.SetValuesInBytes, so that
// tests of the step do not depend on kargo-yaml.
type inProcessValuesUpdater struct{}

func (inProcessValuesUpdater) updateValues(
	_ context.Context,
	in *os.File,
	out *os.File,
	updates []yaml.Update,
) error {
	b, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	if b, err = yaml.SetValuesInBytes(b, updates); err != nil {
		return err
	}
	_, err = out.Write(b)
	return err
}

func Test_yamlUpdater_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name:   "path is not specified",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): path is required",
			},
		},
		{
			name: "path is empty",
			config: promotion.Config{
				"path": "",
			},
			expectedProblems: []string{
				"path: String length must be greater than or equal to 1",
			},
		},
		{
			name:   "updates is null",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): updates is required",
			},
		},
		{
			name: "updates is empty",
			config: promotion.Config{
				"updates": []promotion.Config{},
			},
			expectedProblems: []string{
				"updates: Array must have at least 1 items",
			},
		},
		{
			name: "key not specified",
			config: promotion.Config{
				"updates": []promotion.Config{{}},
			},
			expectedProblems: []string{
				"updates.0: key is required",
			},
		},
		{
			name: "key is empty",
			config: promotion.Config{
				"updates": []promotion.Config{{
					"key": "",
				}},
			},
			expectedProblems: []string{
				"updates.0.key: String length must be greater than or equal to 1",
			},
		},
		{
			name: "value not specified",
			config: promotion.Config{
				"updates": []promotion.Config{{}},
			},
			expectedProblems: []string{
				"updates.0: value is required",
			},
		},
		{
			name: "valid config",
			config: promotion.Config{
				"path": "fake-path",
				"updates": []promotion.Config{
					{
						"key":   "fake-key",
						"value": "fake-value",
					},
					{
						"key":   "another-fake-key",
						"value": "another-fake-value",
					},
					{
						"key":   "yet-another-fake-key",
						"value": 5,
					},
				},
			},
		},
	}

	r := newYAMLUpdater(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*yamlUpdater)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_yamlUpdater_run(t *testing.T) {
	tests := []struct {
		name       string
		stepCtx    *promotion.StepContext
		cfg        stepconfig.YAMLUpdateConfig
		files      map[string]string
		assertions func(*testing.T, string, promotion.StepResult, error)
	}{
		{
			name: "successful run with updates",
			stepCtx: &promotion.StepContext{
				Project: "test-project",
			},
			cfg: stepconfig.YAMLUpdateConfig{
				Path: "values.yaml",
				Updates: []stepconfig.YAMLUpdate{
					{Key: "image.tag", Value: "fake-tag"},
					{Key: "image.numStr", Value: "42"},
					{Key: "image.realNum", Value: 42},
				},
			},
			files: map[string]string{
				"values.yaml": `
image:
  tag: oldtag
  numStr: "5"
  realNum: 5
`,
			},
			assertions: func(t *testing.T, workDir string, result promotion.StepResult, err error) {
				assert.NoError(t, err)
				assert.Equal(t, promotion.StepResult{
					Status: kargoapi.PromotionStepStatusSucceeded,
					Output: map[string]any{
						"commitMessage": `Updated values.yaml

- image.tag: fake-tag
- image.numStr: "42"
- image.realNum: 42`,
					},
				}, result)
				content, err := os.ReadFile(path.Join(workDir, "values.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(content), "  tag: fake-tag")
				assert.Contains(t, string(content), `  numStr: "42"`)
				assert.Contains(t, string(content), "  realNum: 42")
			},
		},
		{
			name: "failed to update file",
			stepCtx: &promotion.StepContext{
				Project: "test-project",
			},
			cfg: stepconfig.YAMLUpdateConfig{
				Path: "non-existent/values.yaml",
				Updates: []stepconfig.YAMLUpdate{
					{Key: "image.tag", Value: "fake-tag"},
				},
			},
			assertions: func(t *testing.T, _ string, result promotion.StepResult, err error) {
				assert.Error(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, result)
				assert.Contains(t, err.Error(), "values file update failed")
			},
		},
	}

	runner := &yamlUpdater{valuesUpdater: inProcessValuesUpdater{}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stepCtx := tt.stepCtx

			stepCtx.WorkDir = t.TempDir()
			stepCtx.Root = newTestRoot(t, stepCtx.WorkDir)
			for p, c := range tt.files {
				require.NoError(t, os.MkdirAll(path.Join(stepCtx.WorkDir, path.Dir(p)), 0o700))
				require.NoError(t, os.WriteFile(path.Join(stepCtx.WorkDir, p), []byte(c), 0o600))
			}

			result, err := runner.run(t.Context(), stepCtx, tt.cfg)
			tt.assertions(t, stepCtx.WorkDir, result, err)
		})
	}
}

func Test_yamlUpdater_updateValuesFile(t *testing.T) {
	tests := []struct {
		name          string
		valuesContent string
		updates       []yaml.Update
		assertions    func(*testing.T, string, error)
	}{
		{
			name:          "successful update",
			valuesContent: "key: value\n",
			updates:       []yaml.Update{{Key: "key", Value: "newvalue"}},
			assertions: func(t *testing.T, valuesFilePath string, err error) {
				require.NoError(t, err)

				require.FileExists(t, valuesFilePath)
				content, err := os.ReadFile(valuesFilePath)
				require.NoError(t, err)
				assert.Contains(t, string(content), "key: newvalue")
			},
		},
		{
			name:          "file does not exist",
			valuesContent: "",
			updates:       []yaml.Update{{Key: "key", Value: "value"}},
			assertions: func(t *testing.T, valuesFilePath string, err error) {
				require.ErrorContains(t, err, "no such file or directory")
				require.NoFileExists(t, valuesFilePath)
			},
		},
		{
			name:          "empty changes",
			valuesContent: "key: value\n",
			updates:       []yaml.Update{},
			assertions: func(t *testing.T, valuesFilePath string, err error) {
				require.NoError(t, err)
				require.FileExists(t, valuesFilePath)
				content, err := os.ReadFile(valuesFilePath)
				require.NoError(t, err)
				assert.Equal(t, "key: value\n", string(content))
			},
		},
	}

	runner := &yamlUpdater{valuesUpdater: inProcessValuesUpdater{}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workDir := t.TempDir()
			valuesFile := path.Join(workDir, "values.yaml")

			if tt.valuesContent != "" {
				err := os.WriteFile(valuesFile, []byte(tt.valuesContent), 0o600)
				require.NoError(t, err)
			}

			err := runner.updateFile(t.Context(), newTestRoot(t, workDir), path.Base(valuesFile), tt.updates)
			tt.assertions(t, valuesFile, err)
		})
	}
}

func Test_yamlUpdater_generateCommitMessage(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		updates    []stepconfig.YAMLUpdate
		assertions func(*testing.T, string)
	}{
		{
			name: "no changes",
			path: "values.yaml",
			assertions: func(t *testing.T, result string) {
				assert.Empty(t, result)
			},
		},
		{
			name:    "single change",
			path:    "values.yaml",
			updates: []stepconfig.YAMLUpdate{{Key: "image", Value: "repo/image:tag1"}},
			assertions: func(t *testing.T, result string) {
				assert.Equal(t, `Updated values.yaml

- image: repo/image:tag1`, result)
			},
		},
		{
			name: "multiple changes",
			path: "chart/values.yaml",
			updates: []stepconfig.YAMLUpdate{
				{Key: "image1", Value: "repo1/image1:tag1"},
				{Key: "image2", Value: "repo2/image2:tag2"},
				{Key: "numStr", Value: "42"},
				{Key: "realNum", Value: 42},
			},
			assertions: func(t *testing.T, result string) {
				assert.Equal(
					t,
					`Updated chart/values.yaml

- image1: repo1/image1:tag1
- image2: repo2/image2:tag2
- numStr: "42"
- realNum: 42`,
					result,
				)
			},
		},
	}

	runner := &yamlUpdater{valuesUpdater: inProcessValuesUpdater{}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := runner.generateCommitMessage(tt.path, tt.updates)
			tt.assertions(t, result)
		})
	}
}

func Test_yamlUpdater_run_escapingSymlink(t *testing.T) {
	workDir, outside := escapingWorkspace(t)
	target := filepath.Join(outside, "values.yaml")
	require.NoError(t, os.WriteFile(target, []byte("key: value\n"), 0o600))
	_, err := (&yamlUpdater{valuesUpdater: inProcessValuesUpdater{}}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.YAMLUpdateConfig{
			Path:    "out/values.yaml",
			Updates: []stepconfig.YAMLUpdate{{Key: "key", Value: "changed"}},
		},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "key: value\n", string(content))
}

func Test_yamlUpdater_updateFile_kargoYAML(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		updates    []yaml.Update
		assertions func(t *testing.T, valuesFile string, err error)
	}{
		{
			name:    "values file is replaced, keeping its mode",
			script:  `cat >/dev/null; printf 'key: new\n'`,
			updates: []yaml.Update{{Key: "key", Value: "new"}},
			assertions: func(t *testing.T, valuesFile string, err error) {
				require.NoError(t, err)
				content, err := os.ReadFile(valuesFile)
				require.NoError(t, err)
				require.Equal(t, "key: new\n", string(content))
				info, err := os.Stat(valuesFile)
				require.NoError(t, err)
				require.Equal(t, os.FileMode(0o400), info.Mode().Perm())
			},
		},
		{
			// What kargo-yaml wrote before it failed is discarded.
			name: "kargo-yaml fails",
			script: `cat >/dev/null; printf 'partial'
echo 'error finding key key: key path not found' >&2; exit 1`,
			updates: []yaml.Update{{Key: "key", Value: "new"}},
			assertions: func(t *testing.T, valuesFile string, err error) {
				require.EqualError(
					t,
					err,
					`error updating image references in values file "values.yaml": `+
						"error finding key key: key path not found",
				)
				content, err := os.ReadFile(valuesFile)
				require.NoError(t, err)
				require.Equal(t, "key: value\n", string(content))
			},
		},
		{
			name:    "invalid key",
			script:  `exit 3`,
			updates: []yaml.Update{{Key: "key..sub", Value: "new"}},
			assertions: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "error splitting key key..sub")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "kargo-yaml")
			require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"+tt.script), 0o700)) // nolint: gosec
			t.Setenv("KARGO_YAML_PATH", bin)
			workDir := t.TempDir()
			valuesFile := filepath.Join(workDir, "values.yaml")
			require.NoError(t, os.WriteFile(valuesFile, []byte("key: value\n"), 0o600))
			require.NoError(t, os.Chmod(valuesFile, 0o400))
			runner, ok := newYAMLUpdater(promotion.StepRunnerCapabilities{}).(*yamlUpdater)
			require.True(t, ok)
			err := runner.updateFile(t.Context(), newTestRoot(t, workDir), "values.yaml", tt.updates)
			tt.assertions(t, valuesFile, err)
			// The temporary file is gone, whether it replaced the values
			// file or not.
			entries, err := os.ReadDir(workDir)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, "values.yaml", entries[0].Name())
		})
	}
}

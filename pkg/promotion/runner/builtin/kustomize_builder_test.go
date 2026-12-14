package builtin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	repo "helm.sh/helm/v4/pkg/repo/v1"
	"k8s.io/utils/ptr"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/io/fs"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_kustomizeBuilder_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name:   "path not specified",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): path is required",
			},
		},
		{
			name: "path is empty string",
			config: promotion.Config{
				"path": "",
			},
			expectedProblems: []string{
				"path: String length must be greater than or equal to 1",
			},
		},
		{
			name: "outPath not specified",
			config: promotion.Config{
				"path": "/kustomization/path",
			},
			expectedProblems: []string{
				"(root): outPath is required",
			},
		},
		{
			name: "outPath is empty string",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "",
			},
			expectedProblems: []string{
				"outPath: String length must be greater than or equal to 1",
			},
		},
		{
			name: "both required fields missing",
			config: promotion.Config{
				"plugin": promotion.Config{},
			},
			expectedProblems: []string{
				"(root): path is required",
				"(root): outPath is required",
			},
		},
		{
			name: "plugin.helm.apiVersions contains empty string",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{
						"apiVersions": []string{"v1", ""},
					},
				},
			},
			expectedProblems: []string{
				"plugin.helm.apiVersions.1: String length must be greater than or equal to 1",
			},
		},
		{
			name: "valid minimal config",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with empty plugin",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin":  promotion.Config{},
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with empty helm plugin",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{},
				},
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with helm kubeVersion only",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{
						"kubeVersion": "1.28.0",
					},
				},
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with helm apiVersions only",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{
						"apiVersions": []string{"v1", "apps/v1", "networking.k8s.io/v1"},
					},
				},
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with both helm fields",
			config: promotion.Config{
				"path":    "/kustomization/path",
				"outPath": "/output/manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{
						"kubeVersion": "1.29.0",
						"apiVersions": []string{"v1", "apps/v1"},
					},
				},
			},
			expectedProblems: nil,
		},
		{
			name: "valid kitchen sink",
			config: promotion.Config{
				"path":    "/path/to/kustomization/directory",
				"outPath": "/output/built-manifests.yaml",
				"plugin": promotion.Config{
					"helm": promotion.Config{
						"kubeVersion": "1.29.2",
						"apiVersions": []string{
							"v1",
							"apps/v1",
							"networking.k8s.io/v1",
							"cert-manager.io/v1",
							"argoproj.io/v1alpha1",
						},
					},
				},
			},
			expectedProblems: nil,
		},
		{
			name: "invalid outputFormat",
			config: promotion.Config{
				"path":         "/kustomization/path",
				"outPath":      "/output/",
				"outputFormat": "invalid",
			},
			expectedProblems: []string{
				"outputFormat: outputFormat must be one of the following:",
			},
		},
		{
			name: "valid config with kargo outputFormat",
			config: promotion.Config{
				"path":         "/kustomization/path",
				"outPath":      "/output/",
				"outputFormat": "kargo",
			},
			expectedProblems: nil,
		},
		{
			name: "valid config with kustomize outputFormat",
			config: promotion.Config{
				"path":         "/kustomization/path",
				"outPath":      "/output/",
				"outputFormat": "kustomize",
			},
			expectedProblems: nil,
		},
	}

	r := newKustomizeBuilder(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*kustomizeBuilder)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

// Test_newKustomizeBuilder_helmCommand guards against the builder silently
// running helm directly, which would bypass helm-wrapper.
func Test_newKustomizeBuilder_helmCommand(t *testing.T) {
	r := newKustomizeBuilder(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*kustomizeBuilder)
	require.True(t, ok)
	require.Equal(t, helmWrapperPath, runner.helmCommand)
}

func Test_kustomizeBuilder_run(t *testing.T) {
	tests := []struct {
		name       string
		setupFiles func(*testing.T, string)
		config     stepconfig.KustomizeBuildConfig
		assertions func(*testing.T, string, promotion.StepResult, error)
	}{
		{
			name: "successful build",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "deployment.yaml"), []byte(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				assert.FileExists(t, filepath.Join(dir, "output.yaml"))
				b, err := os.ReadFile(filepath.Join(dir, "output.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(b), "test-deployment")
			},
		},
		{
			name: "successful build with HelmChartInflationGenerator",
			setupFiles: func(t *testing.T, dir string) {
				repoURL := serveDemoChart(t)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
generators:
- chart.yaml
namespace: demo
`), 0o600))
				writeDemoChartGenerator(t, dir, repoURL)
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				assert.FileExists(t, filepath.Join(dir, "output.yaml"))
				b, err := os.ReadFile(filepath.Join(dir, "output.yaml"))
				require.NoError(t, err)

				// Should be inflated with (part of) the config set.
				assert.Contains(t, string(b), "helm.sh/chart: demo-0.1.0")

				// Since Kustomize 5.8, the Kustomization's namespace is no longer
				// set on chart resources whose templates do not set one.
				// See https://github.com/kubernetes-sigs/kustomize/issues/6058.
				assert.NotContains(t, string(b), "namespace:")

				// The value from the values file should be in the output.
				assert.Contains(t, string(b), "replicas: 3")
			},
		},
		{
			name: "HelmChartInflationGenerator with namespace set by a patch",
			setupFiles: func(t *testing.T, dir string) {
				repoURL := serveDemoChart(t)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
generators:
- chart.yaml
patches:
- target:
    labelSelector: app.kubernetes.io/instance=demo
  patch: |-
    - op: add
      path: /metadata/namespace
      value: demo
`), 0o600))
				writeDemoChartGenerator(t, dir, repoURL)
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				b, err := os.ReadFile(filepath.Join(dir, "output.yaml"))
				require.NoError(t, err)

				// Since Kustomize 5.8, NamespaceTransformer skips chart resources,
				// but a patch still applies to them. This restores the namespace
				// Kustomize set on them before 5.8.
				assert.Equal(t, 4, strings.Count(string(b), "namespace: demo"))
			},
		},
		{
			name: "Helm chart in a shared base with namespace set by an overlay patch",
			setupFiles: func(t *testing.T, dir string) {
				repoURL := serveDemoChart(t)
				base := filepath.Join(dir, "base")
				overlay := filepath.Join(dir, "overlays", "prod")
				require.NoError(t, os.MkdirAll(base, 0o755))
				require.NoError(t, os.MkdirAll(overlay, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(base, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
generators:
- chart.yaml
`), 0o600))
				writeDemoChartGenerator(t, base, repoURL)
				require.NoError(t, os.WriteFile(filepath.Join(overlay, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: prod
resources:
- ../../base
patches:
- target:
    labelSelector: app.kubernetes.io/instance=demo
  patch: |-
    - op: add
      path: /metadata/namespace
      value: prod
`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    "overlays/prod",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				b, err := os.ReadFile(filepath.Join(dir, "output.yaml"))
				require.NoError(t, err)

				// The overlay's namespace field doesn't reach the base's chart
				// resources, but its patch does.
				assert.Equal(t, 4, strings.Count(string(b), "namespace: prod"))
				assert.Equal(t, 4, strings.Count(string(b), "namespace:"))
			},
		},
		{
			name: "successful build with output directory",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "deployment.yaml"), []byte(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output/",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				assert.DirExists(t, filepath.Join(dir, "output"))
				b, err := os.ReadFile(filepath.Join(dir, "output", "deployment-test-deployment.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(b), "test-deployment")
			},
		},
		{
			name: "successful build with kargo output format",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "deployment.yaml"), []byte(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:         ".",
				OutPath:      "output/",
				OutputFormat: ptr.To(stepconfig.Kargo),
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				assert.DirExists(t, filepath.Join(dir, "output"))
				// Kargo format: kind-name.yaml (lowercase)
				b, err := os.ReadFile(filepath.Join(dir, "output", "deployment-test-deployment.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(b), "test-deployment")
			},
		},
		{
			name: "successful build with kustomize output format",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "deployment.yaml"), []byte(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:         ".",
				OutPath:      "output/",
				OutputFormat: ptr.To(stepconfig.Kustomize),
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.NoError(t, err)
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, result)

				assert.DirExists(t, filepath.Join(dir, "output"))
				// Kustomize format: group_version_kind_name.yaml
				b, err := os.ReadFile(filepath.Join(dir, "output", "apps_v1_deployment_test-deployment.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(b), "test-deployment")
			},
		},
		{
			name: "output directory rejects resource metadata that would escape it",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "deployment.yaml"), []byte(`---
apiVersion: v1
kind: ../owned/marker
metadata:
  name: written
`), 0o600))
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "owned"), 0o700))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output/",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.ErrorContains(t, err, "unsafe generated resource filename")
				assert.Equal(
					t,
					promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					result,
				)
				assert.NoFileExists(t, filepath.Join(dir, "owned", "marker-written.yaml"))
			},
		},
		{
			name:       "kustomization file not found",
			setupFiles: func(*testing.T, string) {},
			config: stepconfig.KustomizeBuildConfig{
				Path:    "invalid/",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.ErrorContains(t, err, "no such file or directory")
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, result)

				assert.NoFileExists(t, filepath.Join(dir, "output.yaml"))
			},
		},
		{
			name: "invalid kustomization",
			setupFiles: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(`invalid`), 0o600))
			},
			config: stepconfig.KustomizeBuildConfig{
				Path:    ".",
				OutPath: "output.yaml",
			},
			assertions: func(t *testing.T, dir string, result promotion.StepResult, err error) {
				require.ErrorContains(t, err, "invalid Kustomization")
				assert.Equal(t, promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, result)

				assert.NoFileExists(t, filepath.Join(dir, "output.yaml"))
			},
		},
	}

	runner := &kustomizeBuilder{helmCommand: testHelmWrapper(t)}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tempDir := t.TempDir()

			tt.setupFiles(t, tempDir)

			result, err := runner.run(newTestStepContext(t, tempDir), tt.config)
			tt.assertions(t, tempDir, result, err)
		})
	}
}

func Test_kustomizeBuilder_run_escapingSymlink(t *testing.T) {
	workDir, outside := escapingWorkspace(t)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "kustomization.yaml"), []byte(`
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- deployment.yaml
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "deployment.yaml"), []byte(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`), 0o600))
	result, err := (&kustomizeBuilder{helmCommand: testHelmWrapper(t)}).run(
		newTestStepContext(t, workDir),
		stepconfig.KustomizeBuildConfig{Path: ".", OutPath: "out/output.yaml"},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, result.Status)
	require.NoFileExists(t, filepath.Join(outside, "output.yaml"))
}

func Test_kustomizeBuilder_run_helmInflation(t *testing.T) {
	const deployment = `---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`
	writeFiles := func(t *testing.T, workDir string, files map[string]string) {
		t.Helper()
		for name, content := range files {
			require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(workDir, name)), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(workDir, name), []byte(content), 0o600))
		}
	}
	build := func(t *testing.T, workDir string) error {
		t.Helper()
		_, err := (&kustomizeBuilder{helmCommand: testHelmWrapper(t)}).run(
			newTestStepContext(t, workDir),
			stepconfig.KustomizeBuildConfig{Path: ".", OutPath: "output.yaml"},
		)
		return err
	}

	t.Run("chart home is an escaping symlink", func(t *testing.T) {
		workDir, _ := escapingWorkspace(t)
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmCharts:\n- name: foo\n",
		})
		require.NoError(t, os.Symlink(filepath.Join("..", "out"), filepath.Join(workDir, "charts")))
		require.ErrorContains(t, build(t, workDir), "path escapes from parent")
	})
	t.Run("absolute chart home", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmGlobals:\n  chartHome: /tmp/charts\nhelmCharts:\n- name: foo\n",
		})
		require.ErrorContains(t, build(t, workDir), "must be relative")
	})
	t.Run("chart home climbs out of the workspace", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmGlobals:\n  chartHome: ../../charts\nhelmCharts:\n- name: foo\n",
		})
		require.ErrorContains(t, build(t, workDir), "resolves outside")
	})
	t.Run("chart home in a nested kustomization", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml":      "resources:\n- base\n",
			"base/kustomization.yaml": "helmGlobals:\n  chartHome: ../../../charts\nhelmCharts:\n- name: foo\n",
		})
		require.ErrorContains(t, build(t, workDir), "resolves outside")
	})
	t.Run("chart home in a generator configuration", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "generators:\n- helm.yaml\n",
			"helm.yaml": "apiVersion: builtin\nkind: HelmChartInflationGenerator\n" +
				"chartHome: /tmp/charts\nname: foo\n",
		})
		require.ErrorContains(t, build(t, workDir), "must be relative")
	})
	t.Run("chart home in the legacy field", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmChartInflationGenerator:\n- chartName: foo\n  chartHome: /tmp/charts\n",
		})
		require.ErrorContains(t, build(t, workDir), "must be relative")
	})
	t.Run("chart name with a path separator", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmCharts:\n- name: ../../foo\n",
		})
		require.ErrorContains(t, build(t, workDir), "must be a plain name")
	})
	// flagInjection writes a local chart and a post-renderer script that leaves
	// a marker file behind if helm ever runs it, and returns the script's path
	// and the marker's path.
	flagInjection := func(t *testing.T, workDir string) (string, string) {
		t.Helper()
		for _, chartDir := range []string{"charts/demo", "base/charts/demo"} {
			writeFiles(t, workDir, map[string]string{
				chartDir + "/Chart.yaml":        "apiVersion: v2\nname: demo\nversion: 0.1.0\n",
				chartDir + "/values.yaml":       "{}\n",
				chartDir + "/templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n",
			})
		}
		marker := filepath.Join(workDir, "pwned")
		script := filepath.Join(workDir, "post-renderer.sh")
		require.NoError(t, os.WriteFile(
			script,
			[]byte("#!/bin/sh\ntouch '"+marker+"'\ncat\n"),
			0o700,
		))
		return script, marker
	}
	t.Run("release name that helm would parse as a flag", func(t *testing.T) {
		workDir := t.TempDir()
		script, marker := flagInjection(t, workDir)
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "helmCharts:\n- name: demo\n  releaseName: --post-renderer=" + script + "\n",
		})
		err := build(t, workDir)
		require.NoFileExists(t, marker)
		require.ErrorContains(t, err, "must not start with '-'")
	})
	t.Run("release name that helm would parse as a flag in a nested kustomization", func(t *testing.T) {
		workDir := t.TempDir()
		script, marker := flagInjection(t, workDir)
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml":      "resources:\n- base\n",
			"base/kustomization.yaml": "helmCharts:\n- name: demo\n  releaseName: --post-renderer=" + script + "\n",
		})
		err := build(t, workDir)
		require.NoFileExists(t, marker)
		require.ErrorContains(t, err, "must not start with '-'")
	})
	const chartSetup = "apiVersion: v2\nname: demo\nversion: 0.1.0\n"
	writeChart := func(t *testing.T, workDir string) {
		t.Helper()
		writeFiles(t, workDir, map[string]string{
			"charts/demo/Chart.yaml":        chartSetup,
			"charts/demo/values.yaml":       "{}\n",
			"charts/demo/templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n",
		})
	}
	t.Run("inline generator with a flag-like release name", func(t *testing.T) {
		workDir := t.TempDir()
		writeChart(t, workDir)
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "generators:\n- |\n" +
				"  apiVersion: builtin\n  kind: HelmChartInflationGenerator\n" +
				"  metadata:\n    name: gen\n  name: demo\n" +
				"  releaseName: --e2e-not-a-flag\n  chartHome: charts\n",
		})
		require.ErrorContains(t, build(t, workDir), "must not start with '-'")
	})
	t.Run("patched generator with a flag-like release name", func(t *testing.T) {
		workDir := t.TempDir()
		writeChart(t, workDir)
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "generators:\n- gen\n",
			"gen/helm.yaml": "apiVersion: builtin\nkind: HelmChartInflationGenerator\n" +
				"metadata:\n  name: gen\nname: demo\nreleaseName: demo\n" +
				"chartHome: charts\n",
			"gen/kustomization.yaml": "resources:\n- helm.yaml\n" +
				"patches:\n- target:\n    kind: HelmChartInflationGenerator\n" +
				"  patch: |-\n    - op: replace\n      path: /releaseName\n" +
				"      value: --e2e-not-a-flag\n",
		})
		require.ErrorContains(
			t, build(t, workDir), `generators entry "gen" must be inline or name a local file`,
		)
	})
	t.Run("plugin in configHome is never loaded", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"cfg/.data/plugins/e2e/plugin.yaml": "name: e2e\nversion: 0.1.0\n" +
				"downloaders:\n- command: ./does-not-exist\n  protocols:\n  - e2e\n",
			"kustomization.yaml": "generators:\n- |\n" +
				"  apiVersion: builtin\n  kind: HelmChartInflationGenerator\n" +
				"  metadata:\n    name: gen\n  name: demo\n  version: 0.1.0\n" +
				"  repo: e2e://charts\n  configHome: cfg\n",
		})
		// The validator accepts a relative config home inside the working
		// directory, and Kustomize hands it to helm unresolved, so helm would
		// look for plugins relative to its own working directory. Build the
		// wrapper before changing directory, then make that directory the one
		// holding the plugin.
		testHelmWrapper(t)
		t.Chdir(workDir)
		require.ErrorContains(
			t, build(t, workDir), "could not find protocol handler for: e2e",
		)
	})
	t.Run("helm command not configured", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{"kustomization.yaml": "resources: []\n"})
		_, err := (&kustomizeBuilder{}).run(
			newTestStepContext(t, workDir),
			stepconfig.KustomizeBuildConfig{Path: ".", OutPath: "output.yaml"},
		)
		require.ErrorContains(t, err, "helm command is not configured")
	})
	t.Run("no helm charts builds", func(t *testing.T) {
		workDir := t.TempDir()
		writeFiles(t, workDir, map[string]string{
			"kustomization.yaml": "resources:\n- deployment.yaml\nhelmGlobals:\n  chartHome: vendor/charts\n",
			"deployment.yaml":    deployment,
		})
		require.NoError(t, build(t, workDir))
	})
}

func Test_kustomizeBuilder_run_helmInflationReview(t *testing.T) {
	const outsideChart = "apiVersion: v2\nname: demo\nversion: 1.0.0\n"
	const outsideTemplate = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: outside-secret\n" +
		"data:\n  secret: outside-content\n"
	setup := func(t *testing.T) (*promotion.StepContext, string) {
		workDir, outside := escapingWorkspace(t)
		stepCtx := newTestStepContext(t, workDir)
		require.NoError(t, os.MkdirAll(filepath.Join(outside, "demo", "templates"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(outside, "demo", "Chart.yaml"), []byte(outsideChart), 0o600))
		require.NoError(t, os.WriteFile(
			filepath.Join(outside, "demo", "templates", "secret.yaml"), []byte(outsideTemplate), 0o600,
		))
		require.NoError(t, stepCtx.Root.WriteFile("values.yaml", []byte("{}\n"), 0o600))
		return stepCtx, outside
	}
	build := func(t *testing.T, stepCtx *promotion.StepContext) error {
		t.Helper()
		_, err := (&kustomizeBuilder{helmCommand: testHelmWrapper(t)}).run(
			stepCtx,
			stepconfig.KustomizeBuildConfig{Path: ".", OutPath: "result.yaml"},
		)
		if err == nil {
			content, readErr := stepCtx.Root.ReadFile("result.yaml")
			require.NoError(t, readErr)
			require.NotContains(t, string(content), "outside-content")
		}
		return err
	}

	t.Run("version with a path separator", func(t *testing.T) {
		stepCtx, _ := setup(t)
		require.NoError(t, stepCtx.Root.WriteFile("kustomization.yaml", []byte(
			"helmCharts:\n- name: demo\n  repo: https://example.invalid\n"+
				"  version: v/../../../outside\n  valuesFile: values.yaml\n",
		), 0o600))
		require.ErrorContains(t, build(t, stepCtx), "must be a plain")
	})
	t.Run("inflation generator in a later document of a generator file", func(t *testing.T) {
		stepCtx, outside := setup(t)
		require.NoError(t, stepCtx.Root.WriteFile("kustomization.yaml", []byte("generators:\n- generators.yaml\n"), 0o600))
		config := "apiVersion: builtin\nkind: ConfigMapGenerator\nmetadata:\n  name: benign\n" +
			"literals:\n- key=value\n---\napiVersion: builtin\nkind: HelmChartInflationGenerator\n" +
			"metadata:\n  name: escape\nname: demo\nchartHome: " + outside + "\nvaluesFile: values.yaml\n"
		require.NoError(t, stepCtx.Root.WriteFile("generators.yaml", []byte(config), 0o600))
		require.ErrorContains(t, build(t, stepCtx), "must be relative")
	})
}

// serveDemoChart serves the demo chart from a Helm HTTP repository and returns
// the repository's URL.
func serveDemoChart(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fs.CopyFile(
		"../../../helm/testdata/charts/demo-0.1.0.tgz",
		filepath.Join(root, "demo-0.1.0.tgz"),
	))
	srv := httptest.NewServer(http.FileServer(http.Dir(root)))
	t.Cleanup(srv.Close)
	index, err := repo.IndexDirectory(root, srv.URL)
	require.NoError(t, err)
	require.NoError(t, index.WriteFile(filepath.Join(root, "index.yaml"), 0o600))
	return srv.URL
}

// writeDemoChartGenerator writes a HelmChartInflationGenerator for the demo
// chart, as chart.yaml, and its values file to dir.
func writeDemoChartGenerator(t *testing.T, dir, repoURL string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "chart.yaml"), []byte(fmt.Sprintf(`---
apiVersion: builtin
kind: HelmChartInflationGenerator
metadata:
  name: demo
name: demo
releaseName: demo
repo: %s
valuesFile: values.yaml
`, repoURL)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "values.yaml"), []byte(`---
replicaCount: 3`), 0o600))
}

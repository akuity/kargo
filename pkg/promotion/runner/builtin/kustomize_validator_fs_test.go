package builtin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	securefs "github.com/fluxcd/pkg/kustomize/filesys"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/kustomize/kyaml/filesys"

	"github.com/akuity/kargo/pkg/kustomize"
)

func Test_validateQueryValues(t *testing.T) {
	testCases := []struct {
		name   string
		entry  string
		assert func(*testing.T, error)
	}{
		{
			name:  "local path",
			entry: "../base",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "remote without query",
			entry: "https://github.com/example/repo//base",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "remote with safe ref",
			entry: "https://github.com/example/repo//base?ref=main",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "remote with safe version and other params",
			entry: "https://github.com/example/repo//base?version=v1.2.3&timeout=90s",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "unparseable query",
			entry: "https://github.com/example/repo?ref=%zz",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "value containing but not beginning with -",
			entry: "https://github.com/example/repo?ref=release-1.0&timeout=1m",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "ref beginning with -",
			entry: "https://github.com/example/repo?ref=--upload-pack=touch /tmp/pwned",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter ref "--upload-pack=touch /tmp/pwned"`)
			},
		},
		{
			name:  "version beginning with -",
			entry: "https://github.com/example/repo?version=-x",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter version "-x"`)
			},
		},
		{
			name:  "percent-encoded ref beginning with -",
			entry: "https://github.com/example/repo?ref=%2D%2Dupload-pack%3Dx",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter ref "--upload-pack=x"`)
			},
		},
		{
			name:  "safe ref followed by unsafe duplicate",
			entry: "https://github.com/example/repo?ref=main&ref=--upload-pack=x",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter ref "--upload-pack=x"`)
			},
		},
		{
			name:  "safe ref with unsafe version",
			entry: "https://github.com/example/repo?ref=main&version=--upload-pack=x",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter version "--upload-pack=x"`)
			},
		},
		{
			name:  "other known parameter beginning with -",
			entry: "https://github.com/example/repo?ref=main&timeout=-5",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter timeout "-5"`)
			},
		},
		{
			name:  "unknown parameter beginning with -",
			entry: "https://github.com/example/repo?ref=main&future=--upload-pack=x",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter future "--upload-pack=x"`)
			},
		},
		{
			name:  "local path with parameter beginning with -",
			entry: "../base?foo=-bar",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter foo "-bar"`)
			},
		},
		{
			name:  "partially unparseable query with parameter beginning with -",
			entry: "https://github.com/example/repo?bad=%zz&ref=--upload-pack=x",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `specifies query parameter ref "--upload-pack=x"`)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, validateQueryValues(testCase.entry))
		})
	}
}

func Test_kustomizeValidatorFS_ReadFile(t *testing.T) {
	const badRef = "https://github.com/example/repo?ref=--upload-pack=x"
	testCases := []struct {
		name     string
		fileName string
		content  string
		assert   func(t *testing.T, content []byte, err, recordedErr error)
	}{
		{
			name:     "file does not exist",
			fileName: "",
			assert: func(t *testing.T, _ []byte, err, recordedErr error) {
				require.Error(t, err)
				require.NoError(t, recordedErr)
			},
		},
		{
			name:     "non-kustomization file is not inspected",
			fileName: "resources.yaml",
			content:  "resources:\n- " + badRef + "\n",
			assert: func(t *testing.T, content []byte, err, recordedErr error) {
				require.NoError(t, err)
				require.NoError(t, recordedErr)
				require.Contains(t, string(content), badRef)
			},
		},
		{
			name:     "unparseable kustomization is passed through",
			fileName: "kustomization.yaml",
			content:  "unknownField: " + badRef + "\n",
			assert: func(t *testing.T, content []byte, err, recordedErr error) {
				require.NoError(t, err)
				require.NoError(t, recordedErr)
				require.Contains(t, string(content), badRef)
			},
		},
		{
			name:     "safe kustomization is passed through",
			fileName: "kustomization.yaml",
			content: `resources:
- ../base
- https://github.com/example/repo?ref=main
`,
			assert: func(t *testing.T, content []byte, err, recordedErr error) {
				require.NoError(t, err)
				require.NoError(t, recordedErr)
				require.Contains(t, string(content), "ref=main")
			},
		},
	}
	for _, field := range []string{
		"resources",
		"bases",
		"components",
		"generators",
		"transformers",
		"validators",
	} {
		for _, fileName := range []string{
			"kustomization.yaml",
			"kustomization.yml",
			"Kustomization",
		} {
			testCases = append(testCases, struct {
				name     string
				fileName string
				content  string
				assert   func(t *testing.T, content []byte, err, recordedErr error)
			}{
				name:     fmt.Sprintf("unsafe ref in %s of %s", field, fileName),
				fileName: fileName,
				content:  fmt.Sprintf("%s:\n- %s\n", field, badRef),
				assert: func(t *testing.T, content []byte, err, recordedErr error) {
					require.ErrorContains(t, err, "must not begin with")
					require.Nil(t, content)
					require.Equal(t, err, recordedErr)
				},
			})
		}
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			memFS := filesys.MakeFsInMemory()
			path := filepath.Join("/work", "missing")
			if testCase.fileName != "" {
				path = filepath.Join("/work", testCase.fileName)
				require.NoError(t, memFS.WriteFile(path, []byte(testCase.content)))
			}
			validatingFS, err := newKustomizeValidatorFS(memFS, newTestRoot(t, t.TempDir()))
			require.NoError(t, err)
			content, err := validatingFS.ReadFile(path)
			testCase.assert(t, content, err, validatingFS.Err())
		})
	}
}

// Test_kustomizeBuild_remoteGitRefInjection is a regression test for
// GHSA-927c-fm24-cq67. Kustomize passes the ref of a remote entry to
// `git fetch` as a literal argument, so a ref such as --upload-pack=<cmd>
// causes git to execute <cmd>. kustomizeBuild must reject such refs -- both
// directly and in remote entries referenced by other remote entries -- while
// still resolving remote entries with safe refs.
func Test_kustomizeBuild_remoteGitRefInjection(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary not available")
	}

	// A script git would execute as its upload-pack helper if an injected
	// option were honored.
	markerPath := filepath.Join(t.TempDir(), "pwned")
	scriptPath := filepath.Join(t.TempDir(), "upload-pack.sh")
	// The script must be executable.
	require.NoError(t, os.WriteFile( // nolint: gosec
		scriptPath,
		[]byte("#!/bin/sh\ntouch "+markerPath+"\nexit 1\n"),
		0o700,
	))
	maliciousRef := "?ref=--upload-pack=" + scriptPath

	// A repository that generates a single, harmless resource.
	safeRepo := newTestGitRepo(t, gitPath, `configMapGenerator:
- name: remote
  literals:
  - key=value
`)
	// A repository whose own kustomization contains a malicious ref.
	maliciousRepo := newTestGitRepo(t, gitPath, fmt.Sprintf(
		"resources:\n- file://%s%s\n",
		safeRepo, maliciousRef,
	))

	testCases := []struct {
		name     string
		resource string
		assert   func(*testing.T, error)
	}{
		{
			name:     "remote resource with safe ref",
			resource: "file://" + safeRepo + "?ref=main",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "remote resource with malicious ref",
			resource: "file://" + safeRepo + maliciousRef,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not begin with")
			},
		},
		{
			name:     "remote resource that references a malicious ref",
			resource: "file://" + maliciousRepo + "?ref=main",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not begin with")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			workDir := t.TempDir()
			require.NoError(t, os.WriteFile(
				filepath.Join(workDir, "kustomization.yaml"),
				[]byte("resources:\n- "+testCase.resource+"\n"),
				0o600,
			))
			diskFS, err := securefs.MakeFsOnDiskSecureBuild(workDir)
			require.NoError(t, err)

			builder := &kustomizeBuilder{helmCommand: testHelmWrapper(t)}
			err = builder.kustomizeBuild(
				diskFS,
				newTestRoot(t, workDir),
				workDir,
				nil,
				func(kustomize.ResMap) error { return nil },
			)
			require.NoFileExists(t, markerPath)
			testCase.assert(t, err)
		})
	}
}

// newTestGitRepo creates a Git repository with a main branch containing a
// kustomization.yaml with the given content, and returns its path.
func newTestGitRepo(t *testing.T, gitPath, kustomization string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "kustomization.yaml"),
		[]byte(kustomization),
		0o600,
	))
	for _, args := range [][]string{
		{"init", "--initial-branch=main"},
		{"add", "."},
		{
			"-c", "user.name=test",
			"-c", "user.email=test@example.com",
			"-c", "commit.gpgsign=false",
			"commit", "-m", "initial commit",
		},
	} {
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return dir
}

func Test_kustomizeValidatorFS_ReadFile_helmInflation(t *testing.T) {
	testCases := []struct {
		name string
		// kusDir is the directory of the kustomization, relative to the
		// workspace, or absolute for one outside it.
		kusDir   string
		fileName string
		content  string
		setup    func(t *testing.T, workDir string)
		assert   func(t *testing.T, err error)
	}{
		{
			name:     "default chart home",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "chart home elsewhere in the workspace",
			kusDir:   "overlays/dev",
			fileName: "kustomization.yaml",
			content:  "helmGlobals:\n  chartHome: ../../charts\nhelmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "chart home climbs out of the workspace",
			kusDir:   "overlays/dev",
			fileName: "kustomization.yaml",
			content:  "helmGlobals:\n  chartHome: ../../../charts\nhelmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "chart home \"../../../charts\" resolves outside")
			},
		},
		{
			name:     "absolute chart home",
			fileName: "kustomization.yaml",
			content:  "helmGlobals:\n  chartHome: /srv/charts\nhelmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must be relative")
			},
		},
		{
			name:     "absolute config home",
			fileName: "kustomization.yaml",
			content:  "helmGlobals:\n  configHome: /root/.config/helm\nhelmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "config home \"/root/.config/helm\" must be relative")
			},
		},
		{
			name:     "chart home leads outside through a symlink",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n",
			setup: func(t *testing.T, workDir string) {
				require.NoError(t, os.Symlink(filepath.Join("..", "outside"), filepath.Join(workDir, "charts")))
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "path escapes from parent")
			},
		},
		{
			name:     "chart name with a path separator",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: ../foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must be a plain name")
			},
		},
		{
			name:     "chart name that helm would parse as a flag",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `chart name "--post-renderer=sh" must not start with '-'`)
			},
		},
		{
			name:     "release name that helm would parse as a flag",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n  releaseName: --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `release name "--post-renderer=sh" must not start with '-'`)
			},
		},
		{
			name:     "release name starting with '-' after leading whitespace",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n  releaseName: \" \\t--post-renderer=sh\"\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not start with '-'")
			},
		},
		{
			name:     "chart name starting with '-' after leading whitespace",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: \" --post-renderer=sh\"\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not start with '-'")
			},
		},
		{
			// The whole value reaches helm as a single argument, which helm
			// does not parse as a flag because it does not start with '-'.
			name:     "release name with an embedded flag-like value",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n  releaseName: my-release --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "release name that helm would parse as a flag in the legacy field",
			fileName: "Kustomization",
			content:  "helmChartInflationGenerator:\n- chartName: foo\n  releaseName: --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not start with '-'")
			},
		},
		{
			name:     "release name that helm would parse as a flag in a later document of a generator file",
			fileName: "gen.yaml",
			content: "apiVersion: builtin\nkind: ConfigMapGenerator\nliterals:\n- key=value\n---\n" +
				"apiVersion: builtin\nkind: HelmChartInflationGenerator\nname: foo\nreleaseName: --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not start with '-'")
			},
		},
		{
			name:     "safe helm chart is passed through",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n  releaseName: my-release\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "release name that helm would parse as a flag in a generator configuration",
			fileName: "helm.yaml",
			content: "apiVersion: builtin\nkind: HelmChartInflationGenerator\n" +
				"name: foo\nreleaseName: --post-renderer=sh\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must not start with '-'")
			},
		},
		{
			name:     "legacy field",
			fileName: "Kustomization",
			content:  "helmChartInflationGenerator:\n- chartName: foo\n  chartHome: /srv/charts\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must be relative")
			},
		},
		{
			name:     "generator configuration",
			fileName: "helm.yaml",
			content:  "apiVersion: builtin\nkind: HelmChartInflationGenerator\nchartHome: ../../charts\nname: foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "resolves outside")
			},
		},
		{
			name:     "generator configuration of another kind is not inspected",
			fileName: "gen.yaml",
			content:  "apiVersion: builtin\nkind: ConfigMapGenerator\nchartHome: /srv/charts\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "remote kustomization uses a directory beneath its own",
			kusDir:   "/remote",
			fileName: "kustomization.yaml",
			content:  "helmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:     "remote kustomization climbs out of its own directory",
			kusDir:   "/remote",
			fileName: "kustomization.yaml",
			content:  "helmGlobals:\n  chartHome: ../charts\nhelmCharts:\n- name: foo\n",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "resolves outside")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			workDir, _ := escapingWorkspace(t)
			if testCase.setup != nil {
				testCase.setup(t, workDir)
			}
			kusDir := filepath.Join(workDir, testCase.kusDir)
			if filepath.IsAbs(testCase.kusDir) {
				// A kustomization Kustomize cloned from a remote lives outside
				// the workspace.
				kusDir = filepath.Join(filepath.Dir(workDir), testCase.kusDir)
			}
			require.NoError(t, os.MkdirAll(kusDir, 0o755))
			memFS := filesys.MakeFsInMemory()
			path := filepath.Join(kusDir, testCase.fileName)
			require.NoError(t, memFS.WriteFile(path, []byte(testCase.content)))
			validatingFS, err := newKustomizeValidatorFS(memFS, newTestRoot(t, workDir))
			require.NoError(t, err)
			_, err = validatingFS.ReadFile(path)
			testCase.assert(t, err)
			require.Equal(t, err, validatingFS.Err())
		})
	}
}

func Test_kustomizeValidatorFS_ReadFile_generators(t *testing.T) {
	testCases := []struct {
		name string
		// files are written relative to the workspace. Each is written to the
		// in-memory file system Kustomize reads through, except that a path
		// ending in "/" is created there as an empty directory.
		files  map[string]string
		setup  func(t *testing.T, workDir string)
		assert func(t *testing.T, err error)
	}{
		{
			name: "inline generator",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- |\n  apiVersion: builtin\n" +
					"  kind: HelmChartInflationGenerator\n  metadata:\n    name: gen\n  name: foo\n",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "inline generator with an absolute chart home",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- |\n  apiVersion: builtin\n" +
					"  kind: HelmChartInflationGenerator\n  metadata:\n    name: gen\n  name: foo\n" +
					"  chartHome: /srv/charts\n",
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must be relative")
			},
		},
		{
			name: "inline generator with a release name that helm would parse as a flag",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- |\n  apiVersion: builtin\n" +
					"  kind: HelmChartInflationGenerator\n  metadata:\n    name: gen\n  name: foo\n" +
					"  releaseName: --post-renderer=sh\n",
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `release name "--post-renderer=sh" must not start with '-'`)
			},
		},
		{
			name: "inline generator whose chart home leads outside through a symlink",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- |\n  apiVersion: builtin\n" +
					"  kind: HelmChartInflationGenerator\n  metadata:\n    name: gen\n  name: foo\n",
			},
			setup: func(t *testing.T, workDir string) {
				require.NoError(t, os.Symlink(filepath.Join("..", "outside"), filepath.Join(workDir, "charts")))
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "path escapes from parent")
			},
		},
		{
			name: "generator file",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- helm.yaml\n",
				"helm.yaml":          "apiVersion: builtin\nkind: HelmChartInflationGenerator\nname: foo\n",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// Kustomize resolves the chart home against the directory of the
			// kustomization, not of the generator file, so ".." leads out of
			// the workspace.
			name: "generator file in a subdirectory",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- gen/helm.yaml\n",
				"gen/helm.yaml": "apiVersion: builtin\nkind: HelmChartInflationGenerator\n" +
					"name: foo\nchartHome: ..\n",
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `chart home ".." resolves outside`)
			},
		},
		{
			name: "generator file of another kind is not inspected",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- gen.yaml\n",
				"gen.yaml":           "apiVersion: builtin\nkind: ConfigMapGenerator\nchartHome: /srv/charts\n",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "generator directory",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- gen\n",
				"gen/":               "",
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, `generators entry "gen" must be inline or name a local file`)
			},
		},
		{
			name: "remote generator",
			files: map[string]string{
				"kustomization.yaml": "generators:\n- https://github.com/example/repo//gen?ref=main\n",
			},
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "must be inline or name a local file")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			workDir, _ := escapingWorkspace(t)
			if testCase.setup != nil {
				testCase.setup(t, workDir)
			}
			memFS := filesys.MakeFsInMemory()
			for name, content := range testCase.files {
				path := filepath.Join(workDir, name)
				if strings.HasSuffix(name, "/") {
					require.NoError(t, memFS.MkdirAll(path))
					continue
				}
				require.NoError(t, memFS.WriteFile(path, []byte(content)))
			}
			validatingFS, err := newKustomizeValidatorFS(memFS, newTestRoot(t, workDir))
			require.NoError(t, err)
			_, err = validatingFS.ReadFile(filepath.Join(workDir, "kustomization.yaml"))
			testCase.assert(t, err)
			require.Equal(t, err, validatingFS.Err())
		})
	}
}

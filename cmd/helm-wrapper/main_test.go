package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckArgs(t *testing.T) {
	testCases := []struct {
		name   string
		args   []string
		assert func(*testing.T, error)
	}{
		{
			name: "template with all allowed flags",
			args: []string{
				"template", "demo", "/abs/charts/demo",
				"--namespace", "ns", "-f", "/abs/v.yaml",
				"--api-versions", "v1", "--kube-version", "1.30",
				"--include-crds", "--skip-tests", "--no-hooks",
				"--debug", "--devel",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "template with generate-name",
			args: []string{"template", "--generate-name", "/abs/charts/demo"},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "pull with repo",
			args: []string{
				"pull", "--untar", "--untardir", "/abs/charts",
				"--repo", "https://charts.example", "demo",
				"--version", "1.0.0", "--devel",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "pull OCI chart",
			args: []string{
				"pull", "oci://registry.example/charts/demo",
				"--version", "1.0.0", "--untar",
				"--untardir", "/abs/charts",
			},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "version with --short",
			args: []string{"version", "--short"},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "allowed flag in a name slot is harmless",
			args: []string{"template", "--debug", "/abs/charts/demo"},
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "template with unknown flag",
			args: []string{
				"template", "--e2e-not-a-flag", "/abs/charts/demo",
			},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--e2e-not-a-flag": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "template with name-template",
			args: []string{
				"template", "demo", "/abs/charts/demo",
				"--name-template", "x",
			},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--name-template": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "template with unknown short flag",
			args: []string{"template", "-x", "/abs/c"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "-x": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "template with whitespace-padded flag",
			args: []string{"template", "  --post-renderer=x", "/abs/c"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "  --post-renderer=x": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "template with flag=value form",
			args: []string{"template", "demo", "/abs/c", "--namespace=ns"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--namespace=ns": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "template with bare double dash",
			args: []string{"template", "demo", "/abs/c", "--"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--": `+
						`Kustomize never passes it to "helm template"`,
				)
			},
		},
		{
			name: "pull with unknown flag",
			args: []string{
				"pull", "--e2e-not-a-flag", "--untar", "--untardir", "/abs",
			},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--e2e-not-a-flag": `+
						`Kustomize never passes it to "helm pull"`,
				)
			},
		},
		{
			name: "version with -c",
			args: []string{"version", "-c", "--short"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "-c": `+
						`Kustomize never passes it to "helm version"`,
				)
			},
		},
		{
			name: "version with unknown flag",
			args: []string{"version", "--client"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing argument "--client": `+
						`Kustomize never passes it to "helm version"`,
				)
			},
		},
		{
			name: "disallowed subcommand",
			args: []string{"plugin", "list"},
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing helm subcommand "plugin"`,
				)
			},
		},
		{
			name: "no args",
			assert: func(t *testing.T, err error) {
				require.EqualError(
					t,
					err,
					`helm-wrapper: refusing helm subcommand ""`,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, checkArgs(testCase.args))
		})
	}
}

const fakeHelmScript = `#!/bin/sh
echo "args: $*"
echo "HOME=$HOME"
echo "HELM_CONFIG_HOME=$HELM_CONFIG_HOME"
echo "HELM_DATA_HOME=$HELM_DATA_HOME"
echo "HELM_CACHE_HOME=$HELM_CACHE_HOME"
echo "HELM_PLUGINS=$HELM_PLUGINS"
echo "DOCKER_CONFIG=$DOCKER_CONFIG"
touch "$HELM_DATA_HOME/written"
touch "$FAKE_MARKER"
exit ${FAKE_EXIT:-0}
`

// newFakeHelm writes a fake helm script and returns its path and the path of
// the marker file it creates when run.
func newFakeHelm(t *testing.T) (string, string) {
	t.Helper()
	d := t.TempDir()
	helm := filepath.Join(d, "helm")
	require.NoError(t, os.WriteFile(helm, []byte(fakeHelmScript), 0o755))
	return helm, filepath.Join(d, "marker")
}

func parseFakeOutput(out string) map[string]string {
	vals := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			vals[k] = v
		}
	}
	return vals
}

func TestHelmEnv(t *testing.T) {
	t.Parallel()
	in := []string{
		"HOME=/h", "HELM_PLUGINS=/a:/b", "HELM_CONFIG_HOME=/c",
		"DOCKER_CONFIG=/d", "FOO=bar", "HOMEPATH=x", "HELM_CACHE_HOME=",
	}
	out := helmEnv(in, "/x")
	for _, k := range pinnedEnvKeys {
		n, want := 0, k+"=/x"
		for _, e := range out {
			if strings.HasPrefix(e, k+"=") {
				require.Equal(t, want, e)
				n++
			}
		}
		require.Equal(t, 1, n, k)
	}
	require.Contains(t, out, "DOCKER_CONFIG=/d")
	require.Contains(t, out, "FOO=bar")
	require.Contains(t, out, "HOMEPATH=x")
	require.NotContains(t, out, "HOME=/h")
}

func TestRun(t *testing.T) {
	testCases := []struct {
		name   string
		args   []string
		exit   string
		noHelm bool
		assert func(*testing.T, int, string, string, string)
	}{
		{
			name: "allowed args",
			args: []string{"template", "demo", "/abs/chart", "--debug"},
			assert: func(t *testing.T, code int, out, _, _ string) {
				require.Equal(t, 0, code)
				require.Contains(t, out, "args: template demo /abs/chart --debug\n")
				vals := parseFakeOutput(out)
				dir := vals["HOME"]
				require.NotEmpty(t, dir)
				for _, k := range pinnedEnvKeys {
					require.Equal(t, dir, vals[k], k)
				}
				require.Equal(t, "/docker", vals["DOCKER_CONFIG"])
				_, err := os.Stat(dir)
				require.True(t, os.IsNotExist(err))
			},
		},
		{
			name: "refused args",
			args: []string{"template", "demo", "--post-renderer", "x"},
			assert: func(t *testing.T, code int, out, errOut, marker string) {
				require.Equal(t, 1, code)
				require.Empty(t, out)
				require.Contains(t, errOut, "helm-wrapper: refusing argument")
				require.NoFileExists(t, marker)
			},
		},
		{
			name: "helm failure keeps exit code and removes dir",
			args: []string{"version"},
			exit: "3",
			assert: func(t *testing.T, code int, out, _, _ string) {
				require.Equal(t, 3, code)
				dir := parseFakeOutput(out)["HOME"]
				require.NotEmpty(t, dir)
				_, err := os.Stat(dir)
				require.True(t, os.IsNotExist(err))
			},
		},
		{
			name:   "helm cannot start",
			args:   []string{"version"},
			noHelm: true,
			assert: func(t *testing.T, code int, _, errOut, _ string) {
				require.Equal(t, 1, code)
				require.Contains(t, errOut, "helm-wrapper: ")
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			helm, marker := newFakeHelm(t)
			if tc.noHelm {
				helm = filepath.Join(t.TempDir(), "missing")
			}
			env := []string{"DOCKER_CONFIG=/docker", "FAKE_MARKER=" + marker}
			if tc.exit != "" {
				env = append(env, "FAKE_EXIT="+tc.exit)
			}
			var stdout, stderr bytes.Buffer
			code := run(tc.args, env, nil, &stdout, &stderr, helm)
			tc.assert(t, code, stdout.String(), stderr.String(), marker)
		})
	}
}

func TestRunUsesFreshDirPerCall(t *testing.T) {
	t.Parallel()
	helm, marker := newFakeHelm(t)
	env := []string{"FAKE_MARKER=" + marker}
	dirs := map[string]struct{}{}
	for range 2 {
		var stdout, stderr bytes.Buffer
		code := run([]string{"version"}, env, nil, &stdout, &stderr, helm)
		require.Equal(t, 0, code)
		dirs[parseFakeOutput(stdout.String())["HOME"]] = struct{}{}
	}
	require.Len(t, dirs, 2)
}

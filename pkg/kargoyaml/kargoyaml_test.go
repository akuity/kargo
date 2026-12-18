package kargoyaml

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// useFakeBinary writes a shell script that stands in for kargo-yaml, and
// points KARGO_YAML_PATH at it for the rest of the test.
func useFakeBinary(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kargo-yaml")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700)) // nolint: gosec
	t.Setenv(pathEnvVar, path)
}

func Test_binaryPath(t *testing.T) {
	t.Setenv(pathEnvVar, "")
	require.Equal(t, defaultPath, binaryPath())
	t.Setenv(pathEnvVar, "/opt/kargo-yaml")
	require.Equal(t, "/opt/kargo-yaml", binaryPath())
}

func TestUpdateFile(t *testing.T) {
	testCases := []struct {
		name       string
		script     string
		updates    []Update
		assertions func(*testing.T, string, error)
	}{
		{
			name: "success",
			// The updates arrive as one JSON argument after the subcommand,
			// the document on stdin, and the result goes to stdout.
			script: `[ "$1" = update ] && [ $# = 2 ] || exit 3
[ "$2" = '{"updates":[{"key":"a.0","path":["a","0"],"value":"\"42\""}]}' ] || exit 4
[ "$(cat)" = 'a: [1]' ] || exit 5
printf 'a: ["42"]\n'`,
			updates: []Update{{Key: "a.0", Path: []string{"a", "0"}, Value: `"42"`}},
			assertions: func(t *testing.T, out string, err error) {
				require.NoError(t, err)
				require.Equal(t, "a: [\"42\"]\n", out)
			},
		},
		{
			name:   "no updates",
			script: `[ "$2" = '{"updates":[]}' ] || exit 4; cat`,
			assertions: func(t *testing.T, out string, err error) {
				require.NoError(t, err)
				require.Equal(t, "a: [1]", out)
			},
		},
		{
			name:   "environment is not passed on",
			script: `cat >/dev/null; printf '%s' "$KARGO_TEST_SECRET"`,
			assertions: func(t *testing.T, out string, err error) {
				require.NoError(t, err)
				require.Empty(t, out)
			},
		},
		{
			name:   "kargo-yaml fails",
			script: `echo 'error finding key a.b: key path not found' >&2; exit 1`,
			assertions: func(t *testing.T, _ string, err error) {
				require.EqualError(t, err, "error finding key a.b: key path not found")
			},
		},
		{
			name:    "updates too large to pass as an argument",
			script:  `cat`,
			updates: []Update{{Key: "a", Path: []string{"a"}, Value: strings.Repeat("x", 128<<10)}},
			assertions: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "more than the limit")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("KARGO_TEST_SECRET", "hunter2")
			useFakeBinary(t, testCase.script)
			dir := t.TempDir()
			inPath := filepath.Join(dir, "in.yaml")
			outPath := filepath.Join(dir, "out.yaml")
			require.NoError(t, os.WriteFile(inPath, []byte("a: [1]"), 0o600))
			in, err := os.Open(inPath)
			require.NoError(t, err)
			defer in.Close()
			out, err := os.Create(outPath)
			require.NoError(t, err)
			defer out.Close()
			err = UpdateFile(t.Context(), in, out, testCase.updates)
			content, readErr := os.ReadFile(outPath)
			require.NoError(t, readErr)
			testCase.assertions(t, string(content), err)
		})
	}
}

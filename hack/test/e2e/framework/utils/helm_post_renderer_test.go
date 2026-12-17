package utils

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
)

func TestNewDropResourcesPostRenderer(t *testing.T) {
	pluginsDir := t.TempDir()
	droppedFile := filepath.Join(t.TempDir(), "dropped.yaml")

	renderer, err := NewDropResourcesPostRenderer(
		context.Background(),
		pluginsDir,
		droppedFile,
		"",
		"ConfigMap/b",
	)
	require.NoError(t, err)
	require.Equal(
		t,
		&envfuncs.HelmPostRenderer{
			PluginsDir: pluginsDir,
			Name:       dropResourcesPlugin,
			Args:       []string{droppedFile, "ConfigMap/b"},
		},
		renderer,
	)

	binary := filepath.Join(pluginsDir, dropResourcesPlugin, "helm-drop-resources")
	plugin, err := os.ReadFile(filepath.Join(pluginsDir, dropResourcesPlugin, "plugin.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(plugin), "type: postrenderer/v1")
	require.Contains(t, string(plugin), "name: "+dropResourcesPlugin)
	require.Contains(t, string(plugin), `command: "`+binary+`"`)

	// Run the plugin command as helm does
	cmd := exec.Command(binary, renderer.Args...)
	cmd.Stdin = strings.NewReader(
		"kind: ConfigMap\nmetadata:\n  name: a\n---\nkind: ConfigMap\nmetadata:\n  name: b\n",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	require.Equal(t, "---\nkind: ConfigMap\nmetadata:\n  name: a\n", string(out))
	dropped, err := os.ReadFile(droppedFile)
	require.NoError(t, err)
	require.Equal(t, "---\nkind: ConfigMap\nmetadata:\n  name: b\n", string(dropped))
}

func TestNewDropResourcesPostRendererWithPrevious(t *testing.T) {
	pluginsDir := t.TempDir()
	droppedFile := filepath.Join(t.TempDir(), "dropped.yaml")
	previousFile := filepath.Join(t.TempDir(), "previous.yaml")
	require.NoError(t, os.WriteFile(
		previousFile,
		[]byte("kind: ConfigMap\nmetadata:\n  name: b\ndata:\n  v: old\n"),
		0o600,
	))

	renderer, err := NewDropResourcesPostRenderer(
		context.Background(),
		pluginsDir,
		droppedFile,
		previousFile,
		"ConfigMap/b",
	)
	require.NoError(t, err)
	require.Equal(t, []string{"-previous", previousFile, droppedFile, "ConfigMap/b"}, renderer.Args)

	// Run the plugin command as helm does
	binary := filepath.Join(pluginsDir, dropResourcesPlugin, "helm-drop-resources")
	cmd := exec.Command(binary, renderer.Args...)
	cmd.Stdin = strings.NewReader(
		"kind: ConfigMap\nmetadata:\n  name: a\n---\nkind: ConfigMap\nmetadata:\n  name: b\ndata:\n  v: new\n",
	)
	out, err := cmd.Output()
	require.NoError(t, err)
	require.Equal(
		t,
		"---\nkind: ConfigMap\nmetadata:\n  name: a\n"+
			"---\nkind: ConfigMap\nmetadata:\n  name: b\ndata:\n  v: old\n",
		string(out),
	)
	dropped, err := os.ReadFile(droppedFile)
	require.NoError(t, err)
	require.Equal(t, "---\nkind: ConfigMap\nmetadata:\n  name: b\ndata:\n  v: new\n", string(dropped))
}

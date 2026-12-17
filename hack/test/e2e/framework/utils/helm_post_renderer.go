package utils

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"sigs.k8s.io/e2e-framework/pkg/envconf"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
)

const (
	dropResourcesPlugin  = "drop-resources"
	dropResourcesPackage = "github.com/akuity/kargo/hack/test/e2e/tools/helm-drop-resources"
)

// NewDropResourcesPostRenderer builds the helm-drop-resources post-renderer
// (hack/test/e2e/tools/helm-drop-resources) as a plugin into pluginsDir. It
// removes the resources referenced as "<Kind>/<name>" from the manifests and
// writes them to droppedFile, e.g. to be applied by the test later. When
// previousFile is set, the removed resources found in it, e.g. the manifests
// of the release before an upgrade (see SaveReleaseManifest), are put in
// their place, so that the upgrade leaves them unchanged: Helm deletes
// resources of the release missing from the new manifests. Building requires
// the Go toolchain and a working directory inside the Kargo module, as when
// running tests.
func NewDropResourcesPostRenderer(
	ctx context.Context,
	pluginsDir string,
	droppedFile string,
	previousFile string,
	refs ...string,
) (*envfuncs.HelmPostRenderer, error) {
	pluginDir := filepath.Join(pluginsDir, dropResourcesPlugin)
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		return nil, fmt.Errorf("error creating plugin dir: %w", err)
	}
	binary := filepath.Join(pluginDir, "helm-drop-resources")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, dropResourcesPackage)
	if out, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("error building %s: %w: %s", dropResourcesPackage, err, out)
	}
	if err := writeHelmPlugin(pluginDir, dropResourcesPlugin, binary); err != nil {
		return nil, err
	}
	var args []string
	if previousFile != "" {
		args = append(args, "-previous", previousFile)
	}
	args = append(args, droppedFile)
	return &envfuncs.HelmPostRenderer{
		PluginsDir: pluginsDir,
		Name:       dropResourcesPlugin,
		Args:       append(args, refs...),
	}, nil
}

// SaveReleaseManifest writes the manifests of the installed release of the
// chart (`helm get manifest`) to file.
func SaveReleaseManifest(
	ctx context.Context,
	cfg *envconf.Config,
	kargoChart KargoChart,
	file string,
) error {
	release, namespace := kargoChart.HelmRelease()
	// The release and namespace are set by the test
	cmd := exec.CommandContext( // #nosec G204
		ctx,
		"helm", "get", "manifest", release,
		"--namespace", namespace,
		"--kubeconfig", cfg.KubeconfigFile(),
	)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("error getting manifest of release %q: %w: %s", release, err, exitErr.Stderr)
		}
		return fmt.Errorf("error getting manifest of release %q: %w", release, err)
	}
	if err = os.WriteFile(file, out, 0o600); err != nil {
		return fmt.Errorf("error writing %s: %w", file, err)
	}
	return nil
}

// writeHelmPlugin writes the plugin.yaml of a postrenderer/v1 plugin running
// command into pluginDir.
func writeHelmPlugin(pluginDir, name, command string) error {
	manifest := fmt.Sprintf(`apiVersion: v1
type: postrenderer/v1
name: %s
version: 0.1.0
runtime: subprocess
runtimeConfig:
  platformCommand:
  - command: %q
`, name, command)
	file := filepath.Join(pluginDir, "plugin.yaml")
	if err := os.WriteFile(file, []byte(manifest), 0o600); err != nil {
		return fmt.Errorf("error writing %s: %w", file, err)
	}
	return nil
}

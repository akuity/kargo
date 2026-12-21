package envfuncs

import (
	"fmt"
	"os"
)

const helmPluginsEnv = "HELM_PLUGINS"

// HelmPostRenderer is a Helm v4 postrenderer/v1 plugin, e.g. built by
// utils.NewDropResourcesPostRenderer.
type HelmPostRenderer struct {
	// PluginsDir holds the plugin; it is used as HELM_PLUGINS while helm runs,
	// so the plugin needs no `helm plugin install`.
	PluginsDir string
	// Name of the plugin, passed as --post-renderer.
	Name string
	// Args are passed as --post-renderer-args.
	Args []string
}

// setEnv sets an environment variable of the test process and returns a func
// restoring its previous value.
func setEnv(key, value string) (func(), error) {
	prev, had := os.LookupEnv(key)
	if err := os.Setenv(key, value); err != nil {
		return nil, fmt.Errorf("error setting %s: %w", key, err)
	}
	return func() {
		if had {
			_ = os.Setenv(key, prev)
		} else {
			_ = os.Unsetenv(key)
		}
	}, nil
}

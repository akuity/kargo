package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// helmPath is the absolute path of the real helm binary. The default is where
// the Kargo image's Wolfi helm-4 package installs helm, so the Dockerfile builds the wrapper without
// overriding it. Tests override it with -ldflags "-X main.helmPath=..." so it
// points at the test runner's helm, wherever that is. It is never looked up on
// PATH, which also keeps the wrapper from recursively running itself.
var helmPath = "/usr/bin/helm"

// pinnedEnvKeys are the variables rewritten to point at a fresh directory.
var pinnedEnvKeys = []string{
	"HOME",
	"HELM_CONFIG_HOME",
	"HELM_DATA_HOME",
	"HELM_CACHE_HOME",
	"HELM_PLUGINS",
}

// allowedFlags lists, per helm subcommand, the flags Kustomize passes that
// are safe to run. Anything else that looks like a flag is refused.
// "template --name-template" is deliberately absent even though Kustomize
// can pass it: Helm renders it with sprig's full function map (env,
// expandenv, getHostByName), which could read the controller's environment
// and leak it over DNS.
var allowedFlags = map[string]map[string]struct{}{
	"template": toSet(
		"--generate-name", "--namespace", "-f",
		"--api-versions", "--kube-version", "--include-crds",
		"--skip-tests", "--no-hooks", "--debug", "--devel",
	),
	"pull": toSet(
		"--untar", "--untardir", "--repo", "--version", "--devel",
	),
	"version": toSet("--short"),
}

func toSet(items ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}

// checkArgs refuses any helm subcommand or flag-like argument that Kustomize
// never passes. args excludes the program name. An allowed flag appearing in
// a positional slot (e.g. a release name) passes; that is harmless.
func checkArgs(args []string) error {
	subcommand := ""
	if len(args) > 0 {
		subcommand = args[0]
	}
	allowed, known := allowedFlags[subcommand]
	if !known {
		return fmt.Errorf(
			"helm-wrapper: refusing helm subcommand %q",
			subcommand,
		)
	}
	for _, arg := range args[1:] {
		if !strings.HasPrefix(strings.TrimSpace(arg), "-") {
			continue
		}
		if _, ok := allowed[arg]; !ok {
			return fmt.Errorf(
				"helm-wrapper: refusing argument %q: "+
					"Kustomize never passes it to \"helm %s\"",
				arg, subcommand,
			)
		}
	}
	return nil
}

// helmEnv returns environ with the pinned variables removed (matched by exact
// key) and each re-added once, set to dir. All other entries pass through.
func helmEnv(environ []string, dir string) []string {
	pinned := toSet(pinnedEnvKeys...)
	out := make([]string, 0, len(environ)+len(pinnedEnvKeys))
	for _, entry := range environ {
		key, _, _ := strings.Cut(entry, "=")
		if _, ok := pinned[key]; !ok {
			out = append(out, entry)
		}
	}
	for _, key := range pinnedEnvKeys {
		out = append(out, key+"="+dir)
	}
	return out
}

// run validates args, then runs helm at the absolute path helm with a fresh
// directory pinned as HOME and helm's config, data, cache and plugin
// locations. It returns the process exit code.
func run(
	args, environ []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	helm string,
) int {
	if err := checkArgs(args); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	dir, err := os.MkdirTemp("", "helm-wrapper-")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "helm-wrapper: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)

	cmd := exec.Command(helm, args...) // #nosec G204 G702 -- helm is a build-time absolute path; args are allowlisted
	cmd.Env = helmEnv(environ, dir)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err = cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		_, _ = fmt.Fprintf(stderr, "helm-wrapper: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(
		os.Args[1:], os.Environ(), os.Stdin, os.Stdout, os.Stderr, helmPath,
	))
}

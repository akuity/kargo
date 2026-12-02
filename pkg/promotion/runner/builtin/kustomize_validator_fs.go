package builtin

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/kustomize/api/konfig"
	kustypes "sigs.k8s.io/kustomize/api/types"
	"sigs.k8s.io/kustomize/kyaml/filesys"
	"sigs.k8s.io/yaml"
)

// kustomizeValidatorFS is a filesys.FileSystem that inspects every
// kustomization file read through it and rejects entries with a query
// parameter value that git could interpret as an option, as well as Helm
// chart inflation settings that would make Kustomize read or write outside
// the promotion's working directory.
//
// Kustomize resolves remote Git references by running the system git binary
// as `git fetch --depth=1 <repository> <ref>`, passing the ref (taken from the
// entry's ?ref= or ?version= query parameter) as a literal argument without an
// end-of-options separator. A ref such as --upload-pack=<cmd> therefore causes
// git to execute an arbitrary command.
//
// Kustomize reads every kustomization file -- including those inside
// repositories it has cloned to resolve remote entries -- through the
// filesys.FileSystem passed to it, and it always reads and parses a
// kustomization file before resolving any of its entries. Validating at this
// layer therefore rejects a malicious ref before git is ever invoked, and also
// covers remote entries referenced transitively by other remote entries. See
// validateQueryValues for which values are rejected.
//
// Kustomize's Helm chart inflation runs the helm binary on the chart home,
// which it derives from the kustomization file or generator configuration by
// path, outside the filesys.FileSystem it was given. Those settings are
// validated here too, for every kustomization and generator configuration
// Kustomize reads, so that the chart home and any configured config home
// resolve inside the working directory, or beneath the kustomization's own
// directory when Kustomize has cloned it from a remote. See
// validateHelmInflation.
//
// Kustomize treats any error reading a kustomization file as the file being
// absent, which would obscure the reason for the failure. The first validation
// error is therefore also recorded, so that callers can report it via Err.
type kustomizeValidatorFS struct {
	filesys.FileSystem
	root *os.Root
	// workDir is root's directory with symlinks resolved, which is how
	// Kustomize reports the paths it reads.
	workDir string
	err     error
}

// newKustomizeValidatorFS wraps the given filesys.FileSystem so that
// kustomization files containing entries with unsafe query parameter values or
// Helm chart inflation settings that reach outside root cannot be read through
// it.
func newKustomizeValidatorFS(fileSystem filesys.FileSystem, root *os.Root) (*kustomizeValidatorFS, error) {
	workDir, err := filepath.EvalSymlinks(root.Name())
	if err != nil {
		return nil, fmt.Errorf("failed to resolve working directory: %w", err)
	}
	return &kustomizeValidatorFS{FileSystem: fileSystem, root: root, workDir: workDir}, nil
}

// helmInflationGeneratorKind is the kind of a Kustomize generator configuration
// that inflates a Helm chart.
const helmInflationGeneratorKind = "HelmChartInflationGenerator"

// helmInflationGeneratorConfig is the subset of a HelmChartInflationGenerator
// configuration that names directories or files, or that is passed to helm as
// a bare argument.
type helmInflationGeneratorConfig struct {
	Kind string `json:"kind"`
	kustypes.HelmGlobals
	kustypes.HelmChart
}

// Err returns the first validation error encountered by ReadFile, if any.
func (r *kustomizeValidatorFS) Err() error {
	return r.err
}

// ReadFile implements filesys.FileSystem.
func (r *kustomizeValidatorFS) ReadFile(path string) ([]byte, error) {
	content, err := r.FileSystem.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(
		konfig.RecognizedKustomizationFileNames(),
		filepath.Base(path),
	) {
		// A generator configuration that inflates a Helm chart is validated
		// like the equivalent kustomization fields. The file may hold several
		// documents.
		if err = r.validateHelmInflationGenerators(path, content); err != nil {
			return nil, r.record(err)
		}
		return content, nil
	}
	// Parse the kustomization exactly as Kustomize does. If it cannot be
	// parsed, Kustomize will fail to parse it as well and none of its entries
	// will be resolved, so it is safe to return the content as-is and let
	// Kustomize report the error.
	var k kustypes.Kustomization
	if err = k.Unmarshal(content); err != nil {
		return content, nil
	}
	// Merges deprecated fields (e.g. bases) into their replacements.
	k.FixKustomization()
	for _, entries := range [][]string{
		k.Resources,
		k.Components,
		k.Generators,
		k.Transformers,
		k.Validators,
	} {
		for _, entry := range entries {
			if err = validateQueryValues(entry); err != nil {
				return nil, r.record(fmt.Errorf("error validating %s: %w", path, err))
			}
		}
	}
	if len(k.HelmCharts) > 0 {
		if err = r.validateHelmInflation(path, k.HelmGlobals, k.HelmCharts); err != nil {
			return nil, r.record(err)
		}
	}
	if err = r.validateGenerators(path, k.Generators); err != nil {
		return nil, r.record(err)
	}
	return content, nil
}

// validateGenerators validates each entry of the generators field of the
// kustomization file at path. Kustomize takes a generator configuration either
// from an inline entry or from the file or directory an entry names, and
// resolves a Helm chart home in it against the kustomization's directory, not
// the directory of the file it came from. A directory or remote entry is built
// as a kustomization of its own, whose patches can change a configuration after
// it has been read, so such entries are refused. Inline entries and local files
// are validated as Helm chart inflation settings of the kustomization at path.
func (r *kustomizeValidatorFS) validateGenerators(path string, entries []string) error {
	for _, entry := range entries {
		// Kustomize treats an entry that parses as YAML resources as inline.
		var inline map[string]any
		if err := yaml.Unmarshal([]byte(entry), &inline); err == nil && inline != nil {
			if err = r.validateHelmInflationGenerators(path, []byte(entry)); err != nil {
				return err
			}
			continue
		}
		entryPath := entry
		if !filepath.IsAbs(entryPath) {
			entryPath = filepath.Join(filepath.Dir(path), entry)
		}
		if !r.Exists(entryPath) || r.IsDir(entryPath) {
			return fmt.Errorf(
				"error validating %s: generators entry %q must be inline or name a local file",
				path, entry,
			)
		}
		content, err := r.FileSystem.ReadFile(entryPath)
		if err != nil {
			return fmt.Errorf("error validating %s: error reading %q: %w", path, entry, err)
		}
		if err = r.validateHelmInflationGenerators(path, content); err != nil {
			return err
		}
	}
	return nil
}

// record records err as the first validation error, if none has been
// recorded yet, and returns it.
func (r *kustomizeValidatorFS) record(err error) error {
	if r.err == nil {
		r.err = err
	}
	return err
}

// validateHelmInflationGenerators validates every HelmChartInflationGenerator
// configuration among the YAML documents in content, read from the file at
// path. Documents that are not YAML or not of that kind are ignored.
func (r *kustomizeValidatorFS) validateHelmInflationGenerators(path string, content []byte) error {
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(content)))
	for {
		doc, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return nil
		}
		var cfg helmInflationGeneratorConfig
		if err = yaml.Unmarshal(doc, &cfg); err != nil || cfg.Kind != helmInflationGeneratorKind {
			continue
		}
		if err = r.validateHelmInflation(path, &cfg.HelmGlobals, []kustypes.HelmChart{cfg.HelmChart}); err != nil {
			return err
		}
	}
}

// validateHelmInflation returns an error if the Helm chart inflation settings
// read from the file at path would make Kustomize read or write outside the
// working directory: a chart home or config home that is absolute or resolves
// outside, a symlink beneath either that leads outside, or a chart name or
// version with a path separator, which Kustomize joins onto the chart home.
// It also returns an error for a chart name or release name starting with '-',
// which helm would parse as a flag. Kustomize rejects these itself from
// sigs.k8s.io/kustomize/api v0.21.2, but Kargo pins an earlier version.
func (r *kustomizeValidatorFS) validateHelmInflation(
	path string,
	globals *kustypes.HelmGlobals,
	charts []kustypes.HelmChart,
) error {
	chartHome := kustypes.HelmDefaultHome
	var configHome string
	if globals != nil {
		if globals.ChartHome != "" {
			chartHome = globals.ChartHome
		}
		configHome = globals.ConfigHome
	}
	if err := r.validateHelmDir(filepath.Dir(path), chartHome); err != nil {
		return fmt.Errorf("error validating %s: chart home %w", path, err)
	}
	if configHome != "" {
		if err := r.validateHelmDir(filepath.Dir(path), configHome); err != nil {
			return fmt.Errorf("error validating %s: config home %w", path, err)
		}
	}
	for _, chart := range charts {
		// Kustomize runs helm via exec, not a shell, passing the chart name and
		// release name each as a single bare argument. Helm's flag parser
		// treats an argument as a flag only if it starts with '-', so a value
		// starting with '-' (e.g. --post-renderer=sh) can make helm run
		// arbitrary commands. A value with '-' anywhere else (e.g.
		// "foo --post-renderer=sh") stays a single positional argument and
		// cannot inject a flag. Leading whitespace is trimmed before the check
		// so that its safety does not depend on how helm treats such values.
		if strings.HasPrefix(strings.TrimSpace(chart.Name), "-") {
			return fmt.Errorf("error validating %s: chart name %q must not start with '-'", path, chart.Name)
		}
		if strings.HasPrefix(strings.TrimSpace(chart.ReleaseName), "-") {
			return fmt.Errorf(
				"error validating %s: release name %q must not start with '-'",
				path, chart.ReleaseName,
			)
		}
		if !isPlainName(chart.Name) {
			return fmt.Errorf("error validating %s: chart name %q must be a plain name", path, chart.Name)
		}
		if chart.Version != "" && !isPlainName(chart.Version) {
			return fmt.Errorf("error validating %s: chart version %q must be a plain name", path, chart.Version)
		}
	}
	return nil
}

// isPlainName reports whether name is a single, non-empty path component that
// is neither "." nor "..".
func isPlainName(name string) bool {
	return name != "" && name != "." && name != ".." && name == filepath.Base(name)
}

// validateHelmDir returns an error if dir, a directory a Helm chart inflation
// setting names relative to the directory kusDir of the kustomization, is
// absolute or does not resolve inside the working directory, or if anything
// beneath it does not. A kustomization outside the working directory is one
// Kustomize cloned from a remote, and may only name directories beneath its
// own.
func (r *kustomizeValidatorFS) validateHelmDir(kusDir, dir string) error {
	if filepath.IsAbs(dir) {
		return fmt.Errorf("%q must be relative", dir)
	}
	// Kustomize reports the directory with symlinks resolved, as workDir is.
	kusDir, err := filepath.EvalSymlinks(kusDir)
	if err != nil {
		return fmt.Errorf("failed to resolve %q: %w", kusDir, err)
	}
	base := r.workDir
	root := r.root
	if rel, relErr := filepath.Rel(r.workDir, kusDir); relErr != nil || !filepath.IsLocal(rel) {
		base = kusDir
		if root, err = os.OpenRoot(kusDir); err != nil {
			return fmt.Errorf("failed to open %q: %w", kusDir, err)
		}
		defer root.Close()
	}
	rel, err := filepath.Rel(base, filepath.Join(kusDir, dir))
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("%q resolves outside %s", dir, base)
	}
	if err = statTree(root, rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%q: %w", dir, err)
	}
	return nil
}

// validateQueryValues returns an error if the value of any query parameter of
// the given kustomization entry begins with "-".
//
// Kustomize currently passes only the ref (taken from the ref or version query
// parameter) to git, and a valid Git ref never begins with "-". Every
// parameter is checked nonetheless, so that a parameter Kustomize starts
// passing to git in the future cannot silently reintroduce option injection.
func validateQueryValues(entry string) error {
	_, query, ok := strings.Cut(entry, "?")
	if !ok {
		return nil
	}
	// A query that cannot be fully parsed still yields every parameter that
	// could be parsed. Those are checked too, rather than relying on Kustomize
	// ignoring malformed queries.
	values, _ := url.ParseQuery(query)
	for _, param := range slices.Sorted(maps.Keys(values)) {
		for _, value := range values[param] {
			if strings.HasPrefix(value, "-") {
				return fmt.Errorf(
					"entry %q specifies query parameter %s %q, which must not begin with %q",
					entry, param, value, "-",
				)
			}
		}
	}
	return nil
}

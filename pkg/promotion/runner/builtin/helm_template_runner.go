package builtin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/xeipuuv/gojsonschema"
	"helm.sh/helm/v4/pkg/action"
	helmchart "helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/cli/values"
	release "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	libyaml "sigs.k8s.io/yaml"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/helm"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

const stepKindHelmTemplate = "helm-template"

func init() {
	registryCfg := helm.RegistryConfigFromEnv()
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name: stepKindHelmTemplate,
			Metadata: promotion.StepRunnerMetadata{
				RequiredCapabilities: []promotion.StepRunnerCapability{
					promotion.StepCapabilityAccessCredentials,
				},
			},
			Value: func(
				caps promotion.StepRunnerCapabilities,
			) promotion.StepRunner {
				return newHelmTemplateRunner(caps, registryCfg)
			},
		},
	)
}

// outLayoutIsFlat returns true if the output layout is "flat".
func outLayoutIsFlat(cfg stepconfig.HelmTemplateConfig) bool {
	return cfg.OutLayout != nil && *cfg.OutLayout == stepconfig.Flat
}

// outLayoutIsHelm returns true if the output layout is "helm" or not specified
// (default).
func outLayoutIsHelm(cfg stepconfig.HelmTemplateConfig) bool {
	if cfg.OutLayout == nil {
		return true
	}
	return cfg.OutLayout != nil && *cfg.OutLayout == stepconfig.Helm
}

// outPathIsFile returns true if the output path contains a YAML extension.
// When true, all rendered manifests will be written to a single file.
// Otherwise, the output path is considered to target a directory where the
// rendered manifests will be written according to the specified outLayout.
func outPathIsFile(cfg stepconfig.HelmTemplateConfig) bool {
	ext := filepath.Ext(cfg.OutPath)
	return ext == ".yaml" || ext == ".yml"
}

// helmTemplateRunner is an implementation of the promotion.StepRunner interface
// that renders a Helm chart.
type helmTemplateRunner struct {
	schemaLoader gojsonschema.JSONLoader
	credsDB      credentials.Database
	registryCfg  helm.RegistryConfig
}

// newHelmTemplateRunner returns an implementation of the promotion.StepRunner
// interface that renders a Helm chart.
func newHelmTemplateRunner(
	caps promotion.StepRunnerCapabilities,
	registryCfg helm.RegistryConfig,
) promotion.StepRunner {
	return &helmTemplateRunner{
		credsDB:      caps.CredsDB,
		registryCfg:  registryCfg,
		schemaLoader: getConfigSchemaLoader(stepKindHelmTemplate),
	}
}

// Run implements the promotion.StepRunner interface.
func (h *helmTemplateRunner) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := h.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return h.run(ctx, stepCtx, cfg)
}

func (h *helmTemplateRunner) convert(cfg promotion.Config) (stepconfig.HelmTemplateConfig, error) {
	return validateAndConvert[stepconfig.HelmTemplateConfig](h.schemaLoader, cfg, stepKindHelmTemplate)
}

func (h *helmTemplateRunner) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.HelmTemplateConfig,
) (promotion.StepResult, error) {
	// Helm and its dependency manager read and write the chart by path and
	// follow symlinks while doing so, so nothing beneath it may lead outside
	// the workspace.
	chartPath, err := promotion.WorkspacePath(cfg.Path)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}
	if err = statTree(stepCtx.Root, chartPath); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to check chart path %q: %w", cfg.Path, err)
	}
	absChartPath, err := promotion.ExternalPath(stepCtx, cfg.Path)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	composedValues, err := h.composeValues(stepCtx, cfg)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to compose values: %w", err)
	}

	if cfg.BuildDependencies {
		if err = h.buildDependencies(ctx, stepCtx, cfg.Path); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("failed to build chart dependencies: %w", err)
		}
	}

	chartRequested, err := loader.Load(absChartPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to load chart from %q: %w", cfg.Path, err)
	}

	outPath, err := promotion.WorkspacePath(cfg.OutPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}
	var absOutPath string
	if !outPathIsFile(cfg) && outLayoutIsHelm(cfg) {
		// Helm writes the rendered files beneath the output directory itself,
		// by path, so it is handed the absolute path and nothing already
		// beneath it may lead outside the workspace.
		if absOutPath, err = promotion.ExternalPath(stepCtx, cfg.OutPath); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
		}
		if err = statTree(stepCtx.Root, outPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("failed to check output path %q: %w", cfg.OutPath, err)
		}
	}

	if err = h.checkDependencies(chartRequested); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("missing chart dependencies: %w", err)
	}

	install, err := h.newInstallAction(cfg, stepCtx.Project, absOutPath)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to initialize Helm action config: %w", err)
	}

	releaser, err := install.RunWithContext(ctx, chartRequested, composedValues)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to render chart: %w", err)
	}
	rls, ok := releaser.(*release.Release)
	if !ok {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("unexpected Helm release type %T", releaser)
	}

	if err = h.writeOutput(stepCtx.Root, cfg, rls, outPath); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to write rendered chart: %w", err)
	}
	return promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, nil

}

// buildDependencies builds the dependencies for the given chart
func (h *helmTemplateRunner) buildDependencies(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	relPath string,
) error {
	manager, err := helm.NewEphemeralDependencyManager(
		h.credsDB,
		h.registryCfg,
		stepCtx.Project,
		stepCtx.WorkDir,
	)
	if err != nil {
		return fmt.Errorf("failed to create Helm dependency manager: %w", err)
	}
	return manager.Build(ctx, relPath)
}

// composeValues composes the values from the given values files and set values.
// It merges the value files in the order they are provided. Set values are merged
// into last as overrides
func (h *helmTemplateRunner) composeValues(
	stepCtx *promotion.StepContext,
	cfg stepconfig.HelmTemplateConfig,
) (map[string]any, error) {
	valueOpts := &values.Options{}
	for _, p := range cfg.ValuesFiles {
		relValuesPath, err := promotion.WorkspacePath(p)
		if err != nil {
			return nil, err
		}
		if cfg.IgnoreMissingValueFiles {
			if _, err = stepCtx.Root.Stat(relValuesPath); errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		// Helm reads the file by path. A values file is a single file, so a
		// successful ExternalPath check covers everything Helm will read.
		absValuesPath, err := promotion.ExternalPath(stepCtx, p)
		if err != nil {
			return nil, err
		}
		valueOpts.ValueFiles = append(valueOpts.ValueFiles, absValuesPath)
	}

	// Process setValues, separating forceString values from regular values
	for _, setValue := range cfg.SetValues {
		if setValue.Literal {
			// When literal is true, use --set-literal behavior.
			valueOpts.LiteralValues = append(
				valueOpts.LiteralValues,
				fmt.Sprintf("%s=%s", setValue.Key, setValue.Value),
			)
			continue
		}

		// Default behavior uses --set which allows type inference.
		valueOpts.Values = append(valueOpts.Values, fmt.Sprintf("%s=%s", setValue.Key, setValue.Value))
	}

	return valueOpts.MergeValues(nil)
}

// newInstallAction creates a new Helm install action with the given
// configuration. It sets the action to dry-run mode and client-only mode,
// meaning that it will not install the chart, but only render the manifest.
func (h *helmTemplateRunner) newInstallAction(
	cfg stepconfig.HelmTemplateConfig,
	project, absOutPath string,
) (*action.Install, error) {
	client := action.NewInstall(&action.Configuration{})

	client.DryRunStrategy = action.DryRunClient
	client.Replace = true
	client.ReleaseName = defaultValue(cfg.ReleaseName, "release-name")
	client.UseReleaseName = cfg.UseReleaseName
	client.Namespace = defaultValue(cfg.Namespace, project)
	client.IncludeCRDs = cfg.IncludeCRDs
	client.APIVersions = cfg.APIVersions
	client.DisableHooks = cfg.DisableHooks

	// If the output path is a directory AND the output layout is "helm" or not
	// specified, set the output directory to the output path.
	if !outPathIsFile(cfg) && outLayoutIsHelm(cfg) {
		client.OutputDir = absOutPath
	}

	if cfg.KubeVersion != "" {
		kubeVersion, err := common.ParseKubeVersion(cfg.KubeVersion)
		if err != nil {
			return nil, fmt.Errorf("failed to parse Kubernetes version %q: %w", cfg.KubeVersion, err)
		}
		client.KubeVersion = kubeVersion
	}

	return client, nil
}

// checkDependencies checks if the chart has all its dependencies.
func (h *helmTemplateRunner) checkDependencies(chartRequested *chart.Chart) error {
	deps := chartRequested.Metadata.Dependencies
	if len(deps) == 0 {
		return nil
	}
	// Helm v4 takes the dependencies of any chart API version, as untyped
	// values.
	reqs := make([]helmchart.Dependency, len(deps))
	for i, dep := range deps {
		reqs[i] = dep
	}
	return action.CheckDependencies(chartRequested, reqs)
}

// writeOutput writes the rendered manifest to outPath, which is relative to
// root, based on the configured layout.
func (h *helmTemplateRunner) writeOutput(
	root *os.Root,
	cfg stepconfig.HelmTemplateConfig,
	rls *release.Release,
	outPath string,
) error {
	var (
		manifests       bytes.Buffer
		outPathIsFile   = outPathIsFile(cfg)
		outLayoutIsFlat = outLayoutIsFlat(cfg)
	)

	// Handle the main manifest resources based on the output layout.
	switch {
	case outPathIsFile:
		_, _ = fmt.Fprintln(&manifests, strings.TrimSpace(rls.Manifest))
	case outLayoutIsFlat:
		// Flat layout: write the main manifest resources to individual files.
		if err := h.writeManifestFlat(root, outPath, rls.Manifest); err != nil {
			return fmt.Errorf("failed to write rendered manifest: %w", err)
		}
	}

	if !cfg.DisableHooks {
		for _, hook := range rls.Hooks {
			if cfg.SkipTests && isTestHook(hook) {
				continue
			}

			if outPathIsFile {
				_, _ = fmt.Fprintf(&manifests, "---\n# Source: %s\n%s\n", hook.Path, hook.Manifest)
				continue
			}

			// Handle hooks based on the output layout.
			switch {
			case outLayoutIsFlat:
				// Flat layout: write hook manifest resources to individual
				// files.
				if err := h.writeHookFlat(root, outPath, hook); err != nil {
					return fmt.Errorf("failed to write hook %q: %w", hook.Path, err)
				}
			case outLayoutIsHelm(cfg):
				// Helm layout: use Helm's file writing logic.
				exists := true
				outDir := outPath
				if cfg.UseReleaseName {
					outDir = filepath.Join(outDir, cfg.ReleaseName)
				}
				if _, err := root.Stat(filepath.Join(outDir, hook.Path)); err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						return fmt.Errorf("failed to check if file %q exists: %w", hook.Path, err)
					}
					exists = false
				}

				if err := writeToHelmFile(root, outDir, hook.Path, hook.Manifest, exists); err != nil {
					return fmt.Errorf("failed to write hook %q: %w", hook.Path, err)
				}
			}
		}
	}

	if !outPathIsFile {
		return nil
	}

	if err := root.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return fmt.Errorf("failed to create directory %q: %w", cfg.OutPath, err)
	}
	return root.WriteFile(outPath, manifests.Bytes(), 0o600)
}

// writeManifestFlat writes the main manifest resources to individual files in
// the output directory.
func (h *helmTemplateRunner) writeManifestFlat(root *os.Root, outPath, manifest string) error {
	if manifest == "" {
		return nil
	}

	// Ensure the output directory exists.
	if err := root.MkdirAll(outPath, 0o700); err != nil {
		return fmt.Errorf("failed to create output directory %q: %w", outPath, err)
	}

	// Write the manifest resources to individual files.
	return h.writeResourcesFlat(root, outPath, manifest)
}

// writeHookFlat writes a hook's resources to individual files in the output
// directory.
func (h *helmTemplateRunner) writeHookFlat(root *os.Root, outPath string, hook *release.Hook) error {
	// Ensure the output directory exists.
	if err := root.MkdirAll(outPath, 0o700); err != nil {
		return fmt.Errorf("failed to create output directory %q: %w", outPath, err)
	}

	// Write the hook's manifest resources to individual files.
	return h.writeResourcesFlat(root, outPath, hook.Manifest)
}

// writeResourcesFlat reads YAML documents from a manifest and writes each
// resource to its own file.
func (h *helmTemplateRunner) writeResourcesFlat(root *os.Root, outPath, manifest string) error {
	if strings.TrimSpace(manifest) == "" {
		return nil
	}

	reader := yaml.NewYAMLReader(bufio.NewReader(strings.NewReader(manifest)))

	var i int

	for {
		document, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read YAML document: %w", err)
		}

		// Skip empty documents.
		resource := bytes.TrimSpace(document)
		if resource == nil {
			continue
		}

		// Generate a filename for the resource.
		fileName := h.generateResourceFilename(resource)
		if fileName == "" {
			fileName = fmt.Sprintf("resource-%d.yaml", i)
		}

		// Filenames are derived from rendered resource metadata, which is
		// untrusted input. Reject anything that isn't a plain filename so a
		// malicious or malformed manifest cannot write outside outPath.
		if err = validateGeneratedResourceFilename(fileName); err != nil {
			return err
		}

		// Write the resource to the output directory.
		if err = root.WriteFile(filepath.Join(outPath, fileName), resource, 0o600); err != nil {
			return fmt.Errorf("failed to write resource to file %q: %w", fileName, err)
		}
	}

	return nil
}

// generateResourceFilename generates a descriptive filename based on the
// Kubernetes resource metadata in the format of [group-]kind-namespace-name.yaml.
func (h *helmTemplateRunner) generateResourceFilename(resource []byte) string {
	group, kind, namespace, name := extractObjectMetadata(resource)

	if kind == "" || name == "" {
		return ""
	}

	fileName := kind
	if group != "" {
		fileName = strings.ReplaceAll(group, ".", "_") + "-" + fileName
	}
	if namespace != "" {
		fileName += "-" + namespace
	}
	fileName += "-" + name

	return fmt.Sprintf("%s.yaml", strings.ToLower(fileName))
}

// extractObjectMetadata extracts the group, kind, namespace, and name from the
// metadata of a Kubernetes YAML resource.
func extractObjectMetadata(resource []byte) (group, kind, namespace, name string) {
	var metaObj struct {
		APIVersion string `json:"apiVersion,omitempty"`
		Kind       string `json:"kind,omitempty"`
		Metadata   struct {
			Name      string `json:"name,omitempty"`
			Namespace string `json:"namespace,omitempty"`
		} `json:"metadata,omitempty"`
	}

	if err := libyaml.Unmarshal(resource, &metaObj); err != nil {
		return "", "", "", ""
	}

	if parts := strings.Split(metaObj.APIVersion, "/"); len(parts) > 1 {
		group = strings.Join(parts[:len(parts)-1], "/")
	}

	return group, metaObj.Kind, metaObj.Metadata.Namespace, metaObj.Metadata.Name
}

// defaultValue returns the value if it is not zero or empty, otherwise it
// returns the default value.
func defaultValue[T any](value, defaultValue T) T {
	if v := reflect.ValueOf(value); !v.IsValid() || v.IsZero() || (v.Kind() == reflect.Slice && v.Len() == 0) {
		return defaultValue
	}
	return value
}

// isTestHook returns true if the hook is a test hook.
func isTestHook(h *release.Hook) bool {
	for _, e := range h.Events {
		if e == release.HookTest {
			return true
		}
	}
	return false
}

// The logic below is directly derived from the Helm source code:
// https://github.com/helm/helm/blob/b2286c4caabdfdcf2baaecb42819db9d38c04597/cmd/helm/template.go#L222
// Licensed under the Apache License 2.0.

// writeToHelmFile writes the given data to the output directory, which is
// relative to root, with the given name. If the appendMode flag is set to true,
// the data is appended to the file.
func writeToHelmFile(root *os.Root, outputDir string, name string, data string, appendMode bool) (err error) {
	outfileName := strings.Join([]string{outputDir, name}, string(filepath.Separator))

	if err = ensureDirectoryForHelmFile(root, outfileName); err != nil {
		return err
	}

	f, err := createOrOpenHelmFile(root, outfileName, appendMode)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	if _, err = fmt.Fprintf(f, "---\n# Source: %s\n%s\n", name, data); err != nil {
		return err
	}

	return nil
}

// createOrOpenHelmFile creates or opens the file with the given name. If the
// append flag is set to true, the file is opened in append mode.
func createOrOpenHelmFile(root *os.Root, filename string, appendMode bool) (*os.File, error) {
	if appendMode {
		return root.OpenFile(filename, os.O_APPEND|os.O_WRONLY, 0o600)
	}
	return root.Create(filename)
}

// ensureDirectoryForHelmFile ensures that the directory for the given file
// exists. If the directory does not exist, it is created with the default
// permissions.
func ensureDirectoryForHelmFile(root *os.Root, file string) error {
	baseDir := path.Dir(file)
	if _, err := root.Stat(baseDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return root.MkdirAll(baseDir, 0o755)
}

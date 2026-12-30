package builtin

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xeipuuv/gojsonschema"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/kargoyaml"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/sjson"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
	"github.com/akuity/kargo/pkg/yaml"
)

const stepKindYAMLUpdate = "yaml-update"

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:  stepKindYAMLUpdate,
			Value: newYAMLUpdater,
		},
	)
}

// yamlUpdater is an implementation of the promotion.StepRunner interface that
// updates the values of specified keys in a YAML file.
type yamlUpdater struct {
	schemaLoader  gojsonschema.JSONLoader
	valuesUpdater valuesUpdater
}

// valuesUpdater writes the YAML document in the file in to the file out with
// updates applied.
type valuesUpdater interface {
	updateValues(
		ctx context.Context,
		in *os.File,
		out *os.File,
		updates []yaml.Update,
	) error
}

// newYAMLUpdater returns an implementation of the promotion.StepRunner interface
// that updates the values of specified keys in a YAML file.
func newYAMLUpdater(promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &yamlUpdater{
		schemaLoader:  getConfigSchemaLoader(stepKindYAMLUpdate),
		valuesUpdater: kargoYAMLValuesUpdater{},
	}
}

// Run implements the promotion.StepRunner interface.
func (y *yamlUpdater) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := y.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return y.run(ctx, stepCtx, cfg)
}

// convert validates yamlUpdater configuration against a JSON schema and
// converts it into a stepconfig.YAMLUpdateConfig struct.
func (y *yamlUpdater) convert(cfg promotion.Config) (stepconfig.YAMLUpdateConfig, error) {
	return validateAndConvert[stepconfig.YAMLUpdateConfig](y.schemaLoader, cfg, stepKindYAMLUpdate)
}

func (y *yamlUpdater) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.YAMLUpdateConfig,
) (promotion.StepResult, error) {
	updates := make([]yaml.Update, len(cfg.Updates))
	for i, update := range cfg.Updates {
		updates[i] = yaml.Update{
			Key:   update.Key,
			Value: update.Value,
		}
	}

	result := promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}
	if len(updates) > 0 {
		if err := y.updateFile(ctx, stepCtx.Root, cfg.Path, updates); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("values file update failed: %w", err)
		}

		if commitMsg := y.generateCommitMessage(cfg.Path, cfg.Updates); commitMsg != "" {
			result.Output = map[string]any{
				"commitMessage": commitMsg,
			}
		}
	}
	return result, nil
}

// updateFile applies updates to the values file at path in root. The file
// comes from a Git repository, so it is only ever opened through root, which
// keeps symlinks in the repository from reaching outside of it, and is
// handed to the values updater already open. The result is written to a
// temporary file beside it, which then replaces it.
func (y *yamlUpdater) updateFile(
	ctx context.Context,
	root *os.Root,
	path string,
	updates []yaml.Update,
) (err error) {
	relPath, err := promotion.WorkspacePath(path)
	if err != nil {
		return err
	}
	in, err := root.Open(relPath)
	if err != nil {
		return fmt.Errorf("error reading values file %q: %w", path, err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("error reading values file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("error reading values file %q: not a regular file", path)
	}
	tmpPath := filepath.Join(
		filepath.Dir(relPath),
		"."+filepath.Base(relPath)+".kargo-yaml-"+rand.Text(),
	)
	tmp, err := root.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("error writing values file %q: %w", path, err)
	}
	defer func() {
		// Closing twice is harmless: on success, tmp is closed already.
		_ = tmp.Close()
		if err != nil {
			err = errors.Join(err, removeIfExists(root, tmpPath))
		}
	}()
	if err = y.valuesUpdater.updateValues(ctx, in, tmp, updates); err != nil {
		return fmt.Errorf("error updating image references in values file %q: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("error writing values file %q: %w", path, err)
	}
	if err = root.Chmod(tmpPath, info.Mode().Perm()); err != nil {
		return fmt.Errorf("error writing values file %q: %w", path, err)
	}
	if err = root.Rename(tmpPath, relPath); err != nil {
		return fmt.Errorf("error writing values file %q: %w", path, err)
	}
	return nil
}

// removeIfExists removes the file at path in root, unless there is none.
func removeIfExists(root *os.Root, path string) error {
	if err := root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("error removing temporary file: %w", err)
	}
	return nil
}

// kargoYAMLValuesUpdater applies updates with kargo-yaml, which finds the
// values to update by reading the document as a stream, with bounded memory,
// in a process of its own, where yaml.SetValuesInBytes would decode it into
// a yaml.v3 tree in the controller, at around 100 times its size. Values
// files come from Git repositories that a Project's users control. See
// package kargoyaml.
type kargoYAMLValuesUpdater struct{}

func (kargoYAMLValuesUpdater) updateValues(
	ctx context.Context,
	in *os.File,
	out *os.File,
	updates []yaml.Update,
) error {
	// Keys are split, and values rendered, as yaml.SetValuesInBytes does.
	kyUpdates := make([]kargoyaml.Update, len(updates))
	for i, update := range updates {
		keyPath, err := sjson.SplitKey(update.Key)
		if err != nil {
			return fmt.Errorf("error splitting key %s: %w", update.Key, err)
		}
		kyUpdates[i] = kargoyaml.Update{
			Key:   update.Key,
			Path:  keyPath,
			Value: fmt.Sprintf("%v", yaml.QuoteIfNecessary(update.Value)),
		}
	}
	return kargoyaml.UpdateFile(ctx, in, out, kyUpdates)
}

func (y *yamlUpdater) generateCommitMessage(path string, updates []stepconfig.YAMLUpdate) string {
	if len(updates) == 0 {
		return ""
	}

	var commitMsg strings.Builder
	_, _ = fmt.Fprintf(&commitMsg, "Updated %s\n", path)
	for _, update := range updates {
		_, _ = fmt.Fprintf(
			&commitMsg,
			"\n- %s: %v",
			update.Key, yaml.QuoteIfNecessary(update.Value),
		)
	}

	return commitMsg.String()
}

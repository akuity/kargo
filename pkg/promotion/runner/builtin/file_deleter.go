package builtin

import (
	"context"
	"fmt"
	"os"

	"github.com/xeipuuv/gojsonschema"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/runner/builtin"
)

const stepKindDelete = "delete"

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:  stepKindDelete,
			Value: newFileDeleter,
		},
	)
}

// fileDeleter is an implementation of the promotion.StepRunner interface that
// deletes a file or directory.
type fileDeleter struct {
	schemaLoader gojsonschema.JSONLoader
}

// newFileDeleter returns an implementation of the promotion.StepRunner interface
// that deletes a file or directory.
func newFileDeleter(promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &fileDeleter{schemaLoader: getConfigSchemaLoader(stepKindDelete)}
}

// Run implements the promotion.StepRunner interface.
func (f *fileDeleter) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := f.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return f.run(ctx, stepCtx, cfg)
}

// convert validates fileDeleter configuration against a JSON schema and
// converts it into a builtin.DeleteConfig struct.
func (f *fileDeleter) convert(cfg promotion.Config) (builtin.DeleteConfig, error) {
	return validateAndConvert[builtin.DeleteConfig](f.schemaLoader, cfg, stepKindDelete)
}

func (f *fileDeleter) run(
	_ context.Context,
	stepCtx *promotion.StepContext,
	cfg builtin.DeleteConfig,
) (promotion.StepResult, error) {
	relPath, err := promotion.WorkspacePath(cfg.Path)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}

	if err = f.ignoreNotExist(
		cfg.Strict,
		removePath(stepCtx.Root, relPath),
	); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("failed to delete %q: %w", cfg.Path, err)
	}

	return promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, nil
}

// ignoreNotExist ignores os.IsNotExist errors depending on the strict
// flag. If strict is false and the error is os.IsNotExist, it returns
// nil.
func (f *fileDeleter) ignoreNotExist(strict bool, err error) error {
	if !strict && os.IsNotExist(err) {
		return nil
	}
	return err
}

// removePath deletes the file, directory, or symlink at relPath within root.
// A symlink is removed as a link rather than followed through to its target.
func removePath(root *os.Root, relPath string) error {
	fi, err := root.Lstat(relPath)
	if err != nil {
		return err
	}

	if fi.IsDir() {
		return root.RemoveAll(relPath)
	}

	return root.Remove(relPath)
}

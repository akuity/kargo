package builtin

import (
	"context"
	"fmt"

	"github.com/xeipuuv/gojsonschema"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

const stepKindGitClear = "git-clear"

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name:  stepKindGitClear,
			Value: newGitTreeClearer,
		},
	)
}

// gitTreeClearer is an implementation of the promotion.StepRunner interface
// that removes the content of a Git working tree.
type gitTreeClearer struct {
	schemaLoader gojsonschema.JSONLoader
}

// newGitTreeClearer returns an implementation of the promotion.StepRunner
// interface that removes the content of a Git working tree.
func newGitTreeClearer(promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &gitTreeClearer{schemaLoader: getConfigSchemaLoader(stepKindGitClear)}
}

// Run implements the promotion.StepRunner interface.
func (g *gitTreeClearer) Run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
) (promotion.StepResult, error) {
	cfg, err := g.convert(stepCtx.Config)
	if err != nil {
		return promotion.StepResult{
			Status: kargoapi.PromotionStepStatusFailed,
		}, &promotion.TerminalError{Err: err}
	}
	return g.run(ctx, stepCtx, cfg)
}

// convert validates gitTreeClearer configuration against a JSON schema and
// converts it into a stepconfig.GitClearConfig struct.
func (g *gitTreeClearer) convert(cfg promotion.Config) (stepconfig.GitClearConfig, error) {
	return validateAndConvert[stepconfig.GitClearConfig](g.schemaLoader, cfg, stepKindGitClear)
}

func (g *gitTreeClearer) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg stepconfig.GitClearConfig,
) (promotion.StepResult, error) {
	p, err := promotion.ExternalPath(stepCtx, cfg.Path)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
	}
	if _, err = checkWorkTreeGitDirs(stepCtx, cfg.Path); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusFailed},
			&promotion.TerminalError{Err: err}
	}
	workTree, err := git.LoadWorkTree(ctx, p, nil)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error loading working tree from %s: %w", cfg.Path, err)
	}
	// workTree.Clear() won't remove any files that aren't indexed. This is a bit
	// of a hack to ensure that we don't have any untracked files in the working
	// tree so that workTree.Clear() will remove everything.
	if err = workTree.AddAll(ctx); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error adding all files to working tree at %s: %w", cfg.Path, err)
	}
	if err = workTree.Clear(ctx); err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error clearing working tree at %s: %w", cfg.Path, err)
	}
	return promotion.StepResult{Status: kargoapi.PromotionStepStatusSucceeded}, nil
}

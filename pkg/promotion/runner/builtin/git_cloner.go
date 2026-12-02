package builtin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xeipuuv/gojsonschema"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/runner/builtin"
)

const stepKindGitClone = "git-clone"

func init() {
	promotion.DefaultStepRunnerRegistry.MustRegister(
		promotion.StepRunnerRegistration{
			Name: stepKindGitClone,
			Metadata: promotion.StepRunnerMetadata{
				RequiredCapabilities: []promotion.StepRunnerCapability{
					promotion.StepCapabilityAccessCredentials,
					promotion.StepCapabilityAccessGitUser,
					// This step runner doesn't directly use the k8s client for the Kargo
					// control plane's underlying cluster directly, but the default
					// GitUserResolver implementation, which is injected when
					// StepCapabilityAccessGitUser is requested, DOES use it.
					//
					// At present, this fact requires this runner to request
					// StepCapabilityAccessControlPlane as well, as this is the only
					// capability that will cause EE's much more complex promotion
					// orchestrator to perform necessary k8s client setup for this step.
					//
					// TODO(krancour): This is something to revisit in the future as OSS
					// and EE both continue to evolve.
					promotion.StepCapabilityAccessControlPlane,
				},
			},
			Value: newGitCloner,
		},
	)
}

// gitCloner is an implementation of the promotion.StepRunner interface that
// clones one or more refs from a remote Git repository to one or more working
// directories.
type gitCloner struct {
	gitUserResolver promotion.GitUserResolver
	credsDB         credentials.Database
	schemaLoader    gojsonschema.JSONLoader
}

// filterForCheckouts returns the clone filter to use based on checkout
// configurations. Returns git.FilterBlobless if all checkouts specify sparse
// patterns, returns empty string otherwise to avoid on-demand blob fetches for
// full checkouts.
func filterForCheckouts(checkouts []builtin.Checkout) string {
	for _, checkout := range checkouts {
		if len(checkout.Sparse) == 0 {
			return ""
		}
	}
	return git.FilterBlobless
}

// newGitCloner returns an implementation of the promotion.StepRunner interface
// that clones one or more refs from a remote Git repository to one or more
// working directories.
func newGitCloner(caps promotion.StepRunnerCapabilities) promotion.StepRunner {
	return &gitCloner{
		credsDB:         caps.CredsDB,
		gitUserResolver: caps.GitUserResolver,
		schemaLoader:    getConfigSchemaLoader(stepKindGitClone),
	}
}

// Run implements the promotion.StepRunner interface.
func (g *gitCloner) Run(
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

func (g *gitCloner) convert(cfg promotion.Config) (builtin.GitCloneConfig, error) {
	typedCfg, err := validateAndConvert[builtin.GitCloneConfig](g.schemaLoader, cfg, stepKindGitClone)
	if err != nil {
		return builtin.GitCloneConfig{}, err
	}

	// Ensure any specified aliases are unique across all checkouts
	seen := make(map[string]struct{})
	for i, checkout := range typedCfg.Checkout {
		// A checkout at the working directory itself would make everything that
		// any step writes there part of its working tree.
		if rel, pathErr := promotion.WorkspacePath(checkout.Path); pathErr == nil && rel == "." {
			return builtin.GitCloneConfig{}, fmt.Errorf(
				"checkout[%d]: path %q is the working directory itself; "+
					"check out into a subdirectory",
				i, checkout.Path,
			)
		}
		if checkout.As != "" {
			if _, exists := seen[checkout.As]; exists {
				return builtin.GitCloneConfig{},
					fmt.Errorf("duplicate checkout alias %q at checkout[%d]", checkout.As, i)
			}
			seen[checkout.As] = struct{}{}
		}
	}

	return typedCfg, nil
}

func (g *gitCloner) run(
	ctx context.Context,
	stepCtx *promotion.StepContext,
	cfg builtin.GitCloneConfig,
) (promotion.StepResult, error) {
	var repoCreds *git.RepoCredentials
	creds, err := g.credsDB.Get(
		ctx,
		stepCtx.Project,
		credentials.TypeGit,
		cfg.RepoURL,
	)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error getting credentials for %s: %w", cfg.RepoURL, err)
	}
	if creds != nil {
		repoCreds = &git.RepoCredentials{
			Username:      creds.Username,
			Password:      creds.Password,
			SSHPrivateKey: creds.SSHPrivateKey,
		}
	}

	var repoUser git.User
	if cfg.Author != nil {
		repoUser = git.User{
			Name:       cfg.Author.Name,
			Email:      cfg.Author.Email,
			SigningKey: cfg.Author.SigningKey, // Optional, may be empty
		}
	} else {
		repoUser, err = g.gitUserResolver.Resolve(ctx)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("error resolving system git user: %w", err)
		}
	}

	storageDir, err := gitStorageDir(stepCtx.WorkDir)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error preparing repository storage: %w", err)
	}

	repo, err := git.CloneBare(
		cfg.RepoURL,
		&git.ClientOptions{
			User:                  &repoUser,
			Credentials:           repoCreds,
			InsecureSkipTLSVerify: cfg.InsecureSkipTLSVerify,
		},
		&git.BareCloneOptions{
			BaseDir: storageDir,
			Filter:  filterForCheckouts(cfg.Checkout),
		},
	)
	if err != nil {
		return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
			fmt.Errorf("error cloning %s: %w", cfg.RepoURL, err)
	}
	commits := make(map[string]any)
	for _, checkout := range cfg.Checkout {
		var ref string
		switch {
		case checkout.Branch != "":
			ref = checkout.Branch
			if err = ensureRemoteBranch(stepCtx.Root, repo, ref, checkout.Create); err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("error ensuring existence of remote branch %s: %w", ref, err)
			}
		case checkout.Commit != "":
			ref = checkout.Commit
		case checkout.Tag != "":
			ref = checkout.Tag
		}
		path, err := promotion.ExternalPath(stepCtx, checkout.Path)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored}, err
		}
		worktree, err := repo.AddWorkTree(
			path,
			&git.AddWorkTreeOptions{
				Ref:    ref,
				Sparse: checkout.Sparse,
			},
		)
		if err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf(
					"error adding work tree %s to repo %s: %w",
					checkout.Path, cfg.RepoURL, err,
				)
		}
		if cfg.RecurseSubmodules {
			if err = worktree.UpdateSubmodules(); err != nil {
				return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
					fmt.Errorf("error updating submodules for worktree at %s: %w", path, err)
			}
		}
		key := checkout.Path
		if checkout.As != "" {
			key = checkout.As
		}
		if commits[key], err = worktree.LastCommitID(); err != nil {
			return promotion.StepResult{Status: kargoapi.PromotionStepStatusErrored},
				fmt.Errorf("error resolving HEAD for worktree at %s: %w", path, err)
		}
	}
	// Note: We do NOT defer repo.Close() because we want to keep the repository
	// around on the FS for subsequent promotion steps to use. The Engine will
	// handle all work dir cleanup.
	return promotion.StepResult{
		Status: kargoapi.PromotionStepStatusSucceeded,
		Output: map[string]any{"commits": commits},
	}, nil
}

// ensureRemoteBranch checks for the existence of a remote branch. If the remote
// branch exists, no action is taken and nil is returned. If the branch does not
// exist and create == true, an empty orphaned branch is created, using a
// temporary working tree in root, and pushed to the remote. If the branch does
// not exist and create == false, an error is returned.
func ensureRemoteBranch(
	root *os.Root,
	repo git.BareRepo,
	branch string,
	create bool,
) error {
	exists, err := repo.RemoteBranchExists(branch)
	if err != nil {
		return fmt.Errorf(
			"error checking if remote branch %q of repo %s exists: %w",
			branch, repo.URL(), err,
		)
	}
	if exists {
		return nil
	}
	if !create {
		return fmt.Errorf(
			"remote branch %q of repo %s does not exist; set create=true if you'd "+
				"like a non-existent remote branch to be automatically created at "+
				"checkout",
			branch,
			repo.URL(),
		)
	}
	tmpDir, err := mkdirTemp(root, ".", "repo-*")
	if err != nil {
		return fmt.Errorf("error creating temporary directory: %w", err)
	}
	workTree, err := repo.AddWorkTree(
		filepath.Join(root.Name(), tmpDir),
		&git.AddWorkTreeOptions{Orphan: true},
	)
	if err != nil {
		return fmt.Errorf(
			"error adding temporary working tree for branch %q of repo %s: %w",
			branch, repo.URL(), err,
		)
	}
	defer workTree.Close()
	// `git worktree add --orphan some/path` (i.e. the preceding
	// repo.AddWorkTree() call) creates a new orphaned branch named "path". We
	// have no control over the branch name. It will always be equal to the last
	// component of the path. So, we will immediately create _another_ orphaned
	// branch with the name we really wanted before making an initial commit and
	// pushing it to the remote.
	if err = workTree.CreateOrphanedBranch(branch); err != nil {
		return err
	}
	if err = workTree.Commit(
		"Initial commit",
		&git.CommitOptions{AllowEmpty: true},
	); err != nil {
		return fmt.Errorf(
			"error making initial commit to new branch %q of repo %s: %w",
			branch, repo.URL(), err,
		)
	}
	if err = workTree.Push(&git.PushOptions{TargetBranch: branch}); err != nil {
		return fmt.Errorf(
			"error pushing initial commit to new branch %q to repo %s: %w",
			branch, repo.URL(), err,
		)
	}
	return nil
}

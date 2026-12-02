package git

import (
	"context"
	"fmt"
	"os"

	libExec "github.com/akuity/kargo/pkg/exec"
)

// Repo is an interface for interacting with a Git repository with a single
// working tree.
type Repo interface {
	// Close cleans up file system resources used by this repository. This should
	// always be called before a repository goes out of scope.
	Close(ctx context.Context) error
	// Dir returns an absolute path to the repository.
	Dir() string
	// HomeDir returns an absolute path to the home directory of the system user
	// who has cloned this repo.
	HomeDir() string
	// URL returns the remote URL of the repository as it was originally provided
	// when the repository was cloned.
	URL() string
	WorkTree
}

// repo is an implementation of the Repo interface for interacting with a Git
// repository.
type repo struct {
	*baseRepo
	*workTree
}

// CloneOptions represents options for cloning a Git repository with a single
// working tree.
type CloneOptions struct {
	// BaseDir is an existing directory within which all other directories created
	// and managed by the Repo implementation will be created. If not specified,
	// the operating system's temporary directory will be used. Overriding that
	// default is useful under certain circumstances.
	BaseDir string
	// Branch is the name of the branch to clone. If not specified, the default
	// branch will be cloned. This option is ignored if Bare is true.
	Branch string
	// Depth is the number of commits to fetch from the remote repository. If
	// zero, all commits will be fetched. This option is ignored if Bare is true.
	Depth uint
	// Blobless enables blobless cloning (--filter=blob:none). When set, the
	// initial clone downloads all commits and trees but defers blob downloads
	// until checkout. Combine with sparse checkout to minimize disk usage on
	// large repositories. The server must support partial clones; if it does
	// not, the clone will fail.
	Blobless bool
	// SingleBranch indicates whether the clone should be a single-branch clone.
	// This option is ignored if Bare is true.
	SingleBranch bool
}

// Clone produces a local clone of the remote git repository at the specified
// URL and returns an implementation of the Repo interface that is stateful and
// NOT suitable for use across multiple goroutines. This function will also
// perform any setup that is required for successfully authenticating to the
// remote repository.
func Clone(
	ctx context.Context,
	repoURL string,
	clientOpts *ClientOptions,
	cloneOpts *CloneOptions,
) (_ Repo, err error) {
	if err = validateRepoURL(repoURL); err != nil {
		return nil, err
	}
	if clientOpts == nil {
		clientOpts = &ClientOptions{}
	}
	if cloneOpts == nil {
		cloneOpts = &CloneOptions{}
	}
	baseRepo := &baseRepo{
		creds:       clientOpts.Credentials,
		originalURL: repoURL,
		accessURL:   repoURL,
	}
	r := &repo{
		baseRepo: baseRepo,
		workTree: &workTree{
			baseRepo: baseRepo,
		},
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(r.homeDir)
		}
	}()
	if err = r.setupDirs(ctx, cloneOpts.BaseDir); err != nil {
		return nil, err
	}
	if err = r.setupClient(ctx, clientOpts); err != nil {
		return nil, err
	}
	if err = r.clone(ctx, cloneOpts); err != nil {
		return nil, err
	}
	if err = r.saveDirs(ctx); err != nil {
		return nil, err
	}
	if err = r.saveOriginalURL(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *repo) clone(ctx context.Context, opts *CloneOptions) error {
	if opts == nil {
		opts = &CloneOptions{}
	}
	args := []string{"clone", "--no-tags"}
	if opts.Branch != "" {
		args = append(args, "--branch", opts.Branch)
	}
	if opts.SingleBranch {
		args = append(args, "--single-branch")
	}
	if opts.Depth > 0 {
		args = append(args, "--depth", fmt.Sprint(opts.Depth))
	}
	if opts.Blobless {
		args = append(args, "--filter", "blob:none")
	}
	args = append(args, r.accessURL, r.dir)
	cmd := r.buildGitCommand(ctx, args...)
	cmd.Dir = r.homeDir // Override the cmd.Dir that's set by r.buildGitCommand()
	if _, err := libExec.Exec(cmd); err != nil {
		return fmt.Errorf("error cloning repo %q into %q: %w", r.originalURL, r.dir, err)
	}
	return nil
}

type LoadRepoOptions struct {
	Credentials *RepoCredentials
}

func LoadRepo(
	ctx context.Context,
	path string,
	opts *LoadRepoOptions,
) (Repo, error) {
	if opts == nil {
		opts = &LoadRepoOptions{}
	}
	baseRepo := &baseRepo{
		creds: opts.Credentials,
		dir:   path,
	}
	r := &repo{
		baseRepo: baseRepo,
		workTree: &workTree{
			baseRepo: baseRepo,
		},
	}
	if err := r.loadHomeDir(ctx); err != nil {
		return nil, fmt.Errorf("error reading repo home dir from config: %w", err)
	}
	if err := r.loadURLs(ctx); err != nil {
		return nil,
			fmt.Errorf(`error reading URL of remote "origin" from config: %w`, err)
	}
	if err := r.setupAuth(r.homeDir); err != nil {
		return nil, fmt.Errorf("error configuring the credentials: %w", err)
	}
	return r, nil
}

func (r *repo) Close(context.Context) error {
	return os.RemoveAll(r.homeDir)
}

package livediff

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/logging"
)

const (
	headRef         = "HEAD"
	branchRefPrefix = "refs/heads/"
	tagRefPrefix    = "refs/tags/"

	// maxConcurrentCheckouts limits how many repositories are cloned at once,
	// across all requests, so that requests cannot make the API server clone
	// without bound.
	maxConcurrentCheckouts = 4
)

// commitIDRegex matches full SHA-1 and SHA-256 commit IDs.
var commitIDRegex = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// CredentialsFunc returns the credentials, if any, for reading the Git
// repository at repoURL on behalf of project.
type CredentialsFunc func(
	ctx context.Context,
	project string,
	repoURL string,
) (*git.RepoCredentials, error)

// lsRemoteFunc lists the refs of the remote repository at repoURL that match
// patterns.
type lsRemoteFunc func(
	ctx context.Context,
	repoURL string,
	clientOpts *git.ClientOptions,
	patterns ...string,
) ([]git.RemoteRef, error)

// NewGitCheckout returns a Checkout that clones repositories with the Git CLI,
// using credentials from credsFn, which may be nil to clone anonymously. Only
// the revision that is checked out is fetched, and only as deep as needed.
func NewGitCheckout(credsFn CredentialsFunc) Checkout {
	slots := make(chan struct{}, maxConcurrentCheckouts)
	return func(
		ctx context.Context,
		project string,
		repoURL string,
		revision string,
	) (string, func(), error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}

		var creds *git.RepoCredentials
		if credsFn != nil {
			var err error
			if creds, err = credsFn(ctx, project, repoURL); err != nil {
				return "", nil, err
			}
		}
		clientOpts := &git.ClientOptions{Credentials: creds}
		ref, err := qualifyRevision(ctx, git.LsRemote, repoURL, clientOpts, revision)
		if err != nil {
			return "", nil, err
		}
		repo, err := git.Clone(
			ctx,
			repoURL,
			clientOpts,
			&git.CloneOptions{
				BaseCloneOptions: git.BaseCloneOptions{
					Refs:  []string{ref},
					Depth: 1,
				},
				Checkout: ref,
			},
		)
		if err != nil {
			return "", nil, err
		}
		// The clone is removed even if the request has ended, e.g. because it
		// timed out.
		cleanupCtx := context.WithoutCancel(ctx)
		cleanup := func() {
			if err := repo.Close(cleanupCtx); err != nil {
				logging.LoggerFromContext(cleanupCtx).Error(
					err, "error cleaning up repository clone", "repo", repoURL,
				)
			}
		}
		return repo.Dir(), cleanup, nil
	}
}

// qualifyRevision returns revision in a form that can be cloned: HEAD, a
// fully qualified branch or tag ref, or a full commit ID. Those are returned
// as they are. Anything else (e.g. "main" or "v1.0.0", as an Argo CD
// Application's targetRevision often is) is looked up in the remote
// repository as a branch, then as a tag.
func qualifyRevision(
	ctx context.Context,
	lsRemote lsRemoteFunc,
	repoURL string,
	clientOpts *git.ClientOptions,
	revision string,
) (string, error) {
	if revision == headRef ||
		commitIDRegex.MatchString(revision) ||
		strings.HasPrefix(revision, branchRefPrefix) ||
		strings.HasPrefix(revision, tagRefPrefix) {
		return revision, nil
	}
	branch, tag := branchRefPrefix+revision, tagRefPrefix+revision
	refs, err := lsRemote(ctx, repoURL, clientOpts, branch, tag)
	if err != nil {
		return "", fmt.Errorf("error resolving revision %q: %w", revision, err)
	}
	for _, want := range []string{branch, tag} {
		for _, ref := range refs {
			if ref.Name == want {
				return want, nil
			}
		}
	}
	return "", fmt.Errorf(
		"revision %q is not a branch or tag of the repository, nor a full commit ID",
		revision,
	)
}

package livediff

import (
	"context"

	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/logging"
)

// CredentialsFunc returns the credentials, if any, for reading the Git
// repository at repoURL on behalf of project.
type CredentialsFunc func(
	ctx context.Context,
	project string,
	repoURL string,
) (*git.RepoCredentials, error)

// NewGitCheckout returns a Checkout that clones repositories with the Git CLI,
// using credentials from credsFn, which may be nil to clone anonymously.
func NewGitCheckout(credsFn CredentialsFunc) Checkout {
	return func(
		ctx context.Context,
		project string,
		repoURL string,
		revision string,
	) (string, func(), error) {
		var creds *git.RepoCredentials
		if credsFn != nil {
			var err error
			if creds, err = credsFn(ctx, project, repoURL); err != nil {
				return "", nil, err
			}
		}
		repo, err := git.Clone(
			ctx,
			repoURL,
			&git.ClientOptions{Credentials: creds},
			&git.CloneOptions{Checkout: revision},
		)
		if err != nil {
			return "", nil, err
		}
		cleanup := func() {
			if err := repo.Close(ctx); err != nil {
				logging.LoggerFromContext(ctx).Error(
					err, "error cleaning up repository clone", "repo", repoURL,
				)
			}
		}
		return repo.Dir(), cleanup, nil
	}
}

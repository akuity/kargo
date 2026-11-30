package gitprovider

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrPullRequestNotFound is returned when a pull request does not exist.
	ErrPullRequestNotFound = errors.New("pull request not found")
	// ErrPullRequestClosedUnmerged is returned when a pull request was closed
	// without being merged and can therefore never be merged.
	ErrPullRequestClosedUnmerged = errors.New("pull request is closed but not merged")
	// ErrPullRequestNotMergeable is returned when a pull request is open but
	// cannot be merged without human intervention (e.g. it has conflicts, or
	// the provider permanently rejected the merge).
	ErrPullRequestNotMergeable = errors.New("pull request cannot be merged")
	// ErrUnsupportedMergeMethod is returned when the requested merge method is
	// not supported by the provider.
	ErrUnsupportedMergeMethod = errors.New("unsupported merge method")
	// ErrMergeInProgress is returned when the provider is already merging the
	// pull request, typically on behalf of an earlier attempt whose response
	// was lost. The merge will either complete or be abandoned, so the outcome
	// should be observed later rather than treated as final.
	ErrMergeInProgress = errors.New("merge already in progress")
)

// PullRequestState represents the state of a pull request. e.g. Closed, Open,
// etc.
type PullRequestState string

const (
	// PullRequestStateAny represents all pull requests, regardless of state.
	PullRequestStateAny PullRequestState = "Any"
	// PullRequestStateClosed represents pull requests that are (logically)
	// closed. Depending on the underlying provider, this may encompass pull
	// requests in other states such as "merged" or "declined".
	PullRequestStateClosed PullRequestState = "Closed"
	// PullRequestStateOpen represents pull requests that are (logically) open.
	// Depending on the underlying provider, this may encompass pull requests in
	// other states such as "draft" or "ready for review".
	PullRequestStateOpen PullRequestState = "Open"
)

// Options encapsulates options used in instantiating any implementation
// of Interface.
type Options struct {
	// Name specifies which Git provider to use when that information cannot be
	// inferred from the repository URL.
	Name string
	// Token is the access token used to authenticate against the Git provider's
	// API.
	Token string
	// InsecureSkipTLSVerify specifies whether certificate verification errors
	// should be ignored when connecting to the Git provider's API.
	InsecureSkipTLSVerify bool
}

// Interface is an abstracted interface for interacting with a single repository
// hosted by some a Git hosting provider (e.g. GitHub, GitLab, BitBucket,
// etc.).
type Interface interface {
	// CreatePullRequest creates a pull request.
	CreatePullRequest(context.Context, *CreatePullRequestOpts) (*PullRequest, error)

	// GetPullRequest gets an existing pull request by ID
	GetPullRequest(context.Context, int64) (*PullRequest, error)

	// ListPullRequests lists pull requests by the given options. Implementations
	// have no obligation to sort the results in any particular order, due mainly
	// to differences in the underlying provider APIs. It is the responsibility of
	// the caller to sort the results as needed.
	ListPullRequests(context.Context, *ListPullRequestOptions) ([]PullRequest, error)

	// MergePullRequest attempts to merge a pull request.
	// Returns:
	// - *PullRequest: the merged PR if successful
	// - bool: true if merge was performed, false if PR is not ready to merge
	// - error: only for actual errors (auth, network, invalid PR, etc.).
	//   Implementations wrap ErrPullRequestNotFound,
	//   ErrPullRequestClosedUnmerged, ErrPullRequestNotMergeable, or
	//   ErrUnsupportedMergeMethod when retrying cannot succeed without human
	//   intervention, so callers can tell those apart from errors that may be
	//   transient. Implementations wrap ErrMergeInProgress when the provider is
	//   already merging the PR and the outcome is not yet known.
	MergePullRequest(context.Context, int64, *MergePullRequestOpts) (*PullRequest, bool, error)

	// DeleteBranch deletes the named branch from the repository. Deleting a
	// branch that does not exist is not an error, so that callers may safely
	// retry.
	DeleteBranch(context.Context, string) error

	// GetCommitURL returns a commit URL inferred from the provided repository URL
	// and commit ID.
	GetCommitURL(repoURL string, commitID string) (string, error)
}

// CreatePullRequestOpts encapsulates the options used when creating a pull
// request.
type CreatePullRequestOpts struct {
	// Title is the title of the pull request.
	Title string
	// Description is the body of the pull request.
	Description string
	// Head is the name of the source branch.
	Head string
	// Base is the name of the target branch.
	Base string
	// Labels is an array of strings that should be added as labels to the pull request.
	Labels []string
}

// ListPullRequestOptions encapsulates the options used when listing pull
// requests.
type ListPullRequestOptions struct {
	// State is the pull request state (one of: Any, Closed, or Open).
	State PullRequestState
	// HeadBranch is the name of the source branch. A non-empty value will limit
	// results to pull requests with the given source branch.
	HeadBranch string
	// HeadCommit is the SHA of the commit at the head of the source branch. A
	// non-empty value will limit results to pull requests with the given head
	// commit.
	HeadCommit string
	// BaseBranch is the name of the target branch. A non-empty value will limit
	// results to pull requests with the given target branch.
	BaseBranch string
}

// MergePullRequestOpts encapsulates the options used when merging a pull
// request.
type MergePullRequestOpts struct {
	// MergeMethod is the method to use when merging. If empty, the provider's
	// API uses the repository's configured default merge method.
	MergeMethod string
}

// PullRequest is an abstracted representation of a Git hosting provider's pull
// request object (or equivalent; e.g. a GitLab merge request).
type PullRequest struct {
	// Number is the pull request number, which is unique only within a single
	// repository.
	Number int64 `json:"id"`
	// URL is the URL to the pull request.
	URL string `json:"url"`
	// Open is true if the pull request is logically open. Depending on the
	// underlying Git hosting provider, this may encompass pull requests in other
	// states such as "draft" or "ready for review".
	Open bool `json:"open"`
	// Merged is true if the pull request was merged.
	Merged bool `json:"merged"`
	// MergeCommitSHA is the SHA of the merge commit.
	MergeCommitSHA string `json:"mergeCommitSHA"`
	// Object is the underlying object from the Git hosting provider.
	Object any `json:"-"`
	// HeadSHA is the SHA of the commit at the head of the source branch.
	HeadSHA string `json:"headSHA"`
	// HeadBranch is the name of the source branch.
	HeadBranch string `json:"headBranch"`
	// CreatedAt is the time the pull request was created.
	CreatedAt *time.Time `json:"createdAt"`
}

// Fake is a fake implementation of the provider Interface used to facilitate
// testing.
type Fake struct {
	// CreatePullRequestFn defines the functionality of the CreatePullRequest
	// method.
	CreatePullRequestFn func(
		context.Context,
		*CreatePullRequestOpts,
	) (*PullRequest, error)
	// GetPullRequestFn defines the functionality of the GetPullRequest method.
	GetPullRequestFn func(context.Context, int64) (*PullRequest, error)
	// ListPullRequestsFn defines the functionality of the ListPullRequests
	// method.
	ListPullRequestsFn func(
		context.Context,
		*ListPullRequestOptions,
	) ([]PullRequest, error)
	// MergePullRequestFn defines the functionality of the MergePullRequest method.
	MergePullRequestFn func(context.Context, int64, *MergePullRequestOpts) (*PullRequest, bool, error)
	// DeleteBranchFn defines the functionality of the DeleteBranch method.
	DeleteBranchFn func(context.Context, string) error
	// GetCommitURLFn defines the functionality of the GetCommitURL method.
	GetCommitURLFn func(repoURL string, commitID string) (string, error)
}

// CreatePullRequest implements gitprovider.Interface.
func (f *Fake) CreatePullRequest(
	ctx context.Context,
	opts *CreatePullRequestOpts,
) (*PullRequest, error) {
	return f.CreatePullRequestFn(ctx, opts)
}

// GetPullRequest implements gitprovider.Interface.
func (f *Fake) GetPullRequest(
	ctx context.Context,
	number int64,
) (*PullRequest, error) {
	return f.GetPullRequestFn(ctx, number)
}

// ListPullRequests implements gitprovider.Interface.
func (f *Fake) ListPullRequests(
	ctx context.Context,
	opts *ListPullRequestOptions,
) ([]PullRequest, error) {
	return f.ListPullRequestsFn(ctx, opts)
}

// MergePullRequest implements gitprovider.Interface.
func (f *Fake) MergePullRequest(
	ctx context.Context,
	id int64,
	opts *MergePullRequestOpts,
) (*PullRequest, bool, error) {
	return f.MergePullRequestFn(ctx, id, opts)
}

// DeleteBranch implements gitprovider.Interface.
func (f *Fake) DeleteBranch(ctx context.Context, branch string) error {
	return f.DeleteBranchFn(ctx, branch)
}

// GetCommitURL implements gitprovider.Interface.
func (f *Fake) GetCommitURL(repoURL string, sha string) (string, error) {
	return f.GetCommitURLFn(repoURL, sha)
}

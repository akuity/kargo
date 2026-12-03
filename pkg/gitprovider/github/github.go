package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/go-github/v76/github"
	"k8s.io/utils/ptr"

	ghutil "github.com/akuity/kargo/pkg/github"
	"github.com/akuity/kargo/pkg/gitprovider"
)

const ProviderName = "github"

// GitHub pull request states
const (
	prStateAll    = "all"
	prStateClosed = "closed"
	prStateOpen   = "open"
)

// GitHub pull request mergeable states. GitHub computes mergeability
// asynchronously and reports the outcome via the PR's mergeable_state field.
// These values are not formally documented but are stable in practice.
const (
	// mergeableStateClean indicates the PR is mergeable and all required checks
	// have passed.
	mergeableStateClean = "clean"
	// mergeableStateUnstable indicates the PR is mergeable, but some
	// non-required checks are failing.
	mergeableStateUnstable = "unstable"
	// mergeableStateHasHooks indicates the PR is mergeable and pre-receive hooks
	// are configured.
	mergeableStateHasHooks = "has_hooks"
	// mergeableStateBlocked indicates the merge is blocked by required reviews or
	// checks that have not yet been satisfied.
	mergeableStateBlocked = "blocked"
	// mergeableStateBehind indicates the head branch is behind the base branch,
	// typically because the base branch moved forward.
	mergeableStateBehind = "behind"
	// mergeableStateDraft indicates the PR is a draft and cannot be merged.
	mergeableStateDraft = "draft"
	// mergeableStateDirty indicates the PR has merge conflicts.
	mergeableStateDirty = "dirty"
	// mergeableStateUnknown indicates GitHub has not finished computing
	// mergeability.
	mergeableStateUnknown = "unknown"
)

// Substrings GitHub includes in the message of a 405 from the merge endpoint.
// GitHub uses that one status code for every reason a merge cannot be
// performed, so the message is the only way to tell a condition that may clear
// on its own from one that never will.
const (
	// mergeBaseModifiedMsg appears when the base branch moved between the
	// mergeability check and the merge call. Full message: "Base branch was
	// modified. Review and try the merge again."
	mergeBaseModifiedMsg = "Base branch was modified"
	// mergeNotMergeableMsg is GitHub's generic rejection when the PR's state does
	// not permit a merge -- most often an unsatisfied branch protection rule.
	// Full message: "Pull Request is not mergeable"
	mergeNotMergeableMsg = "Pull Request is not mergeable"
	// mergeNotAllowedMsg marks a merge method the repository will not accept.
	// GitHub words this several ways -- "Squash merges are not allowed on this
	// repository", "Merge commits are not allowed on this repository.", "Rebase
	// merges are not allowed", and, where a ruleset restricts the methods
	// permitted for a branch, wording that names the selected method -- so match
	// only the phrase they share. No transient rejection contains it as far as we
	// can tell.
	mergeNotAllowedMsg = "not allowed"
)

// refNotFoundMsg is the message GitHub includes in the 422 returned when
// deleting a ref that does not exist. Full message: "Reference does not exist"
const refNotFoundMsg = "Reference does not exist"

var registration = gitprovider.Registration{
	Predicate: func(repoURL string) bool {
		u, err := url.Parse(repoURL)
		if err != nil {
			return false
		}
		// We assume that any hostname with the word "github" in it can use this
		// provider. We also explicitly support 'ghe.com' (GitHub Enterprise Cloud).
		// NOTE: We will miss cases where the host is GitHub Enterprise
		// but doesn't incorporate the word "github" or "ghe.com" (e.g. 'git.mycompany.com').
		return strings.Contains(u.Host, ProviderName) || strings.HasSuffix(u.Host, ".ghe.com")
	},
	NewProvider: func(
		repoURL string,
		opts *gitprovider.Options,
	) (gitprovider.Interface, error) {
		return NewProvider(repoURL, opts)
	},
}

func init() {
	gitprovider.Register(ProviderName, registration)
}

type githubClient interface {
	CreatePullRequest(
		ctx context.Context,
		owner string,
		repo string,
		pull *github.NewPullRequest,
	) (*github.PullRequest, *github.Response, error)

	ListPullRequests(
		ctx context.Context,
		owner string,
		repo string,
		opts *github.PullRequestListOptions,
	) ([]*github.PullRequest, *github.Response, error)

	GetPullRequests(
		ctx context.Context,
		owner string,
		repo string,
		number int,
	) (*github.PullRequest, *github.Response, error)

	MergePullRequest(
		ctx context.Context,
		owner string,
		repo string,
		number int,
		commitMessage string,
		options *github.PullRequestOptions,
	) (*github.PullRequestMergeResult, *github.Response, error)

	AddLabelsToIssue(
		ctx context.Context,
		owner string,
		repo string,
		number int,
		labels []string,
	) ([]*github.Label, *github.Response, error)

	DeleteRef(
		ctx context.Context,
		owner string,
		repo string,
		ref string,
	) (*github.Response, error)
}

// provider is a GitHub implementation of gitprovider.Interface.
type provider struct { // nolint: revive
	owner  string
	repo   string
	client githubClient
}

// NewProvider returns a GitHub-based implementation of gitprovider.Interface.
func NewProvider(
	repoURL string,
	opts *gitprovider.Options,
) (gitprovider.Interface, error) {
	if opts == nil {
		opts = &gitprovider.Options{}
	}

	_, _, owner, repo, err := ghutil.ParseRepoURL(repoURL)
	if err != nil {
		return nil, err
	}

	client, err := ghutil.NewClient(repoURL, &ghutil.ClientOptions{
		Token:                 opts.Token,
		InsecureSkipTLSVerify: opts.InsecureSkipTLSVerify,
	})
	if err != nil {
		return nil, err
	}

	return &provider{
		owner:  owner,
		repo:   repo,
		client: &githubClientWrapper{client},
	}, nil
}

type githubClientWrapper struct {
	client *github.Client
}

func (g githubClientWrapper) CreatePullRequest(
	ctx context.Context,
	owner string,
	repo string,
	pull *github.NewPullRequest,
) (*github.PullRequest, *github.Response, error) {
	return g.client.PullRequests.Create(ctx, owner, repo, pull)
}

func (g githubClientWrapper) ListPullRequests(
	ctx context.Context,
	owner string,
	repo string,
	opts *github.PullRequestListOptions,
) ([]*github.PullRequest, *github.Response, error) {
	return g.client.PullRequests.List(ctx, owner, repo, opts)
}

func (g githubClientWrapper) GetPullRequests(
	ctx context.Context,
	owner string,
	repo string,
	number int,
) (*github.PullRequest, *github.Response, error) {
	return g.client.PullRequests.Get(ctx, owner, repo, number)
}

func (g githubClientWrapper) MergePullRequest(
	ctx context.Context,
	owner string,
	repo string,
	number int,
	commitMessage string,
	options *github.PullRequestOptions,
) (*github.PullRequestMergeResult, *github.Response, error) {
	return g.client.PullRequests.Merge(ctx, owner, repo, number, commitMessage, options)
}

func (g githubClientWrapper) AddLabelsToIssue(
	ctx context.Context,
	owner string,
	repo string,
	number int,
	labels []string,
) ([]*github.Label, *github.Response, error) {
	return g.client.Issues.AddLabelsToIssue(ctx, owner, repo, number, labels)
}

func (g githubClientWrapper) DeleteRef(
	ctx context.Context,
	owner string,
	repo string,
	ref string,
) (*github.Response, error) {
	return g.client.Git.DeleteRef(ctx, owner, repo, ref)
}

// CreatePullRequest implements gitprovider.Interface.
func (p *provider) CreatePullRequest(
	ctx context.Context,
	opts *gitprovider.CreatePullRequestOpts,
) (*gitprovider.PullRequest, error) {
	if opts == nil {
		opts = &gitprovider.CreatePullRequestOpts{}
	}
	ghPR, _, err := p.client.CreatePullRequest(
		ctx,
		p.owner,
		p.repo,
		&github.NewPullRequest{
			Title:               &opts.Title,
			Head:                &opts.Head,
			Base:                &opts.Base,
			Body:                &opts.Description,
			MaintainerCanModify: github.Ptr(false),
		},
	)
	if err != nil {
		return nil, err
	}
	if ghPR == nil {
		return nil, fmt.Errorf("unexpected nil pull request")
	}
	pr := convertGithubPR(*ghPR)
	if len(opts.Labels) > 0 {
		_, _, err = p.client.AddLabelsToIssue(
			ctx,
			p.owner,
			p.repo,
			int(pr.Number),
			opts.Labels,
		)
	}
	if err != nil {
		return nil, err
	}
	return &pr, nil
}

// GetPullRequest implements gitprovider.Interface.
func (p *provider) GetPullRequest(
	ctx context.Context,
	id int64,
) (*gitprovider.PullRequest, error) {
	ghPR, _, err := p.client.GetPullRequests(ctx, p.owner, p.repo, int(id))
	if err != nil {
		return nil, err
	}
	if ghPR == nil {
		return nil, fmt.Errorf("unexpected nil pull request")
	}
	pr := convertGithubPR(*ghPR)
	return &pr, nil
}

// ListPullRequests implements gitprovider.Interface.
func (p *provider) ListPullRequests(
	ctx context.Context,
	opts *gitprovider.ListPullRequestOptions,
) ([]gitprovider.PullRequest, error) {
	if opts == nil {
		opts = &gitprovider.ListPullRequestOptions{}
	}
	if opts.State == "" {
		opts.State = gitprovider.PullRequestStateOpen
	}
	listOpts := github.PullRequestListOptions{
		Head: opts.HeadBranch,
		Base: opts.BaseBranch,
		ListOptions: github.ListOptions{
			PerPage: 100, // Max
		},
	}
	switch opts.State {
	case gitprovider.PullRequestStateAny:
		listOpts.State = prStateAll
	case gitprovider.PullRequestStateClosed:
		listOpts.State = prStateClosed
	case gitprovider.PullRequestStateOpen:
		listOpts.State = prStateOpen
	default:
		return nil, fmt.Errorf("unknown pull request state %q", opts.State)
	}
	var prs []gitprovider.PullRequest
	for {
		ghPRs, res, err := p.client.ListPullRequests(ctx, p.owner, p.repo, &listOpts)
		if err != nil {
			return nil, err
		}
		for _, ghPR := range ghPRs {
			if opts.HeadCommit == "" || ptr.Deref(ghPR.Head.SHA, "") == opts.HeadCommit {
				prs = append(prs, convertGithubPR(*ghPR))
			}
		}
		if res == nil || res.NextPage == 0 {
			break
		}
		listOpts.Page = res.NextPage
	}

	return prs, nil
}

// MergePullRequest implements gitprovider.Interface.
func (p *provider) MergePullRequest(
	ctx context.Context,
	id int64,
	opts *gitprovider.MergePullRequestOpts,
) (*gitprovider.PullRequest, bool, error) {
	if opts == nil {
		opts = &gitprovider.MergePullRequestOpts{}
	}

	ghPR, _, err := p.client.GetPullRequests(ctx, p.owner, p.repo, int(id))
	if err != nil {
		var ghErr *github.ErrorResponse
		if errors.As(err, &ghErr) && ghErr.Response != nil &&
			ghErr.Response.StatusCode == http.StatusNotFound {
			return nil, false, fmt.Errorf(
				"%w: %w",
				gitprovider.ErrPullRequestNotFound,
				err,
			)
		}
		return nil, false, fmt.Errorf("error getting pull request %d: %w", id, err)
	}
	if ghPR == nil {
		return nil, false, gitprovider.ErrPullRequestNotFound
	}

	if ghPR.MergedAt != nil {
		pr := convertGithubPR(*ghPR)
		return &pr, true, nil
	}
	if ptr.Deref(ghPR.State, prStateClosed) != prStateOpen {
		return nil, false, gitprovider.ErrPullRequestClosedUnmerged
	}

	// Decide whether to attempt the merge based on GitHub's mergeable_state. This
	// is richer than the Mergeable boolean: it lets us distinguish a permanent
	// conflict (which will never resolve on its own) from transient conditions
	// such as pending checks, a base branch that has moved forward, or
	// mergeability that GitHub is still computing -- all of which a caller should
	// retry rather than fail on.
	//
	// policyBlocked records that the merge is blocked by repository policy, which
	// changes how a rejection from the merge call itself is interpreted below.
	var policyBlocked bool
	switch ghPR.GetMergeableState() {
	case mergeableStateClean, mergeableStateUnstable, mergeableStateHasHooks:
		// Mergeable now; fall through to the merge attempt below.
	case mergeableStateDirty:
		// A genuine merge conflict will not clear without human intervention.
		return nil, false, fmt.Errorf(
			"pull request has conflicts: %w",
			gitprovider.ErrPullRequestNotMergeable,
		)
	case mergeableStateBlocked, mergeableStateBehind:
		// The merge is blocked by branch protection or a repository ruleset: an
		// unsatisfied required review or status check, or a base branch that has
		// moved forward under a strict check requirement.
		//
		// mergeable_state describes the rules configured on the repository, not
		// the permissions of the caller, so it cannot tell us whether these rules
		// actually apply to the token in hand. A ruleset may name that identity as
		// a bypass actor, in which case GitHub will merge the PR despite the
		// blocked state. Attempt the merge and let GitHub adjudicate; if it
		// declines, the error handling below treats that as "not ready" rather
		// than as a failure.
		policyBlocked = true
	case mergeableStateDraft, mergeableStateUnknown:
		// A draft cannot be merged by anyone, and unknown means GitHub has not
		// finished computing mergeability. Neither warrants a merge attempt, but
		// both may clear; signal "not ready" so the caller can retry on a
		// subsequent reconciliation.
		return nil, false, nil
	default:
		// mergeable_state is unset or unrecognized; fall back to the Mergeable
		// boolean and the draft flag.
		if ptr.Deref(ghPR.Draft, false) || !ptr.Deref(ghPR.Mergeable, false) {
			return nil, false, nil
		}
	}

	// Merge the PR
	mergeResult, _, err := p.client.MergePullRequest(
		ctx,
		p.owner,
		p.repo,
		int(id),
		"", // Use default commit message.
		&github.PullRequestOptions{MergeMethod: opts.MergeMethod},
	)
	if err != nil {
		// GitHub returns 405 ("Method Not Allowed") whenever the merge cannot be
		// performed, which spans both transient and permanent conditions. Only the
		// transient ones may be reported as "not ready" for the caller to retry;
		// reporting a permanent one that way would loop forever under wait=true.
		var ghErr *github.ErrorResponse
		if errors.As(err, &ghErr) && ghErr.Response != nil &&
			ghErr.Response.StatusCode == http.StatusMethodNotAllowed {
			if isTransientMerge405(ghErr.Message, policyBlocked) {
				return nil, false, nil
			}
			// Permanent, or at least not recognizably transient. Surface GitHub's
			// message (carried by the wrapped error) so the cause is visible.
			if strings.Contains(ghErr.Message, mergeNotAllowedMsg) {
				// The requested merge method is disabled for the repository or
				// restricted for the branch.
				return nil, false, fmt.Errorf(
					"%w: %w",
					gitprovider.ErrUnsupportedMergeMethod,
					err,
				)
			}
			if !policyBlocked {
				// policyBlocked came from a read that may be stale by now. A required
				// check can go back to pending between that read and the merge call
				// (e.g. after a push to the head branch), and GitHub then rejects the
				// merge with a policy message we do not recognize. Before calling the
				// rejection permanent, re-read the PR and report not-ready if its
				// state now shows a condition that may clear on its own.
				mayClear, refreshErr := p.mergeMayBecomePossible(ctx, id)
				if refreshErr != nil {
					return nil, false, fmt.Errorf(
						"error re-reading pull request %d after merge rejection (%w): %w",
						id,
						err,
						refreshErr,
					)
				}
				if mayClear {
					return nil, false, nil
				}
			}
			return nil, false, fmt.Errorf(
				"%w: %w",
				gitprovider.ErrPullRequestNotMergeable,
				err,
			)
		}
		// Not a 405, so the failure may be transient (e.g. a 5xx).
		return nil, false, fmt.Errorf("error merging pull request %d: %w", id, err)
	}
	if mergeResult == nil {
		return nil, false, fmt.Errorf("unexpected nil merge result")
	}
	if !ptr.Deref(mergeResult.Merged, false) {
		return nil, false,
			fmt.Errorf("merge rejected for pull request %d", id)
	}

	updatedPR, _, err := p.client.GetPullRequests(ctx, p.owner, p.repo, int(id))
	if err != nil {
		return nil, false, fmt.Errorf("error getting pull request %d after merge: %w", id, err)
	}
	if updatedPR == nil {
		return nil, false, fmt.Errorf("unexpected nil pull request after merge")
	}

	pr := convertGithubPR(*updatedPR)

	return &pr, true, nil
}

// isTransientMerge405 reports whether the message of a 405 from GitHub's merge endpoint describes a
// condition that may clear on its own, meaning the merge is worth re-attempting. policyBlocked
// indicates the pull request was blocked by repository policy when its mergeability was checked,
// which widens what counts as transient.
func isTransientMerge405(msg string, policyBlocked bool) bool {
	switch {
	case strings.Contains(msg, mergeNotAllowedMsg):
		// The requested merge method is not permitted, whether disabled for the repository (e.g.
		// mergeMethod: squash with squash merges turned off) or restricted for the branch by a
		// ruleset. This is a misconfiguration that no amount of waiting will resolve, and it is
		// permanent even for a PR that policy blocks -- check it first.
		return false
	case strings.Contains(msg, mergeBaseModifiedMsg):
		// The base tip moved between the mergeability check and the merge call: a
		// TOCTOU race that fires when concurrent merges land on the same base.
		return true
	case strings.Contains(msg, mergeNotMergeableMsg):
		// GitHub's generic rejection: its own view of the pull request does not permit the merge,
		// contradicting the mergeable_state it reported moments earlier. This is deliberately not
		// gated on policyBlocked, which is derived from that same read. This case is what handles a
		// stale one, so gating it would mean trusting the value the rejection just discredited.
		// Report not-ready and let a fresher read decide.
		//
		// The retry cannot spin forever, because the caller should re-read the PR before trying
		// again. Once GitHub finishes recomputing, a conflict surfaces as mergeable_state dirty and
		// fails terminally, while an unsatisfied rule surfaces as blocked and takes the
		// policyBlocked path.
		return true
	default:
		// Anything else is transient only if the PR was already blocked by policy when we checked.
		// In that case the rejection tells us the caller is not authorized to bypass the rules, and
		// the merge becomes possible once the rules are satisfied -- a review lands, a required
		// check passes. Absent that context, treat the 405 as permanent rather than retry blindly.
		return policyBlocked
	}
}

// mergeMayBecomePossible re-reads the pull request and reports whether its
// current mergeable_state describes a condition that may clear without human
// intervention: a repository policy that is not yet satisfied, a base branch
// that has moved forward, a draft, or mergeability that GitHub is still
// computing.
func (p *provider) mergeMayBecomePossible(
	ctx context.Context,
	id int64,
) (bool, error) {
	ghPR, _, err := p.client.GetPullRequests(ctx, p.owner, p.repo, int(id))
	if err != nil {
		return false, err
	}
	if ghPR == nil {
		return false, nil
	}
	switch ghPR.GetMergeableState() {
	case mergeableStateBlocked,
		mergeableStateBehind,
		mergeableStateDraft,
		mergeableStateUnknown:
		return true, nil
	default:
		return false, nil
	}
}

// DeleteBranch implements gitprovider.Interface.
func (p *provider) DeleteBranch(ctx context.Context, branch string) error {
	_, err := p.client.DeleteRef(ctx, p.owner, p.repo, "heads/"+branch)
	if err == nil {
		return nil
	}
	// A branch that is already gone is not an error. GitHub reports this as a
	// 422 whose message names the missing reference; treat a 404 the same way.
	var ghErr *github.ErrorResponse
	if errors.As(err, &ghErr) && ghErr.Response != nil {
		switch {
		case ghErr.Response.StatusCode == http.StatusNotFound:
			return nil
		case ghErr.Response.StatusCode == http.StatusUnprocessableEntity &&
			strings.Contains(ghErr.Message, refNotFoundMsg):
			return nil
		}
	}
	return fmt.Errorf("error deleting branch %q: %w", branch, err)
}

// GetCommitURL implements gitprovider.Interface.
func (p *provider) GetCommitURL(
	repoURL string,
	sha string,
) (string, error) {
	_, host, owner, repo, err := ghutil.ParseRepoURL(repoURL)
	if err != nil {
		return "", fmt.Errorf("error processing repository URL: %s: %s", repoURL, err)
	}
	return fmt.Sprintf("https://%s/%s/%s/commit/%s", host, owner, repo, sha), nil
}

func convertGithubPR(ghPR github.PullRequest) gitprovider.PullRequest {
	pr := gitprovider.PullRequest{
		Number:         int64(ptr.Deref(ghPR.Number, 0)),
		URL:            ptr.Deref(ghPR.HTMLURL, ""),
		Open:           ptr.Deref(ghPR.State, prStateClosed) == prStateOpen,
		Merged:         ghPR.MergedAt != nil,
		MergeCommitSHA: ptr.Deref(ghPR.MergeCommitSHA, ""),
		Object:         ghPR,
		HeadSHA:        ptr.Deref(ghPR.Head.SHA, ""),
		HeadBranch:     ptr.Deref(ghPR.Head.Ref, ""),
	}
	if ghPR.CreatedAt != nil {
		pr.CreatedAt = &ghPR.CreatedAt.Time
	}
	return pr
}

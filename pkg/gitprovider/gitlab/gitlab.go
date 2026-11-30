package gitlab

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/go-cleanhttp"
	gitlab "gitlab.com/gitlab-org/api/client-go"
	"k8s.io/utils/ptr"

	"github.com/akuity/kargo/pkg/gitprovider"
	"github.com/akuity/kargo/pkg/urls"
)

const ProviderName = "gitlab"

var registration = gitprovider.Registration{
	Predicate: func(repoURL string) bool {
		u, err := url.Parse(repoURL)
		if err != nil {
			return false
		}
		// We assume that any hostname with the word "gitlab" in it, can use this
		// provider. NOTE: We will miss cases where the host is self-hosted Gitlab
		// but doesn't incorporate the word "gitlab" in the hostname. e.g.
		// 'git.mycompany.com'
		return strings.Contains(u.Host, ProviderName)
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

type mergeRequestClient interface {
	CreateMergeRequest(
		pid any,
		opt *gitlab.CreateMergeRequestOptions,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error)

	ListProjectMergeRequests(
		pid any,
		opt *gitlab.ListProjectMergeRequestsOptions,
		options ...gitlab.RequestOptionFunc,
	) ([]*gitlab.BasicMergeRequest, *gitlab.Response, error)

	GetMergeRequest(
		pid any,
		mergeRequest int64,
		opt *gitlab.GetMergeRequestsOptions,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error)

	AcceptMergeRequest(
		pid any,
		mergeRequest int64,
		opt *gitlab.AcceptMergeRequestOptions,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error)
}

// branchesClient is the subset of gitlab.BranchesService methods used by the
// provider.
type branchesClient interface {
	DeleteBranch(
		pid any,
		branch string,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.Response, error)
}

// provider is a GitLab-based implementation of gitprovider.Interface.
type provider struct { // nolint: revive
	projectName string
	client      mergeRequestClient
	branches    branchesClient
}

// NewProvider returns a GitLab-based implementation of gitprovider.Interface.
func NewProvider(
	repoURL string,
	opts *gitprovider.Options,
) (gitprovider.Interface, error) {
	if opts == nil {
		opts = &gitprovider.Options{}
	}

	scheme, host, projectName, err := parseRepoURL(repoURL)
	if err != nil {
		return nil, err
	}

	clientOpts := make([]gitlab.ClientOptionFunc, 0, 2)

	if host != "gitlab.com" {
		clientOpts = append(
			clientOpts,
			gitlab.WithBaseURL(fmt.Sprintf("%s://%s/api/v4", scheme, host)),
		)
	}

	httpClient := cleanhttp.DefaultClient()
	if opts.InsecureSkipTLSVerify {
		transport := cleanhttp.DefaultTransport()
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // nolint: gosec
		}
		httpClient.Transport = transport
	}
	clientOpts = append(clientOpts, gitlab.WithHTTPClient(httpClient))

	client, err := gitlab.NewClient(opts.Token, clientOpts...)
	if err != nil {
		return nil, err
	}

	return &provider{
		projectName: projectName,
		client:      client.MergeRequests,
		branches:    client.Branches,
	}, nil
}

// CreatePullRequest implements gitprovider.Interface.
func (p *provider) CreatePullRequest(
	_ context.Context,
	opts *gitprovider.CreatePullRequestOpts,
) (*gitprovider.PullRequest, error) {
	if opts == nil {
		opts = &gitprovider.CreatePullRequestOpts{}
	}
	glMR, _, err := p.client.CreateMergeRequest(p.projectName, &gitlab.CreateMergeRequestOptions{
		Title:        &opts.Title,
		Description:  &opts.Description,
		Labels:       (*gitlab.LabelOptions)(&opts.Labels),
		SourceBranch: &opts.Head,
		TargetBranch: &opts.Base,
	})
	if err != nil {
		return nil, err
	}
	if glMR == nil {
		return nil, fmt.Errorf("unexpected nil merge request")
	}
	pr := convertGitlabMR(glMR.BasicMergeRequest)
	return &pr, nil
}

// GetPullRequest implements gitprovider.Interface.
func (p *provider) GetPullRequest(
	_ context.Context,
	id int64,
) (*gitprovider.PullRequest, error) {
	glMR, _, err := p.client.GetMergeRequest(p.projectName, id, nil)
	if err != nil {
		return nil, err
	}
	if glMR == nil {
		return nil, fmt.Errorf("unexpected nil merge request")
	}
	pr := convertGitlabMR(glMR.BasicMergeRequest)
	return &pr, nil
}

// ListPullRequests implements gitprovider.Interface.
func (p *provider) ListPullRequests(
	_ context.Context,
	opts *gitprovider.ListPullRequestOptions,
) ([]gitprovider.PullRequest, error) {
	if opts == nil {
		opts = &gitprovider.ListPullRequestOptions{}
	}
	if opts.State == "" {
		opts.State = gitprovider.PullRequestStateOpen
	}
	switch opts.State {
	case gitprovider.PullRequestStateAny, gitprovider.PullRequestStateClosed,
		gitprovider.PullRequestStateOpen:
	default:
		return nil, fmt.Errorf("unknown pull request state %q", opts.State)
	}
	listOpts := &gitlab.ListProjectMergeRequestsOptions{
		SourceBranch: &opts.HeadBranch,
		TargetBranch: &opts.BaseBranch,
		ListOptions: gitlab.ListOptions{
			// The max isn't documented, but this doesn't produce an error.
			PerPage: 100,
		},
	}
	var prs []gitprovider.PullRequest
	for {
		glMRs, res, err := p.client.ListProjectMergeRequests(p.projectName, listOpts)
		if err != nil {
			return nil, err
		}
		for _, glMR := range glMRs {
			if (opts.State == gitprovider.PullRequestStateAny ||
				((opts.State == gitprovider.PullRequestStateOpen) == isMROpen(*glMR))) &&
				(opts.HeadCommit == "" || glMR.SHA == opts.HeadCommit) {
				prs = append(prs, convertGitlabMR(*glMR))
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
	_ context.Context,
	id int64,
	opts *gitprovider.MergePullRequestOpts,
) (*gitprovider.PullRequest, bool, error) {
	if opts == nil {
		opts = &gitprovider.MergePullRequestOpts{}
	}

	glMR, resp, err := p.client.GetMergeRequest(p.projectName, id, nil)
	if err != nil {
		// The client reports a 404 as the sentinel gitlab.ErrNotFound rather than
		// as an *ErrorResponse; the status code is checked as well in case a
		// future client version changes that.
		if errors.Is(err, gitlab.ErrNotFound) ||
			(resp != nil && resp.StatusCode == http.StatusNotFound) {
			return nil, false, fmt.Errorf(
				"%w: %w",
				gitprovider.ErrPullRequestNotFound,
				err,
			)
		}
		return nil, false, fmt.Errorf("error getting merge request %d: %w", id, err)
	}
	if glMR == nil {
		return nil, false, gitprovider.ErrPullRequestNotFound
	}

	switch {
	case glMR.State == "merged":
		pr := convertGitlabMR(glMR.BasicMergeRequest)
		return &pr, true, nil

	case glMR.State == "locked":
		// GitLab locks a merge request while a merge is in progress and unlocks it
		// if the merge fails. Either way the state is transitional. It is reported
		// as an error rather than as not-ready because callers may treat not-ready
		// as final, while a lock most often means an earlier attempt of ours is
		// still being processed and a later read will observe how it resolved.
		return nil, false, fmt.Errorf(
			"merge request %d is locked: %w",
			id,
			gitprovider.ErrMergeInProgress,
		)

	case glMR.State != "opened":
		return nil, false, gitprovider.ErrPullRequestClosedUnmerged

	case glMR.Draft || glMR.DetailedMergeStatus != "mergeable":
		return nil, false, nil
	}

	// GitLab's AcceptMergeRequest API only supports "merge" (default) and
	// "squash" (via a boolean flag). Other strategies are not available through
	// this endpoint.
	var squash *bool
	switch opts.MergeMethod {
	case "", "merge":
		// Accept API's default merge method (merge commit)
	case "squash":
		squash = ptr.To(true) // Opt-in to a squash merge
	default:
		return nil, false, fmt.Errorf(
			"merge method %q: %w",
			opts.MergeMethod,
			gitprovider.ErrUnsupportedMergeMethod,
		)
	}
	updatedMR, _, err := p.client.AcceptMergeRequest(
		p.projectName, id, &gitlab.AcceptMergeRequestOptions{Squash: squash},
	)
	if err != nil {
		return nil, false, fmt.Errorf("error merging merge request %d: %w", id, err)
	}
	if updatedMR == nil {
		return nil, false, fmt.Errorf("unexpected nil merge request after merge")
	}

	pr := convertGitlabMR(updatedMR.BasicMergeRequest)
	return &pr, true, nil
}

// DeleteBranch implements gitprovider.Interface.
func (p *provider) DeleteBranch(_ context.Context, branch string) error {
	resp, err := p.branches.DeleteBranch(p.projectName, branch)
	if err == nil {
		return nil
	}
	// A branch that is already gone is not an error. The client reports a 404
	// as the sentinel gitlab.ErrNotFound rather than as an *ErrorResponse, so
	// that is the primary signal; the status code is checked as well in case a
	// future client version changes that.
	if errors.Is(err, gitlab.ErrNotFound) ||
		(resp != nil && resp.StatusCode == http.StatusNotFound) {
		return nil
	}
	return fmt.Errorf("error deleting branch %q: %w", branch, err)
}

// GetCommitURL implements gitprovider.Interface.
func (p *provider) GetCommitURL(repoURL string, sha string) (string, error) {
	normalizedURL := urls.NormalizeGit(repoURL)

	parsedURL, err := url.Parse(normalizedURL)
	if err != nil {
		return "", fmt.Errorf("error processing repository URL: %s: %s", repoURL, err)
	}

	commitURL := fmt.Sprintf("https://%s%s/-/commit/%s", parsedURL.Host, parsedURL.Path, sha)

	return commitURL, nil
}

func convertGitlabMR(glMR gitlab.BasicMergeRequest) gitprovider.PullRequest {
	return gitprovider.PullRequest{
		Number:         glMR.IID,
		URL:            glMR.WebURL,
		Open:           isMROpen(glMR),
		Merged:         glMR.State == "merged",
		MergeCommitSHA: glMR.MergeCommitSHA,
		Object:         glMR,
		HeadSHA:        glMR.SHA,
		HeadBranch:     glMR.SourceBranch,
		CreatedAt:      glMR.CreatedAt,
	}
}

func isMROpen(glMR gitlab.BasicMergeRequest) bool {
	return glMR.State == "opened" || glMR.State == "locked"
}

func parseRepoURL(repoURL string) (string, string, string, error) {
	u, err := url.Parse(urls.NormalizeGit(repoURL))
	if err != nil {
		return "", "", "", fmt.Errorf(
			"error parsing gitlab repository URL %q: %w", u, err,
		)
	}

	if u.Scheme != "https" && u.Scheme != "http" {
		return "", "", "", fmt.Errorf(
			"unsupported gitlab repository URL %q: only HTTP(S) URLs are supported",
			u.Redacted(),
		)
	}

	return u.Scheme, u.Host, strings.TrimPrefix(u.Path, "/"), nil
}

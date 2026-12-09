package gitlab

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/akuity/kargo/pkg/gitprovider"
)

const testProjectName = "group/project"

type mockGitLabClient struct {
	mr         *gitlab.MergeRequest
	createOpts *gitlab.CreateMergeRequestOptions
	listOpts   *gitlab.ListProjectMergeRequestsOptions
	pid        any
	getMRFunc  func(
		pid any, mergeRequest int64, opt *gitlab.GetMergeRequestsOptions,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error)
	acceptMRFunc func(pid any, mergeRequest int64, opt *gitlab.AcceptMergeRequestOptions,
		options ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error)
}

func (m *mockGitLabClient) CreateMergeRequest(
	pid any,
	opt *gitlab.CreateMergeRequestOptions,
	_ ...gitlab.RequestOptionFunc,
) (*gitlab.MergeRequest, *gitlab.Response, error) {
	m.pid = pid
	m.createOpts = opt
	return m.mr, nil, nil
}

func (m *mockGitLabClient) ListProjectMergeRequests(
	pid any,
	opt *gitlab.ListProjectMergeRequestsOptions,
	_ ...gitlab.RequestOptionFunc,
) ([]*gitlab.BasicMergeRequest, *gitlab.Response, error) {
	m.pid = pid
	m.listOpts = opt
	return []*gitlab.BasicMergeRequest{&m.mr.BasicMergeRequest}, nil, nil
}

func (m *mockGitLabClient) GetMergeRequest(
	pid any,
	mergeRequest int64,
	opt *gitlab.GetMergeRequestsOptions,
	options ...gitlab.RequestOptionFunc,
) (*gitlab.MergeRequest, *gitlab.Response, error) {
	m.pid = pid
	if m.getMRFunc != nil {
		return m.getMRFunc(pid, mergeRequest, opt, options...)
	}
	return m.mr, nil, nil
}

func (m *mockGitLabClient) AcceptMergeRequest(
	pid any,
	mergeRequest int64,
	opt *gitlab.AcceptMergeRequestOptions,
	options ...gitlab.RequestOptionFunc,
) (*gitlab.MergeRequest, *gitlab.Response, error) {
	m.pid = pid
	if m.acceptMRFunc != nil {
		return m.acceptMRFunc(pid, mergeRequest, opt, options...)
	}
	return m.mr, nil, nil
}

func TestCreatePullRequest(t *testing.T) {
	mockClient := &mockGitLabClient{
		mr: &gitlab.MergeRequest{
			BasicMergeRequest: gitlab.BasicMergeRequest{
				IID:            1,
				MergeCommitSHA: "sha",
				State:          "merged",
				WebURL:         "url",
			},
		},
	}
	g := provider{
		projectName: testProjectName,
		client:      mockClient,
	}

	opts := gitprovider.CreatePullRequestOpts{
		Head:        "",
		Base:        "",
		Title:       "title",
		Description: "desc",
	}
	pr, err := g.CreatePullRequest(t.Context(), &opts)

	require.NoError(t, err)
	require.Equal(t, testProjectName, mockClient.pid)
	require.Equal(t, opts.Head, *mockClient.createOpts.SourceBranch)
	require.Equal(t, opts.Base, *mockClient.createOpts.TargetBranch)
	require.Equal(t, opts.Title, *mockClient.createOpts.Title)
	require.Equal(t, opts.Description, *mockClient.createOpts.Description)

	require.Equal(t, mockClient.mr.IID, pr.Number)
	require.Equal(t, mockClient.mr.MergeCommitSHA, pr.MergeCommitSHA)
	require.Equal(t, mockClient.mr.WebURL, pr.URL)
	require.False(t, pr.Open)
}

func TestGetPullRequest(t *testing.T) {
	mockClient := &mockGitLabClient{
		mr: &gitlab.MergeRequest{
			BasicMergeRequest: gitlab.BasicMergeRequest{
				IID:            1,
				MergeCommitSHA: "sha",
				State:          "merged",
				WebURL:         "url",
				SourceBranch:   "feature",
			},
		},
	}
	g := provider{
		projectName: testProjectName,
		client:      mockClient,
	}

	pr, err := g.GetPullRequest(t.Context(), 1)

	require.NoError(t, err)
	require.Equal(t, testProjectName, mockClient.pid)
	require.Equal(t, mockClient.mr.IID, pr.Number)
	require.Equal(t, mockClient.mr.MergeCommitSHA, pr.MergeCommitSHA)
	require.Equal(t, mockClient.mr.WebURL, pr.URL)
	require.Equal(t, mockClient.mr.SourceBranch, pr.HeadBranch)
	require.False(t, pr.Open)
}

func TestListPullRequests(t *testing.T) {
	mockClient := &mockGitLabClient{
		mr: &gitlab.MergeRequest{
			BasicMergeRequest: gitlab.BasicMergeRequest{
				IID:            1,
				MergeCommitSHA: "sha",
				State:          "merged",
				WebURL:         "url",
			},
		},
	}
	g := provider{
		projectName: testProjectName,
		client:      mockClient,
	}

	opts := gitprovider.ListPullRequestOptions{
		State:      gitprovider.PullRequestStateAny,
		HeadBranch: "head",
		BaseBranch: "base",
	}
	prs, err := g.ListPullRequests(t.Context(), &opts)
	require.NoError(t, err)

	require.Equal(t, testProjectName, mockClient.pid)
	require.Equal(t, opts.HeadBranch, *mockClient.listOpts.SourceBranch)
	require.Equal(t, opts.BaseBranch, *mockClient.listOpts.TargetBranch)

	require.Equal(t, mockClient.mr.IID, prs[0].Number)
	require.Equal(t, mockClient.mr.MergeCommitSHA, prs[0].MergeCommitSHA)
	require.Equal(t, mockClient.mr.WebURL, prs[0].URL)
	require.False(t, prs[0].Open)
}

func TestMergePullRequest(t *testing.T) {
	testCases := []struct {
		name         string
		mockClient   *mockGitLabClient
		id           int64
		mergeOpts    *gitprovider.MergePullRequestOpts
		expectErr    bool
		expectMerged bool
		expectPR     bool
		errContains  string
		errorIs      error
	}{
		{
			name: "error getting MR",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(
					_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return nil, nil, errors.New("MR not found")
				}
				return mc
			}(),
			id:          999,
			expectErr:   true,
			errContains: "error getting merge request",
		},
		{
			name: "nil MR returned from get",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return nil, &gitlab.Response{}, nil
				}
				return mc
			}(),
			id:          404,
			expectErr:   true,
			errContains: "pull request not found",
			errorIs:     gitprovider.ErrPullRequestNotFound,
		},
		{
			name: "404 from get",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return nil, nil, gitlab.ErrNotFound
				}
				return mc
			}(),
			id:          404,
			expectErr:   true,
			errContains: "pull request not found: 404 Not Found",
			errorIs:     gitprovider.ErrPullRequestNotFound,
		},
		{
			name: "MR already merged",
			mockClient: &mockGitLabClient{
				mr: &gitlab.MergeRequest{
					BasicMergeRequest: gitlab.BasicMergeRequest{
						IID:            123,
						MergeCommitSHA: "sha123",
						State:          "merged",
						WebURL:         "https://gitlab.com/group/project/-/merge_requests/123",
					},
				},
			},
			id:           123,
			expectMerged: true,
			expectPR:     true,
		},
		{
			name: "MR not open",
			mockClient: &mockGitLabClient{
				mr: &gitlab.MergeRequest{
					BasicMergeRequest: gitlab.BasicMergeRequest{
						IID:            456,
						MergeCommitSHA: "sha456",
						State:          "closed",
						WebURL:         "https://gitlab.com/group/project/-/merge_requests/456",
					},
				},
			},
			id:           456,
			expectErr:    true,
			expectMerged: false,
			expectPR:     false,
			errContains:  "closed but not merged",
			errorIs:      gitprovider.ErrPullRequestClosedUnmerged,
		},
		{
			// GitLab locks an MR while a merge is in progress. That is not a
			// closed MR, so it must be reported as a merge in progress.
			name: "MR locked is merge in progress",
			mockClient: &mockGitLabClient{
				mr: &gitlab.MergeRequest{
					BasicMergeRequest: gitlab.BasicMergeRequest{
						IID:   457,
						State: "locked",
					},
				},
			},
			id:          457,
			expectErr:   true,
			errContains: "merge request 457 is locked",
			errorIs:     gitprovider.ErrMergeInProgress,
		},
		{
			name: "MR not ready to merge",
			mockClient: &mockGitLabClient{
				mr: &gitlab.MergeRequest{
					BasicMergeRequest: gitlab.BasicMergeRequest{
						IID:                 333,
						MergeCommitSHA:      "sha333",
						State:               "opened",
						DetailedMergeStatus: "cannot_be_merged",
						WebURL:              "https://gitlab.com/group/project/-/merge_requests/333",
					},
				},
			},
			id:           333,
			expectMerged: false,
			expectPR:     false,
		},
		{
			name: "error accepting MR",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:                 888,
							State:               "opened",
							DetailedMergeStatus: "mergeable",
							WebURL:              "https://gitlab.com/group/project/-/merge_requests/888",
						},
					}, &gitlab.Response{}, nil
				}
				mc.acceptMRFunc = func(_ any, _ int64, _ *gitlab.AcceptMergeRequestOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return nil, nil, errors.New("merge conflicts")
				}
				return mc
			}(),
			id:          888,
			expectErr:   true,
			errContains: "error merging merge request",
		},
		{
			name: "nil MR returned after merge",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:                 777,
							State:               "opened",
							DetailedMergeStatus: "mergeable",
							WebURL:              "https://gitlab.com/group/project/-/merge_requests/777",
						},
					}, &gitlab.Response{}, nil
				}
				mc.acceptMRFunc = func(_ any, _ int64, _ *gitlab.AcceptMergeRequestOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return nil, &gitlab.Response{}, nil
				}
				return mc
			}(),
			id:          777,
			expectErr:   true,
			errContains: "unexpected nil merge request after merge",
		},
		{
			name: "successful merge",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:                 789,
							State:               "opened",
							DetailedMergeStatus: "mergeable",
							WebURL:              "https://gitlab.com/group/project/-/merge_requests/789",
						},
					}, &gitlab.Response{}, nil
				}
				mc.acceptMRFunc = func(_ any, _ int64, _ *gitlab.AcceptMergeRequestOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:            789,
							MergeCommitSHA: "merged_sha789",
							State:          "merged",
							WebURL:         "https://gitlab.com/group/project/-/merge_requests/789",
						},
					}, &gitlab.Response{}, nil
				}
				return mc
			}(),
			id:           789,
			expectMerged: true,
			expectPR:     true,
		},
		{
			name: "successful squash merge",
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:                 100,
							State:               "opened",
							DetailedMergeStatus: "mergeable",
							WebURL:              "https://gitlab.com/group/project/-/merge_requests/100",
						},
					}, &gitlab.Response{}, nil
				}
				mc.acceptMRFunc = func(_ any, _ int64, opts *gitlab.AcceptMergeRequestOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					// Verify squash merge method is passed correctly
					require.NotNil(t, opts.Squash)
					require.Equal(t, true, *opts.Squash)
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:            100,
							MergeCommitSHA: "squash_sha100",
							State:          "merged",
							WebURL:         "https://gitlab.com/group/project/-/merge_requests/100",
						},
					}, &gitlab.Response{}, nil
				}
				return mc
			}(),
			id:           100,
			mergeOpts:    &gitprovider.MergePullRequestOpts{MergeMethod: "squash"},
			expectMerged: true,
			expectPR:     true,
		},
		{
			name: "unsupported merge method",
			id:   101,
			mockClient: func() *mockGitLabClient {
				mc := &mockGitLabClient{}
				mc.getMRFunc = func(_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
					_ ...gitlab.RequestOptionFunc,
				) (*gitlab.MergeRequest, *gitlab.Response, error) {
					return &gitlab.MergeRequest{
						BasicMergeRequest: gitlab.BasicMergeRequest{
							IID:                 101,
							State:               "opened",
							DetailedMergeStatus: "mergeable",
							WebURL:              "https://gitlab.com/group/project/-/merge_requests/101",
						},
					}, &gitlab.Response{}, nil
				}
				return mc
			}(),
			expectErr:   true,
			errContains: "unsupported merge method",
			errorIs:     gitprovider.ErrUnsupportedMergeMethod,
			mergeOpts:   &gitprovider.MergePullRequestOpts{MergeMethod: "rebase"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			g := provider{
				projectName: testProjectName,
				client:      tc.mockClient,
			}

			pr, merged, err := g.MergePullRequest(
				t.Context(), tc.id,
				tc.mergeOpts,
			)

			if tc.expectErr {
				require.Error(t, err)
				if tc.errContains != "" {
					require.Contains(t, err.Error(), tc.errContains)
					if tc.errorIs != nil {
						require.ErrorIs(t, err, tc.errorIs)
					}
				}
				require.False(t, merged)
				require.Nil(t, pr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.expectMerged, merged)
			if tc.expectPR {
				require.NotNil(t, pr)
				require.Equal(t, tc.id, pr.Number)
			} else {
				require.Nil(t, pr)
			}
			require.Equal(t, testProjectName, tc.mockClient.pid)
		})
	}
}

// TestMergePullRequestLockedThenMerged covers a retry that lands while GitLab
// is still merging: the first attempt observes the MR locked and reports a
// merge in progress, and the next attempt observes the completed merge.
func TestMergePullRequestLockedThenMerged(t *testing.T) {
	states := []string{"locked", "merged"}
	var calls int
	mc := &mockGitLabClient{}
	mc.getMRFunc = func(
		_ any, _ int64, _ *gitlab.GetMergeRequestsOptions,
		_ ...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error) {
		state := states[calls]
		calls++
		return &gitlab.MergeRequest{
			BasicMergeRequest: gitlab.BasicMergeRequest{
				IID:            789,
				MergeCommitSHA: "sha789",
				State:          state,
			},
		}, &gitlab.Response{}, nil
	}
	mc.acceptMRFunc = func(
		any, int64, *gitlab.AcceptMergeRequestOptions,
		...gitlab.RequestOptionFunc,
	) (*gitlab.MergeRequest, *gitlab.Response, error) {
		require.Fail(t, "merge must not be attempted")
		return nil, nil, nil
	}
	g := provider{
		projectName: testProjectName,
		client:      mc,
	}

	pr, merged, err := g.MergePullRequest(t.Context(), 789, nil)
	require.ErrorIs(t, err, gitprovider.ErrMergeInProgress)
	require.False(t, merged)
	require.Nil(t, pr)

	pr, merged, err = g.MergePullRequest(t.Context(), 789, nil)
	require.NoError(t, err)
	require.True(t, merged)
	require.NotNil(t, pr)
	require.Equal(t, "sha789", pr.MergeCommitSHA)
}

func TestParseGitLabURL(t *testing.T) {
	const expectedProjectName = "akuity/kargo"
	testCases := []struct {
		url            string
		expectedScheme string
		expectedHost   string
	}{
		{
			url:            "https://gitlab.com/akuity/kargo",
			expectedScheme: "https",
			expectedHost:   "gitlab.com",
		},
		{
			url:            "https://gitlab.com/akuity/kargo.git",
			expectedScheme: "https",
			expectedHost:   "gitlab.com",
		},
		{
			// This isn't a real URL. It's just to validate that the function can
			// handle GitHub Enterprise URLs.
			url:            "https://gitlab.akuity.io/akuity/kargo.git",
			expectedScheme: "https",
			expectedHost:   "gitlab.akuity.io",
		},
		{
			url:            "ssh://gitlab.com/akuity/kargo.git",
			expectedScheme: "https",
			expectedHost:   "gitlab.com",
		},
		{
			url:            "http://git.example.com/akuity/kargo",
			expectedScheme: "http",
			expectedHost:   "git.example.com",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.url, func(t *testing.T) {
			scheme, host, projectName, err := parseRepoURL(testCase.url)
			require.NoError(t, err)
			require.Equal(t, testCase.expectedScheme, scheme)
			require.Equal(t, testCase.expectedHost, host)
			require.Equal(t, expectedProjectName, projectName)
		})
	}
}

func TestGetCommitURL(t *testing.T) {
	testCases := []struct {
		repoURL           string
		sha               string
		expectedCommitURL string
	}{
		{
			repoURL:           "ssh://git@gitlab.com/akuity/kargo.git",
			sha:               "sha",
			expectedCommitURL: "https://gitlab.com/akuity/kargo/-/commit/sha",
		},
		{
			repoURL:           "git@gitlab.com:akuity/kargo.git",
			sha:               "sha",
			expectedCommitURL: "https://gitlab.com/akuity/kargo/-/commit/sha",
		},
		{
			repoURL:           "http://gitlab.com/akuity/kargo",
			sha:               "sha",
			expectedCommitURL: "https://gitlab.com/akuity/kargo/-/commit/sha",
		},
	}

	prov := &provider{}

	for _, testCase := range testCases {
		t.Run(testCase.repoURL, func(t *testing.T) {
			commitURL, err := prov.GetCommitURL(testCase.repoURL, testCase.sha)
			require.NoError(t, err)
			require.Equal(t, testCase.expectedCommitURL, commitURL)
		})
	}
}

type mockBranchesClient struct {
	pid    any
	branch string
	err    error
}

func (m *mockBranchesClient) DeleteBranch(
	pid any,
	branch string,
	_ ...gitlab.RequestOptionFunc,
) (*gitlab.Response, error) {
	m.pid = pid
	m.branch = branch
	return nil, m.err
}

func TestDeleteBranch(t *testing.T) {
	const testBranch = "kargo/promotion/test"

	glErr := func(status int) *gitlab.ErrorResponse {
		return &gitlab.ErrorResponse{
			Response: &http.Response{
				StatusCode: status,
				Request:    &http.Request{URL: &url.URL{Path: "/"}},
			},
			Message: http.StatusText(status),
		}
	}

	testCases := []struct {
		name      string
		deleteErr error
		assert    func(*testing.T, error)
	}{
		{
			name: "branch deleted",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "branch not found",
			deleteErr: gitlab.ErrNotFound,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "wrapped not found",
			deleteErr: fmt.Errorf("wrapped: %w", gitlab.ErrNotFound),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "forbidden",
			deleteErr: glErr(http.StatusForbidden),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error deleting branch")
			},
		},
		{
			name:      "non-GitLab error",
			deleteErr: errors.New("network down"),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "network down")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			mockClient := &mockBranchesClient{err: testCase.deleteErr}
			p := provider{
				projectName: testProjectName,
				branches:    mockClient,
			}
			err := p.DeleteBranch(t.Context(), testBranch)
			require.Equal(t, testProjectName, mockClient.pid)
			require.Equal(t, testBranch, mockClient.branch)
			testCase.assert(t, err)
		})
	}
}

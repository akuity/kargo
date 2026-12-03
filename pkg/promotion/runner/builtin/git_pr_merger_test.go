package builtin

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/gitprovider"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_gitPRMerger_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name:   "repoURL not specified",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): repoURL is required",
			},
		},
		{
			name: "repoURL is empty string",
			config: promotion.Config{
				"repoURL": "",
			},
			expectedProblems: []string{
				"repoURL: String length must be greater than or equal to 1",
			},
		},
		{
			name: "repoURL is an SSH URL",
			config: promotion.Config{
				"repoURL": "ssh://git@github.com/example/repo.git",
			},
			expectedProblems: []string{
				"repoURL: Does not match pattern '^https?://'",
			},
		},
		{
			name: "repoURL is an SCP-style URL",
			config: promotion.Config{
				"repoURL": "git@github.com:example/repo.git",
			},
			expectedProblems: []string{
				"repoURL: Does not match pattern '^https?://'",
			},
		},
		{
			name: "prNumber not specified",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
			},
			expectedProblems: []string{
				"(root): prNumber is required",
			},
		},
		{
			name: "prNumber is less than 1",
			config: promotion.Config{
				"prNumber": 0,
			},
			expectedProblems: []string{
				"prNumber: Must be greater than or equal to 1",
			},
		},
		{
			name: "provider is an invalid value",
			config: promotion.Config{
				"provider": "bogus",
			},
			expectedProblems: []string{
				"provider: provider must be one of the following:",
			},
		},
		{
			name: "valid without explicit provider",
			config: promotion.Config{
				"prNumber": 42,
				"repoURL":  "https://github.com/example/repo.git",
			},
		},
		{
			name: "valid with explicit provider",
			config: promotion.Config{
				"provider": "github",
				"prNumber": 42,
				"repoURL":  "https://github.com/example/repo.git",
			},
		},
		{
			name: "valid with wait enabled",
			config: promotion.Config{
				"provider": "github",
				"prNumber": 42,
				"repoURL":  "https://github.com/example/repo.git",
				"wait":     true,
			},
		},
		{
			name: "valid with deleteSourceBranch",
			config: promotion.Config{
				"repoURL":            "https://github.com/example/repo.git",
				"prNumber":           42,
				"deleteSourceBranch": true,
			},
		},
		{
			name: "deleteSourceBranch is not a boolean",
			config: promotion.Config{
				"repoURL":            "https://github.com/example/repo.git",
				"prNumber":           42,
				"deleteSourceBranch": "yes",
			},
			expectedProblems: []string{
				"deleteSourceBranch: Invalid type. Expected: boolean, given: string",
			},
		},
		{
			name: "valid with merge method",
			config: promotion.Config{
				"provider":    "github",
				"prNumber":    42,
				"repoURL":     "https://github.com/example/repo.git",
				"mergeMethod": "squash",
			},
		},
		{
			name: "pollInterval is not a valid duration",
			config: promotion.Config{
				"prNumber":     42,
				"repoURL":      "https://github.com/example/repo.git",
				"pollInterval": "soon",
			},
			expectedProblems: []string{
				"pollInterval: Does not match pattern",
			},
		},
		{
			name: "valid with pollInterval",
			config: promotion.Config{
				"prNumber":     42,
				"repoURL":      "https://github.com/example/repo.git",
				"wait":         true,
				"pollInterval": "30s",
			},
		},
	}

	r := newGitPRMerger(promotion.StepRunnerCapabilities{
		CredsDB: &credentials.FakeDB{},
	})
	runner, ok := r.(*gitPRMerger)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_gitPRMerger_run(t *testing.T) {
	testCases := []struct {
		name       string
		provider   gitprovider.Interface
		config     stepconfig.GitMergePRConfig
		assertions func(*testing.T, promotion.StepResult, error)
	}{
		{
			name: "transient error during merge attempt",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, errors.New("500 Internal Server Error")
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "error merging pull request 42")
				require.ErrorContains(t, err, "500 Internal Server Error")
				require.False(t, promotion.IsTerminal(err))
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
			},
		},
		{
			// Without wait, a merge still in progress (e.g. one started by an
			// earlier attempt whose response was lost) must leave the step's retry
			// policy in charge instead of failing it terminally.
			name: "merge in progress without wait is not terminal",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, fmt.Errorf(
						"merge request 42 is locked: %w",
						gitprovider.ErrMergeInProgress,
					)
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorIs(t, err, gitprovider.ErrMergeInProgress)
				require.False(t, promotion.IsTerminal(err))
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
			},
		},
		{
			// With wait, a merge still in progress is polled like any other PR
			// that is not ready yet.
			name: "merge in progress with wait is running",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, fmt.Errorf(
						"merge request 42 is locked: %w",
						gitprovider.ErrMergeInProgress,
					)
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
				Wait:     true,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusRunning, res.Status)
				require.NotNil(t, res.RetryAfter)
				require.Equal(t, gitMergePRPollIntervalDefault, *res.RetryAfter)
			},
		},
		{
			name: "PR not found",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, gitprovider.ErrPullRequestNotFound
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorIs(t, termErr.Err, gitprovider.ErrPullRequestNotFound)
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "PR closed but not merged",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, fmt.Errorf(
						"pull request state is DECLINED: %w",
						gitprovider.ErrPullRequestClosedUnmerged,
					)
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorIs(t, termErr.Err, gitprovider.ErrPullRequestClosedUnmerged)
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "PR not mergeable",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, fmt.Errorf(
						"pull request has conflicts: %w",
						gitprovider.ErrPullRequestNotMergeable,
					)
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorIs(t, termErr.Err, gitprovider.ErrPullRequestNotMergeable)
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "unsupported merge method",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, fmt.Errorf(
						"merge method %q: %w",
						"bogus",
						gitprovider.ErrUnsupportedMergeMethod,
					)
				},
			},
			config: stepconfig.GitMergePRConfig{PRNumber: 42},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorIs(t, termErr.Err, gitprovider.ErrUnsupportedMergeMethod)
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "PR not ready to merge with wait enabled",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
				Wait:     true,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusRunning, res.Status)
				require.Nil(t, res.Output)
				// Suggests the default poll interval.
				require.NotNil(t, res.RetryAfter)
				require.Equal(t, gitMergePRPollIntervalDefault, *res.RetryAfter)
			},
		},
		{
			name: "PR not ready to merge with wait and explicit pollInterval",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber:     42,
				Wait:         true,
				PollInterval: "45s",
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusRunning, res.Status)
				require.NotNil(t, res.RetryAfter)
				require.Equal(t, 45*time.Second, *res.RetryAfter)
			},
		},
		{
			name: "PR not ready to merge with wait disabled",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return nil, false, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
				Wait:     false,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "not ready to merge and wait is disabled")
				require.True(t, promotion.IsTerminal(err))
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "PR number validation",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					_ context.Context,
					id int64,
					_ *gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					require.Equal(t, int64(123), id)
					return &gitprovider.PullRequest{
						MergeCommitSHA: "commit456",
					}, true, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 123,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "commit456", res.Output[stateKeyCommit])
			},
		},
		{
			name: "successful merge with empty merge commit SHA",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						MergeCommitSHA: "",
					}, true, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "", res.Output[stateKeyCommit])
			},
		},
		{
			name: "successful PR merge",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						MergeCommitSHA: "abc123",
					}, true, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "abc123", res.Output[stateKeyCommit])
			},
		},
		{
			name: "successful merge with explicit method",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					_ context.Context,
					_ int64,
					opts *gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					require.Equal(t, "squash", opts.MergeMethod)
					return &gitprovider.PullRequest{
						MergeCommitSHA: "squash123",
					}, true, nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber:    42,
				MergeMethod: "squash",
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "squash123", res.Output[stateKeyCommit])
			},
		},
		{
			name: "source branch not deleted when not requested",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						MergeCommitSHA: "abc123",
						HeadBranch:     "kargo/promotion/test",
					}, true, nil
				},
				DeleteBranchFn: func(context.Context, string) error {
					require.Fail(t, "DeleteBranch should not have been called")
					return nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber: 42,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Empty(t, res.Message)
			},
		},
		{
			name: "successful merge and source branch deletion",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						MergeCommitSHA: "abc123",
						HeadBranch:     "kargo/promotion/test",
					}, true, nil
				},
				DeleteBranchFn: func(_ context.Context, branch string) error {
					require.Equal(t, "kargo/promotion/test", branch)
					return nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber:           42,
				DeleteSourceBranch: true,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "abc123", res.Output[stateKeyCommit])
				require.Empty(t, res.Message)
			},
		},
		{
			name: "source branch deletion fails",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						MergeCommitSHA: "abc123",
						HeadBranch:     "kargo/promotion/test",
					}, true, nil
				},
				DeleteBranchFn: func(context.Context, string) error {
					return errors.New("something went wrong")
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber:           42,
				DeleteSourceBranch: true,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				// The merge succeeded, so the step succeeds and its output is
				// available to subsequent steps. The deletion failure is reported via
				// the message.
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "abc123", res.Output[stateKeyCommit])
				require.Contains(t, res.Message, "merged pull request 42")
				require.Contains(t, res.Message, "failed to delete its source branch")
				require.Contains(t, res.Message, "something went wrong")
			},
		},
		{
			name: "source branch unknown",
			provider: &gitprovider.Fake{
				MergePullRequestFn: func(
					context.Context,
					int64,
					*gitprovider.MergePullRequestOpts,
				) (*gitprovider.PullRequest, bool, error) {
					return &gitprovider.PullRequest{
						Number:         42,
						MergeCommitSHA: "abc123",
					}, true, nil
				},
				DeleteBranchFn: func(context.Context, string) error {
					require.Fail(t, "DeleteBranch should not have been called")
					return nil
				},
			},
			config: stepconfig.GitMergePRConfig{
				PRNumber:           42,
				DeleteSourceBranch: true,
			},
			assertions: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.Equal(t, "abc123", res.Output[stateKeyCommit])
				require.Contains(t, res.Message, "did not report a source branch")
			},
		},
	}

	r := newGitPRMerger(promotion.StepRunnerCapabilities{
		CredsDB: &credentials.FakeDB{},
	})
	runner, ok := r.(*gitPRMerger)
	require.True(t, ok)

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Cannot register multiple providers with the same name, so this takes
			// care of that problem
			testGitProviderName := uuid.NewString()

			gitprovider.Register(
				testGitProviderName,
				gitprovider.Registration{
					NewProvider: func(
						string,
						*gitprovider.Options,
					) (gitprovider.Interface, error) {
						return testCase.provider, nil
					},
				},
			)

			cfg := testCase.config
			cfg.Provider = ptr.To(stepconfig.Provider(testGitProviderName))
			cfg.RepoURL = "https://github.com/example/repo.git"

			res, err := runner.run(
				t.Context(),
				&promotion.StepContext{},
				cfg,
			)
			testCase.assertions(t, res, err)
		})
	}
}

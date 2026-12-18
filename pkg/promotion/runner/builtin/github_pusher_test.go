package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-github/v76/github"
	"github.com/sosedoff/gitkit"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_githubPusherConfigFromEnv(t *testing.T) {
	cfg := githubPusherConfigFromEnv()
	require.Equal(t, git.PushIntegrationPolicyRebaseOrMerge, cfg.PushIntegrationPolicy)
}

func Test_githubPusher_convert(t *testing.T) {
	testCases := []validationTestCase{
		{
			name:             "path not specified",
			config:           promotion.Config{},
			expectedProblems: []string{"(root): path is required"},
		},
		{
			name:   "path is empty string",
			config: promotion.Config{"path": ""},
			expectedProblems: []string{
				"path: String length must be greater than or equal to 1",
			},
		},
		{
			name:   "maxAttempts < 1",
			config: promotion.Config{"maxAttempts": 0},
			expectedProblems: []string{
				"maxAttempts: Must be greater than or equal to 1",
			},
		},
		{
			name:   fmt.Sprintf("maxAttempts > %d", math.MaxInt32),
			config: promotion.Config{"maxAttempts": math.MaxInt32 + 1},
			expectedProblems: []string{
				fmt.Sprintf(
					"maxAttempts: Must be less than or equal to %.9e",
					float64(math.MaxInt32),
				),
			},
		},
		{
			name: "generateTargetBranch is true",
			config: promotion.Config{
				"path":                 "/fake/path",
				"generateTargetBranch": true,
			},
		},
		{
			name: "generateTargetBranch is true and targetBranch is specified",
			config: promotion.Config{
				"path":                 "/fake/path",
				"generateTargetBranch": true,
				"targetBranch":         "fake-branch",
			},
			expectedProblems: []string{
				"(root): Must validate one and only one schema",
			},
		},
		{
			name:   "only path specified",
			config: promotion.Config{"path": "/fake/path"},
		},
		{
			name: "targetBranch specified",
			config: promotion.Config{
				"path":         "/fake/path",
				"targetBranch": "fake-branch",
			},
		},
		{
			name: "targetBranch begins with a dash",
			config: promotion.Config{
				"path":         "/fake/path",
				"targetBranch": "--add",
			},
			expectedProblems: []string{"targetBranch: Does not match pattern"},
		},
		{
			name: "force is true",
			config: promotion.Config{
				"path":  "/fake/path",
				"force": true,
			},
		},
		{
			name: "insecureSkipTLSVerify is true",
			config: promotion.Config{
				"path":                  "/fake/path",
				"insecureSkipTLSVerify": true,
			},
		},
	}

	pusher := newGitHubPusher(
		promotion.StepRunnerCapabilities{},
		githubPusherConfig{},
	)
	runner, ok := pusher.(*githubPusher)
	require.True(t, ok)

	runValidationTests(t, runner.convert, testCases)
}

func Test_githubPusher_run(t *testing.T) {
	// Set up a test Git server in-process so that LoadWorkTree succeeds for
	// test cases that get past the initial path validation.
	service := gitkit.New(
		gitkit.Config{
			Dir:        t.TempDir(),
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	defer server.Close()
	testRepoURL := fmt.Sprintf("%s/test.git", server.URL)

	// Set up a real working tree that LoadWorkTree can load.
	workDir := newTestWorkspace(t)
	storageDir, err := gitStorageDir(workDir)
	require.NoError(t, err)
	repo, err := git.CloneBare(
		t.Context(),
		testRepoURL,
		nil,
		&git.BareCloneOptions{BaseDir: storageDir},
	)
	require.NoError(t, err)
	defer repo.Close(t.Context())
	workTreePath := filepath.Join(workDir, "main")
	workTree, err := repo.AddWorkTree(
		t.Context(),
		workTreePath,
		&git.AddWorkTreeOptions{Orphan: true},
	)
	require.NoError(t, err)
	require.NoError(t, workTree.CreateOrphanedBranch(t.Context(), "main"))
	require.NoError(t, os.WriteFile(
		filepath.Join(workTree.Dir(), "test.txt"),
		[]byte("foo"),
		0o600,
	))
	require.NoError(
		t,
		workTree.AddAllAndCommit(t.Context(), "initial commit", nil),
	)

	stepCtx := newTestStepContext(t, workDir)

	testCases := []struct {
		name   string
		setup  func(*testing.T)
		runner *githubPusher
		cfg    stepconfig.GitHubPushConfig
		assert func(*testing.T, promotion.StepResult, error)
	}{
		{
			name:   "not a working tree",
			runner: &githubPusher{cfg: githubPusherConfig{}},
			cfg: stepconfig.GitHubPushConfig{
				Path: "nonexistent", // Invalid path forces a failure
			},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorContains(t, err, `error resolving path "nonexistent"`)
			},
		},
		{
			name: "refuses a nested .git directory",
			setup: func(t *testing.T) {
				vendorDir := filepath.Join(workTree.Dir(), "vendor")
				require.NoError(t, os.MkdirAll(
					filepath.Join(vendorDir, ".git"), 0o700,
				))
				t.Cleanup(func() {
					require.NoError(t, os.RemoveAll(vendorDir))
				})
			},
			runner: &githubPusher{cfg: githubPusherConfig{}},
			cfg:    stepconfig.GitHubPushConfig{Path: "main"},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
				var termErr *promotion.TerminalError
				require.ErrorAs(t, err, &termErr)
				require.ErrorContains(t, err, "vendor/.git")
			},
		},
		{
			name: "error getting credentials",
			runner: &githubPusher{
				cfg: githubPusherConfig{},
				credsDB: &credentials.FakeDB{
					GetFn: func(
						context.Context,
						string,
						credentials.Type,
						string,
						*credentials.GetOptions,
					) (*credentials.Credentials, error) {
						return nil, errors.New("something went wrong")
					},
				},
			},
			cfg: stepconfig.GitHubPushConfig{Path: "main"},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "error getting credentials")
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
			},
		},
		{
			name: "no credentials found",
			runner: &githubPusher{
				cfg: githubPusherConfig{},
				credsDB: &credentials.FakeDB{
					GetFn: func(
						context.Context,
						string,
						credentials.Type,
						string,
						*credentials.GetOptions,
					) (*credentials.Credentials, error) {
						return nil, nil
					},
				},
			},
			cfg: stepconfig.GitHubPushConfig{Path: "main"},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "no credentials found")
				require.True(t, promotion.IsTerminal(err))
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "credentials without a token",
			runner: &githubPusher{
				cfg: githubPusherConfig{},
				credsDB: &credentials.FakeDB{
					GetFn: func(
						context.Context,
						string,
						credentials.Type,
						string,
						*credentials.GetOptions,
					) (*credentials.Credentials, error) {
						return &credentials.Credentials{}, nil
					},
				},
			},
			cfg: stepconfig.GitHubPushConfig{Path: "main"},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "missing a password/token")
				require.True(t, promotion.IsTerminal(err))
				require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
			},
		},
		{
			name: "valid credentials, fails at URL parsing",
			runner: &githubPusher{
				cfg: githubPusherConfig{},
				credsDB: &credentials.FakeDB{
					GetFn: func(
						context.Context,
						string,
						credentials.Type,
						string,
						*credentials.GetOptions,
					) (*credentials.Credentials, error) {
						return &credentials.Credentials{Password: "fake-token"}, nil
					},
				},
			},
			cfg: stepconfig.GitHubPushConfig{Path: "main"},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				// The test repo URL is not GitHub-shaped, so parsing
				// owner/repo fails. This proves we got past credential
				// handling and work tree reload successfully.
				require.ErrorContains(t, err, "error parsing repository URL")
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
			},
		},
		// Test cases beyond this point exercise the push() method and retry
		// loop, which are covered only by integration tests.
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.setup != nil {
				testCase.setup(t)
			}
			res, err := testCase.runner.run(
				context.Background(),
				stepCtx,
				testCase.cfg,
			)
			testCase.assert(t, res, err)
		})
	}
}

func Test_githubPusher_push(t *testing.T) {
	const testRepoURL = "https://github.com/owner/repo"
	testCases := []struct {
		name       string
		workTree   git.WorkTree
		client     githubPushClient
		cfg        githubPushConfig
		assertions func(*testing.T, error)
	}{
		{
			name: "error integrating remote changes",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error integrating remote changes")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error pushing to remote staging ref",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error pushing to staging ref")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error getting last commit ID",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "", errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error getting source HEAD")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error checking for target branch existence",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return false, errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error checking if remote branch")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "remote target branch does not exist; error getting current branch name",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return false, nil
				},
				CurrentBranchFn: func(_ context.Context) (string, error) {
					return "", errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error getting current branch name")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error getting base ref from API",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return nil, nil, errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error getting ref")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error comparing commits",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return nil, nil, errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error comparing commits")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "branches are identical",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{Status: ptr.To("identical")}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "source branch is behind; force is enabled; success via zero-commit replay",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
				FetchCommitsFn: func(context.Context, []string) error {
					return nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("behind"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-source-head")},
					}, nil, nil
				},
				updateRefFn: func(
					context.Context,
					string,
					string,
					string,
					github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					return nil, nil, nil
				},
			},
			cfg: githubPushConfig{force: true},
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "source branch is behind; force is not enabled",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{Status: ptr.To("behind")}, nil, nil
				},
				updateRefFn: func(
					context.Context,
					string,
					string,
					string,
					github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					return nil, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "source branch is behind target branch")
				require.ErrorAs(t, err, ptr.To(&retryableError{}))
			},
		},
		{
			name: "branches have diverged; force is not enabled",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{Status: ptr.To("diverged")}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "source and target branches have diverged")
				require.ErrorAs(t, err, ptr.To(&retryableError{}))
			},
		},
		{
			name: "unexpected comparison status",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{Status: ptr.To("unexpected")}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "unexpected comparison status")
			},
		},
		{
			name: "source branch is ahead or branches have diverged; commits to replay exceed max",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("ahead"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-merge-base")},
						Commits: []*github.RepositoryCommit{
							{}, {}, {}, {}, {}, {}, {}, {}, {}, {}, {}, // 12 commits
						},
					}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "which exceeds the configured maximum")
			},
		},
		{
			name: "source branch is ahead or branches have diverged; error fetching commits to replay",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
				FetchCommitsFn: func(context.Context, []string) error {
					return errors.New("something went wrong")
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("ahead"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-merge-base")},
						Commits: []*github.RepositoryCommit{{
							SHA: ptr.To("fake-sha"),
						}},
					}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error fetching commits to replay")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "source branch is ahead or branches have diverged; error replaying commits",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
				FetchCommitsFn: func(context.Context, []string) error {
					return nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("ahead"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-merge-base")},
						Commits: []*github.RepositoryCommit{
							{}, // Missing tree information should cause replay to fail
						},
					}, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error replaying commits via GitHub API")
				require.ErrorContains(t, err, "has missing tree information")
			},
		},
		{
			name: "source branch is ahead or branches have diverged; error updating remote target ref",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
				FetchCommitsFn: func(context.Context, []string) error {
					return nil
				},
				GetCommitSignatureInfoFn: func(context.Context, string) (*git.CommitSignatureInfo, error) {
					return &git.CommitSignatureInfo{}, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("ahead"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-merge-base")},
						Commits: []*github.RepositoryCommit{{
							Commit: &github.Commit{
								Tree: &github.Tree{SHA: ptr.To("fake-commit")},
							},
						}},
					}, nil, nil
				},
				createCommitFn: func(
					context.Context,
					string,
					string,
					github.Commit,
					*github.CreateCommitOptions,
				) (*github.Commit, *github.Response, error) {
					return &github.Commit{SHA: ptr.To("new-sha")}, nil, nil
				},
				updateRefFn: func(
					context.Context,
					string,
					string,
					string,
					github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					return nil, nil, errors.New("something went wrong")
				},
			},
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error updating target ref")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "source branch is ahead or branches have diverged; success",
			workTree: &git.MockRepo{
				URLFn: func() string {
					return testRepoURL
				},
				IntegrateRemoteChangesFn: func(
					context.Context,
					*git.IntegrationOptions,
				) error {
					return nil
				},
				PushFn: func(context.Context, *git.PushOptions) error {
					return nil
				},
				LastCommitIDFn: func(_ context.Context) (string, error) {
					return "fake-source-head", nil
				},
				RemoteBranchExistsFn: func(context.Context, string) (bool, error) {
					return true, nil
				},
				FetchCommitsFn: func(_ context.Context, ids []string) error {
					if !slices.Equal(ids, []string{"fake-sha"}) {
						return fmt.Errorf("unexpected commit IDs %v", ids)
					}
					return nil
				},
				GetCommitSignatureInfoFn: func(
					context.Context,
					string,
				) (*git.CommitSignatureInfo, error) {
					return &git.CommitSignatureInfo{}, nil
				},
			},
			client: &mockGitHubPushClient{
				getRefFn: func(
					context.Context,
					string,
					string,
					string,
				) (*github.Reference, *github.Response, error) {
					return &github.Reference{}, nil, nil
				},
				compareCommitsFn: func(
					context.Context,
					string,
					string,
					string,
					string,
					*github.ListOptions,
				) (*github.CommitsComparison, *github.Response, error) {
					return &github.CommitsComparison{
						Status:          ptr.To("ahead"),
						MergeBaseCommit: &github.RepositoryCommit{SHA: ptr.To("fake-merge-base")},
						Commits: []*github.RepositoryCommit{{
							SHA: ptr.To("fake-sha"),
							Commit: &github.Commit{
								Tree: &github.Tree{SHA: ptr.To("fake-commit")},
							},
						}},
					}, nil, nil
				},
				createCommitFn: func(
					context.Context,
					string,
					string,
					github.Commit,
					*github.CreateCommitOptions,
				) (*github.Commit, *github.Response, error) {
					return &github.Commit{SHA: ptr.To("new-sha")}, nil, nil
				},
				updateRefFn: func(
					context.Context,
					string,
					string,
					string,
					github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					return nil, nil, nil
				},
			},
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	pusher := &githubPusher{
		cfg:       githubPusherConfig{MaxRevisions: 10},
		branchMus: map[string]*sync.Mutex{},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			err := pusher.push(
				t.Context(),
				testCase.workTree,
				testCase.client,
				testCase.cfg,
			)
			testCase.assertions(t, err)
		})
	}
}

func Test_githubPusher_replayCommits(t *testing.T) {
	testCases := []struct {
		name       string
		workTree   git.WorkTree
		client     githubPushClient
		commits    []*github.RepositoryCommit
		assertions func(*testing.T, string, error)
	}{
		{
			name: "missing tree information",
			commits: []*github.RepositoryCommit{
				{
					SHA:    github.Ptr("old-sha"),
					Commit: &github.Commit{Message: github.Ptr("test")},
				},
			},
			assertions: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "missing tree information")
			},
		},
		{
			name: "error getting signature info",
			workTree: &git.MockRepo{
				GetCommitSignatureInfoFn: func(
					context.Context,
					string,
				) (*git.CommitSignatureInfo, error) {
					return nil, errors.New("something went wrong")
				},
			},
			commits: []*github.RepositoryCommit{{
				SHA: github.Ptr("old-sha"),
				Commit: &github.Commit{
					Message: github.Ptr("test"),
					Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
				},
			}},
			assertions: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "error getting signature info")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "error creating commit via API",
			workTree: &git.MockRepo{
				GetCommitSignatureInfoFn: func(
					context.Context,
					string,
				) (*git.CommitSignatureInfo, error) {
					return &git.CommitSignatureInfo{Trusted: false}, nil
				},
			},
			client: &mockGitHubPushClient{
				createCommitFn: func(
					context.Context,
					string,
					string,
					github.Commit,
					*github.CreateCommitOptions,
				) (*github.Commit, *github.Response, error) {
					return nil, nil, errors.New("something went wrong")
				},
			},
			commits: []*github.RepositoryCommit{
				{
					SHA: github.Ptr("old-sha"),
					Commit: &github.Commit{
						Message: github.Ptr("test"),
						Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
					},
				},
			},
			assertions: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "error creating commit")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name: "success; SHA map chains parents across commits",
			workTree: &git.MockRepo{
				GetCommitSignatureInfoFn: func(
					context.Context,
					string,
				) (*git.CommitSignatureInfo, error) {
					return &git.CommitSignatureInfo{Trusted: false}, nil
				},
			},
			client: func() *mockGitHubPushClient {
				callCount := 0
				return &mockGitHubPushClient{
					createCommitFn: func(
						_ context.Context,
						_, _ string,
						commit github.Commit,
						_ *github.CreateCommitOptions,
					) (*github.Commit, *github.Response, error) {
						callCount++
						sha := fmt.Sprintf("new-%d", callCount)
						if callCount == 2 {
							require.Len(t, commit.Parents, 1)
							require.Equal(t, "new-1", commit.Parents[0].GetSHA())
						}
						return &github.Commit{SHA: github.Ptr(sha)}, nil, nil
					},
				}
			}(),
			commits: []*github.RepositoryCommit{
				{
					SHA: github.Ptr("old-1"),
					Commit: &github.Commit{
						Message: github.Ptr("first"),
						Tree:    &github.Tree{SHA: github.Ptr("tree-1")},
					},
					Parents: []*github.Commit{{SHA: github.Ptr("base-sha")}},
				},
				{
					SHA: github.Ptr("old-2"),
					Commit: &github.Commit{
						Message: github.Ptr("second"),
						Tree:    &github.Tree{SHA: github.Ptr("tree-2")},
					},
					Parents: []*github.Commit{{SHA: github.Ptr("old-1")}},
				},
			},
			assertions: func(t *testing.T, sha string, err error) {
				require.NoError(t, err)
				require.Equal(t, "new-2", sha)
			},
		},
	}
	pusher := &githubPusher{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			sha, err := pusher.replayCommits(
				t.Context(),
				testCase.client,
				"owner",
				"repo",
				testCase.commits,
				"base-sha",
				testCase.workTree,
			)
			testCase.assertions(t, sha, err)
		})
	}
}

func Test_githubPusher_buildReplayCommit(t *testing.T) {
	trustedSigInfo := &git.CommitSignatureInfo{
		Trusted:     true,
		SignerName:  "Kargo",
		SignerEmail: "kargo@example.com",
	}
	testCases := []struct {
		name       string
		original   *github.RepositoryCommit
		sigInfo    *git.CommitSignatureInfo
		assertions func(*testing.T, github.Commit)
	}{
		{
			name: "trusted commit with nil author",
			original: &github.RepositoryCommit{
				Commit: &github.Commit{
					Message: github.Ptr("test"),
					Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
				},
			},
			sigInfo: trustedSigInfo,
			assertions: func(t *testing.T, c github.Commit) {
				require.NotContains(t, c.GetMessage(), "Co-authored-by")
			},
		},
		{
			name: "trusted commit with different author",
			original: &github.RepositoryCommit{
				Commit: &github.Commit{
					Message: github.Ptr("alice's commit"),
					Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
					Author: &github.CommitAuthor{
						Name:  github.Ptr("Alice"),
						Email: github.Ptr("alice@example.com"),
					},
					Committer: &github.CommitAuthor{
						Name:  &trustedSigInfo.SignerName,
						Email: &trustedSigInfo.SignerEmail,
					},
				},
			},
			sigInfo: trustedSigInfo,
			assertions: func(t *testing.T, c github.Commit) {
				require.Nil(t, c.Author)
				require.Nil(t, c.Committer)
				require.Contains(t, c.GetMessage(), "alice's commit")
				require.Contains(
					t,
					c.GetMessage(),
					"Co-authored-by: Alice <alice@example.com>",
				)
			},
		},
		{
			name: "trusted commit with same author",
			original: &github.RepositoryCommit{
				Commit: &github.Commit{
					Message: github.Ptr("test"),
					Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
					Author: &github.CommitAuthor{
						Name:  &trustedSigInfo.SignerName,
						Email: &trustedSigInfo.SignerEmail,
					},
					Committer: &github.CommitAuthor{
						Name:  &trustedSigInfo.SignerName,
						Email: &trustedSigInfo.SignerEmail,
					},
				},
			},
			sigInfo: trustedSigInfo,
			assertions: func(t *testing.T, c github.Commit) {
				require.Nil(t, c.Author)
				require.Nil(t, c.Committer)
				require.Equal(t, "test", c.GetMessage())
				require.NotContains(t, c.GetMessage(), "Co-authored-by")
			},
		},
		{
			name: "untrusted commit",
			original: &github.RepositoryCommit{
				Commit: &github.Commit{
					Message: github.Ptr("test"),
					Tree:    &github.Tree{SHA: github.Ptr("tree-sha")},
					Author: &github.CommitAuthor{
						Name:  github.Ptr("Sally"),
						Email: github.Ptr("sally@example.com"),
					},
					Committer: &github.CommitAuthor{
						Name:  github.Ptr("Sally"),
						Email: github.Ptr("sally@example.com"),
					},
				},
			},
			sigInfo: &git.CommitSignatureInfo{Trusted: false},
			assertions: func(t *testing.T, c github.Commit) {
				require.NotNil(t, c.Author)
				require.NotNil(t, c.Committer)
				require.Equal(t, "Sally", c.Author.GetName())
				require.Equal(t, "test", c.GetMessage())
			},
		},
	}
	pusher := &githubPusher{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assertions(
				t,
				pusher.buildReplayCommit(testCase.original, testCase.sigInfo),
			)
		})
	}
}

func Test_githubPusher_resolveParents(t *testing.T) {
	const previousSHA = "aaa111"
	testCases := []struct {
		name       string
		repoCommit *github.RepositoryCommit
		shaMap     map[string]string
		assertions func(*testing.T, []*github.Commit)
	}{
		{
			name:       "no parents",
			repoCommit: &github.RepositoryCommit{},
			shaMap:     map[string]string{},
			assertions: func(t *testing.T, parents []*github.Commit) {
				require.Len(t, parents, 1)
				require.Equal(t, previousSHA, parents[0].GetSHA())
			},
		},
		{
			name: "single parent",
			repoCommit: &github.RepositoryCommit{
				Parents: []*github.Commit{{SHA: github.Ptr("parent-sha")}},
			},
			shaMap: map[string]string{},
			assertions: func(t *testing.T, parents []*github.Commit) {
				require.Len(t, parents, 1)
				require.Equal(t, previousSHA, parents[0].GetSHA())
			},
		},
		{
			name: "multiple, mapped parents",
			repoCommit: &github.RepositoryCommit{
				Parents: []*github.Commit{
					{SHA: github.Ptr("old-a")},
					{SHA: github.Ptr("old-b")},
				},
			},
			shaMap: map[string]string{"old-a": "new-a"},
			assertions: func(t *testing.T, parents []*github.Commit) {
				require.Len(t, parents, 2)
				require.Equal(t, "new-a", parents[0].GetSHA())
				require.Equal(t, "old-b", parents[1].GetSHA())
			},
		},
	}
	pusher := &githubPusher{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.assertions(
				t,
				pusher.resolveParents(testCase.repoCommit, testCase.shaMap, previousSHA),
			)
		})
	}
}

func Test_githubPusher_upsertTargetRef(t *testing.T) {
	testCases := []struct {
		name         string
		client       githubPushClient
		targetBranch string
		sha          string
		createBranch bool
		force        bool
		assertions   func(*testing.T, error)
	}{
		{
			name: "non-fast-forward",
			client: &mockGitHubPushClient{
				updateRefFn: func(
					_ context.Context,
					_ string,
					_ string,
					_ string,
					_ github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					return nil, &github.Response{
						Response: &http.Response{
							StatusCode: http.StatusUnprocessableEntity,
						},
					}, fmt.Errorf("update failed")
				},
			},
			targetBranch: "main",
			sha:          "abc123",
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				var re *retryableError
				require.ErrorAs(t, err, &re)
			},
		},
		{
			name: "success creating new branch",
			client: &mockGitHubPushClient{
				createRefFn: func(
					_ context.Context,
					_, _ string,
					ref github.CreateRef,
				) (*github.Reference, *github.Response, error) {
					if ref.Ref != "refs/heads/new-branch" || ref.SHA != "abc123" {
						return nil, nil, fmt.Errorf("unexpected ref")
					}
					return &github.Reference{}, nil, nil
				},
			},
			targetBranch: "new-branch",
			sha:          "abc123",
			createBranch: true,
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "success updating existing branch",
			client: &mockGitHubPushClient{
				updateRefFn: func(
					_ context.Context,
					_ string,
					_ string,
					ref string,
					updateRef github.UpdateRef,
				) (*github.Reference, *github.Response, error) {
					if ref != "heads/main" || updateRef.SHA != "abc123" {
						return nil, nil, fmt.Errorf("unexpected ref")
					}
					return &github.Reference{}, nil, nil
				},
			},
			targetBranch: "main",
			sha:          "abc123",
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	pusher := &githubPusher{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			err := pusher.upsertTargetRef(
				t.Context(), testCase.client, "owner", "repo",
				testCase.targetBranch, testCase.sha,
				testCase.createBranch, testCase.force,
			)
			testCase.assertions(t, err)
		})
	}
}

func Test_githubPusher_isRetryableError(t *testing.T) {
	testCases := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "retryable error",
			err:      &retryableError{err: fmt.Errorf("conflict")},
			expected: true,
		},
		{
			name:     "non-retryable error",
			err:      fmt.Errorf("some other error"),
			expected: false,
		},
	}
	pusher := &githubPusher{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, pusher.isRetryableError(testCase.err))
		})
	}
}

type mockGitHubPushClient struct {
	createCommitFn func(
		context.Context, string, string, github.Commit,
		*github.CreateCommitOptions,
	) (*github.Commit, *github.Response, error)
	compareCommitsFn func(
		context.Context, string, string, string, string,
		*github.ListOptions,
	) (*github.CommitsComparison, *github.Response, error)
	getRefFn func(
		context.Context, string, string, string,
	) (*github.Reference, *github.Response, error)
	createRefFn func(
		context.Context, string, string, github.CreateRef,
	) (*github.Reference, *github.Response, error)
	updateRefFn func(
		context.Context, string, string, string, github.UpdateRef,
	) (*github.Reference, *github.Response, error)
	deleteRefFn func(
		context.Context, string, string, string,
	) (*github.Response, error)
}

func (m *mockGitHubPushClient) CreateCommit(
	ctx context.Context,
	owner string,
	repo string,
	commit github.Commit,
	opts *github.CreateCommitOptions,
) (*github.Commit, *github.Response, error) {
	return m.createCommitFn(ctx, owner, repo, commit, opts)
}

func (m *mockGitHubPushClient) CompareCommits(
	ctx context.Context,
	owner string,
	repo string,
	base string,
	head string,
	opts *github.ListOptions,
) (*github.CommitsComparison, *github.Response, error) {
	return m.compareCommitsFn(ctx, owner, repo, base, head, opts)
}

func (m *mockGitHubPushClient) GetRef(
	ctx context.Context,
	owner string,
	repo string,
	ref string,
) (*github.Reference, *github.Response, error) {
	return m.getRefFn(ctx, owner, repo, ref)
}

func (m *mockGitHubPushClient) CreateRef(
	ctx context.Context,
	owner string,
	repo string,
	ref github.CreateRef,
) (*github.Reference, *github.Response, error) {
	return m.createRefFn(ctx, owner, repo, ref)
}

func (m *mockGitHubPushClient) UpdateRef(
	ctx context.Context,
	owner string,
	repo string,
	ref string,
	updateRef github.UpdateRef,
) (*github.Reference, *github.Response, error) {
	return m.updateRefFn(ctx, owner, repo, ref, updateRef)
}

func (m *mockGitHubPushClient) DeleteRef(
	ctx context.Context,
	owner string,
	repo string,
	ref string,
) (*github.Response, error) {
	return m.deleteRefFn(ctx, owner, repo, ref)
}

func Test_githubPusher_run_escapingSymlink(t *testing.T) {
	workDir, _ := escapingWorkspace(t)
	res, err := (&githubPusher{}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitHubPushConfig{Path: "out/repo"},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
}

func Test_githubPusher_run_subdirectoryPath(t *testing.T) {
	testCases := []struct {
		name              string
		targetBranch      string
		integrationPolicy git.PushIntegrationPolicy
	}{
		{
			name:              "target branch with ordinary content",
			targetBranch:      "main",
			integrationPolicy: git.PushIntegrationPolicyRebaseOrMerge,
		},
		{
			name:              "target branch with a repository at the path, rebase",
			targetBranch:      "target",
			integrationPolicy: git.PushIntegrationPolicyRebaseOrMerge,
		},
		{
			name:              "target branch with a repository at the path, merge",
			targetBranch:      "target",
			integrationPolicy: git.PushIntegrationPolicyAlwaysMerge,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			gitDir := t.TempDir()
			service := gitkit.New(gitkit.Config{Dir: gitDir, AutoCreate: true})
			require.NoError(t, service.Setup())
			mux := http.NewServeMux()
			mux.Handle("/", service)
			(&fakeGitHubAPI{
				repoDir: filepath.Join(gitDir, "owner", "repo.git"),
			}).register(mux)
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			repoURL := fmt.Sprintf("%s/owner/repo.git", server.URL)
			stepCtx, marker := prepareSubdirectoryPush(t, repoURL)

			pusher, ok := newGitHubPusher(
				promotion.StepRunnerCapabilities{
					CredsDB: &credentials.FakeDB{
						GetFn: func(
							context.Context,
							string,
							credentials.Type,
							string,
							*credentials.GetOptions,
						) (*credentials.Credentials, error) {
							return &credentials.Credentials{Password: "fake-token"}, nil
						},
					},
				},
				githubPusherConfig{
					PushIntegrationPolicy: testCase.integrationPolicy,
					MaxRevisions:          10,
				},
			).(*githubPusher)
			require.True(t, ok)
			res, err := pusher.run(
				t.Context(),
				stepCtx,
				stepconfig.GitHubPushConfig{
					Path:         "out/env/dev",
					TargetBranch: testCase.targetBranch,
				},
			)
			require.NoFileExists(t, marker)
			require.NoError(t, err)
			require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
			require.Equal(t, testCase.targetBranch, res.Output[stateKeyBranch])
			requireRemoteBranchHasChange(
				t,
				repoURL,
				testCase.targetBranch,
				res.Output[stateKeyCommit],
			)
		})
	}
}

func Test_githubPusher_getBranchMu(t *testing.T) {
	pusher := &githubPusher{branchMus: map[string]*sync.Mutex{}}

	// Concurrent lookups of new and existing keys must not race on the map
	// (run with -race).
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			mu := pusher.getBranchMu("repo", fmt.Sprintf("branch-%d", i%10))
			mu.Lock()
			defer mu.Unlock()
		})
	}
	wg.Wait()

	require.Len(t, pusher.branchMus, 10)
	require.Same(t, pusher.getBranchMu("repo", "branch-0"), pusher.getBranchMu("repo", "branch-0"))
}

// fakeGitHubAPI serves the parts of GitHub's REST API that github-push uses,
// for the bare repository at repoDir. Like GitHub's, its view of the
// repository is the one served over Git, so refs and commits created through
// either are visible through the other.
type fakeGitHubAPI struct {
	repoDir string
}

// register adds the API's routes to mux, at the paths a client for a GitHub
// Enterprise server at mux's address requests.
func (f *fakeGitHubAPI) register(mux *http.ServeMux) {
	const repoPath = "/api/v3/repos/{owner}/{repo}"
	mux.HandleFunc("GET "+repoPath+"/git/ref/{ref...}", f.getRef)
	mux.HandleFunc("POST "+repoPath+"/git/refs", f.createRef)
	mux.HandleFunc("PATCH "+repoPath+"/git/refs/{ref...}", f.updateRef)
	mux.HandleFunc("DELETE "+repoPath+"/git/refs/{ref...}", f.deleteRef)
	mux.HandleFunc("GET "+repoPath+"/compare/{basehead}", f.compare)
	mux.HandleFunc("POST "+repoPath+"/git/commits", f.createCommit)
}

func (f *fakeGitHubAPI) getRef(w http.ResponseWriter, r *http.Request) {
	ref := "refs/" + r.PathValue("ref")
	sha, err := f.git(nil, "", "rev-parse", "--verify", ref)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeFakeGitHubJSON(w, http.StatusOK, github.Reference{
		Ref:    &ref,
		Object: &github.GitObject{SHA: &sha},
	})
}

func (f *fakeGitHubAPI) createRef(w http.ResponseWriter, r *http.Request) {
	var body github.CreateRef
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// An empty old value makes Git refuse to update a ref that exists.
	if _, err := f.git(nil, "", "update-ref", body.Ref, body.SHA, ""); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeFakeGitHubJSON(w, http.StatusCreated, github.Reference{
		Ref:    &body.Ref,
		Object: &github.GitObject{SHA: &body.SHA},
	})
}

func (f *fakeGitHubAPI) updateRef(w http.ResponseWriter, r *http.Request) {
	ref := "refs/" + r.PathValue("ref")
	var body github.UpdateRef
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !body.GetForce() {
		if _, err := f.git(
			nil, "", "merge-base", "--is-ancestor", ref, body.SHA,
		); err != nil {
			http.Error(w, "update is not a fast forward", http.StatusUnprocessableEntity)
			return
		}
	}
	if _, err := f.git(nil, "", "update-ref", ref, body.SHA); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeFakeGitHubJSON(w, http.StatusOK, github.Reference{
		Ref:    &ref,
		Object: &github.GitObject{SHA: &body.SHA},
	})
}

func (f *fakeGitHubAPI) deleteRef(w http.ResponseWriter, r *http.Request) {
	ref := "refs/" + r.PathValue("ref")
	if _, err := f.git(nil, "", "update-ref", "-d", ref); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeGitHubAPI) compare(w http.ResponseWriter, r *http.Request) {
	base, head, ok := strings.Cut(r.PathValue("basehead"), "...")
	if !ok {
		http.NotFound(w, r)
		return
	}
	mergeBase, err := f.git(nil, "", "merge-base", base, head)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var status string
	switch {
	case base == head:
		status = "identical"
	case mergeBase == base:
		status = "ahead"
	case mergeBase == head:
		status = "behind"
	default:
		status = "diverged"
	}
	ids, err := f.git(
		nil, "", "rev-list", "--reverse", "--topo-order", base+".."+head,
	)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	commits := []*github.RepositoryCommit{}
	for _, id := range strings.Fields(ids) {
		var commit *github.RepositoryCommit
		if commit, err = f.repositoryCommit(id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		commits = append(commits, commit)
	}
	writeFakeGitHubJSON(w, http.StatusOK, github.CommitsComparison{
		Status:          &status,
		MergeBaseCommit: &github.RepositoryCommit{SHA: &mergeBase},
		Commits:         commits,
	})
}

// repositoryCommit returns the commit id as GitHub describes it in a
// comparison.
func (f *fakeGitHubAPI) repositoryCommit(
	id string,
) (*github.RepositoryCommit, error) {
	out, err := f.git(
		nil, "", "log", "-1", "--format=%T%x00%P%x00%an%x00%ae%x00%cn%x00%ce%x00%B", id,
	)
	if err != nil {
		return nil, err
	}
	fields := strings.SplitN(out, "\x00", 7)
	if len(fields) != 7 {
		return nil, fmt.Errorf("unexpected log output for commit %s", id)
	}
	commit := &github.RepositoryCommit{
		SHA: &id,
		Commit: &github.Commit{
			Tree:      &github.Tree{SHA: &fields[0]},
			Author:    &github.CommitAuthor{Name: &fields[2], Email: &fields[3]},
			Committer: &github.CommitAuthor{Name: &fields[4], Email: &fields[5]},
			Message:   &fields[6],
		},
	}
	for _, parent := range strings.Fields(fields[1]) {
		commit.Parents = append(commit.Parents, &github.Commit{SHA: &parent})
	}
	return commit, nil
}

func (f *fakeGitHubAPI) createCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Message   string               `json:"message"`
		Tree      string               `json:"tree"`
		Parents   []string             `json:"parents"`
		Author    *github.CommitAuthor `json:"author"`
		Committer *github.CommitAuthor `json:"committer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// GitHub attributes a commit to the authenticated user when it is given no
	// author or committer.
	author := &github.CommitAuthor{Name: ptr.To("user"), Email: ptr.To("user@example.com")}
	if body.Author != nil {
		author = body.Author
	}
	committer := author
	if body.Committer != nil {
		committer = body.Committer
	}
	args := []string{"commit-tree", body.Tree, "-F", "-"}
	for _, parent := range body.Parents {
		args = append(args, "-p", parent)
	}
	sha, err := f.git(
		[]string{
			"GIT_AUTHOR_NAME=" + author.GetName(),
			"GIT_AUTHOR_EMAIL=" + author.GetEmail(),
			"GIT_COMMITTER_NAME=" + committer.GetName(),
			"GIT_COMMITTER_EMAIL=" + committer.GetEmail(),
		},
		body.Message,
		args...,
	)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	writeFakeGitHubJSON(w, http.StatusCreated, github.Commit{SHA: &sha})
}

// git runs Git with args in the repository, adding env to the environment and
// feeding it stdin, and returns its output with surrounding space trimmed.
// Configuration outside the repository is ignored.
func (f *fakeGitHubAPI) git(
	env []string,
	stdin string,
	args ...string,
) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = f.repoDir
	cmd.Env = append(
		os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
	)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("error running git %v: %w", args, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// writeFakeGitHubJSON writes v to w as a JSON response with the given status.
func writeFakeGitHubJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The client reports a response it cannot read, so an error here needs no
	// handling of its own.
	_ = json.NewEncoder(w).Encode(v)
}

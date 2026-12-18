package builtin

import (
	"errors"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/sosedoff/gitkit"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/gitprovider"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_gitPusherConfigFromEnv(t *testing.T) {
	cfg := gitPusherConfigFromEnv()
	require.Equal(t, git.PushIntegrationPolicyRebaseOrMerge, cfg.PushIntegrationPolicy)
}

func Test_gitPusher_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name:   "path not specified",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): path is required",
			},
		},
		{
			name: "path is empty string",
			config: promotion.Config{
				"path": "",
			},
			expectedProblems: []string{
				"path: String length must be greater than or equal to 1",
			},
		},
		{
			name: "maxAttempts < 1",
			config: promotion.Config{
				"maxAttempts": 0,
			},
			expectedProblems: []string{
				"maxAttempts: Must be greater than or equal to 1",
			},
		},
		{
			name: fmt.Sprintf("maxAttempts > %d", math.MaxInt32),
			config: promotion.Config{
				"maxAttempts": math.MaxInt32 + 1,
			},
			expectedProblems: []string{
				fmt.Sprintf("maxAttempts: Must be less than or equal to %.9e", float64(math.MaxInt32)),
			},
		},
		{
			name: "just generateTargetBranch is true",
			config: promotion.Config{ // Should be completely valid
				"path":                 "/fake/path",
				"generateTargetBranch": true,
			},
		},
		{
			name: "generateTargetBranch is true and targetBranch is empty string",
			config: promotion.Config{ // Should be completely valid
				"path":                 "/fake/path",
				"generateTargetBranch": true,
				"targetBranch":         "",
			},
		},
		{
			name: "generateTargetBranch is true and targetBranch is specified",
			// These are meant to be mutually exclusive.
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
			name: "generateTargetBranch, targetBranch, and tag not specified",
			config: promotion.Config{ // Should be completely valid
				"path": "/fake/path",
			},
		},
		{
			name: "generateTargetBranch not specified and targetBranch is empty string",
			config: promotion.Config{ // Should be completely valid
				"path":         "/fake/path",
				"targetBranch": "",
			},
		},
		{
			name: "generateTargetBranch not specified and targetBranch is specified",
			config: promotion.Config{ // Should be completely valid
				"path":         "/fake/path",
				"targetBranch": "fake-branch",
			},
		},
		{
			name: "just generateTargetBranch is false",
			config: promotion.Config{ // Should be completely valid
				"path":                 "/fake/path",
				"generateTargetBranch": false,
			},
		},
		{
			name: "generateTargetBranch is false and targetBranch is empty string",
			config: promotion.Config{ // Should be completely valid
				"path":                 "/fake/path",
				"generateTargetBranch": false,
				"targetBranch":         "",
			},
		},
		{
			name: "generateTargetBranch is false and targetBranch is specified",
			config: promotion.Config{ // Should be completely valid
				"path":         "/fake/path",
				"targetBranch": "fake-branch",
			},
		},
		{
			name: "force is true",
			config: promotion.Config{ // Should be completely valid
				"path":  "/fake/path",
				"force": true,
			},
		},
		{
			name: "force is false",
			config: promotion.Config{ // Should be completely valid
				"path":  "/fake/path",
				"force": false,
			},
		},
		{
			name: "tag and generateTargetBranch both specified",
			config: promotion.Config{
				"path":                 "/fake/path",
				"generateTargetBranch": true,
				"tag":                  "v1.0.0",
			},
			expectedProblems: []string{
				"(root): Must validate one and only one schema",
			},
		},
		{
			name: "tag and targetBranch both specified",
			config: promotion.Config{
				"path":         "/fake/path",
				"targetBranch": "fake-branch",
				"tag":          "v1.0.0",
			},
			expectedProblems: []string{
				"(root): Must validate one and only one schema",
			},
		},
		{
			name: "targetBranch begins with a dash",
			config: promotion.Config{
				"path":         "/fake/path",
				"targetBranch": "--force",
			},
			expectedProblems: []string{"targetBranch: Does not match pattern"},
		},
		{
			name: "targetBranch contains a refspec separator",
			config: promotion.Config{
				"path":         "/fake/path",
				"targetBranch": "main:refs/heads/other",
			},
			expectedProblems: []string{"targetBranch: Does not match pattern"},
		},
		{
			name: "tag begins with a dash",
			config: promotion.Config{
				"path": "/fake/path",
				"tag":  "--delete",
			},
			expectedProblems: []string{"tag: Does not match pattern"},
		},
	}

	r := newGitPusher(promotion.StepRunnerCapabilities{}, gitPusherConfig{})
	runner, ok := r.(*gitPushPusher)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_gitPusher_run(t *testing.T) {
	// Set up a test Git server in-process
	service := gitkit.New(
		gitkit.Config{
			Dir:        t.TempDir(),
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	defer server.Close()

	// This is the URL of the "remote" repository
	testRepoURL := fmt.Sprintf("%s/test.git", server.URL)

	workDir := newTestWorkspace(t)
	storageDir, err := gitStorageDir(workDir)
	require.NoError(t, err)

	// Finagle a local bare repo and working tree into place the way that
	// gitCloner might have so we can verify gitPusher's ability to reload the
	// working tree from the file system.
	repo, err := git.CloneBare(
		t.Context(),
		testRepoURL,
		nil,
		&git.BareCloneOptions{
			BaseDir: storageDir,
		},
	)
	require.NoError(t, err)
	defer repo.Close(t.Context())
	// "master" is still the default branch name for a new repository
	// unless you configure it otherwise.
	workTreePath := filepath.Join(workDir, "master")
	workTree, err := repo.AddWorkTree(
		t.Context(),
		workTreePath,
		&git.AddWorkTreeOptions{Orphan: true},
	)
	require.NoError(t, err)
	// `git worktree add` doesn't give much control over the branch name when you
	// create an orphaned working tree, so we have to follow up with this to make
	// the branch name look like what we wanted. gitCloner does this internally as
	// well.
	err = workTree.CreateOrphanedBranch(t.Context(), "master")
	require.NoError(t, err)

	// Write a file.
	err = os.WriteFile(filepath.Join(workTree.Dir(), "test.txt"), []byte("foo"), 0600)
	require.NoError(t, err)

	// Commit the changes similarly to how gitCommitter would
	// have. It will be gitPushStepRunner's job to push this commit.
	err = workTree.AddAllAndCommit(t.Context(), "Initial commit", nil)
	require.NoError(t, err)

	// Tag the commit so we can also test pushing tags later.
	require.NoError(t, workTree.CreateTag(t.Context(), "v1.0.0", "hello", nil))

	// Set up a fake git provider
	// Cannot register multiple providers with the same name, so this takes
	// care of that problem
	fakeGitProviderName := uuid.NewString()
	gitprovider.Register(
		fakeGitProviderName,
		gitprovider.Registration{
			Predicate: func(_ string) bool {
				return true
			},
			NewProvider: func(
				string,
				*gitprovider.Options,
			) (gitprovider.Interface, error) {
				return &gitprovider.Fake{
					GetCommitURLFn: func(
						repoURL string,
						sha string,
					) (string, error) {
						return fmt.Sprintf("%s/commit/%s", repoURL, sha), nil
					},
				}, nil
			},
		},
	)

	// Now we can proceed to test gitPusher...
	r := newGitPusher(
		promotion.StepRunnerCapabilities{CredsDB: &credentials.FakeDB{}},
		gitPusherConfig{},
	)
	runner, ok := r.(*gitPushPusher)
	require.True(t, ok)
	require.NotNil(t, runner.branchMus)

	t.Run("push commit to generated branch", func(t *testing.T) {
		res, err := runner.run(
			t.Context(),
			&promotion.StepContext{
				Project:   "fake-project",
				Stage:     "fake-stage",
				Promotion: "fake-promotion",
				WorkDir:   workDir,
				Root:      newTestRoot(t, workDir),
			},
			stepconfig.GitPushConfig{
				Path:                 "master",
				GenerateTargetBranch: true,
				Provider:             ptr.To(stepconfig.Provider(fakeGitProviderName)),
			},
		)
		require.NoError(t, err)
		branchName, ok := res.Output[stateKeyBranch]
		require.True(t, ok)
		require.Equal(t, "kargo/promotion/fake-promotion", branchName)
		expectedCommit, err := workTree.LastCommitID(t.Context())
		require.NoError(t, err)
		actualCommit, ok := res.Output[stateKeyCommit]
		require.True(t, ok)
		require.Equal(t, expectedCommit, actualCommit)
		expectedCommitURL := fmt.Sprintf("%s/commit/%s", testRepoURL, expectedCommit)
		actualCommitURL := res.Output[stateKeyCommitURL]
		require.Equal(t, expectedCommitURL, actualCommitURL)
	})
	t.Run("push tag", func(t *testing.T) {
		res, err := runner.run(
			t.Context(),
			&promotion.StepContext{
				Project:   "fake-project",
				Stage:     "fake-stage",
				Promotion: "fake-promotion",
				WorkDir:   workDir,
				Root:      newTestRoot(t, workDir),
			},
			stepconfig.GitPushConfig{
				Path: "master",
				Tag:  "v1.0.0",
			},
		)
		require.NoError(t, err)
		require.NoError(t, workTree.Checkout(t.Context(), "v1.0.0"))
		expectedCommit, err := workTree.LastCommitID(t.Context())
		require.NoError(t, err)
		actualCommit, ok := res.Output[stateKeyCommit]
		require.True(t, ok)
		require.Equal(t, expectedCommit, actualCommit)
		expectedCommitURL := fmt.Sprintf("%s/commit/%s", testRepoURL, expectedCommit)
		actualCommitURL := res.Output[stateKeyCommitURL]
		require.Equal(t, expectedCommitURL, actualCommitURL)
	})
	t.Run("refuses a nested .git directory", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(
			filepath.Join(workTree.Dir(), "vendor", ".git"), 0o700,
		))
		res, err := runner.run(
			t.Context(),
			newTestStepContext(t, workDir),
			stepconfig.GitPushConfig{
				Path:                 "master",
				GenerateTargetBranch: true,
			},
		)
		require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
		var termErr *promotion.TerminalError
		require.ErrorAs(t, err, &termErr)
		require.ErrorContains(t, err, "vendor/.git")
	})
}

func Test_gitPushPusher_run_escapingSymlink(t *testing.T) {
	workDir, _ := escapingWorkspace(t)
	res, err := (&gitPushPusher{}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitPushConfig{Path: "out/repo"},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
}

func Test_gitPushPusher_run_subdirectoryPath(t *testing.T) {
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
			service := gitkit.New(gitkit.Config{Dir: t.TempDir(), AutoCreate: true})
			require.NoError(t, service.Setup())
			server := httptest.NewServer(service)
			t.Cleanup(server.Close)
			repoURL := fmt.Sprintf("%s/test.git", server.URL)
			stepCtx, marker := prepareSubdirectoryPush(t, repoURL)

			pusher, ok := newGitPusher(
				promotion.StepRunnerCapabilities{CredsDB: &credentials.FakeDB{}},
				gitPusherConfig{
					PushIntegrationPolicy: testCase.integrationPolicy,
				},
			).(*gitPushPusher)
			require.True(t, ok)
			res, err := pusher.run(
				t.Context(),
				stepCtx,
				stepconfig.GitPushConfig{
					Path:         "out/env/dev",
					TargetBranch: testCase.targetBranch,
				},
			)
			require.NoFileExists(t, marker)
			require.NoError(t, err)
			require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
			requireRemoteBranchHasChange(
				t,
				repoURL,
				testCase.targetBranch,
				res.Output[stateKeyCommit],
			)
		})
	}
}

func Test_gitPushPusher_getBranchMu(t *testing.T) {
	pusher := &gitPushPusher{branchMus: map[string]*sync.Mutex{}}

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

func Test_pushFailureResult(t *testing.T) {
	requireTerminal := func(t *testing.T, res promotion.StepResult, err error) {
		require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
		var terminalErr *promotion.TerminalError
		require.ErrorAs(t, err, &terminalErr)
	}
	testCases := []struct {
		name   string
		err    error
		assert func(*testing.T, promotion.StepResult, error)
	}{
		{
			name:   "merge conflict",
			err:    fmt.Errorf("error integrating: %w", git.ErrMergeConflict),
			assert: requireTerminal,
		},
		{
			name:   "unsafe rebase",
			err:    fmt.Errorf("error integrating: %w", git.ErrRebaseUnsafe),
			assert: requireTerminal,
		},
		{
			name:   "insufficient shallow clone history",
			err:    fmt.Errorf("error integrating: %w", git.ErrShallowHistoryIncomplete),
			assert: requireTerminal,
		},
		{
			name: "any other error",
			err:  errors.New("something went wrong"),
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
				require.ErrorContains(t, err, "error pushing commits to remote")
				require.ErrorContains(t, err, "something went wrong")
				var terminalErr *promotion.TerminalError
				require.False(t, errors.As(err, &terminalErr))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			res, err := pushFailureResult(testCase.err)
			testCase.assert(t, res, err)
		})
	}
}

// prepareSubdirectoryPush seeds the empty repository at repoURL with a branch
// "main" holding env/dev/app.yaml and a branch "target" that adds, in env/dev,
// files that make Git take env/dev for a repository. That repository's
// configuration runs a command that creates a file at the returned marker path
// whenever Git contacts its remote; prepareSubdirectoryPush requires Git, run
// in env/dev, to do so, and then removes the file. It then clones "main" into
// "out" in a new working directory, commits a change to out/env/dev/app.yaml
// there, and returns a StepContext for that working directory.
func prepareSubdirectoryPush(
	t *testing.T,
	repoURL string,
) (*promotion.StepContext, string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "marker")

	seed, err := git.Clone(t.Context(), repoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = seed.Close(t.Context()) })
	devDir := filepath.Join(seed.Dir(), "env", "dev")
	require.NoError(t, os.MkdirAll(devDir, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(devDir, "app.yaml"),
		[]byte("v1\n"),
		0o600,
	))
	require.NoError(t, seed.AddAllAndCommit(t.Context(), "initial commit", nil))
	require.NoError(t, seed.Push(
		t.Context(),
		&git.PushOptions{TargetBranch: "main"},
	))
	require.NoError(t, seed.CreateChildBranch(t.Context(), "target"))
	// env/dev becomes a repository whose HEAD is the commit just made, so that
	// Git, run there, has something to push.
	commitID, err := seed.LastCommitID(t.Context())
	require.NoError(t, err)
	require.NoError(t, os.CopyFS(
		filepath.Join(devDir, "objects"),
		os.DirFS(filepath.Join(seed.Dir(), ".git", "objects")),
	))
	for name, content := range map[string]string{
		"HEAD":       commitID + "\n",
		"refs/.keep": "",
		"config": "[core]\n\tbare = true\n" +
			"[protocol \"ext\"]\n\tallow = always\n" +
			"[remote \"origin\"]\n\turl = ext::sh -c touch% " + marker + "\n",
	} {
		p := filepath.Join(devDir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	require.NoError(t, seed.AddAllAndCommit(t.Context(), "add a repository", nil))
	require.NoError(t, seed.Push(
		t.Context(),
		&git.PushOptions{TargetBranch: "target"},
	))
	// Git, run in env/dev, takes it for a repository and obeys its
	// configuration. The command fails, as the remote it runs speaks no Git
	// protocol, but the marker shows it ran.
	cmd := exec.Command("git", "ls-remote", "origin")
	cmd.Dir = devDir
	cmd.Env = append(
		os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
	)
	_ = cmd.Run()
	require.FileExists(t, marker)
	require.NoError(t, os.Remove(marker))

	workDir := newTestWorkspace(t)
	stepCtx := &promotion.StepContext{
		Project:   "fake-project",
		Stage:     "fake-stage",
		Promotion: "fake-promotion",
		WorkDir:   workDir,
		Root:      newTestRoot(t, workDir),
	}
	cloner, ok := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	}).(*gitCloner)
	require.True(t, ok)
	res, err := cloner.run(
		t.Context(),
		stepCtx,
		stepconfig.GitCloneConfig{
			RepoURL:  repoURL,
			Checkout: []stepconfig.Checkout{{Branch: "main", Path: "out"}},
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.NoError(t, os.WriteFile(
		filepath.Join(workDir, "out", "env", "dev", "app.yaml"),
		[]byte("v2\n"),
		0o600,
	))
	committer, ok := newGitCommitter(
		promotion.StepRunnerCapabilities{},
	).(*gitCommitter)
	require.True(t, ok)
	res, err = committer.run(
		t.Context(),
		stepCtx,
		stepconfig.GitCommitConfig{
			Path:    "out/env/dev",
			Message: "update env/dev/app.yaml",
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	return stepCtx, marker
}

// requireRemoteBranchHasChange requires the head of branch in the repository at
// repoURL to be commitID, holding the change committed by
// prepareSubdirectoryPush.
func requireRemoteBranchHasChange(
	t *testing.T,
	repoURL string,
	branch string,
	commitID any,
) {
	t.Helper()
	repo, err := git.Clone(
		t.Context(),
		repoURL,
		nil,
		&git.CloneOptions{Checkout: "refs/heads/" + branch},
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close(t.Context()) })
	head, err := repo.LastCommitID(t.Context())
	require.NoError(t, err)
	require.Equal(t, head, commitID)
	app, err := os.ReadFile(filepath.Join(repo.Dir(), "env", "dev", "app.yaml"))
	require.NoError(t, err)
	require.Equal(t, "v2\n", string(app))
}

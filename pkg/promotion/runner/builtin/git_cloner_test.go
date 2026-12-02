package builtin

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sosedoff/gitkit"
	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_gitCloner_convert(t *testing.T) {
	fakeSHA1 := strings.Repeat("a", 40)
	fakeSHA256 := strings.Repeat("b", 64)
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
			name:   "no checkout specified",
			config: promotion.Config{},
			expectedProblems: []string{
				"(root): checkout is required",
			},
		},
		{
			name: "checkout is an empty array",
			config: promotion.Config{
				"checkout": []promotion.Config{},
			},
			expectedProblems: []string{
				"checkout: Array must have at least 1 items",
			},
		},
		{
			name: "checkout path is not specified",
			config: promotion.Config{
				"checkout": []promotion.Config{{}},
			},
			expectedProblems: []string{
				"checkout.0: path is required",
			},
		},
		{
			name: "checkout path is empty string",
			config: promotion.Config{
				"checkout": []promotion.Config{{
					"path": "",
				}},
			},
			expectedProblems: []string{
				"checkout.0.path: String length must be greater than or equal to 1",
			},
		},
		{
			name: "branch and commit are both specified",
			// These are meant to be mutually exclusive.
			config: promotion.Config{
				"checkout": []promotion.Config{{
					"branch": "fake-branch",
					"commit": fakeSHA1,
				}},
			},
			expectedProblems: []string{
				"checkout.0: Must validate one and only one schema",
			},
		},
		{
			name: "branch and tag are both specified",
			// These are meant to be mutually exclusive.
			config: promotion.Config{
				"checkout": []promotion.Config{{
					"branch": "fake-branch",
					"tag":    "fake-tag",
				}},
			},
			expectedProblems: []string{
				"checkout.0: Must validate one and only one schema",
			},
		},
		{
			name: "commit and tag are both specified",
			// These are meant to be mutually exclusive.
			config: promotion.Config{
				"checkout": []promotion.Config{{
					"commit": fakeSHA1,
					"tag":    "fake-tag",
				}},
			},
			expectedProblems: []string{
				"checkout.0: Must validate one and only one schema",
			},
		},
		{
			name: "commit is an abbreviated SHA",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{
					"commit": "abc1234",
					"path":   "/fake/path/0",
				}},
			},
			expectedProblems: []string{
				"checkout.0.commit: Does not match pattern '^$|^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$'",
			},
		},
		{
			name: "commit is not a valid hex SHA",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{
					"commit": strings.Repeat("g", 40),
					"path":   "/fake/path/0",
				}},
			},
			expectedProblems: []string{
				"checkout.0.commit: Does not match pattern '^$|^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$'",
			},
		},
		{
			name: "duplicate aliases",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"as":   "alias1",
						"path": "/fake/path/0",
					},
					{
						"as":   "alias1",
						"path": "/fake/path/1",
					},
				},
			},
			expectedProblems: []string{
				`duplicate checkout alias "alias1" at checkout[1]`,
			},
		},
		{
			name: "author name is missing",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/0",
					},
				},
				"author": promotion.Config{
					"email": "tony@starkindustries.com",
					// Missing "name"
				},
			},
			expectedProblems: []string{
				"author: name is required",
			},
		},
		{
			name: "author name is empty",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/0",
					},
				},
				"author": promotion.Config{
					"name":  "",
					"email": "tony@starkindustries.com",
				},
			},
			expectedProblems: []string{
				"author.name: String length must be greater than or equal to 1",
			},
		},
		{
			name: "author email is missing",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/1",
					},
				},
				"author": promotion.Config{
					"name": "Tony Stark",
					// Missing "email"
				},
			},
			expectedProblems: []string{
				"author: email is required",
			},
		},
		{
			name: "author email is empty",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/1",
					},
				},
				"author": promotion.Config{
					"name":  "Tony Stark",
					"email": "",
				},
			},
			expectedProblems: []string{
				"author.email: Does not match format 'email'",
			},
		},
		{
			name: "signingKey is missing",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/2",
					},
				},
				"author": promotion.Config{
					"name":  "Tony Stark",
					"email": "tony@starkindustries.com",
					// signingKey is absent
				},
			},
			// No expected problems because signingKey is optional
		},
		{
			name: "signingKey is empty string",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/1",
					},
				},
				"author": promotion.Config{
					"name":       "Tony Stark",
					"email":      "tony@starkindustries.com",
					"signingKey": "", // Empty string for signing key
				},
			},
			// No expected problems because signingKey is optional and empty is valid
		},
		{
			name: "depth is zero",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"depth":    0,
				"checkout": []promotion.Config{{"path": "/fake/path/0"}},
			},
			expectedProblems: []string{
				"depth: Must be greater than or equal to 1",
			},
		},
		{
			name: "depth is negative",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"depth":    -1,
				"checkout": []promotion.Config{{"path": "/fake/path/0"}},
			},
			expectedProblems: []string{
				"depth: Must be greater than or equal to 1",
			},
		},
		{
			name: "depth exceeds maximum",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"depth":    2147483648,
				"checkout": []promotion.Config{{"branch": "main", "path": "/fake/path/0"}},
			},
			expectedProblems: []string{
				"depth: Must be less than or equal to 2.147483647e+09",
			},
		},
		{
			name: "depth with branch, tag, commit, and default branch checkouts",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"depth":   100,
				"checkout": []promotion.Config{
					{"branch": "main", "path": "/fake/path/0"},
					{"tag": "v1.0.0", "path": "/fake/path/1"},
					{"commit": fakeSHA1, "path": "/fake/path/2"},
					{"path": "/fake/path/3"},
				},
			},
		},
		{
			name: "valid kitchen sink",
			config: promotion.Config{
				"repoURL": "https://github.com/example/repo.git",
				"checkout": []promotion.Config{
					{
						"path": "/fake/path/0",
					},
					{
						"branch": "",
						"commit": "",
						"tag":    "",
						"path":   "/fake/path/1",
					},
					{
						"branch": "fake-branch",
						"path":   "/fake/path/2",
					},
					{
						"branch": "fake-branch",
						"commit": "",
						"tag":    "",
						"path":   "/fake/path/3",
					},
					{
						"commit": fakeSHA1,
						"path":   "/fake/path/4",
					},
					{
						"branch": "",
						"commit": fakeSHA256,
						"tag":    "",
						"path":   "/fake/path/5",
					},
					{
						"tag":  "fake-tag",
						"path": "/fake/path/6",
					},
					{
						"branch": "",
						"commit": "",
						"tag":    "fake-tag",
						"path":   "/fake/path/7",
					},
					{
						"path": "/fake/path/8",
						"as":   "alias1",
					},
					{
						"branch": "",
						"commit": "",
						"tag":    "",
						"path":   "/fake/path/9",
						"as":     "alias2",
					},
					{
						"path": "/fake/path/10",
					},
				},
			},
		},
	}

	r := newGitCloner(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_gitCloner_run(t *testing.T) {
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

	// Create some content and push it to the remote repository's default branch
	repo, err := git.Clone(t.Context(), testRepoURL, nil, nil)
	require.NoError(t, err)
	defer repo.Close(t.Context())
	err = os.WriteFile(filepath.Join(repo.Dir(), "test.txt"), []byte("foo"), 0600)
	require.NoError(t, err)
	err = repo.AddAllAndCommit(t.Context(), "Initial commit", nil)
	require.NoError(t, err)
	err = repo.Push(t.Context(), nil)
	require.NoError(t, err)

	srcBranchCommitID, err := repo.LastCommitID(t.Context())
	require.NoError(t, err)

	// Now we can proceed to test gitCloner...

	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	stepCtx := newTestStepContext(t, t.TempDir())

	res, err := runner.run(
		t.Context(),
		stepCtx,
		stepconfig.GitCloneConfig{
			RepoURL: fmt.Sprintf("%s/test.git", server.URL),
			Checkout: []stepconfig.Checkout{
				{
					Commit: srcBranchCommitID,
					Path:   "src",
				},
				{
					Branch: "stage/dev",
					Path:   "out",
					Create: true,
				},
			},
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.DirExists(t, filepath.Join(stepCtx.WorkDir, "src"))
	// The checked out main branch should have the content we know is in the
	// test remote's main branch.
	require.FileExists(t, filepath.Join(stepCtx.WorkDir, "src", "test.txt"))
	require.DirExists(t, filepath.Join(stepCtx.WorkDir, "out"))
	// The stage/dev branch is a new orphan branch with a single empty commit.
	// It should lack any content.
	dirEntries, err := os.ReadDir(filepath.Join(stepCtx.WorkDir, "out"))
	require.NoError(t, err)
	require.Len(t, dirEntries, 1) // Just the .git file
	require.FileExists(t, filepath.Join(stepCtx.WorkDir, "out", ".git"))

	// Assert output map contains the expected commit hashes for each checkout
	outTree, err := git.LoadWorkTree(
		t.Context(),
		filepath.Join(stepCtx.WorkDir, "out"),
		nil,
	)
	require.NoError(t, err)
	outBranchCommitID, err := outTree.LastCommitID(t.Context())
	require.NoError(t, err)
	require.Equal(
		t,
		map[string]any{
			"src": srcBranchCommitID,
			"out": outBranchCommitID,
		},
		res.Output["commits"],
	)

	// A checkout path that resolves outside the working directory is refused.
	escapingWorkDir, outside := escapingWorkspace(t)
	res, err = runner.run(
		t.Context(),
		newTestStepContext(t, escapingWorkDir),
		stepconfig.GitCloneConfig{
			RepoURL:  fmt.Sprintf("%s/test.git", server.URL),
			Checkout: []stepconfig.Checkout{{Commit: srcBranchCommitID, Path: "out/escaped"}},
		},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
	require.NoDirExists(t, filepath.Join(outside, "escaped"))
}

func Test_cloneRefs(t *testing.T) {
	t.Parallel()
	commitID := strings.Repeat("a", 40)
	testCases := []struct {
		name      string
		checkouts []stepconfig.Checkout
		expected  []string
	}{
		{
			name: "branches, tags, and commits",
			checkouts: []stepconfig.Checkout{
				{Branch: "main", Path: "src"},
				{Tag: "v1.0.0", Path: "release"},
				{Commit: commitID, Path: "pinned"},
			},
			expected: []string{
				"refs/heads/main",
				"refs/tags/v1.0.0",
				commitID,
			},
		},
		{
			name:      "default branch only",
			checkouts: []stepconfig.Checkout{{Path: "src"}},
			expected:  []string{"HEAD"},
		},
		{
			name: "default branch checkout after other checkouts puts HEAD first",
			checkouts: []stepconfig.Checkout{
				{Branch: "stage/dev", Path: "out"},
				{Tag: "v1.0.0", Path: "release"},
				{Path: "src"},
			},
			expected: []string{
				"HEAD",
				"refs/heads/stage/dev",
				"refs/tags/v1.0.0",
			},
		},
		{
			name: "multiple default branch checkouts emit HEAD once",
			checkouts: []stepconfig.Checkout{
				{Branch: "stage/dev", Path: "out"},
				{Path: "src1"},
				{Path: "src2"},
			},
			expected: []string{"HEAD", "refs/heads/stage/dev"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, cloneRefs(testCase.checkouts))
		})
	}
}

func Test_gitCloner_run_with_depth_and_ref_limiting(t *testing.T) {
	// Set up a test Git server in-process
	serviceDir := t.TempDir()
	initCmd := exec.CommandContext(
		t.Context(),
		"git", "init", "--bare", "--initial-branch=main",
		filepath.Join(serviceDir, "test.git"),
	)
	out, err := initCmd.CombinedOutput()
	require.NoErrorf(t, err, "git init failed: %s", out)

	service := gitkit.New(
		gitkit.Config{
			Dir:        serviceDir,
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)

	testRepoURL := fmt.Sprintf("%s/test.git", server.URL)

	// Create a main branch with three commits (tagged v1.0.0 on commit 1 and
	// v2.0.0 on commit 2), plus two other branches that each add one commit on
	// top of main.
	repo, err := git.Clone(t.Context(), testRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, repo.Close(context.Background()))
	})
	commit := func(msg string) string {
		require.NoError(t, os.WriteFile(
			filepath.Join(repo.Dir(), "test.txt"),
			[]byte(msg),
			0o600,
		))
		require.NoError(t, repo.AddAllAndCommit(t.Context(), msg, nil))
		id, idErr := repo.LastCommitID(t.Context())
		require.NoError(t, idErr)
		return id
	}
	tag := func(name string) {
		require.NoError(t, repo.CreateTag(t.Context(), name, name, nil))
		require.NoError(t, repo.Push(t.Context(), &git.PushOptions{Tag: name}))
	}

	firstMainCommit := commit("commit 0")
	v1Commit := commit("commit 1")
	tag("v1.0.0")
	mainTip := commit("commit 2")
	tag("v2.0.0")
	require.NoError(t, repo.Push(t.Context(), nil))

	var stageDevTip string
	for _, branch := range []string{"stage/dev", "feature/foo"} {
		require.NoError(t, repo.Checkout(t.Context(), "main"))
		require.NoError(t, repo.CreateChildBranch(t.Context(), branch))
		require.NoError(t, repo.AddAllAndCommit(
			t.Context(),
			fmt.Sprintf("%s commit", branch),
			&git.CommitOptions{AllowEmpty: true},
		))
		require.NoError(t, repo.Push(t.Context(), nil))
		if branch == "stage/dev" {
			stageDevTip, err = repo.LastCommitID(t.Context())
			require.NoError(t, err)
		}
	}

	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	gitOut := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, cmdErr := cmd.CombinedOutput()
		require.NoErrorf(t, cmdErr, "git %v failed: %s", args, out)
		return strings.TrimSpace(string(out))
	}

	depth1 := int64(1)
	depth2 := int64(2)
	testCases := []struct {
		name     string
		depth    *int64
		checkout []stepconfig.Checkout
		assert   func(*testing.T, string, promotion.StepResult)
	}{
		{
			name:     "branch checkout without depth limits clone to checkout branch",
			checkout: []stepconfig.Checkout{{Branch: "stage/dev", Path: "out"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				outDir := filepath.Join(workDir, "out")
				require.Equal(t, map[string]any{"out": stageDevTip}, res.Output["commits"])
				require.Equal(t, "4", gitOut(t, outDir, "rev-list", "--count", "HEAD"))
				require.Equal(
					t,
					[]string{"stage/dev"},
					strings.Fields(gitOut(
						t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
				require.Empty(t, gitOut(
					t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/tags",
				))
			},
		},
		{
			name:     "branch checkout with depth limits history and cloned refs",
			depth:    &depth2,
			checkout: []stepconfig.Checkout{{Branch: "stage/dev", Path: "out"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				outDir := filepath.Join(workDir, "out")
				require.Equal(t, map[string]any{"out": stageDevTip}, res.Output["commits"])
				require.Equal(t, "2", gitOut(t, outDir, "rev-list", "--count", "HEAD"))
				require.Equal(
					t,
					[]string{"stage/dev"},
					strings.Fields(gitOut(
						t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
				require.Empty(t, gitOut(
					t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/tags",
				))
			},
		},
		{
			name:     "tag checkout with depth limits history and cloned refs",
			depth:    &depth2,
			checkout: []stepconfig.Checkout{{Tag: "v2.0.0", Path: "src"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				srcDir := filepath.Join(workDir, "src")
				require.Equal(t, map[string]any{"src": mainTip}, res.Output["commits"])
				require.Equal(t, "2", gitOut(t, srcDir, "rev-list", "--count", "HEAD"))
				require.Empty(t, gitOut(
					t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
				))
				require.Equal(
					t,
					[]string{"v2.0.0"},
					strings.Fields(gitOut(
						t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/tags",
					)),
				)
			},
		},
		{
			name:     "commit checkout at branch tip with depth",
			depth:    &depth2,
			checkout: []stepconfig.Checkout{{Commit: stageDevTip, Path: "src"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				srcDir := filepath.Join(workDir, "src")
				require.Equal(t, map[string]any{"src": stageDevTip}, res.Output["commits"])
				require.Equal(t, "2", gitOut(t, srcDir, "rev-list", "--count", "HEAD"))
				require.Equal(
					t,
					[]string{"stage/dev"},
					strings.Fields(gitOut(
						t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
			},
		},
		{
			name:     "commit checkout older than depth deepens until found",
			depth:    &depth1,
			checkout: []stepconfig.Checkout{{Commit: firstMainCommit, Path: "src"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				srcDir := filepath.Join(workDir, "src")
				require.Equal(
					t,
					map[string]any{"src": firstMainCommit},
					res.Output["commits"],
				)
				content, readErr := os.ReadFile(filepath.Join(srcDir, "test.txt"))
				require.NoError(t, readErr)
				require.Equal(t, "commit 0", string(content))
			},
		},
		{
			name:  "mixed tag and branch checkouts with depth",
			depth: &depth1,
			checkout: []stepconfig.Checkout{
				{Tag: "v1.0.0", Path: "src"},
				{Branch: "stage/dev", Path: "out"},
			},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				srcDir := filepath.Join(workDir, "src")
				outDir := filepath.Join(workDir, "out")
				require.Equal(
					t,
					map[string]any{"src": v1Commit, "out": stageDevTip},
					res.Output["commits"],
				)
				require.Equal(t, "1", gitOut(t, srcDir, "rev-list", "--count", "HEAD"))
				require.Equal(t, "1", gitOut(t, outDir, "rev-list", "--count", "HEAD"))
				require.Equal(
					t,
					[]string{"stage/dev"},
					strings.Fields(gitOut(
						t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
				require.Equal(
					t,
					[]string{"v1.0.0"},
					strings.Fields(gitOut(
						t, outDir, "for-each-ref", "--format=%(refname:short)", "refs/tags",
					)),
				)
			},
		},
		{
			name:     "default branch checkout with depth",
			depth:    &depth2,
			checkout: []stepconfig.Checkout{{Path: "src"}},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				srcDir := filepath.Join(workDir, "src")
				require.Equal(t, map[string]any{"src": mainTip}, res.Output["commits"])
				require.Equal(t, "main", gitOut(t, srcDir, "branch", "--show-current"))
				require.Equal(t, "2", gitOut(t, srcDir, "rev-list", "--count", "HEAD"))
				require.Equal(
					t,
					[]string{"main"},
					strings.Fields(gitOut(
						t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
				require.Empty(t, gitOut(
					t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/tags",
				))
			},
		},
		{
			name:  "default branch checkout after another branch checkout with depth",
			depth: &depth1,
			checkout: []stepconfig.Checkout{
				{Branch: "stage/dev", Path: "out"},
				{Path: "src"},
			},
			assert: func(t *testing.T, workDir string, res promotion.StepResult) {
				outDir := filepath.Join(workDir, "out")
				srcDir := filepath.Join(workDir, "src")
				require.Equal(
					t,
					map[string]any{"out": stageDevTip, "src": mainTip},
					res.Output["commits"],
				)
				require.Equal(t, "stage/dev", gitOut(t, outDir, "branch", "--show-current"))
				require.Equal(t, "main", gitOut(t, srcDir, "branch", "--show-current"))
				require.Equal(
					t,
					[]string{"main", "stage/dev"},
					strings.Fields(gitOut(
						t, srcDir, "for-each-ref", "--format=%(refname:short)", "refs/heads",
					)),
				)
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			stepCtx := newTestStepContext(t, t.TempDir())
			res, runErr := runner.run(
				t.Context(),
				stepCtx,
				stepconfig.GitCloneConfig{
					RepoURL:  testRepoURL,
					Depth:    testCase.depth,
					Checkout: testCase.checkout,
				},
			)
			require.NoError(t, runErr)
			require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
			testCase.assert(t, stepCtx.WorkDir, res)
		})
	}
}

func Test_gitCloner_run_with_branch_create(t *testing.T) {
	// Set up a test Git server in-process
	service := gitkit.New(
		gitkit.Config{
			Dir:        t.TempDir(),
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)

	testRepoURL := fmt.Sprintf("%s/test.git", server.URL)

	// Push some content to the remote's main branch
	repo, err := git.Clone(t.Context(), testRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, repo.Close(context.Background()))
	})
	err = os.WriteFile(filepath.Join(repo.Dir(), "test.txt"), []byte("foo"), 0600)
	require.NoError(t, err)
	err = repo.AddAllAndCommit(t.Context(), "Initial commit", nil)
	require.NoError(t, err)
	err = repo.Push(t.Context(), nil)
	require.NoError(t, err)

	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	remoteHasBranch := func(t *testing.T, branch string) bool {
		t.Helper()
		cmd := exec.CommandContext(
			t.Context(),
			"git", "ls-remote", "--heads", testRepoURL, "refs/heads/"+branch,
		)
		out, cmdErr := cmd.CombinedOutput()
		require.NoErrorf(t, cmdErr, "git ls-remote failed: %s", out)
		return strings.TrimSpace(string(out)) != ""
	}

	depth := int64(1)
	testCases := []struct {
		name     string
		depth    *int64
		checkout []stepconfig.Checkout
		assert   func(*testing.T, promotion.StepResult, error)
	}{
		{
			name: "branch does not exist and create is false",
			checkout: []stepconfig.Checkout{
				{Branch: "main", Path: "src"},
				{Branch: "stage/new", Path: "out", Create: false},
			},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.ErrorContains(t, err, "does not exist")
				require.ErrorContains(t, err, "create=true")
				require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
				require.False(t, remoteHasBranch(t, "stage/new"))
			},
		},
		{
			name: "only checked-out branch does not exist and create is true",
			checkout: []stepconfig.Checkout{{
				Branch: "stage/new",
				Path:   "out",
				Create: true,
			}},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.True(t, remoteHasBranch(t, "stage/new"))
			},
		},
		{
			name:  "shallow clone with existing branch and missing create branch",
			depth: &depth,
			checkout: []stepconfig.Checkout{
				{Branch: "main", Path: "src"},
				{Branch: "stage/new-shallow", Path: "out", Create: true},
			},
			assert: func(t *testing.T, res promotion.StepResult, err error) {
				require.NoError(t, err)
				require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
				require.True(t, remoteHasBranch(t, "stage/new-shallow"))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			res, err := runner.run(
				t.Context(),
				newTestStepContext(t, t.TempDir()),
				stepconfig.GitCloneConfig{
					RepoURL:  testRepoURL,
					Depth:    testCase.depth,
					Checkout: testCase.checkout,
				},
			)
			testCase.assert(t, res, err)
		})
	}
}

func Test_gitCloner_run_with_ambiguous_tag(t *testing.T) {
	service := gitkit.New(
		gitkit.Config{
			Dir:        t.TempDir(),
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)

	testRepoURL := fmt.Sprintf("%s/test.git", server.URL)

	repo, err := git.Clone(t.Context(), testRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, repo.Close(context.Background()))
	})

	require.NoError(t, os.WriteFile(
		filepath.Join(repo.Dir(), "test.txt"),
		[]byte("commit 0"),
		0o600,
	))
	require.NoError(t, repo.AddAllAndCommit(t.Context(), "commit 0", nil))
	tagCommit, err := repo.LastCommitID(t.Context())
	require.NoError(t, err)
	require.NoError(t, repo.Push(t.Context(), nil))

	require.NoError(t, repo.CreateChildBranch(t.Context(), "release"))
	require.NoError(t, os.WriteFile(
		filepath.Join(repo.Dir(), "test.txt"),
		[]byte("branch commit"),
		0o600,
	))
	require.NoError(t, repo.AddAllAndCommit(t.Context(), "branch commit", nil))
	branchCommit, err := repo.LastCommitID(t.Context())
	require.NoError(t, err)
	require.NoError(t, repo.Push(t.Context(), nil))

	require.NoError(t, repo.Checkout(t.Context(), "main"))
	require.NoError(t, repo.CreateTag(t.Context(), "release", "release tag", nil))
	require.NoError(t, repo.Push(t.Context(), &git.PushOptions{Tag: "release"}))

	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	gitOut := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, cmdErr := cmd.CombinedOutput()
		require.NoErrorf(t, cmdErr, "git %v failed: %s", args, out)
		return strings.TrimSpace(string(out))
	}

	stepCtx := newTestStepContext(t, t.TempDir())
	res, err := runner.run(
		t.Context(),
		stepCtx,
		stepconfig.GitCloneConfig{
			RepoURL: testRepoURL,
			Checkout: []stepconfig.Checkout{
				{Branch: "release", Path: "branch"},
				{Tag: "release", Path: "tag"},
			},
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.Equal(
		t,
		map[string]any{"branch": branchCommit, "tag": tagCommit},
		res.Output["commits"],
	)
	require.Equal(
		t,
		"release",
		gitOut(t, filepath.Join(stepCtx.WorkDir, "branch"), "branch", "--show-current"),
	)
	require.Empty(
		t,
		gitOut(t, filepath.Join(stepCtx.WorkDir, "tag"), "branch", "--show-current"),
	)
}

func Test_gitCloner_run_with_submodules(t *testing.T) {
	// Set up a test Git server in-process
	service := gitkit.New(
		gitkit.Config{
			Dir:        t.TempDir(),
			AutoCreate: true,
		},
	)
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)

	// Create submodule remote repo and push a file
	subRepoURL := fmt.Sprintf("%s/sub.git", server.URL)
	subRepo, err := git.Clone(t.Context(), subRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = subRepo.Close(t.Context())
	})
	err = os.WriteFile(filepath.Join(subRepo.Dir(), "sub.txt"), []byte("sub"), 0o600)
	require.NoError(t, err)
	err = subRepo.AddAllAndCommit(t.Context(), "Initial commit sub", nil)
	require.NoError(t, err)
	err = subRepo.Push(t.Context(), nil)
	require.NoError(t, err)

	// Create main repo and add the submodule
	mainRepoURL := fmt.Sprintf("%s/main.git", server.URL)
	mainRepo, err := git.Clone(t.Context(), mainRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = mainRepo.Close(t.Context())
	})

	// Use git submodule add to create proper submodule metadata
	cmd := exec.Command("git", "submodule", "add", "-b", "main", subRepoURL, "sub")
	cmd.Dir = mainRepo.Dir()
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git submodule add failed: %s", string(out))

	// Commit and push the submodule addition
	err = mainRepo.AddAllAndCommit(t.Context(), "Add submodule", nil)
	require.NoError(t, err)
	err = mainRepo.Push(t.Context(), nil)
	require.NoError(t, err)

	mainCommitID, err := mainRepo.LastCommitID(t.Context())
	require.NoError(t, err)

	// Run git-cloner with recurseSubmodules = true
	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	stepCtx := newTestStepContext(t, t.TempDir())

	res, err := runner.run(
		t.Context(),
		stepCtx,
		stepconfig.GitCloneConfig{
			RepoURL:           mainRepoURL,
			Checkout:          []stepconfig.Checkout{{Commit: mainCommitID, Path: "src"}},
			RecurseSubmodules: true,
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)

	// Assert submodule file was populated inside worktree
	require.FileExists(t, filepath.Join(stepCtx.WorkDir, "src", "sub", "sub.txt"))
}

// fakeGitUserResolver is a mock implementation of the promotion.GitUserResolver
// interface that is used to facilitate unit testing.
type fakeGitUserResolver struct {
	ResolveFn func(context.Context) (git.User, error)
}

func (f *fakeGitUserResolver) Resolve(
	ctx context.Context,
) (git.User, error) {
	if f.ResolveFn != nil {
		return f.ResolveFn(ctx)
	}
	return git.User{}, nil
}

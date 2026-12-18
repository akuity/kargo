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
	"github.com/akuity/kargo/pkg/x/promotion/runner/builtin"
)

func Test_gitCloner_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name: "branch begins with a dash",
			config: promotion.Config{
				"checkout": []promotion.Config{{"branch": "--output=/tmp/x"}},
			},
			expectedProblems: []string{"checkout.0.branch: Does not match pattern"},
		},
		{
			name: "branch contains a refspec separator",
			config: promotion.Config{
				"checkout": []promotion.Config{{"branch": "main:refs/heads/other"}},
			},
			expectedProblems: []string{"checkout.0.branch: Does not match pattern"},
		},
		{
			name: "tag begins with a dash",
			config: promotion.Config{
				"checkout": []promotion.Config{{"tag": "-bnew"}},
			},
			expectedProblems: []string{"checkout.0.tag: Does not match pattern"},
		},
		{
			name: "commit begins with a dash",
			config: promotion.Config{
				"checkout": []promotion.Config{{"commit": "--detach"}},
			},
			expectedProblems: []string{"checkout.0.commit: Does not match pattern"},
		},
		{
			name: "commit contains whitespace",
			config: promotion.Config{
				"checkout": []promotion.Config{{"commit": "HEAD -b"}},
			},
			expectedProblems: []string{"checkout.0.commit: Does not match pattern"},
		},
		{
			name: "commit is a revision expression",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{"commit": "HEAD~1", "path": "/fake/path"}},
			},
		},
		{
			name: "sparse path begins with a dash",
			config: promotion.Config{
				"checkout": []promotion.Config{{"path": "/fake/path", "sparse": []string{"--no-cone"}}},
			},
			expectedProblems: []string{"checkout.0.sparse.0: Does not match pattern"},
		},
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
					"commit": "fake-commit",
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
					"commit": "fake-commit",
					"tag":    "fake-tag",
				}},
			},
			expectedProblems: []string{
				"checkout.0: Must validate one and only one schema",
			},
		},
		{
			name: "checkout path '.' is the working directory",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{"path": "."}},
			},
			expectedProblems: []string{
				`path "." is the working directory itself`,
			},
		},
		{
			name: "checkout path '/' is the working directory",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{"path": "/"}},
			},
			expectedProblems: []string{
				`path "/" is the working directory itself`,
			},
		},
		{
			name: "checkout path './' is the working directory",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{"path": "./"}},
			},
			expectedProblems: []string{
				`path "./" is the working directory itself`,
			},
		},
		{
			name: "checkout path 'a/..' is the working directory",
			config: promotion.Config{
				"repoURL":  "https://github.com/example/repo.git",
				"checkout": []promotion.Config{{"path": "a/.."}},
			},
			expectedProblems: []string{
				`path "a/.." is the working directory itself`,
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
						"commit": "fake-commit",
						"path":   "/fake/path/4",
					},
					{
						"branch": "",
						"commit": "fake-commit",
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
	repo, err := git.Clone(testRepoURL, nil, nil)
	require.NoError(t, err)
	defer repo.Close()
	err = os.WriteFile(filepath.Join(repo.Dir(), "test.txt"), []byte("foo"), 0600)
	require.NoError(t, err)
	err = repo.AddAllAndCommit("Initial commit", nil)
	require.NoError(t, err)
	err = repo.Push(nil)
	require.NoError(t, err)

	srcBranchCommitID, err := repo.LastCommitID()
	require.NoError(t, err)

	// Now we can proceed to test gitCloner...

	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	stepCtx := newTestStepContext(t, newTestWorkspace(t))

	res, err := runner.run(
		t.Context(),
		stepCtx,
		builtin.GitCloneConfig{
			RepoURL: fmt.Sprintf("%s/test.git", server.URL),
			Checkout: []builtin.Checkout{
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
	// Repository storage lives beside the working directory, not in it.
	workEntries, err := os.ReadDir(stepCtx.WorkDir)
	require.NoError(t, err)
	for _, entry := range workEntries {
		require.False(t, strings.HasPrefix(entry.Name(), "repo-"))
	}
	storageEntries, err := os.ReadDir(
		filepath.Join(filepath.Dir(stepCtx.WorkDir), promotion.GitStorageDirName),
	)
	require.NoError(t, err)
	repoCount := 0
	for _, entry := range storageEntries {
		if strings.HasPrefix(entry.Name(), "repo-") {
			repoCount++
		}
	}
	require.Equal(t, 1, repoCount)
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
	outTree, err := git.LoadWorkTree(filepath.Join(stepCtx.WorkDir, "out"), nil)
	require.NoError(t, err)
	outBranchCommitID, err := outTree.LastCommitID()
	require.NoError(t, err)
	require.Equal(
		t,
		map[string]any{
			"src": srcBranchCommitID,
			"out": outBranchCommitID,
		},
		res.Output["commits"],
	)

	// A workspace without a sibling storage directory cannot be cloned into.
	noStorageParent := t.TempDir()
	noStorageWorkDir := filepath.Join(noStorageParent, promotion.WorkDirName)
	require.NoError(t, os.Mkdir(noStorageWorkDir, 0o700))
	resolvedParent, err := filepath.EvalSymlinks(noStorageParent)
	require.NoError(t, err)
	res, err = runner.run(
		t.Context(),
		newTestStepContext(t, noStorageWorkDir),
		builtin.GitCloneConfig{
			RepoURL:  fmt.Sprintf("%s/test.git", server.URL),
			Checkout: []builtin.Checkout{{Commit: srcBranchCommitID, Path: "src"}},
		},
	)
	require.ErrorContains(
		t, err, filepath.Join(resolvedParent, promotion.GitStorageDirName),
	)
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)

	// A checkout path that resolves outside the working directory is refused.
	escapingWorkDir, outside := escapingWorkspace(t)
	res, err = runner.run(
		t.Context(),
		newTestStepContext(t, escapingWorkDir),
		builtin.GitCloneConfig{
			RepoURL:  fmt.Sprintf("%s/test.git", server.URL),
			Checkout: []builtin.Checkout{{Commit: srcBranchCommitID, Path: "out/escaped"}},
		},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
	require.NoDirExists(t, filepath.Join(outside, "escaped"))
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
	subRepo, err := git.Clone(subRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = subRepo.Close()
	})
	err = os.WriteFile(filepath.Join(subRepo.Dir(), "sub.txt"), []byte("sub"), 0o600)
	require.NoError(t, err)
	err = subRepo.AddAllAndCommit("Initial commit sub", nil)
	require.NoError(t, err)
	err = subRepo.Push(nil)
	require.NoError(t, err)

	// Create main repo and add the submodule
	mainRepoURL := fmt.Sprintf("%s/main.git", server.URL)
	mainRepo, err := git.Clone(mainRepoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = mainRepo.Close()
	})

	// Use git submodule add to create proper submodule metadata
	cmd := exec.Command("git", "submodule", "add", "-b", "main", subRepoURL, "sub")
	cmd.Dir = mainRepo.Dir()
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git submodule add failed: %s", string(out))

	// Commit and push the submodule addition
	err = mainRepo.AddAllAndCommit("Add submodule", nil)
	require.NoError(t, err)
	err = mainRepo.Push(nil)
	require.NoError(t, err)

	mainCommitID, err := mainRepo.LastCommitID()
	require.NoError(t, err)

	// Run git-cloner with recurseSubmodules = true
	r := newGitCloner(promotion.StepRunnerCapabilities{
		CredsDB:         &credentials.FakeDB{},
		GitUserResolver: &fakeGitUserResolver{},
	})
	runner, ok := r.(*gitCloner)
	require.True(t, ok)

	stepCtx := newTestStepContext(t, newTestWorkspace(t))

	res, err := runner.run(
		t.Context(),
		stepCtx,
		builtin.GitCloneConfig{
			RepoURL:           mainRepoURL,
			Checkout:          []builtin.Checkout{{Commit: mainCommitID, Path: "src"}},
			RecurseSubmodules: true,
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)

	// Assert submodule file was populated inside worktree
	require.FileExists(t, filepath.Join(stepCtx.WorkDir, "src", "sub", "sub.txt"))
}

func Test_filterForCheckouts(t *testing.T) {
	tests := []struct {
		name      string
		checkouts []builtin.Checkout
		expected  string
	}{
		{
			name:      "empty checkouts returns filter",
			checkouts: nil,
			expected:  git.FilterBlobless,
		},
		{
			name: "all checkouts with sparse returns filter",
			checkouts: []builtin.Checkout{
				{Sparse: []string{"dir1"}},
				{Sparse: []string{"dir2"}},
			},
			expected: git.FilterBlobless,
		},
		{
			name: "any checkout without sparse returns empty",
			checkouts: []builtin.Checkout{
				{Sparse: []string{"dir1"}},
				{Branch: "main"},
			},
			expected: "",
		},
		{
			name: "empty sparse slice returns empty",
			checkouts: []builtin.Checkout{
				{Sparse: []string{}},
			},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := filterForCheckouts(tt.checkouts)
			require.Equal(t, tt.expected, result)
		})
	}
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

func Test_gitCloner_run_localRepoURL(t *testing.T) {
	const repoName = "local.git"
	// Creating a branch pushes it to the repository, which runs the
	// repository's pre-receive hook.
	createBranch := func(string) builtin.Checkout {
		return builtin.Checkout{Branch: "stage/dev", Create: true, Path: "out"}
	}
	testCases := []struct {
		name     string
		repoURL  func(workDir string) string
		checkout func(commitID string) builtin.Checkout
	}{
		{
			name: "absolute path",
			repoURL: func(workDir string) string {
				return filepath.Join(workDir, repoName)
			},
			checkout: createBranch,
		},
		{
			// A relative path is resolved against the repository's home
			// directory, which is in the storage directory beside the working
			// directory. Checking for a remote branch resolves it against a
			// different directory, so a commit is checked out instead.
			name: "relative path",
			repoURL: func(string) string {
				return "../../" + promotion.WorkDirName + "/" + repoName
			},
			checkout: func(commitID string) builtin.Checkout {
				return builtin.Checkout{Commit: commitID, Path: "out"}
			},
		},
		{
			name: "file URL",
			repoURL: func(workDir string) string {
				return "file://" + filepath.Join(workDir, repoName)
			},
			checkout: createBranch,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			stepCtx := newTestStepContext(t, newTestWorkspace(t))
			marker, commitID := initBareRepoWithHook(
				t,
				filepath.Join(stepCtx.WorkDir, repoName),
			)
			runner, ok := newGitCloner(promotion.StepRunnerCapabilities{
				CredsDB:         &credentials.FakeDB{},
				GitUserResolver: &fakeGitUserResolver{},
			}).(*gitCloner)
			require.True(t, ok)
			res, err := runner.run(
				t.Context(),
				stepCtx,
				builtin.GitCloneConfig{
					RepoURL:  testCase.repoURL(stepCtx.WorkDir),
					Checkout: []builtin.Checkout{testCase.checkout(commitID)},
				},
			)
			require.NoFileExists(t, marker)
			require.ErrorContains(t, err, "unsupported repository URL")
			require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
			require.NoDirExists(t, filepath.Join(stepCtx.WorkDir, "out"))
		})
	}
}

func initBareRepoWithHook(t *testing.T, path string) (string, string) {
	t.Helper()
	seedDir := t.TempDir()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Env = append(
			os.Environ(),
			"GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	runGit("init", "--initial-branch=main", seedDir)
	runGit(
		"-C", seedDir,
		"-c", "user.name=test",
		"-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-m", "initial commit",
	)
	runGit("clone", "--bare", seedDir, path)
	marker := filepath.Join(t.TempDir(), "marker")
	require.NoError(t, os.WriteFile(
		filepath.Join(path, "hooks", "pre-receive"),
		[]byte("#!/bin/sh\ntouch '"+marker+"'\n"),
		0o700,
	))
	return marker, runGit("-C", path, "rev-parse", "main")
}

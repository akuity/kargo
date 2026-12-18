package builtin

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/sosedoff/gitkit"
	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/git"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_gitTagger_convert(t *testing.T) {
	tests := []validationTestCase{
		{
			name: "path not specified",
			config: promotion.Config{
				"tag":     "v1.0.0",
				"message": "hello",
			},
			expectedProblems: []string{
				"(root): path is required",
			},
		},
		{
			name: "path is empty string",
			config: promotion.Config{
				"path":    "",
				"tag":     "v1.0.0",
				"message": "hello",
			},
			expectedProblems: []string{
				"path: String length must be greater than or equal to 1",
			},
		},
		{
			name: "tag not specified",
			config: promotion.Config{
				"path":    "/tmp/foo",
				"message": "hello",
			},
			expectedProblems: []string{
				"(root): tag is required",
			},
		},
		{
			name: "tag is empty string",
			config: promotion.Config{
				"path":    "/tmp/foo",
				"tag":     "",
				"message": "hello",
			},
			expectedProblems: []string{
				"tag: String length must be greater than or equal to 1",
			},
		},
		{
			name: "tag begins with a dash",
			config: promotion.Config{
				"path":    "/fake/path",
				"tag":     "-f",
				"message": "fake message",
			},
			expectedProblems: []string{"tag: Does not match pattern"},
		},
		{
			name: "message not specified",
			config: promotion.Config{
				"path": "/tmp/foo",
			},
			expectedProblems: []string{
				"(root): message is required",
			},
		},
		{
			name: "message is empty string",
			config: promotion.Config{
				"path":    "/tmp/foo",
				"tag":     "v1.0.0",
				"message": "",
			},
			expectedProblems: []string{
				"message: String length must be greater than or equal to 1",
			},
		},
		{
			name: "valid config",
			config: promotion.Config{
				"path":    "/tmp/foo",
				"tag":     "v1.0.0",
				"message": "hello",
			},
		},
		{
			name: "valid config with force",
			config: promotion.Config{
				"path":    "/tmp/foo",
				"tag":     "v1.0.0",
				"message": "hello",
				"force":   true,
			},
		},
	}

	r := newGitTagger(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*gitTagTagger)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_gitTagger_run(t *testing.T) {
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

	// Finagle a local bare repo and working tree into place the way that the
	// gitCloner might have so we can verify gitTagger's ability to reload the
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

	// Write a file. It will be gitTagger's job to tag the current commit.
	err = os.WriteFile(
		filepath.Join(workTree.Dir(), "test.txt"),
		[]byte("foo"), 0600,
	)
	require.NoError(t, err)

	// Commit the file
	err = workTree.AddAll(t.Context())
	require.NoError(t, err)
	err = workTree.Commit(t.Context(), "Initial commit", nil)
	require.NoError(t, err)

	// Now we can proceed to test gitTagger...
	r := newGitTagger(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*gitTagTagger)
	require.True(t, ok)

	// Test creating a tag
	res, err := runner.run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitTagConfig{
			Path: "master",
			Tag:  "v1.0.0",
		},
	)
	// Verify
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.NoError(t, workTree.Checkout(t.Context(), "v1.0.0"))
	expectedCommit, err := workTree.LastCommitID(t.Context())
	require.NoError(t, err)
	actualCommit, ok := res.Output[stateKeyCommit]
	require.True(t, ok)
	require.Equal(t, expectedCommit, actualCommit)

	// Switch back to the branch and add another commit so the tag would need to
	// move to a different commit.
	require.NoError(t, workTree.Checkout(t.Context(), "master"))
	require.NoError(t, os.WriteFile(
		filepath.Join(workTree.Dir(), "test.txt"),
		[]byte("bar"), 0600,
	))
	require.NoError(t, workTree.AddAll(t.Context()))
	require.NoError(t, workTree.Commit(t.Context(), "Second commit", nil))

	// Re-tagging without force should fail because the tag already exists.
	res, err = runner.run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitTagConfig{
			Path: "master",
			Tag:  "v1.0.0",
		},
	)
	require.Error(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)

	// Re-tagging with force should succeed and move the tag to the new commit.
	res, err = runner.run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitTagConfig{
			Path:  "master",
			Tag:   "v1.0.0",
			Force: true,
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.NoError(t, workTree.Checkout(t.Context(), "v1.0.0"))
	expectedCommit, err = workTree.LastCommitID(t.Context())
	require.NoError(t, err)
	actualCommit, ok = res.Output[stateKeyCommit]
	require.True(t, ok)
	require.Equal(t, expectedCommit, actualCommit)

	t.Run("refuses a nested .git directory", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(
			filepath.Join(workTree.Dir(), "vendor", ".git"), 0o700,
		))
		res, err := runner.run(
			t.Context(),
			newTestStepContext(t, workDir),
			stepconfig.GitTagConfig{
				Path: "master",
				Tag:  "v2.0.0",
			},
		)
		require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
		var termErr *promotion.TerminalError
		require.ErrorAs(t, err, &termErr)
		require.ErrorContains(t, err, "vendor/.git")
	})
}

func Test_gitTagTagger_run_escapingSymlink(t *testing.T) {
	workDir, _ := escapingWorkspace(t)
	res, err := (&gitTagTagger{}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitTagConfig{Path: "out/repo", Tag: "v1.0.0"},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
}

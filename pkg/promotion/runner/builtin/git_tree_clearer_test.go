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

func Test_gitTreeOverwriter_convert(t *testing.T) {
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
	}

	r := newGitTreeClearer(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*gitTreeClearer)
	require.True(t, ok)

	runValidationTests(t, runner.convert, tests)
}

func Test_gitTreeOverwriter_run(t *testing.T) {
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
	t.Cleanup(func() {
		_ = repo.Close(t.Context())
	})
	// "master" is still the default branch name for a new repository
	// unless you configure it otherwise.
	workTreePath := filepath.Join(workDir, "master")
	workTree, err := repo.AddWorkTree(
		t.Context(),
		workTreePath,
		&git.AddWorkTreeOptions{Orphan: true},
	)
	require.NoError(t, err)

	// Write a file. Later, we will expect to see this has been deleted.
	err = os.WriteFile(filepath.Join(workTree.Dir(), "original.txt"), []byte("foo"), 0600)
	require.NoError(t, err)

	// Run the directive
	r := newGitTreeClearer(promotion.StepRunnerCapabilities{})
	runner, ok := r.(*gitTreeClearer)
	require.True(t, ok)

	res, err := runner.run(
		t.Context(),
		&promotion.StepContext{
			Project: "fake-project",
			Stage:   "fake-stage",
			WorkDir: workDir,
			Root:    newTestRoot(t, workDir),
		},
		stepconfig.GitClearConfig{
			Path: "master",
		},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)

	// Make sure old files are gone
	_, err = os.Stat(filepath.Join(workTree.Dir(), "original.txt"))
	require.Error(t, err)
	require.True(t, os.IsNotExist(err))
	// Make sure the .git directory is still there
	_, err = os.Stat(filepath.Join(workTree.Dir(), ".git"))
	require.NoError(t, err)

	t.Run("refuses a nested .git directory", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(
			filepath.Join(workTree.Dir(), "vendor", ".git"), 0o700,
		))
		res, err := runner.run(
			t.Context(),
			newTestStepContext(t, workDir),
			stepconfig.GitClearConfig{Path: "master"},
		)
		require.Equal(t, kargoapi.PromotionStepStatusFailed, res.Status)
		var termErr *promotion.TerminalError
		require.ErrorAs(t, err, &termErr)
		require.ErrorContains(t, err, "vendor/.git")
	})
}

func Test_gitTreeClearer_run_subdirectory(t *testing.T) {
	service := gitkit.New(gitkit.Config{Dir: t.TempDir(), AutoCreate: true})
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)

	workDir := newTestWorkspace(t)
	storageDir, err := gitStorageDir(workDir)
	require.NoError(t, err)
	repo, err := git.CloneBare(
		t.Context(),
		fmt.Sprintf("%s/test.git", server.URL),
		nil,
		&git.BareCloneOptions{BaseDir: storageDir},
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = repo.Close(t.Context())
	})
	workTree, err := repo.AddWorkTree(
		t.Context(),
		filepath.Join(workDir, "master"),
		&git.AddWorkTreeOptions{Orphan: true},
	)
	require.NoError(t, err)
	devDir := filepath.Join(workTree.Dir(), "env", "dev")
	require.NoError(t, os.MkdirAll(devDir, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(devDir, "app.yaml"),
		[]byte("dev"),
		0o600,
	))
	prodDir := filepath.Join(workTree.Dir(), "env", "prod")
	require.NoError(t, os.MkdirAll(prodDir, 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(prodDir, "app.yaml"),
		[]byte("prod"),
		0o600,
	))
	require.NoError(t, workTree.AddAllAndCommit(t.Context(), "Initial commit", nil))

	res, err := (&gitTreeClearer{}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitClearConfig{Path: "master/env/dev"},
	)
	require.NoError(t, err)
	require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
	require.NoFileExists(t, filepath.Join(devDir, "app.yaml"))
	require.FileExists(t, filepath.Join(prodDir, "app.yaml"))
	require.FileExists(t, filepath.Join(workTree.Dir(), ".git"))
}

func Test_gitTreeClearer_run_escapingSymlink(t *testing.T) {
	workDir, _ := escapingWorkspace(t)
	res, err := (&gitTreeClearer{}).run(
		t.Context(),
		newTestStepContext(t, workDir),
		stepconfig.GitClearConfig{Path: "out/repo"},
	)
	require.ErrorContains(t, err, "path escapes from parent")
	require.Equal(t, kargoapi.PromotionStepStatusErrored, res.Status)
}

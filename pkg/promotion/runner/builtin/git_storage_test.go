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
	"github.com/akuity/kargo/pkg/credentials"
	"github.com/akuity/kargo/pkg/promotion"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_gitStorageDir(t *testing.T) {
	testCases := []struct {
		name   string
		setup  func(*testing.T) (workDir string, expected string)
		assert func(*testing.T, string, string, error)
	}{
		{
			name: "sibling of the working directory",
			setup: func(t *testing.T) (string, string) {
				workDir := newTestWorkspace(t)
				resolved, err := filepath.EvalSymlinks(workDir)
				require.NoError(t, err)
				return workDir,
					filepath.Join(filepath.Dir(resolved), promotion.GitStorageDirName)
			},
			assert: func(t *testing.T, expected, dir string, err error) {
				require.NoError(t, err)
				require.Equal(t, expected, dir)
			},
		},
		{
			name: "under a symlinked directory",
			setup: func(t *testing.T) (string, string) {
				tmp := t.TempDir()
				resolvedTmp, err := filepath.EvalSymlinks(tmp)
				require.NoError(t, err)
				require.NoError(t, os.MkdirAll(
					filepath.Join(tmp, "real", promotion.WorkDirName), 0o700,
				))
				require.NoError(t, os.Mkdir(
					filepath.Join(tmp, "real", promotion.GitStorageDirName), 0o700,
				))
				require.NoError(t, os.Symlink(
					filepath.Join(tmp, "real"),
					filepath.Join(tmp, "link"),
				))
				return filepath.Join(tmp, "link", promotion.WorkDirName),
					filepath.Join(resolvedTmp, "real", promotion.GitStorageDirName)
			},
			assert: func(t *testing.T, expected, dir string, err error) {
				require.NoError(t, err)
				require.Equal(t, expected, dir)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			workDir, expected := testCase.setup(t)
			dir, err := gitStorageDir(workDir)
			testCase.assert(t, expected, dir, err)
		})
	}
}

func Test_checkWorkTreeGitDirs(t *testing.T) {
	testCases := []struct {
		name string
		// workspace returns the working directory to check. newTestWorkspace is
		// used when it is nil.
		workspace func(*testing.T) string
		// path is the path to check. "out" is used when it is empty.
		path   string
		setup  func(t *testing.T, workDir string, storage string)
		assert func(*testing.T, string, string, error)
	}{
		{
			name: "root gitfile into storage",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git",
					storage+"/repo-1/repo/worktrees/out",
				)
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "CRLF-terminated root gitfile",
			setup: func(t *testing.T, workDir, storage string) {
				require.NoError(t, os.WriteFile(
					filepath.Join(workDir, "out", ".git"),
					[]byte("gitdir: "+testWorkTreeGitDir(storage, "out")+"\r\n"),
					0o600,
				))
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "submodules with relative pointers, two deep",
			setup: func(t *testing.T, workDir, storage string) {
				outGitDir := testWorkTreeGitDir(storage, "out")
				writeGitFile(t, workDir, "out/.git", outGitDir)
				subGitDir := filepath.Join(outGitDir, "modules", "sub")
				writeGitFile(
					t, workDir, "out/sub/.git",
					relativeGitDir(t, workDir, "out/sub/.git", subGitDir),
				)
				writeGitFile(
					t, workDir, "out/sub/nested/.git",
					relativeGitDir(
						t, workDir, "out/sub/nested/.git",
						filepath.Join(subGitDir, "modules", "nested"),
					),
				)
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "nested worktree into storage",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				writeGitFile(
					t, workDir, "out/inner/.git",
					testWorkTreeGitDir(storage, "inner"),
				)
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "subdirectory of a working tree",
			path: "out/env/dev",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "env", "dev"), 0o700,
				))
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "HEAD at the root of a working tree",
			path: "out/env",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.Mkdir(
					filepath.Join(workDir, "out", "env"), 0o700,
				))
				require.NoError(t, os.WriteFile(
					filepath.Join(workDir, "out", "HEAD"),
					[]byte("ref: refs/heads/main\n"),
					0o600,
				))
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "under a symlinked directory",
			workspace: func(t *testing.T) string {
				tmp := t.TempDir()
				require.NoError(t, os.MkdirAll(
					filepath.Join(tmp, "real", promotion.WorkDirName), 0o700,
				))
				require.NoError(t, os.Mkdir(
					filepath.Join(tmp, "real", promotion.GitStorageDirName), 0o700,
				))
				require.NoError(t, os.Symlink(
					filepath.Join(tmp, "real"),
					filepath.Join(tmp, "link"),
				))
				return filepath.Join(tmp, "link", promotion.WorkDirName)
			},
			setup: func(t *testing.T, workDir, storage string) {
				outGitDir := testWorkTreeGitDir(storage, "out")
				writeGitFile(t, workDir, "out/.git", outGitDir)
				writeGitFile(
					t, workDir, "out/sub/.git",
					relativeGitDir(
						t, workDir, "out/sub/.git",
						filepath.Join(outGitDir, "modules", "sub"),
					),
				)
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "path through an in-workspace symlink",
			path: "link",
			setup: func(t *testing.T, workDir, storage string) {
				outGitDir := testWorkTreeGitDir(storage, "out")
				writeGitFile(t, workDir, "out/.git", outGitDir)
				writeGitFile(
					t, workDir, "out/sub/.git",
					relativeGitDir(
						t, workDir, "out/sub/.git",
						filepath.Join(outGitDir, "modules", "sub"),
					),
				)
				require.NoError(t, os.Symlink(
					"out", filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "out"), root)
			},
		},
		{
			name: "submodule pointer through a symlink to another depth",
			path: "link",
			setup: func(t *testing.T, workDir, storage string) {
				outGitDir := testWorkTreeGitDir(storage, "out")
				writeGitFile(t, workDir, "a/b/c/out/.git", outGitDir)
				writeGitFile(
					t, workDir, "a/b/c/out/sub/.git",
					relativeGitDir(
						t, workDir, "a/b/c/out/sub/.git",
						filepath.Join(outGitDir, "modules", "sub"),
					),
				)
				require.NoError(t, os.Symlink(
					filepath.Join("a", "b", "c", "out"),
					filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "a", "b", "c", "out"), root)
			},
		},
		{
			name: "root gitfile through a symlink to another depth",
			path: "link",
			setup: func(t *testing.T, workDir, _ string) {
				// Resolved against link, this pointer lies inside storage. Resolved
				// against the directory link points to, as Git resolves it, it lies
				// inside the working directory.
				writeGitFile(
					t, workDir, "a/b/c/out/.git",
					"../../git/repo-1/repo/worktrees/out",
				)
				require.NoError(t, os.Symlink(
					filepath.Join("a", "b", "c", "out"),
					filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "a/b/c/out/.git")
			},
		},
		{
			name: "path through a symlink out of the working directory",
			path: "link/out",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.Symlink(
					"..", filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "outside the working directory")
			},
		},
		{
			name: "path through an absolute symlink",
			path: "link",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.Symlink(
					filepath.Join(workDir, "out"),
					filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "absolute symlink")
			},
		},
		{
			name: "path through a symlink loop",
			path: "link",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.Symlink(
					"link", filepath.Join(workDir, "link"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "too many symlinks")
			},
		},
		{
			name: "root .git is a directory",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.Mkdir(
					filepath.Join(workDir, "out", ".git"), 0o700,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "root .git is a symlink",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "gitfile", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.Symlink(
					filepath.Join("..", "gitfile"),
					filepath.Join(workDir, "out", ".git"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name:  "missing root .git",
			setup: func(*testing.T, string, string) {},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(
					t, err, "out is not in a working tree created by git-clone",
				)
			},
		},
		{
			name: "no .git in or above a subdirectory",
			path: "out/env/dev",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "env", "dev"), 0o700,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(
					t, err,
					"out/env/dev is not in a working tree created by git-clone",
				)
			},
		},
		{
			name: "HEAD in the path directory",
			path: "out/env/dev",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "env", "dev"), 0o700,
				))
				require.NoError(t, os.WriteFile(
					filepath.Join(workDir, "out", "env", "dev", "HEAD"),
					[]byte("ref: refs/heads/main\n"),
					0o600,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(
					t, err, "out/env/dev contains an entry named HEAD",
				)
			},
		},
		{
			name: "HEAD in a directory between the path and the root",
			path: "out/env/dev",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "env", "dev"), 0o700,
				))
				require.NoError(t, os.Mkdir(
					filepath.Join(workDir, "out", "env", "HEAD"), 0o700,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(
					t, err, "out/env contains an entry named HEAD",
				)
			},
		},
		{
			name: "foreign .git outside a subdirectory path",
			path: "out/env/dev",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "env", "dev"), 0o700,
				))
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "vendor", ".git"), 0o700,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/vendor/.git")
			},
		},
		{
			name: "root gitfile points into the workspace (absolute)",
			setup: func(t *testing.T, workDir, _ string) {
				writeGitFile(
					t, workDir, "out/.git", filepath.Join(workDir, "evil"),
				)
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "root gitfile points into the workspace (relative)",
			setup: func(t *testing.T, workDir, _ string) {
				writeGitFile(t, workDir, "out/.git", "../evil")
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "root gitfile climbs out of storage",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(t, workDir, "out/.git", storage+"/../work/evil")
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "malformed .git file",
			setup: func(t *testing.T, workDir, _ string) {
				require.NoError(t, os.WriteFile(
					filepath.Join(workDir, "out", ".git"),
					[]byte("hello"),
					0o600,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "root gitfile steps back out of a symlink",
			setup: func(t *testing.T, workDir, storage string) {
				// Cleaned by name, this pointer lies inside storage. Git follows p
				// before applying "..", which leads inside the working directory.
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "a", "b", "c"), 0o700,
				))
				require.NoError(t, os.Symlink(
					filepath.Join("a", "b", "c"),
					filepath.Join(workDir, "out", "p"),
				))
				writeGitFile(
					t, workDir, "out/.git",
					filepath.Dir(storage)+"/work/out/p/../../../git/fake",
				)
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "gitfile pointer with a NUL byte",
			setup: func(t *testing.T, workDir, storage string) {
				// Cleaned as a Go string, this pointer lies inside storage. Git
				// reads it as a C string, which ends at the NUL byte, inside the
				// working directory.
				writeGitFile(
					t, workDir, "out/.git",
					filepath.Dir(storage)+"/work/evil\x00/../../git/repo-1/repo",
				)
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/.git")
			},
		},
		{
			name: "nested .git directory",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "vendor", ".git"), 0o700,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/vendor/.git")
			},
		},
		{
			name: "nested .git symlink",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.Mkdir(
					filepath.Join(workDir, "out", "vendor"), 0o700,
				))
				require.NoError(t, os.Symlink(
					filepath.Join("..", ".git"),
					filepath.Join(workDir, "out", "vendor", ".git"),
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/vendor/.git")
			},
		},
		{
			name: "nested gitfile points elsewhere",
			setup: func(t *testing.T, workDir, storage string) {
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				writeGitFile(
					t, workDir, "out/vendor/.git", filepath.Join(workDir, "evil"),
				)
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/vendor/.git")
			},
		},
		{
			name: "nested gitfile steps back out of a symlink",
			setup: func(t *testing.T, workDir, storage string) {
				// Cleaned by name, this pointer lies inside storage. Git follows p
				// before applying "..", which leads inside the working directory.
				writeGitFile(
					t, workDir, "out/.git", testWorkTreeGitDir(storage, "out"),
				)
				require.NoError(t, os.MkdirAll(
					filepath.Join(workDir, "out", "vendor", "d1", "d2", "d3"), 0o700,
				))
				require.NoError(t, os.Symlink(
					filepath.Join("d1", "d2", "d3"),
					filepath.Join(workDir, "out", "vendor", "p"),
				))
				writeGitFile(
					t, workDir, "out/vendor/.git", "p/../../../../git/x",
				)
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(t, err, "out/vendor/.git")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			workspace := newTestWorkspace
			if testCase.workspace != nil {
				workspace = testCase.workspace
			}
			workDir := workspace(t)
			storage, err := gitStorageDir(workDir)
			require.NoError(t, err)
			require.NoError(t, os.Mkdir(filepath.Join(workDir, "out"), 0o700))
			testCase.setup(t, workDir, storage)
			path := "out"
			if testCase.path != "" {
				path = testCase.path
			}
			root, err := checkWorkTreeGitDirs(newTestStepContext(t, workDir), path)
			testCase.assert(t, workDir, root, err)
		})
	}
}

func Test_checkWorkTreeGitDirs_gitClone(t *testing.T) {
	service := gitkit.New(gitkit.Config{Dir: t.TempDir(), AutoCreate: true})
	require.NoError(t, service.Setup())
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)
	repoURL := fmt.Sprintf("%s/test.git", server.URL)

	// Push a commit with a subdirectory to the remote repository.
	repo, err := git.Clone(t.Context(), repoURL, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = repo.Close(t.Context())
	})
	require.NoError(t, os.MkdirAll(filepath.Join(repo.Dir(), "env", "dev"), 0o700))
	require.NoError(t, os.WriteFile(
		filepath.Join(repo.Dir(), "env", "dev", "app.yaml"),
		[]byte("app"),
		0o600,
	))
	require.NoError(t, repo.AddAllAndCommit(t.Context(), "Initial commit", nil))
	require.NoError(t, repo.Push(t.Context(), nil))
	commitID, err := repo.LastCommitID(t.Context())
	require.NoError(t, err)

	testCases := []struct {
		name string
		path string
		// setup, when not nil, modifies the checkout at checkoutDir.
		setup  func(t *testing.T, checkoutDir string)
		assert func(*testing.T, string, string, error)
	}{
		{
			name: "root of the checkout",
			path: "src",
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "src"), root)
			},
		},
		{
			name: "subdirectory of the checkout",
			path: "src/env/dev",
			assert: func(t *testing.T, workDir, root string, err error) {
				require.NoError(t, err)
				require.Equal(t, filepath.Join(workDir, "src"), root)
			},
		},
		{
			name: "HEAD in a directory between the path and the root",
			path: "src/env/dev",
			setup: func(t *testing.T, checkoutDir string) {
				require.NoError(t, os.WriteFile(
					filepath.Join(checkoutDir, "env", "HEAD"),
					[]byte("ref: refs/heads/main\n"),
					0o600,
				))
			},
			assert: func(t *testing.T, _, _ string, err error) {
				require.ErrorContains(
					t, err, "src/env contains an entry named HEAD",
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			stepCtx := newTestStepContext(t, newTestWorkspace(t))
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
					Checkout: []stepconfig.Checkout{{Commit: commitID, Path: "src"}},
				},
			)
			require.NoError(t, err)
			require.Equal(t, kargoapi.PromotionStepStatusSucceeded, res.Status)
			if testCase.setup != nil {
				testCase.setup(t, filepath.Join(stepCtx.WorkDir, "src"))
			}
			root, err := checkWorkTreeGitDirs(stepCtx, testCase.path)
			testCase.assert(t, stepCtx.WorkDir, root, err)
		})
	}
}

// testWorkTreeGitDir returns the path, in storage, of the administrative
// directory Git keeps for the working tree named name.
func testWorkTreeGitDir(storage string, name string) string {
	return filepath.Join(storage, "repo-1", "repo", "worktrees", name)
}

// writeGitFile writes a .git file pointing to gitDir at name, a path relative
// to workDir, creating any missing parent directories.
func writeGitFile(t *testing.T, workDir string, name string, gitDir string) {
	t.Helper()
	p := filepath.Join(workDir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte("gitdir: "+gitDir+"\n"), 0o600))
}

// relativeGitDir returns the path to gitDir relative to the directory holding
// the .git file at name, a path relative to workDir, as Git writes it for a
// submodule.
func relativeGitDir(
	t *testing.T,
	workDir string,
	name string,
	gitDir string,
) string {
	t.Helper()
	resolvedWorkDir, err := filepath.EvalSymlinks(workDir)
	require.NoError(t, err)
	rel, err := filepath.Rel(
		filepath.Join(resolvedWorkDir, filepath.Dir(name)),
		gitDir,
	)
	require.NoError(t, err)
	return rel
}

package builtin

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/akuity/kargo/pkg/promotion"
)

const (
	// dotGitName is the name of the entry through which Git finds the
	// repository for a working tree.
	dotGitName = ".git"

	// headName is the name of an entry that Git requires a directory to contain
	// before it takes that directory for a repository.
	headName = "HEAD"

	// gitFilePrefix begins the contents of a .git file that points Git to a
	// repository stored elsewhere.
	gitFilePrefix = "gitdir: "

	// maxWorkspaceSymlinks is the most symlinks resolveWorkspacePath follows
	// before giving up, as filepath.EvalSymlinks does.
	maxWorkspaceSymlinks = 255
)

// gitStorageDir returns the path to the directory used to store Git
// repositories for the Promotion whose working directory is workDir. It is a
// sibling of the working directory (symlinks in workDir are resolved first).
// The directory is created along with the working directory; this function
// does not check that it exists.
func gitStorageDir(workDir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return "", fmt.Errorf(
			"error resolving working directory %q: %w", workDir, err,
		)
	}
	return gitStorageDirFor(resolved), nil
}

// gitStorageDirFor returns the path to the directory used to store Git
// repositories for the Promotion whose working directory is resolvedWorkDir, a
// path with no symlinks in it.
func gitStorageDirFor(resolvedWorkDir string) string {
	return filepath.Join(
		filepath.Dir(resolvedWorkDir),
		promotion.GitStorageDirName,
	)
}

// checkWorkTreeGitDirs returns the absolute path to the root of the Git working
// tree containing path, a path from a step's configuration, and returns an
// error unless that working tree uses only repositories in the directory
// returned by gitStorageDir. The root of the working tree is found by
// findWorkTreeRoot, and its entry named .git, along with every other entry
// named .git within the working tree, must be a regular file whose pointer
// leads into that directory. The whole working tree is checked, because Git,
// run in any directory of it, can read all of it. Symlinks in path are
// resolved first, and everything is checked at the location they lead to, where
// Git finds it. Symlinks below the root of the working tree are not followed.
// Pointers are compared as paths; their targets are never opened.
func checkWorkTreeGitDirs(
	stepCtx *promotion.StepContext,
	path string,
) (string, error) {
	rel, err := promotion.WorkspacePath(path)
	if err != nil {
		return "", err
	}
	if rel, err = resolveWorkspacePath(stepCtx, rel); err != nil {
		return "", err
	}
	treeRoot, found, err := findWorkTreeRoot(stepCtx, rel)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf(
			"%s is not in a working tree created by git-clone", path,
		)
	}
	resolvedWorkDir, err := filepath.EvalSymlinks(stepCtx.WorkDir)
	if err != nil {
		return "", fmt.Errorf(
			"error resolving working directory %q: %w", stepCtx.WorkDir, err,
		)
	}
	storageDir := gitStorageDirFor(resolvedWorkDir)
	rootGitFile := filepath.Join(treeRoot, dotGitName)
	info, err := stepCtx.Root.Lstat(rootGitFile)
	if err != nil {
		return "", fmt.Errorf("error reading %s: %w", rootGitFile, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", rootGitFile)
	}
	if err = checkGitFile(
		stepCtx,
		rootGitFile,
		resolvedWorkDir,
		storageDir,
	); err != nil {
		return "", err
	}
	if err = fs.WalkDir(
		stepCtx.Root.FS(),
		filepath.ToSlash(treeRoot),
		func(p string, d fs.DirEntry, walkErr error) error {
			name := filepath.FromSlash(p)
			if walkErr != nil {
				return fmt.Errorf("error reading %s: %w", name, walkErr)
			}
			if d.Name() != dotGitName || name == rootGitFile {
				return nil
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("%s is not a regular file", name)
			}
			return checkGitFile(stepCtx, name, resolvedWorkDir, storageDir)
		},
	); err != nil {
		return "", err
	}
	return filepath.Join(stepCtx.WorkDir, treeRoot), nil
}

// findWorkTreeRoot returns the root of the Git working tree containing dir, a
// path relative to the working directory with no symlinks in it. The root is
// the nearest directory, starting at dir and moving up but not above the
// working directory, that contains an entry named .git. It returns false if
// there is no such directory. Git, run in dir, searches the same directories in
// the same order, but stops early at any directory that is itself shaped like a
// repository, and such a directory must contain an entry named HEAD. So
// findWorkTreeRoot returns an error if any directory from dir up to, but not
// including, the root contains an entry named HEAD.
func findWorkTreeRoot(
	stepCtx *promotion.StepContext,
	dir string,
) (string, bool, error) {
	var below []string
	for {
		hasGit, err := workspaceEntryExists(
			stepCtx,
			filepath.Join(dir, dotGitName),
		)
		if err != nil {
			return "", false, err
		}
		if hasGit {
			break
		}
		if dir == "." {
			return "", false, nil
		}
		below = append(below, dir)
		dir = filepath.Dir(dir)
	}
	for _, d := range below {
		hasHead, err := workspaceEntryExists(stepCtx, filepath.Join(d, headName))
		if err != nil {
			return "", false, err
		}
		if hasHead {
			return "", false, fmt.Errorf(
				"%s contains an entry named %s, so Git could take it for a repository",
				d, headName,
			)
		}
	}
	return dir, true, nil
}

// workspaceEntryExists reports whether there is an entry at name, a path
// relative to the working directory. A symlink at name is not followed.
func workspaceEntryExists(
	stepCtx *promotion.StepContext,
	name string,
) (bool, error) {
	_, err := stepCtx.Root.Lstat(name)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("error reading %s: %w", name, err)
}

// checkGitFile returns an error unless the .git file at name, a path relative
// to the working directory, points into storageDir. A relative pointer is
// resolved against the file's directory within resolvedWorkDir.
func checkGitFile(
	stepCtx *promotion.StepContext,
	name string,
	resolvedWorkDir string,
	storageDir string,
) error {
	data, err := stepCtx.Root.ReadFile(name)
	if err != nil {
		return fmt.Errorf("error reading %s: %w", name, err)
	}
	gitDir, ok := strings.CutPrefix(string(data), gitFilePrefix)
	// Git reads the pointer as a C string, which ends at the first NUL byte, so
	// a pointer containing one means something different to Git than it does
	// here.
	if !ok || strings.ContainsRune(gitDir, 0) {
		return fmt.Errorf("%s is not a valid .git file", name)
	}
	gitDir = strings.TrimRight(gitDir, "\r\n")
	if !gitDirInStorage(
		gitDir,
		filepath.Join(resolvedWorkDir, filepath.Dir(name)),
		storageDir,
	) {
		return fmt.Errorf(
			"%s does not point to a repository cloned by Kargo", name,
		)
	}
	return nil
}

// gitDirInStorage reports whether gitDir, the pointer in a .git file in
// baseDir, leads into storageDir. baseDir must have no symlinks in it. A ".."
// component is allowed only in a leading run of them in a relative pointer,
// where each one leads to the parent of a directory with no symlinks in it.
// Elsewhere, a ".." may follow a symlink, which Git resolves before applying
// the "..", and filepath.Clean does not.
func gitDirInStorage(gitDir string, baseDir string, storageDir string) bool {
	leading := !filepath.IsAbs(gitDir)
	for _, part := range strings.Split(gitDir, string(filepath.Separator)) {
		switch part {
		case "..":
			if !leading {
				return false
			}
		case "", ".":
		default:
			leading = false
		}
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(baseDir, gitDir)
	}
	rel, err := filepath.Rel(storageDir, filepath.Clean(gitDir))
	return err == nil &&
		rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveWorkspacePath returns rel, a path relative to the working directory,
// with every symlink in it resolved. Symlinks are read through stepCtx.Root,
// and the result is relative to the working directory. It returns an error if
// resolution leaves the working directory, meets an absolute symlink, or
// follows more than maxWorkspaceSymlinks symlinks.
func resolveWorkspacePath(
	stepCtx *promotion.StepContext,
	rel string,
) (string, error) {
	resolved := "."
	remaining := rel
	links := 0
	for remaining != "" {
		var part string
		part, remaining, _ = strings.Cut(remaining, string(filepath.Separator))
		switch part {
		case "", ".":
			continue
		case "..":
			// resolved contains no symlinks, so its parent is found by name.
			if resolved == "." {
				return "", fmt.Errorf(
					"path %q leads outside the working directory", rel,
				)
			}
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, part)
		info, err := stepCtx.Root.Lstat(next)
		if err != nil {
			return "", fmt.Errorf("error resolving path %q: %w", rel, err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			resolved = next
			continue
		}
		if links++; links > maxWorkspaceSymlinks {
			return "", fmt.Errorf("too many symlinks in path %q", rel)
		}
		target, err := stepCtx.Root.Readlink(next)
		if err != nil {
			return "", fmt.Errorf("error resolving path %q: %w", rel, err)
		}
		if filepath.IsAbs(target) {
			return "", fmt.Errorf(
				"error resolving path %q: %s is an absolute symlink", rel, next,
			)
		}
		// The target replaces the symlink, relative to the symlink's directory,
		// which resolved already names.
		if remaining == "" {
			remaining = target
		} else {
			remaining = target + string(filepath.Separator) + remaining
		}
	}
	return resolved, nil
}

package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	libExec "github.com/akuity/kargo/pkg/exec"
	"github.com/akuity/kargo/pkg/logging"
)

const (
	defaultUsername = "Kargo"
	defaultEmail    = "no-reply@kargo.io"

	repoDirConfigKey     = "kargo.repoDir"
	repoHomeDirConfigKey = "kargo.repoHomeDir"

	// cmdWaitDelay is the grace period between context cancellation and
	// forcible termination of a command. It also bounds how long Wait can
	// remain blocked on the command's output pipes after cancellation:
	// killing the command does not unblock Wait if a grandchild process
	// (e.g. a credential helper) inherited the pipes and holds them
	// open, so a non-zero WaitDelay is required to guarantee Wait returns.
	cmdWaitDelay = 10 * time.Second

	// credentialHelperPath is the path of the git credential helper that
	// supplies a repository's credentials to git.
	//
	// #nosec G101 -- This is not a credential, just the path to a program.
	credentialHelperPath = "/usr/local/bin/credential-helper"

	// gitHTTPLowSpeedLimit and gitHTTPLowSpeedTime together configure git's stall
	// detector for HTTP(S) transfers: git aborts any transfer whose throughput
	// stays below gitHTTPLowSpeedLimit (bytes per second) for gitHTTPLowSpeedTime
	// (seconds). This detects connections that have effectively stopped moving
	// data -- e.g. a connection severed at the network layer with no RST/FIN
	// delivered -- without imposing any bound on the total duration of a healthy
	// transfer, however large or slow.
	gitHTTPLowSpeedLimit = "1024"
	gitHTTPLowSpeedTime  = "30"
)

// baseRepo implements the common underpinnings of a Git repository with a
// single working tree, a bare repository, or working tree associated with a
// bare repository.
type baseRepo struct {
	creds   *RepoCredentials
	dir     string
	homeDir string
	url     string
}

// ClientOptions represents options for a repository-specific Git client.
type ClientOptions struct {
	// User represents the actor that performs operations against the git
	// repository. This has no effect on authentication, see Credentials for
	// specifying authentication configuration.
	User *User
	// Credentials represents the authentication information.
	Credentials *RepoCredentials
	// InsecureSkipTLSVerify indicates whether to ignore certificate verification
	// errors when interacting with the remote repository.
	InsecureSkipTLSVerify bool
}

func (b *baseRepo) setupDirs(ctx context.Context, baseDir string) error {
	var err error
	if b.homeDir, err = os.MkdirTemp(baseDir, "repo-"); err != nil {
		return fmt.Errorf(
			"error creating home directory for repo %q: %w",
			b.url, err,
		)
	}
	resolvedHomeDir, err := filepath.EvalSymlinks(b.homeDir)
	if err != nil {
		return fmt.Errorf("error resolving symlinks in path %s: %w", b.homeDir, err)
	}
	b.homeDir = resolvedHomeDir
	b.dir = filepath.Join(b.homeDir, "repo")
	if err = b.setGlobalConfig(ctx, b.homeDir, "init.defaultBranch", "main"); err != nil {
		return err
	}
	return b.disableAutoMaintenance(ctx, b.homeDir)
}

// disableAutoMaintenance stops git commands such as fetch and commit from
// starting a detached "git maintenance run --auto", which can keep writing
// into the repository after Close() has removed it.
func (b *baseRepo) disableAutoMaintenance(ctx context.Context, homeDir string) error {
	return b.setGlobalConfig(ctx, homeDir, "maintenance.auto", "false")
}

// setGlobalConfig writes a "global" git config value into the given virtual
// home directory.
func (b *baseRepo) setGlobalConfig(ctx context.Context, homeDir, key, value string) error {
	cmd := b.buildGitCommand(ctx, "config", "--global", key, value)
	// Override cmd.Dir set by buildGitCommand(). The repo path may not exist
	// yet if called during clone.
	cmd.Dir = homeDir
	b.setCmdHome(cmd, homeDir)
	if _, err := libExec.Exec(cmd); err != nil {
		return fmt.Errorf("error configuring %s: %w", key, err)
	}
	return nil
}

// setupClient sets up "global" git configuration with author and authentication
// details in the specified virtual home directory.
func (b *baseRepo) setupClient(ctx context.Context, opts *ClientOptions) error {
	if opts == nil {
		opts = &ClientOptions{}
	}

	if err := b.setupUser(ctx, b.homeDir, opts.User); err != nil {
		return fmt.Errorf("error configuring the author: %w", err)
	}

	if err := b.setupAuth(); err != nil {
		return fmt.Errorf("error configuring the credentials: %w", err)
	}

	if opts.InsecureSkipTLSVerify {
		cmd := b.buildGitCommand(
			ctx, "config", "--global", "http.sslVerify", "false",
		)
		// Override the cmd.Dir that's set by b.buildGitCommand(). It's normally the
		// repository's path, but if this method was called as part of the cloning
		// process, that path may not exist yet.
		cmd.Dir = b.homeDir
		if _, err := libExec.Exec(cmd); err != nil {
			return fmt.Errorf("error configuring http.sslVerify: %w", err)
		}
	}

	return nil
}

// User represents the user contributing to a git repository.
type User struct {
	// Name is the user's full name.
	Name string
	// Email is the user's email address.
	Email string
	// SigningKeyType indicates the type of signing key.
	SigningKeyType SigningKeyType
	// SigningKey is an optional string containing the raw signing key content.
	// If provided, it takes precedence over SigningKeyPath.
	SigningKey string
	// SigningKeyPath is an optional path referencing a signing key for
	// signing git objects. Ignored if SigningKey is provided.
	SigningKeyPath string
}

// setupUser configures the git CLI with a default user.
// Optionally, the user can have an associated signing key. When using GPG
// signing, the name and email must match the GPG key identity. The directory
// specified by homeDir is used as a virtual home directory for all commands
// executed by this method.
func (b *baseRepo) setupUser(
	ctx context.Context,
	homeDir string,
	user *User,
) error {
	if user == nil {
		user = &User{}
	}

	if user.Name == "" {
		user.Name = defaultUsername
	}

	cmd := b.buildGitCommand(ctx, "config", "--global", "user.name", user.Name)
	// Override cmd.Dir set by buildGitCommand(). The repo path may not exist
	// yet if called during clone. homeDir is safe since we're only writing
	// "global" git config for a synthetic user.
	cmd.Dir = homeDir
	// Override HOME set by buildGitCommand(). The caller may provide a different
	// homeDir to set up ephemeral config for a per-command user identity.
	b.setCmdHome(cmd, homeDir)
	if _, err := libExec.Exec(cmd); err != nil {
		return fmt.Errorf("error configuring git user name: %w", err)
	}

	if user.Email == "" {
		user.Email = defaultEmail
	}

	cmd = b.buildGitCommand(ctx, "config", "--global", "user.email", user.Email)
	// See justification for both of these overrides above.
	cmd.Dir = homeDir
	b.setCmdHome(cmd, homeDir)
	if _, err := libExec.Exec(cmd); err != nil {
		return fmt.Errorf("error configuring git user email: %w", err)
	}

	// For now, since only GPG signing is supported, we will assume GPG if the
	// signing key type is not specified.
	if user.SigningKeyType == SigningKeyTypeGPG || user.SigningKeyType == "" {

		if user.SigningKey != "" {
			user.SigningKeyPath = filepath.Join(homeDir, "signing-key.asc")
			if err := os.WriteFile(
				user.SigningKeyPath,
				[]byte(user.SigningKey),
				0600,
			); err != nil {
				return fmt.Errorf("error writing signing key to %q: %w", user.SigningKeyPath, err)
			}
			defer func() {
				if err := os.Remove(user.SigningKeyPath); err != nil {
					logging.LoggerFromContext(ctx).Error(
						err,
						"error removing file",
						"file", user.SigningKeyPath,
					)
				}
			}()
		}

		if user.SigningKeyPath != "" {
			cmd = b.buildGitCommand(
				ctx, "config", "--global", "commit.gpgSign", "true",
			)
			// See justification for both of these overrides above.
			cmd.Dir = homeDir
			b.setCmdHome(cmd, homeDir)
			if _, err := libExec.Exec(cmd); err != nil {
				return fmt.Errorf("error configuring commit gpg signing: %w", err)
			}

			// Enable signing for tags as well.
			cmd = b.buildGitCommand(ctx, "config", "--global", "tag.gpgSign", "true")
			cmd.Dir = homeDir
			b.setCmdHome(cmd, homeDir)
			if _, err := libExec.Exec(cmd); err != nil {
				return fmt.Errorf("error configuring tag gpg signing: %w", err)
			}

			cmd = b.buildCommand(ctx, "gpg", "--import", user.SigningKeyPath)
			// See justification for both of these overrides above.
			cmd.Dir = homeDir
			b.setCmdHome(cmd, homeDir)
			if _, err := libExec.Exec(cmd); err != nil {
				return fmt.Errorf("error importing gpg key %q: %w", user.SigningKeyPath, err)
			}

			// Set ultimate trust on the imported key so that commits signed
			// by this key are considered trusted during signature
			// verification (e.g. when deciding whether a rebase is safe).
			if err := b.setUltimateTrust(ctx, homeDir, user.SigningKeyPath); err != nil {
				return fmt.Errorf("error setting trust on gpg key: %w", err)
			}
		}

	}

	return nil
}

// validateRepoURL returns an error if the provided URL does not use the HTTP
// or HTTPS scheme. These are the only transports supported for accessing
// remote repositories.
func validateRepoURL(repoURL string) error {
	u, err := url.Parse(repoURL)
	if err != nil {
		// The URL is deliberately omitted because it may contain credentials
		// that cannot be redacted when it fails to parse.
		return errors.New(
			"unsupported repository URL: only HTTP(S) URLs are supported",
		)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf(
			"unsupported repository URL %q: only HTTP(S) URLs are supported",
			u.Redacted(),
		)
	}
	return nil
}

// setupAuth configures the git CLI with authentication information.
func (b *baseRepo) setupAuth() error {
	if b.creds == nil {
		return nil
	}

	// If no password is specified, we're done'.
	if b.creds.Password == "" {
		return nil
	}

	// Nothing guarantees the URL was normalized, which would have removed any
	// credentials embedded in it, so remove them here. git then asks the
	// credential helper for both the username and the password, so the
	// configured credentials take precedence. Given a username without a
	// password, git's HTTP client would first try an empty password, which
	// servers record as a failed login...
	lowerURL := strings.ToLower(b.url)
	if strings.HasPrefix(lowerURL, "http://") || strings.HasPrefix(lowerURL, "https://") {
		u, err := url.Parse(b.url)
		if err != nil {
			return fmt.Errorf("error parsing URL %q: %w", b.url, err)
		}
		u.User = nil
		b.url = u.String()
	}

	return nil
}

// saveDirs saves information about the repository's directories to the
// repository's configuration. This is useful for reliably determining this
// information later if an existing repository or working tree is loaded from
// the file system.
func (b *baseRepo) saveDirs(ctx context.Context) error {
	if _, err := libExec.Exec(b.buildGitCommand(
		ctx, "config", repoDirConfigKey, b.dir,
	)); err != nil {
		return fmt.Errorf("error saving repo dir as config: %w", err)
	}
	if _, err := libExec.Exec(b.buildGitCommand(
		ctx, "config", repoHomeDirConfigKey, b.homeDir,
	)); err != nil {
		return fmt.Errorf("error saving repo home dir as config: %w", err)
	}
	return nil
}

// loadHomeDir restores the repository's home directory from the repository's
// configuration. This is useful for reliably determining this information when
// an existing repository or working tree is loaded from the file system. It
// also reconciles any residual GnuPG state in that home directory that may
// have been left behind by a process in a different container sharing the
// same underlying filesystem.
func (b *baseRepo) loadHomeDir(ctx context.Context) error {
	res, err := libExec.Exec(b.buildGitCommand(
		ctx, "config", repoHomeDirConfigKey,
	))
	if err != nil {
		return fmt.Errorf("error reading repo home dir from config: %w", err)
	}
	b.homeDir = strings.TrimSpace(string(res))
	b.reconcileGPGState(ctx)
	return nil
}

// reconcileGPGState removes any residual GnuPG state associated with this
// repository's GNUPGHOME that may have been orphaned by a process in a
// different container sharing the same underlying filesystem.
//
// Required because in a container-per-step promotion model each step runs
// in its own container — separate PID namespaces, shared UTS namespace,
// shared workspace volume. Several pieces of GnuPG's on-disk state are
// process-bound and become hazardous when inherited by a new container:
//
//   - *.lock    — committed dotlock files. GnuPG's stale-lock heuristic
//     compares (hostname, PID) against /proc; across sibling
//     containers with a shared hostname but independent PID
//     namespaces, the recorded PID can match an unrelated
//     live process, causing indefinite waits that end in a
//     "Connection timed out" signing failure.
//   - .#lk*     — dotlock temp files created via O_CREAT|O_EXCL before
//     being hard-linked to the committed .lock file. Their
//     names embed an in-process memory address + hostname + PID;
//     under weak ASLR and colliding container PIDs
//     these names collide too, causing a "File exists"
//     failure before gpg ever reaches the .lock file.
//   - UNIX-domain sockets (gpg-agent, dirmngr, scdaemon, etc.). A stale
//     socket left by a dead daemon in a prior container can
//     race with a new daemon binding on the same path. After
//     gpgconf --kill, any socket still present in GNUPGHOME
//     is by definition stale, so we identify these by file
//     mode rather than by name — new GnuPG daemons added
//     upstream are covered automatically.
//
// The cleanup walks all of GNUPGHOME rather than enumerating specific
// subdirectories so that GnuPG layout changes (e.g., the ongoing move
// toward public-keys.d/pubring.db) are covered automatically.
//
// Safe to call when no GnuPG state exists (no-op) and in traditional
// single-process deployments, where the next gpg invocation restarts any
// daemons this stopped.
func (b *baseRepo) reconcileGPGState(ctx context.Context) {
	if b.homeDir == "" {
		return
	}
	gnupgDir := filepath.Join(b.homeDir, ".gnupg")
	if _, err := os.Stat(gnupgDir); err != nil {
		return
	}
	// Must run before removing sockets: gpgconf finds each daemon via its
	// socket and tells it to shut down cleanly.
	_, _ = libExec.Exec(b.buildCommand(ctx, "gpgconf", "--kill", "all"))

	logger := logging.LoggerFromContext(ctx)
	remove := func(path string) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logger.Error(
				err,
				"error removing stale GnuPG state file",
				"file", path,
			)
		}
	}
	_ = filepath.WalkDir(gnupgDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		switch {
		case strings.HasSuffix(name, ".lock"),
			strings.HasPrefix(name, ".#lk"):
			remove(path)
		default:
			// Any remaining UNIX-domain socket in GNUPGHOME belongs to a
			// dead daemon (we killed the live daemons above).
			if info, statErr := d.Info(); statErr == nil && info.Mode()&os.ModeSocket != 0 {
				remove(path)
			}
		}
		return nil
	})
}

// loadURL restores the repository's URL from the repository's configuration.
// This is useful for reliably determining this information when an existing
// repository or working tree is loaded from the file system.
func (b *baseRepo) loadURL(ctx context.Context) error {
	res, err := libExec.Exec(b.buildGitCommand(
		ctx, "config", "remote.origin.url",
	))
	if err != nil {
		return fmt.Errorf(`error getting URL of remote "origin": %w`, err)
	}
	b.url = strings.TrimSpace(string(res))
	return nil
}

func (b *baseRepo) buildCommand(
	ctx context.Context,
	command string,
	arg ...string,
) *exec.Cmd {
	cmd := exec.CommandContext(ctx, command, arg...)
	// On cancellation, send SIGTERM rather than the default SIGKILL so the
	// command has a chance to clean up after itself (e.g. git removing lock
	// files).
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = cmdWaitDelay
	homeEnvVar := fmt.Sprintf("HOME=%s", b.homeDir)
	if cmd.Env == nil {
		cmd.Env = []string{homeEnvVar}
	} else {
		cmd.Env = append(cmd.Env, homeEnvVar)
	}
	cmd.Dir = b.dir
	return cmd
}

func (b *baseRepo) buildGitCommand(
	ctx context.Context,
	arg ...string,
) *exec.Cmd {
	cmd := b.buildCommand(ctx, "git", arg...)
	cmd.Env = append(
		cmd.Env,
		"GIT_HTTP_LOW_SPEED_LIMIT="+gitHTTPLowSpeedLimit,
		"GIT_HTTP_LOW_SPEED_TIME="+gitHTTPLowSpeedTime,
		// Fail instead of prompting when no credentials are available
		"GIT_TERMINAL_PROMPT=0",
	)
	if b.creds != nil && b.creds.Password != "" {
		cmd.Env = append(
			cmd.Env,
			credentialHelperEnv(credentialHelperPath, b.url, *b.creds)...,
		)
	}
	if httpProxy := os.Getenv("http_proxy"); httpProxy != "" {
		cmd.Env = append(cmd.Env, fmt.Sprintf("http_proxy=%s", httpProxy))
	}
	if httpsProxy := os.Getenv("https_proxy"); httpsProxy != "" {
		cmd.Env = append(cmd.Env, fmt.Sprintf("https_proxy=%s", httpsProxy))
	}
	if noProxy := os.Getenv("no_proxy"); noProxy != "" {
		cmd.Env = append(cmd.Env, fmt.Sprintf("no_proxy=%s", noProxy))
	}
	return cmd
}

// credentialHelperEnv returns environment variables that make git get
// credentials from the program at helperPath, and no other helper. That
// program supplies creds only to the scheme, host and port of repoURL. It
// supplies nothing if repoURL does not parse.
func credentialHelperEnv(
	helperPath string,
	repoURL string,
	creds RepoCredentials,
) []string {
	var origin string
	if u, err := url.Parse(repoURL); err == nil && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	return []string{
		// An empty value clears helpers set in every git config file, so it
		// must come first
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1=credential.helper",
		"GIT_CONFIG_VALUE_1=" + helperPath,
		"GIT_CREDENTIAL_ORIGIN=" + origin,
		"GIT_USERNAME=" + creds.Username,
		"GIT_PASSWORD=" + creds.Password,
	}
}

func (b *baseRepo) Dir() string {
	return b.dir
}

func (b *baseRepo) HomeDir() string {
	return b.homeDir
}

// hasAnyRef returns true if at least one of the given fully qualified refs
// exists in the local repository.
//
// Equivalent to:
//
//	git show-ref --verify --quiet <ref>
func (b *baseRepo) hasAnyRef(ctx context.Context, refs ...string) (bool, error) {
	for _, ref := range refs {
		_, err := libExec.Exec(b.buildGitCommand(
			ctx, "show-ref", "--verify", "--quiet", ref,
		))
		if err == nil {
			return true, nil
		}
		var exitErr *libExec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode == 1 {
			continue
		}
		return false, fmt.Errorf("error checking ref %q: %w", ref, err)
	}
	return false, nil
}

// isShallow returns true if the repository is a shallow clone.
//
// Equivalent to:
//
//	git rev-parse --is-shallow-repository
func (b *baseRepo) isShallow(ctx context.Context) (bool, error) {
	res, err := libExec.Exec(b.buildGitCommand(
		ctx, "rev-parse", "--is-shallow-repository",
	))
	if err != nil {
		return false, fmt.Errorf(
			"error checking if repository is shallow: %w", err,
		)
	}
	return strings.TrimSpace(string(res)) == "true", nil
}

// shallowCommits returns the set of commit SHAs recorded in the repository's
// shallow file, or nil if the repository is not shallow.
//
// Equivalent to:
//
//	cat $(git rev-parse --git-path shallow)
func (b *baseRepo) shallowCommits(
	ctx context.Context,
) (map[string]struct{}, error) {
	res, err := libExec.Exec(b.buildGitCommand(
		ctx, "rev-parse", "--git-path", "shallow",
	))
	if err != nil {
		return nil, fmt.Errorf("error locating shallow file: %w", err)
	}
	shallowPath := strings.TrimSpace(string(res))
	if !filepath.IsAbs(shallowPath) {
		shallowPath = filepath.Join(b.dir, shallowPath)
	}
	// #nosec G304 -- Path is resolved by Git from the repository's own gitdir.
	data, err := os.ReadFile(filepath.Clean(shallowPath))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf(
			"error reading shallow file %q: %w", shallowPath, err,
		)
	}
	commits := make(map[string]struct{})
	for line := range strings.SplitSeq(string(data), "\n") {
		sha := strings.TrimSpace(line)
		if sha != "" {
			commits[sha] = struct{}{}
		}
	}
	return commits, nil
}

// missingCommits returns those of the specified commit IDs that do not exist
// as commit objects in the local repository. It does not trigger the lazy
// fetches a partial clone would otherwise make for missing objects.
//
// Equivalent to:
//
//	GIT_NO_LAZY_FETCH=1 git cat-file --batch-check="%(objectname) %(objecttype)"
func (b *baseRepo) missingCommits(
	ctx context.Context,
	commitIDs []string,
) ([]string, error) {
	if len(commitIDs) == 0 {
		return nil, nil
	}
	var stdin strings.Builder
	for _, id := range commitIDs {
		stdin.WriteString(id)
		stdin.WriteByte('\n')
	}
	cmd := b.buildGitCommand(
		ctx,
		"cat-file", "--batch-check=%(objectname) %(objecttype)",
	)
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
	cmd.Stdin = strings.NewReader(stdin.String())
	out, err := libExec.Exec(cmd)
	if err != nil {
		return nil, fmt.Errorf("error checking local commit presence: %w", err)
	}
	// git prints one line per ID: "<ID> <object type>" if the object exists, or
	// "<ID> missing" if it does not.
	var missing []string
	for line := range strings.Lines(string(out)) {
		id, objectType, _ := strings.Cut(strings.TrimSpace(line), " ")
		if objectType != "commit" {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// deepen deepens a shallow repository by the specified number of commits along
// the given remote refs or refspecs. Any remote-tracking branch that a
// configured fetch refspec covers is updated to the remote's current tip as
// well. It is a no-op if depth is 0 or the repository is not shallow.
func (b *baseRepo) deepen(
	ctx context.Context,
	depth uint,
	refs ...string,
) error {
	if depth == 0 {
		return nil
	}
	shallow, err := b.isShallow(ctx)
	if err != nil {
		return err
	}
	if !shallow {
		return nil
	}
	args := append(
		[]string{"fetch", "--deepen", fmt.Sprint(depth), "origin"},
		refs...,
	)
	if _, err = libExec.Exec(b.buildGitCommand(ctx, args...)); err != nil {
		return fmt.Errorf(
			"error deepening repo %q by %d commits: %w", b.url, depth, err,
		)
	}
	return nil
}

func (b *baseRepo) RemoteBranchExists(
	ctx context.Context,
	branch string,
) (bool, error) {
	_, err := libExec.Exec(b.buildGitCommand(
		ctx,
		"ls-remote",
		"--heads",
		"--exit-code", // Return 2 if not found
		b.url,
		"refs/heads/"+branch,
	))
	var exitErr *libExec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode == 2 {
		// Branch does not exist
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf(
			"error checking for existence of branch %q in remote repo %q: %w",
			branch,
			b.url,
			err,
		)
	}
	return true, nil
}

func (b *baseRepo) URL() string {
	return b.url
}

// trackBranches adds any fully qualified branch refs among the specified refs
// to the "origin" remote's configured fetch refspecs, unless a configured
// refspec already covers them. "refs/heads/*" stands for all branches. Git
// treats a remote-tracking branch as one only if a configured refspec covers
// it, so without this, a branch fetched with an explicit refspec could not be
// checked out by name, and later fetches would not update it.
//
// Equivalent to:
//
//	git remote set-branches --add origin <branch>...
func (b *baseRepo) trackBranches(ctx context.Context, refs []string) error {
	refspecs, err := b.fetchRefspecs(ctx)
	if err != nil {
		return err
	}
	var branches []string
	for _, ref := range refs {
		branch, ok := strings.CutPrefix(ref, branchRefPrefix)
		if ok && !isTracked(refspecs, branch) && !slices.Contains(branches, branch) {
			branches = append(branches, branch)
		}
	}
	if len(branches) == 0 {
		return nil
	}
	args := append([]string{"remote", "set-branches", "--add", "origin"}, branches...)
	if _, err = libExec.Exec(b.buildGitCommand(ctx, args...)); err != nil {
		return fmt.Errorf(
			"error tracking branches %v of repo %q: %w",
			branches, b.url, err,
		)
	}
	return nil
}

// fetchRefspecs returns the "origin" remote's configured fetch refspecs.
//
// Equivalent to:
//
//	git config --get-all remote.origin.fetch
func (b *baseRepo) fetchRefspecs(ctx context.Context) ([]string, error) {
	out, err := libExec.Exec(b.buildGitCommand(
		ctx,
		"config", "--get-all", "remote.origin.fetch",
	))
	if err != nil {
		var exitErr *libExec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode == 1 {
			// None are configured
			return nil, nil
		}
		return nil, fmt.Errorf(
			"error reading fetch refspecs of repo %q: %w", b.url, err,
		)
	}
	return strings.Fields(string(out)), nil
}

// isTracked returns true if any of the specified fetch refspecs stores the
// specified branch as the corresponding remote-tracking branch of the "origin"
// remote.
func isTracked(refspecs []string, branch string) bool {
	allBranches := branchRefPrefix + "*:" + remoteBranchRefPrefix + "*"
	thisBranch := branchRefPrefix + branch + ":" + remoteBranchRefPrefix + branch
	for _, refspec := range refspecs {
		switch strings.TrimPrefix(refspec, "+") {
		case allBranches, thisBranch:
			return true
		}
	}
	return false
}

// setUltimateTrust sets ultimate trust (level 6) on a GPG key so that
// signatures made by this key are considered fully trusted during verification.
func (b *baseRepo) setUltimateTrust(
	ctx context.Context,
	homeDir string,
	keyPath string,
) error {
	// Get the fingerprint of the key.
	cmd := b.buildCommand(
		ctx,
		"gpg",
		"--with-colons",
		"--fingerprint",
		"--import-options", "show-only",
		"--import",
		keyPath,
	)
	cmd.Dir = homeDir
	b.setCmdHome(cmd, homeDir)
	res, err := libExec.Exec(cmd)
	if err != nil {
		return fmt.Errorf("error getting fingerprint of gpg key: %w", err)
	}
	// Sample response:
	//
	// sec:u:2048:1:C984DEC578866F8A:1773322865:::u:::escarESCA::::::23::0:
	// fpr:::::::::27CDB28C1429C96E91CBAE09C984DEC578866F8A:
	// grp:::::::::2E518991B28783A8A4D06373B4FCBA74D53F397D:
	// uid:u::::1773322865::F2E723F89EE13F7007A48DDACDB395768100ABC3::Test User <test@example.com>::::::::::0:
	var fingerprint string
	for _, line := range strings.Split(string(res), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 10 && fields[0] == "fpr" {
			fingerprint = fields[9]
			break
		}
	}
	if fingerprint == "" {
		return fmt.Errorf("could not determine fingerprint of gpg key %q", keyPath)
	}
	// Import owner trust: level 6 = ultimate trust.
	cmd = b.buildCommand(ctx, "gpg", "--import-ownertrust")
	cmd.Dir = homeDir
	b.setCmdHome(cmd, homeDir)
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s:6:\n", fingerprint))
	if _, err = libExec.Exec(cmd); err != nil {
		return fmt.Errorf("error setting ultimate trust on gpg key: %w", err)
	}
	return nil
}

func (b *baseRepo) setCmdHome(cmd *exec.Cmd, homeDir string) {
	if cmd.Env == nil {
		cmd.Env = []string{fmt.Sprintf("HOME=%s", homeDir)}
	} else {
		cmd.Env = append(cmd.Env, fmt.Sprintf("HOME=%s", homeDir))
	}
}

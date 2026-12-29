package git

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	libExec "github.com/akuity/kargo/pkg/exec"
)

func TestSetupUser(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		// createRepoDir controls whether b.dir exists before calling
		// setupAuthor. When false, simulates a clone-in-progress where
		// the repo directory hasn't been created yet.
		createRepoDir bool
		author        *User
		assert        func(*testing.T, string, string, error)
	}{
		{
			name:          "nil author uses defaults",
			createRepoDir: true,
			author:        nil,
			assert: func(t *testing.T, homeDir, _ string, err error) {
				require.NoError(t, err)
				assertGitConfig(t, homeDir, "user.name", defaultUsername)
				assertGitConfig(t, homeDir, "user.email", defaultEmail)
			},
		},
		{
			name:          "custom name and email",
			createRepoDir: true,
			author: &User{
				Name:  "Test User",
				Email: "test@example.com",
			},
			assert: func(t *testing.T, homeDir, _ string, err error) {
				require.NoError(t, err)
				assertGitConfig(t, homeDir, "user.name", "Test User")
				assertGitConfig(t, homeDir, "user.email", "test@example.com")
			},
		},
		{
			// Regression: setupAuthor must use homeDir (not b.homeDir) so
			// that Commit() can set up per-commit author config in a
			// temporary home directory.
			name:          "config written to homeDir not repo homeDir",
			createRepoDir: true,
			author: &User{
				Name:  "Per-Commit Author",
				Email: "per-commit@example.com",
			},
			assert: func(t *testing.T, homeDir, repoHomeDir string, err error) {
				require.NoError(t, err)
				assertGitConfig(t, homeDir, "user.name", "Per-Commit Author")
				assertNoGitConfig(t, repoHomeDir)
			},
		},
		{
			// During clone, b.dir doesn't exist yet. cmd.Dir is overridden
			// to homeDir so the command can still execute.
			name:          "succeeds when repo dir does not exist",
			createRepoDir: false,
			author:        nil,
			assert: func(t *testing.T, homeDir, _ string, err error) {
				require.NoError(t, err)
				assertGitConfig(t, homeDir, "user.name", defaultUsername)
			},
		},
		{
			name:          "with signing key path",
			createRepoDir: true,
			author: &User{
				Name:           "Test User",
				Email:          "test@example.com",
				SigningKeyPath: "/nonexistent/key.asc",
			},
			assert: func(t *testing.T, homeDir, _ string, err error) {
				// git config succeeds but gpg --import fails because the
				// key file doesn't exist. This exercises the setCmdHome
				// calls in the signing path.
				require.ErrorContains(t, err, "error importing gpg key")
				assertGitConfig(t, homeDir, "commit.gpgsign", "true")
			},
		},
		{
			name:          "with inline signing key",
			createRepoDir: true,
			author: &User{
				Name:       "Test User",
				Email:      "test@example.com",
				SigningKey: "not-a-real-key",
			},
			assert: func(t *testing.T, homeDir, _ string, err error) {
				// The key file is written and git config succeeds but gpg
				// --import fails because the key content is invalid.
				require.ErrorContains(t, err, "error importing gpg key")
				assertGitConfig(t, homeDir, "commit.gpgsign", "true")
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			homeDir := t.TempDir()
			repoHomeDir := t.TempDir()

			repoDir := filepath.Join(t.TempDir(), "repo")
			if tc.createRepoDir {
				require.NoError(t, os.MkdirAll(repoDir, 0o700))
			}

			b := &baseRepo{
				dir:     repoDir,
				homeDir: repoHomeDir,
			}

			err := b.setupUser(t.Context(), homeDir, tc.author)
			tc.assert(t, homeDir, repoHomeDir, err)
		})
	}
}

func TestSetupDirs(t *testing.T) {
	t.Parallel()

	baseDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	b := &baseRepo{}
	require.NoError(t, b.setupDirs(t.Context(), baseDir))
	require.Equal(t, baseDir, filepath.Dir(b.homeDir))
	require.Equal(t, filepath.Join(b.homeDir, "repo"), b.dir)
	assertGitConfig(t, b.homeDir, "init.defaultBranch", "main")
	assertGitConfig(t, b.homeDir, "maintenance.auto", "false")
}

func TestDisableAutoMaintenance(t *testing.T) {
	t.Parallel()

	homeDir := t.TempDir()
	b := &baseRepo{homeDir: t.TempDir()}
	require.NoError(t, b.disableAutoMaintenance(t.Context(), homeDir))
	assertGitConfig(t, homeDir, "maintenance.auto", "false")
	assertNoGitConfig(t, b.homeDir)
}

func TestValidateRepoURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		repoURL string
		assert  func(*testing.T, error)
	}{
		{
			name:    "unparseable URL",
			repoURL: "https://user:secret@bad host/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "only HTTP(S) URLs are supported")
				require.NotContains(t, err.Error(), "secret")
			},
		},
		{
			name:    "SSH URL",
			repoURL: "ssh://git:secret@github.com/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "only HTTP(S) URLs are supported")
				require.ErrorContains(t, err, "ssh://git:xxxxx@github.com")
				require.NotContains(t, err.Error(), "secret")
			},
		},
		{
			name:    "SCP-style URL",
			repoURL: "git@github.com:example/repo.git",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "only HTTP(S) URLs are supported")
			},
		},
		{
			name:    "local path",
			repoURL: "/tmp/repo",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "only HTTP(S) URLs are supported")
			},
		},
		{
			name:    "HTTP URL",
			repoURL: "http://localhost:8080/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "HTTPS URL",
			repoURL: "HTTPS://github.com/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, validateRepoURL(testCase.repoURL))
		})
	}
}

func TestBuildGitCommandStallDetection(t *testing.T) {
	t.Parallel()

	b := &baseRepo{
		dir:     t.TempDir(),
		homeDir: t.TempDir(),
	}

	cmd := b.buildGitCommand(t.Context(), "status")
	require.Contains(t, cmd.Env, "GIT_HTTP_LOW_SPEED_LIMIT="+gitHTTPLowSpeedLimit)
	require.Contains(t, cmd.Env, "GIT_HTTP_LOW_SPEED_TIME="+gitHTTPLowSpeedTime)
}

func TestGitAbortsStalledTransfer(t *testing.T) {
	t.Parallel()

	// A server that accepts git's initial request (GET .../info/refs) and then
	// never sends a byte -- the same shape as a connection black-holed at the
	// network layer.
	blocked := make(chan struct{})
	testServer := httptest.NewServer(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			<-blocked
		}),
	)
	t.Cleanup(func() {
		close(blocked)
		testServer.Close()
	})

	b := &baseRepo{
		dir:     t.TempDir(),
		homeDir: t.TempDir(),
	}

	cmd := b.buildGitCommand(
		t.Context(),
		"clone",
		testServer.URL+"/repo.git",
		filepath.Join(t.TempDir(), "repo"),
	)
	// Shrink the stall window so the test proves the mechanism -- git aborting
	// a transfer that is moving no data -- without waiting out the full
	// production window.
	for i, v := range cmd.Env {
		if strings.HasPrefix(v, "GIT_HTTP_LOW_SPEED_TIME=") {
			cmd.Env[i] = "GIT_HTTP_LOW_SPEED_TIME=2"
		}
	}

	start := time.Now()
	_, err := libExec.Exec(cmd)
	elapsed := time.Since(start)

	// Without stall detection, the clone would block on the silent server
	// indefinitely. With it, git aborts once throughput has stayed below the
	// floor for the configured window.
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "too slow")
	require.Less(t, elapsed, 30*time.Second)
}

func TestBuildCommandCancellation(t *testing.T) {
	t.Parallel()

	b := &baseRepo{
		dir:     t.TempDir(),
		homeDir: t.TempDir(),
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	cmd := b.buildCommand(ctx, "sleep", "30")
	start := time.Now()
	_, err := libExec.Exec(cmd)
	elapsed := time.Since(start)

	require.Error(t, err)
	// The command must be terminated promptly once the context expires rather
	// than running to completion. The bound is generous to avoid flakes on
	// slow machines, but far below the command's 30-second natural duration.
	require.Less(t, elapsed, 10*time.Second)
}

func TestSetupAuth(t *testing.T) {
	const (
		testURLWithCreds    = "https://bob:secret@example.com/repo.git"
		testURLWithoutCreds = "https://example.com/repo.git"
	)
	testCreds := &RepoCredentials{
		Username: "user",
		Password: "pass",
	}
	testCases := []struct {
		name   string
		url    string
		creds  *RepoCredentials
		assert func(*testing.T, string, error)
	}{
		{
			name: "no credentials",
			url:  testURLWithCreds,
			assert: func(t *testing.T, url string, err error) {
				require.NoError(t, err)
				require.Equal(t, testURLWithCreds, url)
			},
		},
		{
			name:  "no password",
			url:   testURLWithCreds,
			creds: &RepoCredentials{Username: "user"},
			assert: func(t *testing.T, url string, err error) {
				require.NoError(t, err)
				require.Equal(t, testURLWithCreds, url)
			},
		},
		{
			name:  "no credentials in URL",
			url:   testURLWithoutCreds,
			creds: testCreds,
			assert: func(t *testing.T, url string, err error) {
				require.NoError(t, err)
				require.Equal(t, testURLWithoutCreds, url)
			},
		},
		{
			name:  "username in URL",
			url:   "https://bob@example.com/repo.git",
			creds: testCreds,
			assert: func(t *testing.T, url string, err error) {
				require.NoError(t, err)
				require.Equal(t, testURLWithoutCreds, url)
			},
		},
		{
			name:  "username and password in URL",
			url:   testURLWithCreds,
			creds: testCreds,
			assert: func(t *testing.T, url string, err error) {
				require.NoError(t, err)
				require.Equal(t, testURLWithoutCreds, url)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := &baseRepo{
				url:   testCase.url,
				creds: testCase.creds,
			}
			err := b.setupAuth()
			testCase.assert(t, b.url, err)
		})
	}
}

func TestBuildGitCommandCredentials(t *testing.T) {
	const testURL = "https://example.com/repo.git"
	testCases := []struct {
		name   string
		creds  *RepoCredentials
		assert func(*testing.T, []string)
	}{
		{
			name: "no credentials",
			assert: func(t *testing.T, env []string) {
				require.Contains(t, env, "GIT_TERMINAL_PROMPT=0")
				requireNoEnvKey(t, env, "GIT_CONFIG_COUNT")
				requireNoEnvKey(t, env, "GIT_ASKPASS")
			},
		},
		{
			name:  "username without password",
			creds: &RepoCredentials{Username: "u"},
			assert: func(t *testing.T, env []string) {
				require.Contains(t, env, "GIT_TERMINAL_PROMPT=0")
				requireNoEnvKey(t, env, "GIT_CONFIG_COUNT")
				requireNoEnvKey(t, env, "GIT_ASKPASS")
			},
		},
		{
			name: "username and password",
			creds: &RepoCredentials{
				Username: "u",
				Password: "p",
			},
			assert: func(t *testing.T, env []string) {
				require.Contains(t, env, "GIT_TERMINAL_PROMPT=0")
				require.Subset(
					t,
					env,
					credentialHelperEnv(
						credentialHelperPath,
						testURL,
						RepoCredentials{
							Username: "u",
							Password: "p",
						},
					),
				)
				requireNoEnvKey(t, env, "GIT_ASKPASS")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b := &baseRepo{
				url:     testURL,
				creds:   testCase.creds,
				dir:     t.TempDir(),
				homeDir: t.TempDir(),
			}
			cmd := b.buildGitCommand(t.Context(), "status")
			testCase.assert(t, cmd.Env)
		})
	}
}

func TestCredentialHelperEnv(t *testing.T) {
	testCreds := RepoCredentials{
		Username: "u",
		Password: "p",
	}
	testCases := []struct {
		name    string
		repoURL string
		assert  func(*testing.T, []string)
	}{
		{
			name:    "repository URL",
			repoURL: "https://example.com/org/repo.git",
			assert: func(t *testing.T, env []string) {
				require.Equal(
					t,
					[]string{
						"GIT_CONFIG_COUNT=2",
						"GIT_CONFIG_KEY_0=credential.helper",
						"GIT_CONFIG_VALUE_0=",
						"GIT_CONFIG_KEY_1=credential.helper",
						"GIT_CONFIG_VALUE_1=/h",
						"GIT_CREDENTIAL_ORIGIN=https://example.com",
						"GIT_USERNAME=u",
						"GIT_PASSWORD=p",
					},
					env,
				)
			},
		},
		{
			name:    "URL with userinfo and port",
			repoURL: "https://u:p@example.com:8443/repo.git",
			assert: func(t *testing.T, env []string) {
				require.Contains(
					t,
					env,
					"GIT_CREDENTIAL_ORIGIN=https://example.com:8443",
				)
			},
		},
		{
			name: "empty URL",
			assert: func(t *testing.T, env []string) {
				require.Contains(t, env, "GIT_CREDENTIAL_ORIGIN=")
			},
		},
		{
			name:    "unparseable URL",
			repoURL: "://bad",
			assert: func(t *testing.T, env []string) {
				require.Contains(t, env, "GIT_CREDENTIAL_ORIGIN=")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(
				t,
				credentialHelperEnv("/h", testCase.repoURL, testCreds),
			)
		})
	}
}

func TestGitHTTPAuthNeverSendsEmptyPassword(t *testing.T) {
	t.Parallel()

	const (
		testUsername = "test-user"
		testPassword = "test-pass"
	)

	helperPath := buildCredentialHelper(t)
	serverURL, received := newRecordingServer(
		t,
		testUsername+":"+testPassword,
	)

	b := &baseRepo{
		url: serverURL + "/repo.git",
		creds: &RepoCredentials{
			Username: testUsername,
			Password: testPassword,
		},
		dir:     t.TempDir(),
		homeDir: t.TempDir(),
	}
	require.NoError(t, b.setupAuth())

	cmd := b.buildGitCommand(t.Context(), "ls-remote", b.url)
	cmd.Env = append(
		cmd.Env,
		// When a key repeats in Env, the last value wins
		credentialHelperEnv(helperPath, b.url, *b.creds)...,
	)
	// Keep a credential helper in the system git config from answering
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
	// The server answers the authenticated request with a 404, so git fails.
	// Only the requests it made matter.
	_, _ = libExec.Exec(cmd)

	requests := received()
	require.NotContains(t, requests, testUsername+":")
	require.NotEmpty(t, requests)
	require.Equal(t, testUsername+":"+testPassword, requests[len(requests)-1])
}

func TestGitHTTPAuthSendsCredentialsOnlyToRepoOrigin(t *testing.T) {
	t.Parallel()

	const (
		testUsername = "test-user"
		testPassword = "test-pass"
		testCreds    = testUsername + ":" + testPassword
	)

	helperPath := buildCredentialHelper(t)

	testCases := []struct {
		name string
		// submoduleURL returns the submodule's URL, given the URLs of the
		// repository's server and of another server.
		submoduleURL func(repoServerURL, otherServerURL string) string
		assert       func(t *testing.T, repoServer, otherServer []string)
	}{
		{
			name: "submodule at the repository's origin",
			submoduleURL: func(repoServerURL, _ string) string {
				return repoServerURL + "/sub.git"
			},
			assert: func(t *testing.T, repoServer, _ []string) {
				require.NotEmpty(t, repoServer)
				require.Equal(t, testCreds, repoServer[len(repoServer)-1])
			},
		},
		{
			name: "submodule at another origin",
			submoduleURL: func(_, otherServerURL string) string {
				return otherServerURL + "/sub.git"
			},
			assert: func(t *testing.T, _, otherServer []string) {
				// Git must have reached the server for its absence of
				// credentials to mean anything
				require.NotEmpty(t, otherServer)
				for _, creds := range otherServer {
					require.Empty(t, creds)
				}
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			repoServerURL, repoServerReceived := newRecordingServer(t, testCreds)
			otherServerURL, otherServerReceived := newRecordingServer(t, testCreds)

			b := &baseRepo{
				url: repoServerURL + "/repo.git",
				creds: &RepoCredentials{
					Username: testUsername,
					Password: testPassword,
				},
				dir:     t.TempDir(),
				homeDir: t.TempDir(),
			}

			// Commit a reference to a submodule
			gitmodules := fmt.Sprintf(
				"[submodule \"sub\"]\n\tpath = sub\n\turl = %s\n",
				testCase.submoduleURL(repoServerURL, otherServerURL),
			)
			require.NoError(t, os.WriteFile(
				filepath.Join(b.dir, ".gitmodules"),
				[]byte(gitmodules),
				0o600,
			))
			for _, args := range [][]string{
				{"init"},
				{
					"update-index", "--add",
					"--cacheinfo", "160000," + strings.Repeat("1", 40) + ",sub",
				},
				{"add", ".gitmodules"},
				{
					"-c", "commit.gpgSign=false",
					"-c", "user.name=test",
					"-c", "user.email=test@example.com",
					"commit", "-m", "add submodule",
				},
			} {
				_, err := libExec.Exec(b.buildGitCommand(t.Context(), args...))
				require.NoError(t, err)
			}

			cmd := b.buildGitCommand(
				t.Context(),
				"submodule", "update", "--init", "--recursive",
			)
			cmd.Env = append(
				cmd.Env,
				// When a key repeats in Env, the last value wins
				credentialHelperEnv(helperPath, b.url, *b.creds)...,
			)
			// Keep a credential helper in the system git config from answering
			cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1")
			// Neither server serves a repository, so git fails. Only the
			// requests it made matter.
			_, _ = libExec.Exec(cmd)

			testCase.assert(t, repoServerReceived(), otherServerReceived())
		})
	}
}

func TestSetUltimateTrust(t *testing.T) {
	const (
		fingerprint = "27CDB28C1429C96E91CBAE09C984DEC578866F8A"
		fprOutput   = "echo 'sec:u:2048:1:C984DEC578866F8A:1773322865:::u:::escarESCA::::::23::0:'\n" +
			"echo 'fpr:::::::::" + fingerprint + ":'\n"
		recordTrust = "while IFS= read -r l; do echo \"$l\" >> \"$HOME/ownertrust\"; done\n"
	)
	testCases := []struct {
		name         string
		onFprint     string
		onOwnerTrust string
		assert       func(*testing.T, string, error)
	}{
		{
			name:     "error getting fingerprint",
			onFprint: "exit 2\n",
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "error getting fingerprint of gpg key")
			},
		},
		{
			name:     "no fingerprint in output",
			onFprint: "echo 'sec:u:2048:1:C984DEC578866F8A:1773322865:::u:::escarESCA::::::23::0:'\n",
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "could not determine fingerprint")
			},
		},
		{
			name:         "error importing owner trust",
			onFprint:     fprOutput,
			onOwnerTrust: "exit 2\n",
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "error setting ultimate trust")
			},
		},
		{
			name:         "imports ultimate trust into home dir",
			onFprint:     fprOutput,
			onOwnerTrust: recordTrust,
			assert: func(t *testing.T, homeDir string, err error) {
				require.NoError(t, err)
				trust, err := os.ReadFile(filepath.Join(homeDir, "ownertrust"))
				require.NoError(t, err)
				require.Equal(t, fingerprint+":6:\n", string(trust))
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			installFakeGPG(t, tc.onFprint, tc.onOwnerTrust)
			homeDir := t.TempDir()
			b := &baseRepo{homeDir: t.TempDir()}
			err := b.setUltimateTrust(t.Context(), homeDir, "/keys/signing-key.asc")
			tc.assert(t, homeDir, err)
		})
	}

	t.Run("setupUser trusts imported signing key", func(t *testing.T) {
		installFakeGPG(t, fprOutput, recordTrust)
		homeDir := t.TempDir()
		b := &baseRepo{dir: t.TempDir(), homeDir: t.TempDir()}
		err := b.setupUser(t.Context(), homeDir, &User{
			Name:       "Test User",
			Email:      "test@example.com",
			SigningKey: "fake-key",
		})
		require.NoError(t, err)
		assertGitConfig(t, homeDir, "commit.gpgsign", "true")
		assertGitConfig(t, homeDir, "tag.gpgsign", "true")
		trust, err := os.ReadFile(filepath.Join(homeDir, "ownertrust"))
		require.NoError(t, err)
		require.Equal(t, fingerprint+":6:\n", string(trust))
		_, err = os.Stat(filepath.Join(homeDir, "signing-key.asc"))
		require.True(t, os.IsNotExist(err), "signing key not removed")
	})
}

func TestReconcileGPGState(t *testing.T) {
	t.Run("no home dir", func(t *testing.T) {
		called := installFakeGPGConf(t)
		(&baseRepo{}).reconcileGPGState(t.Context())
		requireNoFile(t, called)
	})

	t.Run("no GnuPG home", func(t *testing.T) {
		called := installFakeGPGConf(t)
		(&baseRepo{homeDir: t.TempDir()}).reconcileGPGState(t.Context())
		requireNoFile(t, called)
	})

	t.Run("removes stale locks and sockets", func(t *testing.T) {
		called := installFakeGPGConf(t)
		// Short path: UNIX socket paths are limited to ~104 bytes on macOS.
		homeDir, err := os.MkdirTemp("", "gpg")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, os.RemoveAll(homeDir)) })
		gnupgDir := filepath.Join(homeDir, ".gnupg")
		require.NoError(t, os.MkdirAll(filepath.Join(gnupgDir, "public-keys.d"), 0o700))

		stale := []string{
			filepath.Join(gnupgDir, "pubring.kbx.lock"),
			filepath.Join(gnupgDir, "public-keys.d", "pubring.db.lock"),
			filepath.Join(gnupgDir, ".#lk0x00005581.host.42"),
		}
		kept := []string{
			filepath.Join(gnupgDir, "pubring.kbx"),
			filepath.Join(gnupgDir, "trustdb.gpg"),
			filepath.Join(gnupgDir, "public-keys.d", "pubring.db"),
		}
		for _, path := range append(stale, kept...) {
			require.NoError(t, os.WriteFile(path, nil, 0o600))
		}
		socket := filepath.Join(gnupgDir, "S.gpg-agent")
		l, err := net.Listen("unix", socket)
		require.NoError(t, err)
		unixListener, ok := l.(*net.UnixListener)
		require.True(t, ok)
		unixListener.SetUnlinkOnClose(false)
		require.NoError(t, l.Close())
		stale = append(stale, socket)

		(&baseRepo{homeDir: homeDir}).reconcileGPGState(t.Context())

		args, err := os.ReadFile(called)
		require.NoError(t, err)
		require.Equal(t, "--kill all\n", string(args))
		for _, path := range stale {
			requireNoFile(t, path)
		}
		for _, path := range kept {
			require.FileExists(t, path)
		}
	})
}

// installFakeGPG puts a fake gpg first on PATH. It runs onFprint for
// --fingerprint, onOwnerTrust for --import-ownertrust and exits 0 otherwise.
// Commands run with only HOME set, so the scripts must use shell builtins.
func installFakeGPG(t *testing.T, onFprint, onOwnerTrust string) {
	t.Helper()
	installFakeBin(t, "gpg", "case \"$*\" in\n"+
		"*--fingerprint*)\n"+onFprint+";;\n"+
		"*--import-ownertrust*)\n"+onOwnerTrust+";;\n"+
		"esac\n",
	)
}

// installFakeGPGConf puts a fake gpgconf first on PATH and returns the file
// it writes its arguments to.
func installFakeGPGConf(t *testing.T) string {
	t.Helper()
	called := filepath.Join(t.TempDir(), "gpgconf-args")
	installFakeBin(t, "gpgconf", "echo \"$*\" > '"+called+"'\n")
	return called
}

func installFakeBin(t *testing.T, name, body string) {
	t.Helper()
	binDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(binDir, name),
		[]byte("#!/bin/sh\n"+body),
		0o700,
	))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func requireNoFile(t *testing.T, path string) {
	t.Helper()
	_, err := os.Lstat(path)
	require.True(t, os.IsNotExist(err), "expected %s to be absent", path)
}

// assertGitConfig verifies that a git config key has the expected value in
// the .gitconfig within the given home directory.
func assertGitConfig(t *testing.T, homeDir, key, expected string) {
	t.Helper()
	configPath := filepath.Join(homeDir, ".gitconfig")
	out, err := libExec.Exec(
		exec.Command("git", "config", "--file", configPath, "--get", key),
	)
	require.NoError(t, err, "expected %s in %s", key, configPath)
	require.Equal(t, expected, strings.TrimSpace(string(out)), key)
}

// assertNoGitConfig verifies that no .gitconfig exists in the given directory.
func assertNoGitConfig(t *testing.T, homeDir string) {
	t.Helper()
	configPath := filepath.Join(homeDir, ".gitconfig")
	_, err := os.Stat(configPath)
	require.True(t,
		os.IsNotExist(err),
		"expected no .gitconfig in %s but found one", homeDir,
	)
}

// buildCredentialHelper builds the real credential helper program rather than
// a stand-in for it, and returns its path.
func buildCredentialHelper(t *testing.T) string {
	t.Helper()
	helperPath := filepath.Join(t.TempDir(), "credential-helper")
	out, err := exec.Command(
		"go", "build",
		// CI may run tests in a container where git won't read the checkout,
		// so skip stamping VCS info into the binary.
		"-buildvcs=false",
		"-o", helperPath,
		"github.com/akuity/kargo/cmd/credential-helper",
	).CombinedOutput()
	require.NoError(t, err, string(out))
	return helperPath
}

// newRecordingServer starts a server that records the Basic auth credentials
// on each request, as "username:password" ("" for none), and demands Basic
// auth until it gets the credentials given by accept. It answers that request
// with a 404. It returns the server's URL and a function returning the
// credentials received so far.
func newRecordingServer(
	t *testing.T,
	accept string,
) (string, func() []string) {
	t.Helper()
	var (
		mu       sync.Mutex
		received []string
	)
	testServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var creds string
			if username, password, ok := r.BasicAuth(); ok {
				creds = username + ":" + password
			}
			mu.Lock()
			received = append(received, creds)
			mu.Unlock()
			if creds != accept {
				w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}),
	)
	t.Cleanup(testServer.Close)
	return testServer.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(received)
	}
}

// requireNoEnvKey verifies that env sets no value for key.
func requireNoEnvKey(t *testing.T, env []string, key string) {
	t.Helper()
	for _, v := range env {
		require.False(t, strings.HasPrefix(v, key+"="), "%s is set", key)
	}
}

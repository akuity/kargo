package git

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateRepoURL(t *testing.T) {
	t.Parallel()

	const unsupported = "only HTTP(S) and SSH URLs are supported"
	requireUnsupported := func(t *testing.T, err error) {
		require.ErrorContains(t, err, unsupported)
	}
	testCases := []struct {
		name    string
		repoURL string
		assert  func(*testing.T, error)
	}{
		{
			name:    "unparseable URL",
			repoURL: "https://user:secret@bad host/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, unsupported)
				require.NotContains(t, err.Error(), "secret")
			},
		},
		{
			name:    "git URL",
			repoURL: "git://git:secret@github.com/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, unsupported)
				require.ErrorContains(t, err, "git://git:xxxxx@github.com")
				require.NotContains(t, err.Error(), "secret")
			},
		},
		{
			name:    "file URL",
			repoURL: "file:///tmp/repo",
			assert:  requireUnsupported,
		},
		{
			name:    "ext remote helper",
			repoURL: "ext::sh -c touch% /tmp/marker",
			assert:  requireUnsupported,
		},
		{
			name:    "fd remote helper",
			repoURL: "fd::17",
			assert:  requireUnsupported,
		},
		{
			name:    "file remote helper",
			repoURL: "file::/tmp/repo",
			assert:  requireUnsupported,
		},
		{
			name:    "https remote helper",
			repoURL: "https::example.com/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "ssh remote helper",
			repoURL: "ssh::example.com/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "remote helper with punctuation in its name",
			repoURL: "a.b+c-d::example/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "scheme not followed by ://",
			repoURL: "ssh:github.com://example/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "absolute path",
			repoURL: "/tmp/repo",
			assert:  requireUnsupported,
		},
		{
			name:    "relative path",
			repoURL: "work/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "relative path with ..",
			repoURL: "../../work/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "relative path with a colon after a slash",
			repoURL: "./x:y",
			assert:  requireUnsupported,
		},
		{
			name:    "SCP-style URL without a host",
			repoURL: ":example/repo.git",
			assert:  requireUnsupported,
		},
		{
			name:    "SCP-style URL beginning with -",
			repoURL: "--upload-pack=touch:example/repo.git",
			assert:  requireUnsupported,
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
		{
			name:    "SSH URL",
			repoURL: "ssh://git@github.com/example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "SCP-style URL",
			repoURL: "git@github.com:example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "SCP-style URL without a user",
			repoURL: "github.com:example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "SCP-style URL with an IPv6 host",
			repoURL: "git@[::1]:example/repo.git",
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "SCP-style URL with an IPv6 host and without a user",
			repoURL: "[::1]:example/repo.git",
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

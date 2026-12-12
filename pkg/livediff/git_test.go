package livediff

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/controller/git"
)

func TestQualifyRevision(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	remote := func(refs ...string) lsRemoteFunc {
		return func(
			context.Context,
			string,
			*git.ClientOptions,
			...string,
		) ([]git.RemoteRef, error) {
			out := make([]git.RemoteRef, len(refs))
			for i, r := range refs {
				out[i] = git.RemoteRef{Name: r, ID: sha}
			}
			return out, nil
		}
	}
	unreachable := func(
		context.Context,
		string,
		*git.ClientOptions,
		...string,
	) ([]git.RemoteRef, error) {
		return nil, errors.New("must not be called")
	}

	testCases := []struct {
		name     string
		revision string
		lsRemote lsRemoteFunc
		assert   func(*testing.T, string, error)
	}{
		{
			name:     "HEAD as it is",
			revision: "HEAD",
			lsRemote: unreachable,
			assert: func(t *testing.T, ref string, err error) {
				require.NoError(t, err)
				require.Equal(t, "HEAD", ref)
			},
		},
		{
			name:     "full commit ID as it is",
			revision: sha,
			lsRemote: unreachable,
			assert: func(t *testing.T, ref string, err error) {
				require.NoError(t, err)
				require.Equal(t, sha, ref)
			},
		},
		{
			name:     "qualified ref as it is",
			revision: "refs/tags/v1.0.0",
			lsRemote: unreachable,
			assert: func(t *testing.T, ref string, err error) {
				require.NoError(t, err)
				require.Equal(t, "refs/tags/v1.0.0", ref)
			},
		},
		{
			name:     "branch name",
			revision: "main",
			lsRemote: remote("refs/tags/main", "refs/heads/main"),
			assert: func(t *testing.T, ref string, err error) {
				require.NoError(t, err)
				require.Equal(t, "refs/heads/main", ref)
			},
		},
		{
			name:     "tag name",
			revision: "v1.0.0",
			lsRemote: remote("refs/tags/v1.0.0"),
			assert: func(t *testing.T, ref string, err error) {
				require.NoError(t, err)
				require.Equal(t, "refs/tags/v1.0.0", ref)
			},
		},
		{
			name:     "unknown name",
			revision: "nope",
			lsRemote: remote(),
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "is not a branch or tag")
			},
		},
		{
			name:     "ls-remote fails",
			revision: "main",
			lsRemote: func(
				context.Context,
				string,
				*git.ClientOptions,
				...string,
			) ([]git.RemoteRef, error) {
				return nil, errors.New("boom")
			},
			assert: func(t *testing.T, _ string, err error) {
				require.ErrorContains(t, err, "boom")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ref, err := qualifyRevision(
				context.Background(),
				testCase.lsRemote,
				"https://git.example.com/repo.git",
				nil,
				testCase.revision,
			)
			testCase.assert(t, ref, err)
		})
	}
}

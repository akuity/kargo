package builtin

import (
	"testing"

	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	argocdapi "github.com/akuity/kargo/pkg/controller/argocd/api/v1alpha1"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_argoCDUpdater_getDesiredRevisions(t *testing.T) {
	testCases := []struct {
		name string
		app  *argocdapi.Application
		want []string
	}{
		{
			name: "no application",
			want: nil,
		},
		{
			name: "no sources",
			app:  &argocdapi.Application{},
			want: nil,
		},
		{
			name: "multisource",
			app: &argocdapi.Application{
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							// This has no repoURL. This probably cannot actually happen, but
							// our logic says we'll have an empty string (no desired revision)
							// in this case.
						},
						{
							// This has a matching artifact in the Freight, but no update
							// that specifies the desired revision.
							//
							// Before v1.1, we would have inferred the desired revision from
							// the Freight.
							//
							// Beginning with v1.1, we make no attempt to infer the desired
							// revision when it is not explicitly specified.
							//
							// This case is here purely as validation of the updated behavior.
							RepoURL: "https://example.com",
							Chart:   "fake-chart",
						},
						{
							// This has an update that directly specifies the desired
							// revision.
							RepoURL: "https://example.com",
							Chart:   "another-fake-chart",
						},
						{
							// This has a matching artifact in the Freight, but no update
							// that specifies the desired revision.
							//
							// Before v1.1, we would have inferred the desired revision from
							// the Freight.
							//
							// Beginning with v1.1, we make no attempt to infer the desired
							// revision when it is not explicitly specified.
							//
							// This case is here purely as validation of the updated behavior.
							RepoURL: "https://github.com/universe/42",
						},
						{
							// This has an update that directly specifies the desired
							// revision.
							RepoURL: "https://github.com/another-universe/42",
						},
					},
				},
			},
			want: []string{"", "", "another-fake-version", "", "another-fake-commit"},
		},
	}

	runner := &argocdUpdater{}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			revisions := runner.getDesiredRevisions(
				&stepconfig.ArgoCDAppUpdate{
					Sources: []stepconfig.ArgoCDAppSourceUpdate{
						{
							RepoURL:         "https://example.com",
							Chart:           "another-fake-chart",
							DesiredRevision: "another-fake-version",
						},
						{
							RepoURL:         "https://github.com/another-universe/42",
							DesiredRevision: "another-fake-commit",
						},
					},
				},
				testCase.app,
			)
			require.Equal(t, testCase.want, revisions)
		})
	}
}

func Test_argoCDUpdater_getSyncRevisions(t *testing.T) {
	freight := &kargoapi.FreightCollection{
		Freight: map[string]kargoapi.FreightReference{
			"fake-warehouse": {
				Commits: []kargoapi.GitCommit{{
					RepoURL: "https://github.com/example/repo.git",
					ID:      "fake-commit",
					Tag:     "v1.0.0",
				}},
			},
		},
	}
	testCases := []struct {
		name   string
		source argocdapi.ApplicationSource
		update stepconfig.ArgoCDAppSourceUpdate
		want   []string
	}{
		{
			name:   "tag of a Freight commit",
			source: argocdapi.ApplicationSource{RepoURL: "https://github.com/example/repo"},
			update: stepconfig.ArgoCDAppSourceUpdate{
				RepoURL:         "https://github.com/example/repo",
				DesiredRevision: "v1.0.0",
			},
			want: []string{"fake-commit"},
		},
		{
			name:   "tag of a commit in another repo",
			source: argocdapi.ApplicationSource{RepoURL: "https://github.com/example/other"},
			update: stepconfig.ArgoCDAppSourceUpdate{
				RepoURL:         "https://github.com/example/other",
				DesiredRevision: "v1.0.0",
			},
			want: []string{"v1.0.0"},
		},
		{
			name: "chart version",
			source: argocdapi.ApplicationSource{
				RepoURL: "https://github.com/example/repo.git",
				Chart:   "fake-chart",
			},
			update: stepconfig.ArgoCDAppSourceUpdate{
				RepoURL:         "https://github.com/example/repo.git",
				Chart:           "fake-chart",
				DesiredRevision: "v1.0.0",
			},
			want: []string{"v1.0.0"},
		},
		{
			name:   "commit ID",
			source: argocdapi.ApplicationSource{RepoURL: "https://github.com/example/repo.git"},
			update: stepconfig.ArgoCDAppSourceUpdate{
				RepoURL:         "https://github.com/example/repo.git",
				DesiredRevision: "fake-commit",
			},
			want: []string{"fake-commit"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			app := &argocdapi.Application{
				Spec: argocdapi.ApplicationSpec{Source: &testCase.source},
			}
			update := &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{testCase.update},
			}
			require.Equal(
				t,
				testCase.want,
				(&argocdUpdater{}).getSyncRevisions(freight, update, app),
			)
		})
	}
}

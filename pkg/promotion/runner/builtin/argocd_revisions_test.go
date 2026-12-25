package builtin

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	argocdapi "github.com/akuity/kargo/pkg/controller/argocd/api/v1alpha1"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

func Test_argoCDUpdater_getDesiredRevisions(t *testing.T) {
	defaultUpdate := &stepconfig.ArgoCDAppUpdate{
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
	}

	testCases := []struct {
		name           string
		update         *stepconfig.ArgoCDAppUpdate
		app            *argocdapi.Application
		want           []string
		expectedErrMsg string
	}{
		{
			name:   "no application",
			update: defaultUpdate,
			want:   nil,
		},
		{
			name:   "no sources",
			update: defaultUpdate,
			app:    &argocdapi.Application{},
			want:   nil,
		},
		{
			name:   "multisource",
			update: defaultUpdate,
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
		{
			name: "multisource sharing repoURL disambiguated by name",
			update: &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{
					{
						Name:            "chart",
						RepoURL:         "https://github.com/example/monorepo",
						DesiredRevision: "v1.2.3",
					},
					{
						Name:            "values",
						DesiredRevision: "abc1234",
					},
				},
			},
			app: &argocdapi.Application{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "my-app",
					Namespace: "argocd",
				},
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							Name:    "chart",
							RepoURL: "https://github.com/example/monorepo.git",
						},
						{
							Name:    "values",
							RepoURL: "https://github.com/example/monorepo.git",
						},
					},
				},
			},
			want: []string{"v1.2.3", "abc1234"},
		},
		{
			name: "helm chart source matched by name only",
			update: &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{
					{
						Name:            "helm-chart",
						DesiredRevision: "2.0.0",
					},
				},
			},
			app: &argocdapi.Application{
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							Name:    "helm-chart",
							RepoURL: "https://charts.example.com",
							Chart:   "my-chart",
						},
					},
				},
			},
			want: []string{"2.0.0"},
		},
		{
			name: "overlapping source updates preserve first non-empty desired revision",
			update: &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{
					{
						RepoURL:         "https://github.com/example/repo",
						DesiredRevision: "first-rev",
					},
					{
						RepoURL:         "https://github.com/example/repo",
						DesiredRevision: "second-rev",
					},
				},
			},
			app: &argocdapi.Application{
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							RepoURL: "https://github.com/example/repo.git",
						},
					},
				},
			},
			want: []string{"first-rev"},
		},
		{
			name: "error when no source matches",
			update: &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{
					{
						Name:            "missing",
						DesiredRevision: "v1.0.0",
					},
				},
			},
			app: &argocdapi.Application{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "my-app",
					Namespace: "argocd",
				},
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							Name:    "other",
							RepoURL: "https://github.com/example/repo",
						},
					},
				},
			},
			expectedErrMsg: `no source of Argo CD Application "my-app" in namespace "argocd" matched update for source with name "missing"`,
		},
		{
			name: "error when multiple sources match ambiguously",
			update: &stepconfig.ArgoCDAppUpdate{
				Sources: []stepconfig.ArgoCDAppSourceUpdate{
					{
						RepoURL:         "https://github.com/example/monorepo",
						DesiredRevision: "v1.0.0",
					},
				},
			},
			app: &argocdapi.Application{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "my-app",
					Namespace: "argocd",
				},
				Spec: argocdapi.ApplicationSpec{
					Sources: []argocdapi.ApplicationSource{
						{
							RepoURL: "https://github.com/example/monorepo.git",
						},
						{
							RepoURL: "https://github.com/example/monorepo.git",
						},
					},
				},
			},
			expectedErrMsg: `multiple sources of Argo CD Application "my-app" in namespace "argocd" matched update for source with repoURL https://github.com/example/monorepo; specify source 'name' to disambiguate`,
		},
	}

	runner := &argocdUpdater{}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			revisions, err := runner.getDesiredRevisions(
				testCase.update,
				testCase.app,
			)
			if testCase.expectedErrMsg != "" {
				require.ErrorContains(t, err, testCase.expectedErrMsg)
				return
			}
			require.NoError(t, err)
			require.Equal(t, testCase.want, revisions)
		})
	}
}

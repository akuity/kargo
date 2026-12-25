package builtin

import (
	"fmt"
	"strings"

	argocd "github.com/akuity/kargo/pkg/controller/argocd/api/v1alpha1"
	"github.com/akuity/kargo/pkg/urls"
	"github.com/akuity/kargo/pkg/x/promotion/stepconfig"
)

// getDesiredRevisions returns the desired revisions for all sources of the given
// Application. For a single-source Application, the returned slice will have
// precisely one value. For a multi-source Application, the returned slice will
// have the same length as and will be indexed identically to the Application's
// Sources slice. For any source whose desired revision cannot be determined,
// the slice will contain an empty string at the corresponding index.
//
// Each configured source update must match exactly one source of the
// Application; if an update matches zero or multiple sources, an error is
// returned. If multiple source updates match the same source, the first
// non-empty desired revision takes precedence.
func (a *argocdUpdater) getDesiredRevisions(
	update *stepconfig.ArgoCDAppUpdate,
	app *argocd.Application,
) ([]string, error) {
	if app == nil {
		return nil, nil
	}
	sources := app.Spec.Sources
	if len(sources) == 0 && app.Spec.Source != nil {
		sources = []argocd.ApplicationSource{*app.Spec.Source}
	}
	if len(sources) == 0 {
		return nil, nil
	}
	revisions := make([]string, len(sources))
	for i := range update.Sources {
		sourceUpdate := &update.Sources[i]
		matchIdx, err := findMatchingSourceIndex(sourceUpdate, sources, app)
		if err != nil {
			return nil, err
		}
		if sourceUpdate.DesiredRevision != "" && revisions[matchIdx] == "" {
			revisions[matchIdx] = sourceUpdate.DesiredRevision
		}
	}
	return revisions, nil
}

// findMatchingSourceIndex returns the unique index in sources that matches
// sourceUpdate, or an error if zero or multiple sources match.
func findMatchingSourceIndex(
	sourceUpdate *stepconfig.ArgoCDAppSourceUpdate,
	sources []argocd.ApplicationSource,
	app *argocd.Application,
) (int, error) {
	matchIdx := -1
	for j, src := range sources {
		if !sourceMatchesUpdate(sourceUpdate, src) {
			continue
		}
		if matchIdx != -1 {
			return -1, fmt.Errorf(
				"multiple sources of Argo CD Application %q in namespace %q matched update "+
					"for source with %s; specify source 'name' to disambiguate",
				app.Name, app.Namespace, describeSourceUpdate(sourceUpdate),
			)
		}
		matchIdx = j
	}
	if matchIdx == -1 {
		return -1, fmt.Errorf(
			"no source of Argo CD Application %q in namespace %q matched update "+
				"for source with %s",
			app.Name, app.Namespace, describeSourceUpdate(sourceUpdate),
		)
	}
	return matchIdx, nil
}

// sourceMatchesUpdate returns true if the given ArgoCDAppSourceUpdate targets
// the given ApplicationSource.
func sourceMatchesUpdate(
	update *stepconfig.ArgoCDAppSourceUpdate,
	source argocd.ApplicationSource,
) bool {
	if update.Name == "" && update.RepoURL == "" {
		return false
	}
	if update.Name != "" && source.Name != update.Name {
		return false
	}
	if update.Chart != "" {
		if source.Chart != update.Chart {
			return false
		}
		if update.RepoURL != "" && source.RepoURL != update.RepoURL {
			return false
		}
		return true
	}
	if update.RepoURL != "" {
		if source.Chart != "" {
			return false
		}
		if urls.NormalizeGit(source.RepoURL) != urls.NormalizeGit(update.RepoURL) {
			return false
		}
	}
	return true
}

func describeSourceUpdate(update *stepconfig.ArgoCDAppSourceUpdate) string {
	var parts []string
	if update.Name != "" {
		parts = append(parts, fmt.Sprintf("name %q", update.Name))
	}
	if update.RepoURL != "" {
		parts = append(parts, fmt.Sprintf("repoURL %s", update.RepoURL))
	}
	if update.Chart != "" {
		parts = append(parts, fmt.Sprintf("chart %q", update.Chart))
	}
	return strings.Join(parts, " and ")
}

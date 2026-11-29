package builtin

import (
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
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
func (a *argocdUpdater) getDesiredRevisions(
	update *stepconfig.ArgoCDAppUpdate,
	app *argocd.Application,
) []string {
	if app == nil {
		return nil
	}
	sources := app.Spec.Sources
	if len(sources) == 0 && app.Spec.Source != nil {
		sources = []argocd.ApplicationSource{*app.Spec.Source}
	}
	if len(sources) == 0 {
		return nil
	}
	revisions := make([]string, len(sources))
	for i, src := range sources {
		sourceUpdate := a.findSourceUpdate(update, src)
		// If there is a source update that targets this source, it might be
		// specific about a previous step whose output should be used as the desired
		// revision.
		if sourceUpdate != nil {
			revisions[i] = sourceUpdate.DesiredRevision
		}
	}
	return revisions
}

// findSourceUpdate finds and returns the ArgoCDSourceUpdate that targets the
// given source. If no such update exists, it returns nil.
func (a *argocdUpdater) findSourceUpdate(
	update *stepconfig.ArgoCDAppUpdate,
	src argocd.ApplicationSource,
) *stepconfig.ArgoCDAppSourceUpdate {
	for i := range update.Sources {
		sourceUpdate := &update.Sources[i]
		if sourceUpdate.RepoURL == src.RepoURL && sourceUpdate.Chart == src.Chart {
			return sourceUpdate
		}
	}
	return nil
}

// getSyncRevisions returns the same revisions as getDesiredRevisions, except
// that a revision naming the tag of a Git commit in the given Freight is
// replaced with that commit's ID, since Argo CD reports synced revisions of Git
// sources as commit IDs.
func (a *argocdUpdater) getSyncRevisions(
	freight *kargoapi.FreightCollection,
	update *stepconfig.ArgoCDAppUpdate,
	app *argocd.Application,
) []string {
	revisions := a.getDesiredRevisions(update, app)
	if len(revisions) == 0 {
		return revisions
	}
	sources := app.Spec.Sources
	if len(sources) == 0 && app.Spec.Source != nil {
		sources = []argocd.ApplicationSource{*app.Spec.Source}
	}
	for i, src := range sources {
		if revisions[i] == "" || src.Chart != "" {
			continue
		}
		repoURL := urls.NormalizeGit(src.RepoURL)
		tag := revisions[i]
		for _, ref := range freight.References() {
			for _, commit := range ref.Commits {
				if commit.Tag == tag && commit.ID != "" &&
					urls.NormalizeGit(commit.RepoURL) == repoURL {
					revisions[i] = commit.ID
				}
			}
		}
	}
	return revisions
}

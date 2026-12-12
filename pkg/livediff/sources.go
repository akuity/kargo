package livediff

import (
	"errors"
	"fmt"
	"net/url"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// renderingSourceFields are the fields of an Argo CD Application source that
// make Argo CD render manifests (rather than read them as they are), which is
// not supported.
var renderingSourceFields = []string{"helm", "kustomize", "plugin"}

// gitSources returns the Git directory sources of the Application, each with
// the revision whose content is the desired state.
func gitSources(app *unstructured.Unstructured, desiredRevisions []string) ([]SourceRef, error) {
	rawSources, err := appSources(app)
	if err != nil {
		return nil, err
	}
	multiSource := len(rawSources) > 1

	srcs := make([]map[string]any, len(rawSources))
	for i, raw := range rawSources {
		src, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("source %d of the Argo CD Application is malformed", i)
		}
		srcs[i] = src
	}

	syncRevisions, err := syncRevisions(app, multiSource)
	if err != nil {
		return nil, err
	}
	promoted, err := bindDesiredRevisions(app, srcs, desiredRevisions, syncRevisions)
	if err != nil {
		return nil, err
	}

	var sources []SourceRef
	for i, src := range srcs {
		f := sourceFields{src: src, index: i}
		repoURL := f.string("repoURL")
		// Checked before the URL is used anywhere, including in errors
		if hasCredentials(repoURL) {
			return nil, fmt.Errorf(
				"the repository URL of source %d contains credentials, which is not supported", i,
			)
		}
		if chart := f.string("chart"); chart != "" {
			return nil, fmt.Errorf(
				"source %q is a Helm chart; only Git directory sources are supported",
				repoURL,
			)
		}
		path := f.string("path")
		if path == "" {
			// A source without a path (e.g. one that only provides Helm values
			// files to another source) contributes no manifests of its own.
			continue
		}
		if err = f.checkPlainDirectory(repoURL); err != nil {
			return nil, err
		}
		targetRevision := f.string("targetRevision")
		if f.err != nil {
			return nil, f.err
		}

		ref := SourceRef{RepoURL: repoURL, Path: path}
		switch {
		case i < len(promoted) && promoted[i] != "":
			ref.Revision, ref.Promoted = promoted[i], true
		case i < len(syncRevisions) && syncRevisions[i] != "":
			ref.Revision = syncRevisions[i]
		case targetRevision != "":
			ref.Revision = targetRevision
		default:
			ref.Revision = headRef
		}
		sources = append(sources, ref)
	}
	if len(sources) == 0 {
		return nil, errors.New("the Argo CD Application has no Git directory sources")
	}
	return sources, nil
}

// appSources returns the sources of the Application. As with Argo CD (and the
// argocd-update step, which records the promoted revisions), spec.sources
// takes precedence over spec.source when it is not empty.
func appSources(app *unstructured.Unstructured) ([]any, error) {
	srcs, _, err := unstructured.NestedSlice(app.Object, "spec", "sources")
	if err != nil {
		return nil, fmt.Errorf("the Argo CD Application's spec.sources is malformed: %w", err)
	}
	if len(srcs) > 0 {
		return srcs, nil
	}
	src, found, err := unstructured.NestedMap(app.Object, "spec", "source")
	if err != nil {
		return nil, fmt.Errorf("the Argo CD Application's spec.source is malformed: %w", err)
	}
	if !found {
		return nil, errors.New("the Argo CD Application has no sources")
	}
	return []any{src}, nil
}

// syncRevisions returns the revisions the Application last synced to, one per
// source. Argo CD records a single-source Application's revision in
// status.sync.revision, and a multi-source Application's in
// status.sync.revisions.
func syncRevisions(app *unstructured.Unstructured, multiSource bool) ([]string, error) {
	if multiSource {
		revs, _, err := unstructured.NestedStringSlice(app.Object, "status", "sync", "revisions")
		if err != nil {
			return nil, fmt.Errorf(
				"the Argo CD Application's status.sync.revisions is malformed: %w", err,
			)
		}
		return revs, nil
	}
	rev, err := nestedString(app.Object, "status", "sync", "revision")
	if err != nil || rev == "" {
		return nil, err
	}
	return []string{rev}, nil
}

// bindDesiredRevisions returns the promoted revisions, indexed like the
// Application's current sources.
//
// The argocd-update step records one revision per source, in the order the
// sources had when the Promotion ran. If the sources have been reordered (or
// some added or removed) since, the revisions must not be applied to the
// current sources by position. They are bound to their sources by identity
// instead, through the entry in Argo CD's sync history that deployed them,
// which records the sources it deployed alongside their revisions.
func bindDesiredRevisions(
	app *unstructured.Unstructured,
	srcs []map[string]any,
	desired []string,
	syncRevs []string,
) ([]string, error) {
	if !slices.ContainsFunc(desired, func(r string) bool { return r != "" }) {
		return nil, nil
	}
	if len(srcs) <= 1 {
		return desired, nil
	}
	// If the Application is still synced to the promoted revisions, in the
	// current order of its sources, the order is that of the Promotion.
	if len(desired) == len(srcs) && revisionsMatch(desired, syncRevs) {
		return desired, nil
	}

	history, _, err := unstructured.NestedSlice(app.Object, "status", "history")
	if err != nil {
		return nil, fmt.Errorf("the Argo CD Application's status.history is malformed: %w", err)
	}
	for i := len(history) - 1; i >= 0; i-- {
		entry, ok := history[i].(map[string]any)
		if !ok {
			continue
		}
		revs, _, _ := unstructured.NestedStringSlice(entry, "revisions")
		entrySrcs, _, _ := unstructured.NestedSlice(entry, "sources")
		if len(revs) != len(desired) || len(entrySrcs) != len(desired) ||
			!revisionsMatch(desired, revs) {
			continue
		}
		byIdentity := make(map[string]string, len(desired))
		for j, raw := range entrySrcs {
			if src, ok := raw.(map[string]any); ok && desired[j] != "" {
				byIdentity[sourceIdentity(src)] = desired[j]
			}
		}
		bound := make([]string, len(srcs))
		for j, src := range srcs {
			bound[j] = byIdentity[sourceIdentity(src)]
		}
		return bound, nil
	}
	return nil, errors.New(
		"the revisions the last Promotion recorded cannot be matched to the Argo CD " +
			"Application's current sources: its sources changed since, and its sync " +
			"history no longer shows which source each revision belongs to",
	)
}

// revisionsMatch returns true if every revision in desired that is not empty
// is the revision at the same index in actual.
func revisionsMatch(desired, actual []string) bool {
	for i, rev := range desired {
		if rev != "" && (i >= len(actual) || actual[i] != rev) {
			return false
		}
	}
	return true
}

// sourceIdentity identifies an Argo CD Application source independently of
// its position among the Application's sources and of its revision.
func sourceIdentity(src map[string]any) string {
	repoURL, _, _ := unstructured.NestedString(src, "repoURL")
	path, _, _ := unstructured.NestedString(src, "path")
	chart, _, _ := unstructured.NestedString(src, "chart")
	return repoURL + "\x00" + path + "\x00" + chart
}

// hasCredentials returns true if repoURL is an HTTP(S) URL with user
// information, e.g. https://user:token@example.com/repo.git.
func hasCredentials(repoURL string) bool {
	u, err := url.Parse(repoURL)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.User != nil
}

// sourceFields reads fields of an Argo CD Application source, remembering the
// first field that is malformed.
type sourceFields struct {
	src   map[string]any
	index int
	err   error
}

func (f *sourceFields) string(field string) string {
	s, _, err := unstructured.NestedString(f.src, field)
	if err != nil && f.err == nil {
		f.err = fmt.Errorf(
			"field %q of source %d of the Argo CD Application is malformed: %w",
			field, f.index, err,
		)
	}
	return s
}

// checkPlainDirectory returns an error if the source makes Argo CD render
// manifests, or select files from its directory in ways other than the
// default (only the files directly within it). The comparison would otherwise
// be made with a different set of manifests than Argo CD applies.
func (f *sourceFields) checkPlainDirectory(repoURL string) error {
	for _, field := range renderingSourceFields {
		if v, ok := f.src[field]; ok && !isEmptyValue(v) {
			return fmt.Errorf(
				"source %q sets %s; only plain (rendered) manifests are supported",
				repoURL, field,
			)
		}
	}
	dir, _, err := unstructured.NestedMap(f.src, "directory")
	if err != nil {
		return fmt.Errorf(
			"field \"directory\" of source %d of the Argo CD Application is malformed: %w",
			f.index, err,
		)
	}
	recurse, _, _ := unstructured.NestedBool(dir, "recurse")
	include, _, _ := unstructured.NestedString(dir, "include")
	exclude, _, _ := unstructured.NestedString(dir, "exclude")
	jsonnet := dir["jsonnet"]
	if recurse || include != "" || exclude != "" || !isEmptyValue(jsonnet) {
		return fmt.Errorf(
			"source %q sets directory options (recurse, include, exclude or jsonnet), "+
				"which are not supported",
			repoURL,
		)
	}
	return nil
}

// isEmptyValue returns true if v holds no setting: it is nil, false, zero, an
// empty string, or a map or list holding only empty values. Argo CD and its
// clients sometimes write empty defaults, e.g. "jsonnet: {tlas: []}".
func isEmptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case string:
		return t == ""
	case int64:
		return t == 0
	case float64:
		return t == 0
	case map[string]any:
		for _, e := range t {
			if !isEmptyValue(e) {
				return false
			}
		}
		return true
	case []any:
		for _, e := range t {
			if !isEmptyValue(e) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

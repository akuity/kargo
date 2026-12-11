// Package livediff compares the desired state of the resources an Argo CD
// Application manages, as found in Git at the revision Kargo promoted, with
// the live state of those resources in the cluster.
package livediff

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
)

const (
	// inClusterServer is the server URL Argo CD uses for the cluster it runs
	// in.
	inClusterServer = "https://kubernetes.default.svc"
	// inClusterName is the name Argo CD uses for the cluster it runs in.
	inClusterName = "in-cluster"
)

var applicationGVK = schema.GroupVersionKind{
	Group:   "argoproj.io",
	Version: "v1alpha1",
	Kind:    "Application",
}

// ApplicationDiff is the result of comparing the desired state of the
// resources an Argo CD Application manages with their live state.
type ApplicationDiff struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Sources describes the sources the desired state was read from.
	Sources []SourceRef `json:"sources,omitempty"`
	// Error, if not empty, explains why the comparison could not be made, or
	// could only be partly made.
	Error     string         `json:"error,omitempty"`
	Resources []ResourceDiff `json:"resources"`
} // @name LiveDiffApplication

// SourceRef identifies where in Git the desired state was read from.
type SourceRef struct {
	RepoURL  string `json:"repoURL"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
} // @name LiveDiffSource

// Request describes an Argo CD Application to compare.
type Request struct {
	// Stage is the Stage on whose behalf the comparison is made. The
	// Application must authorize it.
	Stage types.NamespacedName
	// Application identifies the Argo CD Application.
	Application types.NamespacedName
	// DesiredRevisions are the revisions, one per source of the Application,
	// that Kargo promoted. Where one is missing, the revision the Application
	// last synced to is used.
	DesiredRevisions []string
}

// Differ compares the desired and live state of Argo CD Applications.
type Differ interface {
	// Diff compares the desired state of the resources the Application
	// manages with their live state. Problems with the Application (as opposed
	// to problems reaching the cluster) are reported in the result's Error
	// field rather than as an error.
	Diff(ctx context.Context, req Request) (ApplicationDiff, error)
}

// Checkout checks out revision of the Git repository at repoURL and returns
// the directory it was checked out to, along with a function that removes it.
type Checkout func(
	ctx context.Context,
	project string,
	repoURL string,
	revision string,
) (dir string, cleanup func(), err error)

type differ struct {
	// argocdClient reads Argo CD Applications.
	argocdClient client.Client
	// liveClient reads live resources from the cluster Applications deploy
	// to.
	liveClient client.Client
	checkout   Checkout
}

// NewDiffer returns a Differ that reads Applications with argocdClient, live
// resources with liveClient, and desired state with checkout.
//
// Only Applications whose destination is the cluster liveClient reaches
// (Argo CD's "in-cluster") are supported.
func NewDiffer(
	argocdClient client.Client,
	liveClient client.Client,
	checkout Checkout,
) Differ {
	return &differ{
		argocdClient: argocdClient,
		liveClient:   liveClient,
		checkout:     checkout,
	}
}

func (d *differ) Diff(ctx context.Context, req Request) (ApplicationDiff, error) {
	res := ApplicationDiff{
		Name:      req.Application.Name,
		Namespace: req.Application.Namespace,
		Resources: []ResourceDiff{},
	}

	app := &unstructured.Unstructured{}
	app.SetGroupVersionKind(applicationGVK)
	if err := d.argocdClient.Get(ctx, req.Application, app); err != nil {
		if apierrors.IsNotFound(err) {
			res.Error = "Argo CD Application not found"
			return res, nil
		}
		return res, fmt.Errorf(
			"error getting Argo CD Application %q in namespace %q: %w",
			req.Application.Name, req.Application.Namespace, err,
		)
	}

	if err := checkAuthorized(app, req.Stage); err != nil {
		res.Error = err.Error()
		return res, nil
	}

	destNamespace, err := inClusterDestination(app)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}

	sources, err := gitSources(app, req.DesiredRevisions)
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}

	var errs []error
	for _, src := range sources {
		res.Sources = append(res.Sources, src)
		desired, loadErr := d.loadDesired(ctx, req.Stage.Namespace, src)
		if loadErr != nil {
			errs = append(errs, loadErr)
			continue
		}
		for _, obj := range desired {
			diff, cmpErr := d.compareWithLive(ctx, obj, destNamespace)
			if cmpErr != nil {
				errs = append(errs, cmpErr)
				continue
			}
			res.Resources = append(res.Resources, diff)
		}
	}
	if err = errors.Join(errs...); err != nil {
		res.Error = err.Error()
	}
	return res, nil
}

// checkAuthorized returns an error if the Application does not authorize the
// Stage to manage it. This is the same check that the argocd-update step
// applies before it modifies an Application. It matters here because live
// resources are read on the API server's own authority, so the user's access
// to the Stage must not grant access to resources of unrelated Applications.
func checkAuthorized(app *unstructured.Unstructured, stage types.NamespacedName) error {
	value, ok := app.GetAnnotations()[kargoapi.AnnotationKeyAuthorizedStage]
	if !ok {
		return fmt.Errorf(
			"the Argo CD Application does not have the %q annotation",
			kargoapi.AnnotationKeyAuthorizedStage,
		)
	}
	stages, err := api.AuthorizedStages(value)
	if err != nil {
		return err
	}
	if !slices.Contains(stages, stage) {
		return fmt.Errorf(
			"the Argo CD Application does not authorize Stage %q in project %q",
			stage.Name, stage.Namespace,
		)
	}
	return nil
}

// inClusterDestination returns the destination namespace of the Application
// if its destination is the cluster Argo CD runs in, and an error otherwise.
func inClusterDestination(app *unstructured.Unstructured) (string, error) {
	server, _, _ := unstructured.NestedString(app.Object, "spec", "destination", "server")
	name, _, _ := unstructured.NestedString(app.Object, "spec", "destination", "name")
	if server != inClusterServer && name != inClusterName {
		dest := server
		if dest == "" {
			dest = name
		}
		return "", fmt.Errorf(
			"destination cluster %q is not supported; only %q is supported",
			dest, inClusterName,
		)
	}
	ns, _, _ := unstructured.NestedString(app.Object, "spec", "destination", "namespace")
	return ns, nil
}

// gitSources returns the Git directory sources of the Application, each with
// the revision whose content is the desired state.
func gitSources(app *unstructured.Unstructured, desiredRevisions []string) ([]SourceRef, error) {
	var rawSources []any
	if src, ok, _ := unstructured.NestedMap(app.Object, "spec", "source"); ok {
		rawSources = []any{src}
	} else if srcs, ok, _ := unstructured.NestedSlice(app.Object, "spec", "sources"); ok {
		rawSources = srcs
	}
	if len(rawSources) == 0 {
		return nil, errors.New("the Argo CD Application has no sources")
	}

	syncRevisions, _, _ := unstructured.NestedStringSlice(app.Object, "status", "sync", "revisions")
	if syncRev, ok, _ := unstructured.NestedString(app.Object, "status", "sync", "revision"); ok {
		syncRevisions = append([]string{syncRev}, syncRevisions...)
	}

	var sources []SourceRef
	for i, raw := range rawSources {
		src, _ := raw.(map[string]any)
		repoURL, _, _ := unstructured.NestedString(src, "repoURL")
		if chart, _, _ := unstructured.NestedString(src, "chart"); chart != "" {
			return nil, fmt.Errorf(
				"source %q is a Helm chart; only Git directory sources are supported",
				repoURL,
			)
		}
		path, _, _ := unstructured.NestedString(src, "path")
		if path == "" {
			// A source without a path (e.g. one that only provides Helm values
			// files to another source) contributes no manifests of its own.
			continue
		}
		var revision string
		switch {
		case i < len(desiredRevisions) && desiredRevisions[i] != "":
			revision = desiredRevisions[i]
		case len(rawSources) == 1 && len(syncRevisions) > 0:
			revision = syncRevisions[0]
		case len(rawSources) > 1 && i+1 < len(syncRevisions):
			// syncRevisions[0] is status.sync.revision, which is unset for
			// multi-source Applications; per-source revisions follow it.
			revision = syncRevisions[i+1]
		default:
			revision, _, _ = unstructured.NestedString(src, "targetRevision")
		}
		if revision == "" {
			revision = "HEAD"
		}
		sources = append(sources, SourceRef{
			RepoURL:  repoURL,
			Path:     path,
			Revision: revision,
		})
	}
	if len(sources) == 0 {
		return nil, errors.New("the Argo CD Application has no Git directory sources")
	}
	return sources, nil
}

func (d *differ) loadDesired(
	ctx context.Context,
	project string,
	src SourceRef,
) ([]*unstructured.Unstructured, error) {
	dir, cleanup, err := d.checkout(ctx, project, src.RepoURL, src.Revision)
	if err != nil {
		return nil, fmt.Errorf(
			"error checking out revision %q of %q: %w", src.Revision, src.RepoURL, err,
		)
	}
	defer cleanup()
	path, err := resolvePath(dir, src.Path)
	if err != nil {
		return nil, err
	}
	objs, err := LoadManifests(path)
	if err != nil {
		return nil, fmt.Errorf(
			"error loading manifests from %q at %q: %w", src.Path, src.RepoURL, err,
		)
	}
	return objs, nil
}

// compareWithLive fetches the live counterpart of a desired object and
// compares the two. The desired object's namespace defaults to the
// Application's destination namespace if the resource is namespaced.
func (d *differ) compareWithLive(
	ctx context.Context,
	desired *unstructured.Unstructured,
	destNamespace string,
) (ResourceDiff, error) {
	gvk := desired.GroupVersionKind()
	namespaced, err := d.liveClient.IsObjectNamespaced(desired)
	if err != nil {
		return ResourceDiff{}, fmt.Errorf(
			"error determining scope of %s %q: %w", gvk.Kind, desired.GetName(), err,
		)
	}
	if namespaced && desired.GetNamespace() == "" {
		desired.SetNamespace(destNamespace)
	}

	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(gvk)
	if err = d.liveClient.Get(
		ctx,
		client.ObjectKey{Namespace: desired.GetNamespace(), Name: desired.GetName()},
		live,
	); err != nil {
		if !apierrors.IsNotFound(err) {
			return ResourceDiff{}, fmt.Errorf(
				"error getting live %s %q: %w", gvk.Kind, desired.GetName(), err,
			)
		}
		live = nil
	}
	return Compare(desired, live)
}

// resolvePath resolves path, relative to the root of a repository checked out
// to dir, to a directory within dir. Symlinks are resolved before the check,
// so that a repository cannot direct the server to read files outside of it.
func resolvePath(dir string, path string) (string, error) {
	rel := filepath.Clean(filepath.FromSlash(path))
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("path %q is outside the repository", path)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("error resolving repository directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", fmt.Errorf("error resolving path %q: %w", path, err)
	}
	if r, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(r) && r != "." {
		return "", fmt.Errorf("path %q is outside the repository", path)
	}
	return resolved, nil
}

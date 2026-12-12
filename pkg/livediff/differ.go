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
	"strings"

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
	// Promoted is true if Revision is the revision the last Promotion
	// recorded for this source. If it is false, the last Promotion recorded no
	// revision for the source, and Revision is the one the Application
	// currently syncs to, so the comparison is with the Application's current
	// source rather than with the promoted Freight.
	Promoted bool `json:"promoted"`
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
	// argocdClient reads Argo CD Applications and Argo CD's configuration.
	argocdClient client.Client
	// argocdNamespace is the namespace Argo CD runs in.
	argocdNamespace string
	// liveClient reads live resources from the cluster Applications deploy
	// to.
	liveClient client.Client
	checkout   Checkout
	cache      *manifestCache
}

// NewDiffer returns a Differ that reads Applications, and Argo CD's
// configuration in argocdNamespace, with argocdClient, live resources with
// liveClient, and desired state with checkout.
//
// Only Applications whose destination is the cluster liveClient reaches
// (Argo CD's "in-cluster") are supported.
//
// liveClient may read any resource. The Differ only returns the live state of
// a resource if the Application tracks it, so that what an Application's
// repository names cannot be used to read other resources.
func NewDiffer(
	argocdClient client.Client,
	argocdNamespace string,
	liveClient client.Client,
	checkout Checkout,
) Differ {
	return &differ{
		argocdClient:    argocdClient,
		argocdNamespace: argocdNamespace,
		liveClient:      liveClient,
		checkout:        checkout,
		cache:           newManifestCache(manifestCacheSize),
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

	tracker, err := d.newTracker(ctx, app)
	if err != nil {
		return res, err
	}

	var errs []error
	var notCompared []string
	for _, src := range sources {
		res.Sources = append(res.Sources, src)
		desired, loadErr := d.loadDesired(ctx, req.Stage.Namespace, src)
		if loadErr != nil {
			errs = append(errs, loadErr)
			continue
		}
		for _, obj := range desired {
			diff, compared, cmpErr := d.compareWithLive(ctx, obj, destNamespace, tracker)
			switch {
			case cmpErr != nil:
				errs = append(errs, cmpErr)
			case !compared:
				notCompared = append(notCompared, describe(obj))
			default:
				res.Resources = append(res.Resources, diff)
			}
		}
	}
	if len(notCompared) > 0 {
		errs = append(errs, fmt.Errorf(
			"not compared, because they are outside the Application's destination "+
				"namespace or are not tracked by the Application: %s",
			strings.Join(notCompared, ", "),
		))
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
	server, err := nestedString(app.Object, "spec", "destination", "server")
	if err != nil {
		return "", err
	}
	name, err := nestedString(app.Object, "spec", "destination", "name")
	if err != nil {
		return "", err
	}
	switch {
	case server != "" && name != "":
		// Argo CD rejects this too. Which of the two would apply is unclear,
		// so neither is assumed.
		return "", errors.New(
			"the Argo CD Application's destination sets both a server and a name",
		)
	case server == inClusterServer, server == "" && name == inClusterName:
	default:
		return "", fmt.Errorf(
			"destination cluster %q is not supported; only %q is supported",
			server+name, inClusterName,
		)
	}
	return nestedString(app.Object, "spec", "destination", "namespace")
}

func (d *differ) loadDesired(
	ctx context.Context,
	project string,
	src SourceRef,
) ([]*unstructured.Unstructured, error) {
	if objs, ok := d.cache.get(src); ok {
		return objs, nil
	}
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
	d.cache.put(src, objs)
	return objs, nil
}

// compareWithLive fetches the live counterpart of a desired object and
// compares the two. The desired object's namespace defaults to the
// Application's destination namespace if the resource is namespaced.
//
// The live object is read on the API server's own authority, so its state is
// only returned if the Application tracks it. A live object that does not
// exist is only reported as missing if it belongs in the Application's
// destination namespace. Otherwise, compared is false, whether or not the
// object exists, so that the result reveals nothing about resources the
// Application does not manage.
func (d *differ) compareWithLive(
	ctx context.Context,
	desired *unstructured.Unstructured,
	destNamespace string,
	tracker *tracker,
) (ResourceDiff, bool, error) {
	gvk := desired.GroupVersionKind()
	namespaced, err := d.liveClient.IsObjectNamespaced(desired)
	if err != nil {
		return ResourceDiff{}, false, fmt.Errorf(
			"error determining scope of %s %q: %w", gvk.Kind, desired.GetName(), err,
		)
	}
	if !namespaced {
		desired.SetNamespace("")
	} else if desired.GetNamespace() == "" {
		desired.SetNamespace(destNamespace)
	}
	if namespaced && desired.GetNamespace() == "" {
		// Neither the manifest nor the Application says where it goes
		return ResourceDiff{}, false, nil
	}
	inDestination := namespaced && desired.GetNamespace() == destNamespace

	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(gvk)
	if err = d.liveClient.Get(
		ctx,
		client.ObjectKey{Namespace: desired.GetNamespace(), Name: desired.GetName()},
		live,
	); err != nil {
		if !apierrors.IsNotFound(err) {
			return ResourceDiff{}, false, fmt.Errorf(
				"error getting live %s %q: %w", gvk.Kind, desired.GetName(), err,
			)
		}
		if !inDestination {
			return ResourceDiff{}, false, nil
		}
		live = nil
	}
	if live != nil && !tracker.tracks(live) {
		return ResourceDiff{}, false, nil
	}
	diff, err := Compare(desired, live)
	return diff, err == nil, err
}

// describe identifies obj by kind, namespace and name, all of which come from
// the desired state.
func describe(obj *unstructured.Unstructured) string {
	if ns := obj.GetNamespace(); ns != "" {
		return fmt.Sprintf("%s %s/%s", obj.GetKind(), ns, obj.GetName())
	}
	return fmt.Sprintf("%s %s", obj.GetKind(), obj.GetName())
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
	r, relErr := filepath.Rel(root, resolved)
	if relErr != nil || !filepath.IsLocal(r) && r != "." {
		return "", fmt.Errorf("path %q is outside the repository", path)
	}
	return resolved, nil
}

// nestedString returns the string at fields of obj, or "" if there is none.
// It returns an error if there is a value that is not a string.
func nestedString(obj map[string]any, fields ...string) (string, error) {
	s, _, err := unstructured.NestedString(obj, fields...)
	if err != nil {
		return "", fmt.Errorf(
			"the Argo CD Application's %s is malformed: %w", strings.Join(fields, "."), err,
		)
	}
	return s, nil
}

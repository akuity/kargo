package utils

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/yaml"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// clusterScopeDir is the dump dir of cluster-scoped resources.
const clusterScopeDir = "_cluster"

// podLogsFunc returns the logs of a container of a pod.
type podLogsFunc func(ctx context.Context, namespace, pod, container string) ([]byte, error)

// dumpKargoInstallation writes the state of all Kargo projects into dir and
// reports whether Kargo is installed; it is a no-op otherwise. It writes, as
// YAML lists in dir/<namespace>/<Kind>.yaml (dir/_cluster for cluster-scoped
// resources):
//   - all resources of the Kargo CRDs,
//   - AnalysisRuns, Events and Pods in Project namespaces,
//
// and the logs of all pods in the release namespace into
// dir/<namespace>/logs/<pod>_<container>.log. It writes as much as it can and
// returns all errors it encountered.
func dumpKargoInstallation(
	ctx context.Context,
	cfg *envconf.Config,
	namespace string,
	dir string,
) (bool, error) {
	c, err := newUnstructuredKargoClient(cfg)
	if err != nil {
		return false, err
	}
	clientset, err := kubernetes.NewForConfig(cfg.Client().RESTConfig())
	if err != nil {
		return false, fmt.Errorf("error creating clientset: %w", err)
	}
	logs := func(ctx context.Context, namespace, pod, container string) ([]byte, error) {
		return clientset.CoreV1().Pods(namespace).
			GetLogs(pod, &corev1.PodLogOptions{Container: container}).
			DoRaw(ctx)
	}
	return dumpKargo(ctx, c, logs, namespace, dir)
}

func dumpKargo(
	ctx context.Context,
	c client.Client,
	logs podLogsFunc,
	namespace string,
	dir string,
) (bool, error) {
	crds, err := listKargoCRDs(ctx, c)
	if err != nil {
		return false, err
	}
	if len(crds) == 0 {
		return false, nil
	}

	var errs []error
	for _, crd := range crds {
		version := storageVersion(crd)
		if version == "" {
			continue
		}
		list := &unstructured.UnstructuredList{}
		list.SetAPIVersion(crd.Spec.Group + "/" + version)
		list.SetKind(crd.Spec.Names.ListKind)
		errs = append(errs, dumpList(ctx, c, dir, crd.Spec.Names.Kind, list))
	}

	namespaces := &corev1.NamespaceList{}
	if err = c.List(ctx, namespaces, client.HasLabels{kargoapi.LabelKeyProject}); err != nil {
		errs = append(errs, fmt.Errorf("error listing Project namespaces: %w", err))
	}
	for _, ns := range namespaces.Items {
		analysisRuns := &unstructured.UnstructuredList{}
		analysisRuns.SetAPIVersion("argoproj.io/v1alpha1")
		analysisRuns.SetKind("AnalysisRunList")
		errs = append(
			errs,
			dumpList(ctx, c, dir, "AnalysisRun", analysisRuns, client.InNamespace(ns.Name)),
			dumpList(ctx, c, dir, "Event", &corev1.EventList{}, client.InNamespace(ns.Name)),
			dumpList(ctx, c, dir, "Pod", &corev1.PodList{}, client.InNamespace(ns.Name)),
		)
	}

	errs = append(errs, dumpPodLogs(ctx, c, logs, namespace, dir))
	return true, errors.Join(errs...)
}

// dumpList lists objects into list and writes them grouped by namespace into
// dir/<namespace>/<kind>.yaml. Resources without a CRD are skipped.
func dumpList(
	ctx context.Context,
	c client.Client,
	dir string,
	kind string,
	list client.ObjectList,
	opts ...client.ListOption,
) error {
	if err := c.List(ctx, list, opts...); err != nil {
		if meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("error listing %s: %w", kind, err)
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		return fmt.Errorf("error extracting %s: %w", kind, err)
	}
	byNamespace := map[string][]runtime.Object{}
	for _, item := range items {
		obj, ok := item.(client.Object)
		if !ok {
			continue
		}
		// Typed objects are listed without their kind
		if obj.GetObjectKind().GroupVersionKind().Empty() {
			if gvk, err := apiutil.GVKForObject(obj, c.Scheme()); err == nil {
				obj.GetObjectKind().SetGroupVersionKind(gvk)
			}
		}
		obj.SetManagedFields(nil)
		ns := obj.GetNamespace()
		if ns == "" {
			ns = clusterScopeDir
		}
		byNamespace[ns] = append(byNamespace[ns], obj)
	}
	var errs []error
	for ns, objs := range byNamespace {
		data, err := yaml.Marshal(map[string]any{
			"apiVersion": "v1",
			"kind":       "List",
			"items":      objs,
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("error marshaling %s: %w", kind, err))
			continue
		}
		errs = append(errs, writeDumpFile(filepath.Join(dir, ns, kind+".yaml"), data))
	}
	return errors.Join(errs...)
}

// dumpPodLogs writes the logs of all containers of all pods in the namespace
// into dir/<namespace>/logs/<pod>_<container>.log. An error getting the logs
// is written into the file instead.
func dumpPodLogs(
	ctx context.Context,
	c client.Client,
	logs podLogsFunc,
	namespace string,
	dir string,
) error {
	pods := &corev1.PodList{}
	if err := c.List(ctx, pods, client.InNamespace(namespace)); err != nil {
		return fmt.Errorf("error listing pods in namespace %q: %w", namespace, err)
	}
	var errs []error
	for _, pod := range pods.Items {
		for _, container := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
			data, err := logs(ctx, namespace, pod.Name, container.Name)
			if err != nil {
				data = fmt.Appendf(nil, "error getting logs: %v\n", err)
			}
			file := filepath.Join(dir, namespace, "logs", pod.Name+"_"+container.Name+".log")
			errs = append(errs, writeDumpFile(file, data))
		}
	}
	return errors.Join(errs...)
}

func writeDumpFile(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("error creating dump dir: %w", err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		return fmt.Errorf("error writing %s: %w", file, err)
	}
	return nil
}

// kargoGroup is the API group of the Kargo CRDs.
const kargoGroup = "kargo.akuity.io"

// newUnstructuredKargoClient returns a client for core and CRD resources,
// which lists Kargo resources as unstructured objects.
func newUnstructuredKargoClient(cfg *envconf.Config) (client.Client, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("error building scheme: %w", err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("error building scheme: %w", err)
	}
	c, err := client.New(cfg.Client().RESTConfig(), client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("error creating client: %w", err)
	}
	return c, nil
}

func listKargoCRDs(
	ctx context.Context,
	c client.Client,
) ([]*apiextensionsv1.CustomResourceDefinition, error) {
	list := &apiextensionsv1.CustomResourceDefinitionList{}
	if err := c.List(ctx, list); err != nil {
		return nil, fmt.Errorf("error listing CRDs: %w", err)
	}
	var crds []*apiextensionsv1.CustomResourceDefinition
	for i := range list.Items {
		if list.Items[i].Spec.Group == kargoGroup {
			crds = append(crds, &list.Items[i])
		}
	}
	return crds, nil
}

// storageVersion returns the version a CRD's resources are stored in, or
// an empty string if there is none.
func storageVersion(crd *apiextensionsv1.CustomResourceDefinition) string {
	for _, version := range crd.Spec.Versions {
		if version.Storage {
			return version.Name
		}
	}
	return ""
}

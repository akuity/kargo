package livediff

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// kustomizationFileNames are the file names Kustomize recognizes as a
// Kustomization.
var kustomizationFileNames = []string{
	"kustomization.yaml",
	"kustomization.yml",
	"Kustomization",
}

// LoadManifests loads the plain Kubernetes manifests found in dir: every YAML
// or JSON file directly within dir (not recursively, as with Argo CD's default
// handling of directory sources). Documents that are not Kubernetes objects
// (no kind) are skipped.
//
// Kustomizations are deliberately not built. Building one can fetch remote
// resources and run Helm, which the API server must not do on behalf of
// whatever a repository contains. Stages that render manifests to a branch
// (e.g. with the kustomize-build step) produce plain manifests, which is the
// layout this supports.
func LoadManifests(dir string) ([]*unstructured.Unstructured, error) {
	for _, name := range kustomizationFileNames {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return nil, fmt.Errorf(
				"found %s: Kustomizations are not supported; only plain (rendered) manifests are",
				name,
			)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("error reading directory %q: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		// Symlinks are skipped so that a repository cannot direct the server
		// to read files outside of it.
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".yaml", ".yml", ".json":
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var objs []*unstructured.Unstructured
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("error reading %q: %w", name, err)
		}
		fileObjs, err := parseManifests(data)
		if err != nil {
			return nil, fmt.Errorf("error parsing %q: %w", name, err)
		}
		objs = append(objs, fileObjs...)
	}
	return objs, nil
}

// parseManifests parses a stream of YAML (or JSON) documents into Kubernetes
// objects. List kinds (e.g. v1/List) are flattened into their items.
func parseManifests(data []byte) ([]*unstructured.Unstructured, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var objs []*unstructured.Unstructured
	for {
		var raw map[string]any
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, err
		}
		if len(raw) == 0 {
			continue
		}
		obj := &unstructured.Unstructured{Object: raw}
		if obj.GetKind() == "" {
			continue
		}
		if obj.IsList() {
			if err := obj.EachListItem(func(o runtime.Object) error {
				if u, ok := o.(*unstructured.Unstructured); ok {
					objs = append(objs, u)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			continue
		}
		objs = append(objs, obj)
	}
}

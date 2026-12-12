package livediff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

// helmChartFileName is the file that makes a directory a Helm chart.
const helmChartFileName = "Chart.yaml"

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
		if err := requireAbsent(dir, name, "Kustomizations"); err != nil {
			return nil, err
		}
	}
	// Argo CD renders a directory with a Chart.yaml as a Helm chart.
	if err := requireAbsent(dir, helmChartFileName, "Helm charts"); err != nil {
		return nil, err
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

// requireAbsent returns an error if a file named name exists in dir, or if
// whether it does cannot be determined. what describes what such a file
// indicates, for the error message.
func requireAbsent(dir string, name string, what string) error {
	_, err := os.Lstat(filepath.Join(dir, name))
	switch {
	case err == nil:
		return fmt.Errorf(
			"found %s: %s are not supported; only plain (rendered) manifests are",
			name, what,
		)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("error checking for %s: %w", name, err)
	}
}

// parseManifests parses a stream of YAML (or JSON) documents into Kubernetes
// objects. List kinds (e.g. v1/List) are flattened into their items.
//
// Each document is decoded to JSON first and then decoded with
// decodeJSONObject, since decoding YAML straight into a map turns every
// number into a float64, which cannot hold every int64.
func parseManifests(data []byte) ([]*unstructured.Unstructured, error) {
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var objs []*unstructured.Unstructured
	for {
		var doc json.RawMessage
		if err := decoder.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, err
		}
		if len(doc) == 0 {
			continue
		}
		raw, err := decodeJSONObject(doc)
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			continue
		}
		obj := &unstructured.Unstructured{Object: raw}
		if obj.GetKind() == "" {
			continue
		}
		// IsList only checks for an items array, which a custom resource may
		// well have, so the kind must name a list too.
		if strings.HasSuffix(obj.GetKind(), "List") && obj.IsList() {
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

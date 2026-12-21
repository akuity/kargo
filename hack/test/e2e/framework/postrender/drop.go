// Package postrender filters rendered Helm manifests. It backs the
// helm-drop-resources post-renderer plugin (hack/test/e2e/tools), used to
// install a chart without some of its resources, or keeping their previous
// version.
package postrender

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

const separator = "---\n"

// ResourceRef identifies a resource by kind and name, e.g.
// "ValidatingAdmissionPolicyBinding/kargo-block-freight-writes".
type ResourceRef struct {
	Kind string
	Name string
}

// ParseResourceRef parses a "<Kind>/<name>" reference.
func ParseResourceRef(ref string) (ResourceRef, error) {
	kind, name, ok := strings.Cut(ref, "/")
	if !ok || kind == "" || name == "" {
		return ResourceRef{}, fmt.Errorf("invalid resource reference %q: expected <Kind>/<name>", ref)
	}
	return ResourceRef{Kind: kind, Name: name}, nil
}

func (r ResourceRef) String() string {
	return r.Kind + "/" + r.Name
}

// ReplaceResources copies the YAML documents of in to out, except for those
// matching refs, which are written to dropped instead. The documents of
// previous matching refs are put in their place, e.g. previous manifests of a
// Helm release to keep resources of the release unchanged by an upgrade;
// resources not in previous are just dropped. previous may be nil. Empty
// documents are skipped. It fails if a ref matches no document of in, so that
// a renamed resource is not silently installed.
func ReplaceResources(in, previous io.Reader, out, dropped io.Writer, refs []ResourceRef) error {
	kept := map[ResourceRef][]byte{}
	if previous != nil {
		docs, err := readDocuments(previous)
		if err != nil {
			return fmt.Errorf("error reading previous manifests: %w", err)
		}
		for _, doc := range docs {
			if slices.Contains(refs, doc.ref) {
				kept[doc.ref] = doc.data
			}
		}
	}
	docs, err := readDocuments(in)
	if err != nil {
		return err
	}
	found := map[ResourceRef]bool{}
	for _, doc := range docs {
		if !slices.Contains(refs, doc.ref) {
			if err = writeDocument(out, doc.data); err != nil {
				return err
			}
			continue
		}
		found[doc.ref] = true
		if err = writeDocument(dropped, doc.data); err != nil {
			return err
		}
		if previousDoc, ok := kept[doc.ref]; ok {
			if err = writeDocument(out, previousDoc); err != nil {
				return err
			}
		}
	}
	var missing []string
	for _, ref := range refs {
		if !found[ref] {
			missing = append(missing, ref.String())
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("resources to drop not found: %s", strings.Join(missing, ", "))
	}
	return nil
}

// document is a non-empty YAML document of a resource.
type document struct {
	ref  ResourceRef
	data []byte
}

func readDocuments(in io.Reader) ([]document, error) {
	var docs []document
	reader := k8syaml.NewYAMLReader(bufio.NewReader(in))
	for {
		data, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("error reading manifests: %w", err)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			continue
		}
		obj := &metav1.PartialObjectMetadata{}
		if err = yaml.Unmarshal(data, obj); err != nil {
			return nil, fmt.Errorf("error parsing manifest: %w", err)
		}
		docs = append(docs, document{
			ref:  ResourceRef{Kind: obj.Kind, Name: obj.Name},
			data: data,
		})
	}
}

func writeDocument(w io.Writer, doc []byte) error {
	// The reader keeps separators of empty documents
	for bytes.HasPrefix(doc, []byte(separator)) {
		doc = doc[len(separator):]
	}
	if !bytes.HasSuffix(doc, []byte("\n")) {
		doc = append(doc, '\n')
	}
	if _, err := io.WriteString(w, separator); err != nil {
		return fmt.Errorf("error writing manifest: %w", err)
	}
	if _, err := w.Write(doc); err != nil {
		return fmt.Errorf("error writing manifest: %w", err)
	}
	return nil
}

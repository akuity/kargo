package livediff

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"
	"sigs.k8s.io/structured-merge-diff/v6/value"
)

// gitOpsManagerPrefixes identify the field managers that apply desired state
// on behalf of a GitOps agent. Fields they own are expected to match the
// desired state and need no special treatment.
var gitOpsManagerPrefixes = []string{"argocd"}

// foreignFields returns the fields of an object that are owned by field
// managers other than the GitOps agent, excluding those set through the
// status subresource. These are the fields that were changed in the cluster
// directly, e.g. with kubectl edit or kubectl set env, or by other
// controllers.
//
// Fields the API server fills in with defaults are not owned by any manager,
// so they never appear in the result.
func foreignFields(managedFields []metav1.ManagedFieldsEntry) *fieldpath.Set {
	set := &fieldpath.Set{}
	for _, mf := range managedFields {
		if mf.Subresource == "status" || mf.FieldsV1 == nil || isGitOpsManager(mf.Manager) {
			continue
		}
		fs := &fieldpath.Set{}
		if err := fs.FromJSON(mf.FieldsV1.GetRawReader()); err != nil {
			continue
		}
		set = set.Union(fs)
	}
	return set
}

func isGitOpsManager(manager string) bool {
	for _, prefix := range gitOpsManagerPrefixes {
		if strings.HasPrefix(manager, prefix) {
			return true
		}
	}
	return false
}

// addForeign adds to projected (the live object projected onto the shape of
// the desired object) every part of live that is owned by a foreign field
// manager but that the desired object does not set. Without this, a field
// added directly in the cluster, e.g. an environment variable added to a
// container that sets none in its desired state, would go unnoticed.
func addForeign(projected, desired, live map[string]any, owned *fieldpath.Set) {
	if owned.Empty() {
		return
	}
	for k, lv := range live {
		pe := fieldpath.PathElement{FieldName: &k}
		children := owned.WithPrefix(pe)
		dv, inDesired := desired[k]
		if inDesired {
			if _, inProjected := projected[k]; inProjected {
				projected[k] = addForeignValue(projected[k], dv, lv, children)
			}
			continue
		}
		if owned.Has(fieldpath.MakePathOrDie(k)) && children.Empty() {
			projected[k] = lv
		} else if !children.Empty() {
			projected[k] = ownedSubset(lv, children)
		}
	}
}

// addForeignValue descends into a value that both the desired and the live
// object set, adding foreign-owned parts of live that desired does not set.
func addForeignValue(projected, desired, live any, owned *fieldpath.Set) any {
	if owned.Empty() {
		return projected
	}
	switch l := live.(type) {
	case map[string]any:
		p, pok := projected.(map[string]any)
		d, dok := desired.(map[string]any)
		if pok && dok {
			addForeign(p, d, l, owned)
		}
		return projected
	case []any:
		p, pok := projected.([]any)
		d, dok := desired.([]any)
		if !pok || !dok {
			return projected
		}
		desiredByName := namedElements(d)
		for i, pe := range p {
			pm, ok := pe.(map[string]any)
			if !ok {
				continue
			}
			name, ok := pm["name"].(string)
			if !ok {
				continue
			}
			lm := liveElementByName(l, name)
			dm := desiredByName[name]
			if lm == nil || dm == nil {
				continue
			}
			addForeign(pm, dm, lm, owned.WithPrefix(namePathElement(name)))
			p[i] = pm
		}
		return p
	default:
		return projected
	}
}

// ownedSubset returns the parts of v that owned covers.
func ownedSubset(v any, owned *fieldpath.Set) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, cv := range t {
			pe := fieldpath.PathElement{FieldName: &k}
			children := owned.WithPrefix(pe)
			switch {
			case !children.Empty():
				out[k] = ownedSubset(cv, children)
			case owned.Has(fieldpath.MakePathOrDie(k)):
				out[k] = cv
			}
		}
		return out
	case []any:
		var out []any
		for _, e := range t {
			m, ok := e.(map[string]any)
			if !ok {
				return v
			}
			name, ok := m["name"].(string)
			if !ok {
				return v
			}
			pe := namePathElement(name)
			if owned.Has(fieldpath.Path{pe}) || !owned.WithPrefix(pe).Empty() {
				out = append(out, e)
			}
		}
		return out
	default:
		return v
	}
}

// namePathElement returns the path element that identifies the element of an
// associative list keyed by name.
func namePathElement(name string) fieldpath.PathElement {
	return fieldpath.PathElement{
		Key: &value.FieldList{{Name: "name", Value: value.NewValueInterface(name)}},
	}
}

func namedElements(list []any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(list))
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			if name, ok := m["name"].(string); ok {
				out[name] = m
			}
		}
	}
	return out
}

func liveElementByName(list []any, name string) map[string]any {
	for _, e := range list {
		if m, ok := e.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	return nil
}

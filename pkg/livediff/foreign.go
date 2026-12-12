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
		keys := elementKeys(owned)
		if len(keys) == 0 {
			return projected
		}
		for _, pair := range pairElements(p, d, l) {
			pe, ok := matchElement(keys, pair.live)
			if !ok {
				continue
			}
			addForeign(pair.projected, pair.desired, pair.live, owned.WithPrefix(pe))
		}
		return p
	default:
		return projected
	}
}

// elementPair holds the projected, desired and live versions of one element
// of a list of maps.
type elementPair struct {
	projected map[string]any
	desired   map[string]any
	live      map[string]any
}

// pairElements pairs the elements of a projected list with their desired and
// live counterparts, the way project produced the projected list: by name if
// every desired element has one, by index otherwise.
func pairElements(projected, desired, live []any) []elementPair {
	var pairs []elementPair
	if _, named := elementNames(desired); named {
		desiredByName := namedElements(desired)
		liveByName := namedElements(live)
		for _, e := range projected {
			pm, ok := e.(map[string]any)
			if !ok {
				continue
			}
			name, ok := pm["name"].(string)
			if !ok {
				continue
			}
			lm, dm := liveByName[name], desiredByName[name]
			if lm != nil && dm != nil {
				pairs = append(pairs, elementPair{projected: pm, desired: dm, live: lm})
			}
		}
		return pairs
	}
	for i := 0; i < len(projected) && i < len(desired) && i < len(live); i++ {
		pm, pok := projected[i].(map[string]any)
		dm, dok := desired[i].(map[string]any)
		lm, lok := live[i].(map[string]any)
		if pok && dok && lok {
			pairs = append(pairs, elementPair{projected: pm, desired: dm, live: lm})
		}
	}
	return pairs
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
		keys := elementKeys(owned)
		var out []any
		for _, e := range t {
			m, ok := e.(map[string]any)
			if !ok {
				// A list of scalars, owned as a whole or by value
				return v
			}
			if _, ok := matchElement(keys, m); ok {
				out = append(out, e)
			}
		}
		return out
	default:
		return v
	}
}

// elementKeys returns the path elements, at the top level of owned, that
// identify elements of an associative list by their key fields, e.g.
// k:{"name":"foo"} or k:{"containerPort":8080,"protocol":"TCP"}.
func elementKeys(owned *fieldpath.Set) []fieldpath.PathElement {
	var keys []fieldpath.PathElement
	seen := map[string]struct{}{}
	owned.Iterate(func(p fieldpath.Path) {
		if len(p) == 0 || p[0].Key == nil {
			return
		}
		s := p[0].String()
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		keys = append(keys, p[0])
	})
	return keys
}

// matchElement returns the path element among keys whose key fields all have
// the same value in elem. Lists are keyed by whatever fields their schema
// names, so this works for lists keyed by name as well as, for example, a
// container's ports, which are keyed by containerPort and protocol.
func matchElement(keys []fieldpath.PathElement, elem map[string]any) (fieldpath.PathElement, bool) {
	for _, pe := range keys {
		matches := true
		for _, f := range *pe.Key {
			v, ok := elem[f.Name]
			if !ok || !value.Equals(value.NewValueInterface(v), f.Value) {
				matches = false
				break
			}
		}
		if matches {
			return pe, true
		}
	}
	return fieldpath.PathElement{}, false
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

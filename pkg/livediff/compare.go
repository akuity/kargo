package livediff

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// ResourceStatus describes how a resource's live state relates to its desired
// state.
type ResourceStatus string // @name LiveDiffResourceStatus

const (
	// ResourceStatusSynced indicates the live resource matches every field of
	// the desired resource.
	ResourceStatusSynced ResourceStatus = "Synced"
	// ResourceStatusDrifted indicates the live resource exists but differs from
	// the desired resource in at least one field.
	ResourceStatusDrifted ResourceStatus = "Drifted"
	// ResourceStatusMissing indicates the desired resource does not exist in
	// the cluster.
	ResourceStatusMissing ResourceStatus = "Missing"
)

const (
	kindSecret = "Secret"

	redacted        = "<redacted>"
	redactedDesired = "<redacted: differs from live>"
	redactedLive    = "<redacted: differs from desired>"
)

// ResourceDiff is the result of comparing a single desired resource with its
// live counterpart.
type ResourceDiff struct {
	Group     string         `json:"group,omitempty"`
	Version   string         `json:"version"`
	Kind      string         `json:"kind"`
	Namespace string         `json:"namespace,omitempty"`
	Name      string         `json:"name"`
	Status    ResourceStatus `json:"status"`
	// Desired is the desired state of the resource, as YAML.
	Desired string `json:"desired"`
	// Live is the live state of the resource, as YAML, reduced to the fields
	// that are present in the desired state (plus any list elements the
	// desired state does not account for). It is empty if the resource is
	// missing.
	Live string `json:"live,omitempty"`
} // @name LiveDiffResource

// Compare compares a desired resource with its live counterpart. live may be
// nil, which indicates the resource does not exist in the cluster.
//
// Live objects carry many fields that are never part of a desired state:
// status, defaulted fields, metadata set by the API server and by controllers.
// To keep the comparison meaningful, the live object is projected onto the
// shape of the desired object first: only the fields the desired object sets
// are compared, plus any fields that field managers other than the GitOps
// agent (e.g. kubectl) have set, so that fields added directly in the cluster
// are not missed. Values of Secrets are never returned; they are replaced with
// placeholders that only reveal whether the desired and live values match.
func Compare(desired, live *unstructured.Unstructured) (ResourceDiff, error) {
	gvk := desired.GroupVersionKind()
	res := ResourceDiff{
		Group:     gvk.Group,
		Version:   gvk.Version,
		Kind:      gvk.Kind,
		Namespace: desired.GetNamespace(),
		Name:      desired.GetName(),
	}

	desiredObj, err := normalize(desired.Object)
	if err != nil {
		return res, fmt.Errorf("error normalizing desired state: %w", err)
	}
	cleanDesired(desiredObj)

	if live == nil {
		if gvk.Kind == kindSecret && gvk.Group == "" {
			redactSecret(desiredObj, nil)
		}
		if res.Desired, err = toYAML(desiredObj); err != nil {
			return res, err
		}
		res.Status = ResourceStatusMissing
		return res, nil
	}

	liveObj, err := normalize(live.Object)
	if err != nil {
		return res, fmt.Errorf("error normalizing live state: %w", err)
	}
	projected, _ := project(desiredObj, liveObj).(map[string]any)
	if projected == nil {
		projected = map[string]any{}
	}
	addForeign(projected, desiredObj, liveObj, foreignFields(live.GetManagedFields()))
	// A controller can own status through a regular update when a custom
	// resource has no status subresource. Status is never part of the desired
	// state, so it must not come back in through foreign fields.
	delete(projected, "status")

	if gvk.Kind == kindSecret && gvk.Group == "" {
		redactSecret(desiredObj, projected)
	}

	if res.Desired, err = toYAML(desiredObj); err != nil {
		return res, err
	}
	if res.Live, err = toYAML(projected); err != nil {
		return res, err
	}
	res.Status = ResourceStatusSynced
	if res.Desired != res.Live {
		res.Status = ResourceStatusDrifted
	}
	return res, nil
}

// normalize deep-copies obj by round-tripping it through JSON. This gives
// desired objects (parsed from YAML) and live objects (decoded by the API
// machinery) a common representation of numbers (see decodeJSONObject).
func normalize(obj map[string]any) (map[string]any, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return decodeJSONObject(data)
}

// decodeJSONObject decodes a JSON object without losing the precision of its
// numbers. Integers become int64 and all other numbers float64, so that the
// same number gets the same representation whichever decoder produced it
// (e.g. 1 and 1.0 are equal, but 2^53 and 2^53+1 are not). A JSON null
// decodes to a nil map.
func decodeJSONObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if err := canonicalizeNumbers(out); err != nil {
		return nil, err
	}
	return out, nil
}

// canonicalizeNumbers replaces, in place, every json.Number within v with an
// int64 if it is an integer that fits one, and with a float64 otherwise.
func canonicalizeNumbers(v any) error {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			n, ok := e.(json.Number)
			if !ok {
				if err := canonicalizeNumbers(e); err != nil {
					return err
				}
				continue
			}
			c, err := canonicalNumber(n)
			if err != nil {
				return err
			}
			t[k] = c
		}
	case []any:
		for i, e := range t {
			n, ok := e.(json.Number)
			if !ok {
				if err := canonicalizeNumbers(e); err != nil {
					return err
				}
				continue
			}
			c, err := canonicalNumber(n)
			if err != nil {
				return err
			}
			t[i] = c
		}
	}
	return nil
}

func canonicalNumber(n json.Number) (any, error) {
	if i, err := n.Int64(); err == nil {
		return i, nil
	}
	f, err := n.Float64()
	if err != nil {
		return nil, fmt.Errorf("invalid number %q: %w", n, err)
	}
	if f == math.Trunc(f) && f >= math.MinInt64 && f < math.MaxInt64 {
		// e.g. 1.0, which is the integer 1
		return int64(f), nil
	}
	return f, nil
}

// cleanDesired removes fields from a desired object that are never meaningful
// to compare against a live object.
func cleanDesired(obj map[string]any) {
	delete(obj, "status")
	if md, ok := obj["metadata"].(map[string]any); ok {
		delete(md, "creationTimestamp")
		if len(md) == 0 {
			delete(obj, "metadata")
		}
	}
	// The API server folds stringData into data. Do the same so that a Secret
	// defined using stringData can be compared with its live counterpart.
	if obj["kind"] == kindSecret {
		if sd, ok := obj["stringData"].(map[string]any); ok {
			data, _ := obj["data"].(map[string]any)
			if data == nil {
				data = map[string]any{}
			}
			for k, v := range sd {
				data[k] = base64.StdEncoding.EncodeToString([]byte(fmt.Sprint(v)))
			}
			obj["data"] = data
			delete(obj, "stringData")
		}
	}
}

// orderSensitiveLists names the lists, keyed by name, whose order changes
// behavior. In a container's env, a variable can only refer to variables
// defined before it, so reordering it is a change even if every element is
// unchanged.
var orderSensitiveLists = map[string]struct{}{
	"env": {},
}

// project returns the parts of live that correspond to the parts of desired.
// Maps are reduced to the keys desired sets. Lists are compared element-wise:
// by "name" if every desired element is a map with a name, by index otherwise.
// Live list elements that desired does not account for are kept whole, so
// that additions (e.g. a manually added environment variable) are visible.
// Scalars are returned as they are.
func project(desired, live any) any {
	return projectField("", desired, live)
}

// projectField is project for the value of the field named field.
func projectField(field string, desired, live any) any {
	switch d := desired.(type) {
	case map[string]any:
		l, ok := live.(map[string]any)
		if !ok {
			return live
		}
		out := make(map[string]any, len(d))
		for k, dv := range d {
			if lv, exists := l[k]; exists {
				out[k] = projectField(k, dv, lv)
			}
		}
		return out
	case []any:
		l, ok := live.([]any)
		if !ok {
			return live
		}
		if names, ok := elementNames(d); ok {
			if _, ordered := orderSensitiveLists[field]; ordered {
				return projectNamedListInLiveOrder(d, names, l)
			}
			return projectNamedList(d, names, l)
		}
		out := make([]any, len(l))
		for i, lv := range l {
			if i < len(d) {
				out[i] = project(d[i], lv)
			} else {
				out[i] = lv
			}
		}
		return out
	default:
		return live
	}
}

// elementNames returns the value of the "name" field of every element of list,
// and true, if every element is a map with a string name. Otherwise it returns
// false.
func elementNames(list []any) ([]string, bool) {
	if len(list) == 0 {
		return nil, false
	}
	names := make([]string, len(list))
	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, false
		}
		if names[i], ok = m["name"].(string); !ok {
			return nil, false
		}
	}
	return names, true
}

// projectNamedList projects a live list onto a desired list whose elements are
// identified by name. Projected elements follow the order of the desired list;
// live elements without a desired counterpart follow, in their live order.
func projectNamedList(desired []any, names []string, live []any) []any {
	liveByName := make(map[string]any, len(live))
	var unnamed []any
	for _, lv := range live {
		if m, ok := lv.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				liveByName[n] = lv
				continue
			}
		}
		unnamed = append(unnamed, lv)
	}
	out := make([]any, 0, len(live))
	desiredNames := make(map[string]struct{}, len(names))
	for i, n := range names {
		desiredNames[n] = struct{}{}
		if lv, ok := liveByName[n]; ok {
			out = append(out, project(desired[i], lv))
		}
	}
	for _, lv := range live {
		if m, ok := lv.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				if _, isDesired := desiredNames[n]; !isDesired {
					out = append(out, lv)
				}
			}
		}
	}
	return append(out, unnamed...)
}

// projectNamedListInLiveOrder is projectNamedList for a list whose order
// matters: elements are matched by name, but keep their live order, so that a
// reordering shows up as a difference.
func projectNamedListInLiveOrder(desired []any, names []string, live []any) []any {
	desiredByName := make(map[string]any, len(names))
	for i, n := range names {
		desiredByName[n] = desired[i]
	}
	out := make([]any, 0, len(live))
	for _, lv := range live {
		if m, ok := lv.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				if dv, isDesired := desiredByName[n]; isDesired {
					out = append(out, project(dv, lv))
					continue
				}
			}
		}
		out = append(out, lv)
	}
	return out
}

// secretMetadataFields are the metadata fields of a Secret that are returned.
// Anything else (e.g. managedFields) could carry a copy of its data.
var secretMetadataFields = map[string]struct{}{
	"name":        {},
	"namespace":   {},
	"labels":      {},
	"annotations": {},
}

// redactSecret replaces the values in the data of a desired Secret and of the
// corresponding live Secret (which may be nil) with placeholders. Matching
// values get identical placeholders; differing ones get distinct placeholders,
// so that a diff shows which keys differ without revealing any value (or even
// a hash of one, which could be brute-forced for low-entropy values).
//
// Annotation values are redacted the same way, since an annotation such as
// kubectl's last-applied-configuration can hold a copy of the data, and
// metadata is reduced to secretMetadataFields.
func redactSecret(desired, live map[string]any) {
	var ld map[string]any
	if live != nil {
		ld, _ = live["data"].(map[string]any)
	}
	dd, _ := desired["data"].(map[string]any)
	redactValues(dd, ld)

	dm, _ := desired["metadata"].(map[string]any)
	var lm map[string]any
	if live != nil {
		lm, _ = live["metadata"].(map[string]any)
	}
	for _, md := range []map[string]any{dm, lm} {
		for k := range md {
			if _, keep := secretMetadataFields[k]; !keep {
				delete(md, k)
			}
		}
	}
	da, _ := dm["annotations"].(map[string]any)
	la, _ := lm["annotations"].(map[string]any)
	redactValues(da, la)
}

// redactValues replaces the values of desired and live (which may be nil)
// with placeholders that only tell whether the values of a key match.
func redactValues(dd, ld map[string]any) {
	for k, dv := range dd {
		lv, inLive := ld[k]
		switch {
		case !inLive:
			dd[k] = redacted
		case fmt.Sprint(dv) == fmt.Sprint(lv):
			dd[k] = redacted
			ld[k] = redacted
		default:
			dd[k] = redactedDesired
			ld[k] = redactedLive
		}
	}
	// Keys only the live Secret has (added in the cluster) are redacted too.
	for k := range ld {
		if _, inDesired := dd[k]; !inDesired {
			ld[k] = redacted
		}
	}
}

func toYAML(obj map[string]any) (string, error) {
	data, err := yaml.Marshal(obj)
	if err != nil {
		return "", fmt.Errorf("error marshaling to YAML: %w", err)
	}
	return string(data), nil
}

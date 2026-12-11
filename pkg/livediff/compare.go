package livediff

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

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
// machinery) a common representation, e.g. all numbers become float64.
func normalize(obj map[string]any) (map[string]any, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err = json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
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

// project returns the parts of live that correspond to the parts of desired.
// Maps are reduced to the keys desired sets. Lists are compared element-wise:
// by "name" if every desired element is a map with a name, by index otherwise.
// Live list elements that desired does not account for are kept whole, so
// that additions (e.g. a manually added environment variable) are visible.
// Scalars are returned as they are.
func project(desired, live any) any {
	switch d := desired.(type) {
	case map[string]any:
		l, ok := live.(map[string]any)
		if !ok {
			return live
		}
		out := make(map[string]any, len(d))
		for k, dv := range d {
			if lv, exists := l[k]; exists {
				out[k] = project(dv, lv)
			}
		}
		return out
	case []any:
		l, ok := live.([]any)
		if !ok {
			return live
		}
		if names, ok := elementNames(d); ok {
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

// redactSecret replaces the values in the data of a desired Secret and of the
// corresponding live Secret (which may be nil) with placeholders. Matching
// values get identical placeholders; differing ones get distinct placeholders,
// so that a diff shows which keys differ without revealing any value (or even
// a hash of one, which could be brute-forced for low-entropy values).
func redactSecret(desired, live map[string]any) {
	dd, _ := desired["data"].(map[string]any)
	var ld map[string]any
	if live != nil {
		ld, _ = live["data"].(map[string]any)
	}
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

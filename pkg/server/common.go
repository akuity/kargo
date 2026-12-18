package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/rbac"
	"github.com/akuity/kargo/pkg/server/user"
)

const trueStr = "true"

// RefreshResourceType represents the type of Kargo resource to refresh. It is
// exported for use by the CLI, which uses it to identify the resource type
// requested by the user and to determine how to build the corresponding
// refresh request.
type RefreshResourceType string

// RefreshResourceType constants for supported resource types. They are
// PascalCase representations of the Kargo resource kinds for compatibility
// purposes with Kubernetes REST mappers.
const (
	RefreshResourceTypeClusterConfig RefreshResourceType = "ClusterConfig"
	RefreshResourceTypeProjectConfig RefreshResourceType = "ProjectConfig"
	RefreshResourceTypeStage         RefreshResourceType = "Stage"
	RefreshResourceTypeWarehouse     RefreshResourceType = "Warehouse"
)

// String returns the string representation of the RefreshResourceType.
func (t RefreshResourceType) String() string {
	return string(t)
}

// IsNamespaced returns true if the resource type is namespaced.
func (t RefreshResourceType) IsNamespaced() bool {
	return !strings.EqualFold(string(t), string(RefreshResourceTypeClusterConfig))
}

// NameEqualsProject returns true if the name of the resource should be the same
// as the project name. This is true for ProjectConfig resources.
func (t RefreshResourceType) NameEqualsProject() bool {
	return strings.EqualFold(string(t), string(RefreshResourceTypeProjectConfig))
}

var (
	projectGVK = schema.GroupVersionKind{
		Group:   kargoapi.GroupVersion.Group,
		Version: kargoapi.GroupVersion.Version,
		Kind:    "Project",
	}

	promotionGVK = schema.GroupVersionKind{
		Group:   kargoapi.GroupVersion.Group,
		Version: kargoapi.GroupVersion.Version,
		Kind:    "Promotion",
	}

	secretGVK = schema.GroupVersionKind{
		Group:   "",
		Version: "v1",
		Kind:    "Secret",
	}

	freightGVK = schema.GroupVersionKind{
		Group:   kargoapi.GroupVersion.Group,
		Version: kargoapi.GroupVersion.Version,
		Kind:    "Freight",
	}

	targetGVK = schema.GroupVersionKind{
		Group:   kargoapi.GroupVersion.Group,
		Version: kargoapi.GroupVersion.Version,
		Kind:    "Target",
	}

	errSecretManagementDisabled = libhttp.ErrorStr(
		"secret management is not enabled",
		http.StatusNotImplemented,
	)

	errArgoRolloutsIntegrationDisabled = libhttp.ErrorStr(
		"Argo Rollouts integration is not enabled",
		http.StatusNotImplemented,
	)

	errEmptySecret = libhttp.ErrorStr(
		"cannot have empty secret",
		http.StatusBadRequest,
	)

	// errAPITokenSecret is returned when the Secret of an API token reaches
	// the generic resource endpoints. API tokens are managed by permissions of
	// their own, which only their own endpoints ask for.
	errAPITokenSecret = libhttp.ErrorStr(
		"Secrets of type "+string(corev1.SecretTypeServiceAccountToken)+
			" cannot be managed as generic resources; "+
			"use the API token endpoints instead",
		http.StatusBadRequest,
	)

	// errTargetNotKubernetesResource is returned when a Target reaches the
	// generic resource endpoints, which only speak Kubernetes. Targets live
	// in the database and have endpoints of their own.
	errTargetNotKubernetesResource = libhttp.ErrorStr(
		"Targets are not Kubernetes resources; "+
			"use /v1beta1/projects/{project}/targets instead",
		http.StatusBadRequest,
	)
)

// splitYAML splits YAML bytes into unstructured objects. It separates Project
// and Namespace resources from all other resources and returns them separately.
// This is because Project and Namespace commonly need to be created first and
// deleted last. This is adapted from GitOps Engine.
func splitYAML(
	yamlData []byte,
) ([]unstructured.Unstructured, []unstructured.Unstructured, error) {
	trimmed := bytes.TrimSpace(yamlData)

	// If input is empty or whitespace-only, return empty results
	if len(trimmed) == 0 {
		return nil, nil, nil
	}

	// If input starts with '[', it's a JSON array - handle separately
	if trimmed[0] == '[' {
		return splitJSONArray(trimmed)
	}

	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(yamlData), 4096)
	var projects, otherResources []unstructured.Unstructured
	for {
		ext := runtime.RawExtension{}
		if err := decoder.Decode(&ext); err != nil {
			if err == io.EOF {
				break
			}
			return nil, nil, fmt.Errorf("error decoding manifest: %w", err)
		}
		ext.Raw = bytes.TrimSpace(ext.Raw)
		if len(ext.Raw) == 0 || bytes.Equal(ext.Raw, []byte("null")) {
			continue
		}
		resource := unstructured.Unstructured{}
		if err := yaml.Unmarshal(ext.Raw, &resource); err != nil {
			return nil, nil, fmt.Errorf("error unmarshaling manifest: %w", err)
		}
		if resource.GroupVersionKind() == projectGVK {
			projects = append(projects, resource)
		} else {
			otherResources = append(otherResources, resource)
		}
	}
	return projects, otherResources, nil
}

// splitJSONArray handles JSON array input, splitting it into individual resources.
func splitJSONArray(
	data []byte,
) ([]unstructured.Unstructured, []unstructured.Unstructured, error) {
	var rawObjects []json.RawMessage
	if err := json.Unmarshal(data, &rawObjects); err != nil {
		return nil, nil, fmt.Errorf("error decoding JSON array: %w", err)
	}

	var projects, otherResources []unstructured.Unstructured
	for _, raw := range rawObjects {
		resource := unstructured.Unstructured{}
		if err := json.Unmarshal(raw, &resource.Object); err != nil {
			return nil, nil, fmt.Errorf("error unmarshaling JSON object: %w", err)
		}
		if resource.GroupVersionKind() == projectGVK {
			projects = append(projects, resource)
		} else {
			otherResources = append(otherResources, resource)
		}
	}
	return projects, otherResources, nil
}

// annotateResourceWithCreator annotates an unstructured object with information
// about the user who is creating the object, but only for resource types where
// that annotation is load-bearing -- i.e. where system behavior keys off of it.
// The API server creates resources using its own (control-plane) service
// account, so for those types, this annotation is the only record of the user
// on whose behalf it acted. The value set here overwrites anything in the
// caller's manifest, which also prevents callers from spoofing another
// identity. Types for which the annotation is purely informational are
// deliberately left untouched to avoid mutating user manifests unnecessarily.
func annotateResourceWithCreator(
	ctx context.Context,
	obj *unstructured.Unstructured,
) {
	if obj == nil {
		return
	}
	if gvk := obj.GroupVersionKind(); gvk != projectGVK && gvk != promotionGVK {
		return
	}
	if userInfo, found := user.IdentityFromContext(ctx); found {
		annotations := obj.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[kargoapi.AnnotationKeyCreateActor] = userInfo.Actor()
		obj.SetAnnotations(annotations)
	}
}

// removeNamespaceCreatedAnnotation removes the AnnotationKeyNamespaceCreated
// annotation from obj if obj is a Project.
func removeNamespaceCreatedAnnotation(obj *unstructured.Unstructured) {
	if obj == nil || obj.GroupVersionKind() != projectGVK {
		return
	}
	unstructured.RemoveNestedField(
		obj.Object,
		"metadata", "annotations", kargoapi.AnnotationKeyNamespaceCreated,
	)
}

// isNamespaceCreated returns true if obj, a Project as returned by the
// Kubernetes API server, carries the annotation recording that its namespace
// was created along with it.
func isNamespaceCreated(obj *unstructured.Unstructured) bool {
	return obj.GetAnnotations()[kargoapi.AnnotationKeyNamespaceCreated] ==
		kargoapi.AnnotationValueTrue
}

// authorizeResourceCreate enforces authorization checks that Kargo's authorizing
// client cannot perform implicitly. That client authorizes only standard
// Kubernetes verbs, but creating a Promotion additionally requires the custom
// "promote" verb on the target Stage. Without this explicit check, a user
// permitted to create Promotion resources could create one targeting any Stage
// in a Project -- bypassing the per-Stage authorization the "promote" verb
// exists to enforce -- because the Promotion mutating webhook's own "promote"
// check evaluates the API server's identity, not the requesting user's, when
// the API server creates the resource on the user's behalf.
func (s *server) authorizeResourceCreate(
	ctx context.Context,
	obj *unstructured.Unstructured,
) error {
	if obj == nil || obj.GroupVersionKind() != promotionGVK {
		return nil
	}
	stage, _, err := unstructured.NestedString(obj.Object, "spec", "stage")
	if err != nil || stage == "" {
		// A Promotion with no target Stage cannot promote anywhere; leave
		// rejection of the malformed resource to normal validation.
		return nil
	}
	return s.authorize(ctx, can.Promote().Stage(obj.GetNamespace(), stage))
}

// verifyNoEscalation blocks a generic resource create or update from conferring
// RBAC permissions the requester does not already hold. It supplies the
// configured global ServiceAccount namespaces and delegates to
// rbac.VerifyResourceNotEscalating.
func (s *server) verifyNoEscalation(
	ctx context.Context,
	obj *unstructured.Unstructured,
) error {
	var globalNamespaces []string
	if s.cfg.OIDCConfig != nil {
		globalNamespaces = s.cfg.OIDCConfig.GlobalServiceAccountNamespaces
	}
	return rbac.VerifyResourceNotEscalating(
		ctx,
		s.client,
		s.client.InternalClient(),
		globalNamespaces,
		obj,
	)
}

// isServiceAccountTokenSecret returns whether obj is a Secret of the type that
// makes Kubernetes issue a ServiceAccount token into it, which is what a
// Kargo API token is.
func isServiceAccountTokenSecret(obj *unstructured.Unstructured) bool {
	if obj == nil || obj.GroupVersionKind() != secretGVK {
		return false
	}
	secretType, _, _ := unstructured.NestedString(obj.Object, "type")
	return secretType == string(corev1.SecretTypeServiceAccountToken)
}

// secretDeleteOptions returns the options with which the generic delete
// endpoint may delete the Secret that obj names, or errAPITokenSecret if that
// Secret holds a ServiceAccount token. The manifest in the request cannot
// answer this, since it need not state a type at all, so the existing Secret
// is consulted.
//
// SECURITY: the existing Secret is read with the API server's own client, so
// that deleting a Secret does not come to require permission to read it. That
// read happens only once the requester is known to be allowed to delete the
// Secret, and nothing but its type is acted upon. The returned options tie
// the delete to the Secret that was examined.
func (s *server) secretDeleteOptions(
	ctx context.Context,
	obj *unstructured.Unstructured,
) ([]client.DeleteOption, error) {
	key := client.ObjectKeyFromObject(obj)
	if err := s.client.Authorize(
		ctx,
		"delete",
		corev1.SchemeGroupVersion.WithResource("secrets"),
		"", // No subresource
		key,
	); err != nil {
		return nil, err
	}
	existing := &corev1.Secret{}
	if err := s.client.InternalClient().Get(ctx, key, existing); err != nil {
		if apierrors.IsNotFound(err) {
			// Reported here, as the delete itself would report it, and not
			// left to a delete that nothing ties to the Secret examined.
			return nil, fmt.Errorf("delete resource: %w", err)
		}
		return nil, fmt.Errorf("get resource: %w", err)
	}
	if existing.Type == corev1.SecretTypeServiceAccountToken {
		return nil, errAPITokenSecret
	}
	return []client.DeleteOption{
		client.Preconditions{UID: &existing.UID},
	}, nil
}

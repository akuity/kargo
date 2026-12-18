package rbac

import (
	"context"
	"fmt"
	"slices"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

// splitResourceType splits a resource type such as "freights/status" into its
// resource ("freights") and subresource ("status"). Resource types without a
// "/" have an empty subresource.
func splitResourceType(resourceType string) (resource, subresource string) {
	resource, subresource, _ = strings.Cut(resourceType, "/")
	return resource, subresource
}

// verifyRulesNotEscalating returns an error unless the user bound to the context
// already holds every permission described by the provided rules in the given
// namespace. It is used when creating or replacing a Role's rules, when granting
// a permission to a Role, and (via VerifyClaimMappingNotEscalating) when binding
// a user to a Role. A nil authorizer disables the check. As a convenience, it
// also returns the normalized rules to avoid the caller having to normalize
// them again for storage in the Role.
//
// The rules are normalized first, which reduces them to atomic permissions -- one
// API group, one resource, at most one resource name, with "*" verbs expanded --
// so the authorization check is a flat loop over concrete permissions.
func verifyRulesNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	namespace string,
	rules []rbacv1.PolicyRule,
) ([]rbacv1.PolicyRule, error) {
	normalized, err := NormalizePolicyRules(
		rules,
		&PolicyRuleNormalizationOptions{IncludeCustomVerbsInExpansion: true},
	)
	if err != nil {
		return nil, err
	}
	if authz == nil {
		return normalized, nil
	}

	for _, rule := range normalized {
		// Normalized rules carry exactly one API group and one resource.
		resourceType := rule.Resources[0]
		resource, subresource := splitResourceType(resourceType)
		gvr := schema.GroupVersionResource{Group: rule.APIGroups[0], Resource: resource}
		if gvr.Group == kargoapi.GroupVersion.Group {
			// The authorizer considers the ServiceAccounts in a Project's
			// namespace, when asked about the Project itself, only if the
			// question names the Project's full group, version and resource.
			gvr.Version = kargoapi.GroupVersion.Version
		}
		var name string
		if len(rule.ResourceNames) > 0 {
			name = rule.ResourceNames[0]
		}
		key := client.ObjectKey{Namespace: namespace, Name: name}
		for _, verb := range rule.Verbs {
			if err := authorizeGrant(
				ctx, authz, verb, gvr, subresource, key, resourceType,
			); err != nil {
				return nil, err
			}
		}
	}
	return normalized, nil
}

// wildcardEscalationVerbs lists, by resource, the verbs Kubernetes treats as
// privilege escalation: binding or escalating a Role, and impersonating an
// identity. A "*" verb on one of these resources includes them, but
// NormalizePolicyRules does not expand "*" to them.
var wildcardEscalationVerbs = map[schema.GroupResource][]string{
	{Group: rbacv1.GroupName, Resource: "roles"}:        {"bind", "escalate"},
	{Group: rbacv1.GroupName, Resource: "clusterroles"}: {"bind", "escalate"},
	{Group: "", Resource: "serviceaccounts"}:            {"impersonate"},
	{Group: "", Resource: "users"}:                      {"impersonate"},
	{Group: "", Resource: "groups"}:                     {"impersonate"},
}

// verifyRulesAsWrittenNotEscalating is verifyRulesNotEscalating for rules that
// confer authority exactly as written -- a Role stored without normalization,
// or the Role a binding or claim mapping confers -- rather than as
// NormalizePolicyRules expands them. Kubernetes reads such a "*" verb as every
// verb, so where it applies to a resource in wildcardEscalationVerbs, the user
// bound to the context must also hold those verbs. A nil authorizer disables
// the check.
func verifyRulesAsWrittenNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	namespace string,
	rules []rbacv1.PolicyRule,
) error {
	// A wildcard resource is refused. A wildcard API group is not.
	if hasWildcardResources(rules) {
		return apierrors.NewBadRequest(
			"a rule for " + wildcardResourcesDesc + " cannot be compared with " +
				"the requester's own permissions; it must name the resource " +
				"types it applies to instead",
		)
	}
	if _, err := verifyRulesNotEscalating(ctx, authz, namespace, rules); err != nil {
		return err
	}
	if authz == nil {
		return nil
	}
	for _, rule := range rules {
		if !slices.Contains(rule.Verbs, rbacv1.VerbAll) {
			continue
		}
		names := rule.ResourceNames
		if len(names) == 0 {
			names = []string{""}
		}
		for _, group := range rule.APIGroups {
			for _, resourceType := range rule.Resources {
				resource, subresource := splitResourceType(resourceType)
				if subresource != "" {
					continue
				}
				gvr := schema.GroupVersionResource{Group: group, Resource: resource}
				for _, verb := range wildcardEscalationVerbsFor(group, resource) {
					for _, name := range names {
						if err := authorizeGrant(
							ctx,
							authz,
							verb,
							gvr,
							"", // No subresource
							client.ObjectKey{Namespace: namespace, Name: name},
							resourceType,
						); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

// wildcardResourcesDesc is how error messages name the wildcard resource.
const wildcardResourcesDesc = `every resource type ("*")`

// hasWildcardResources returns whether any of rules applies to every resource
// type, or to a subresource of every resource type. What such a rule grants
// cannot be listed, so it cannot be compared with what a requester holds.
func hasWildcardResources(rules []rbacv1.PolicyRule) bool {
	for _, rule := range rules {
		for _, resourceType := range rule.Resources {
			if resource, _ := splitResourceType(resourceType); resource == rbacv1.ResourceAll {
				return true
			}
		}
	}
	return false
}

// wildcardEscalationVerbsFor returns the verbs in wildcardEscalationVerbs that
// a "*" verb on resource in group includes. A "*" group includes every group.
func wildcardEscalationVerbsFor(group, resource string) []string {
	var verbs []string
	for gr, grVerbs := range wildcardEscalationVerbs {
		if gr.Resource == resource &&
			(group == rbacv1.APIGroupAll || gr.Group == group) {
			verbs = append(verbs, grVerbs...)
		}
	}
	slices.Sort(verbs)
	return slices.Compact(verbs)
}

// authorizeGrant checks a single granted permission against the user's own
// authority. A forbidden result is rewritten as an escalation error; any other
// error is propagated so the operation fails closed.
func authorizeGrant(
	ctx context.Context,
	authz kubernetes.Authorizer,
	verb string,
	gvr schema.GroupVersionResource,
	subresource string,
	key client.ObjectKey,
	resourceType string,
) error {
	err := authz.Authorize(ctx, verb, gvr, subresource, key)
	if err == nil {
		return nil
	}
	if apierrors.IsForbidden(err) {
		return apierrors.NewForbidden(
			gvr.GroupResource(),
			key.Name,
			fmt.Errorf(
				"requester may not grant permissions it does not hold: verb %q on resource %q",
				verb, resourceType,
			),
		)
	}
	return fmt.Errorf(
		"error verifying permission to grant verb %q on resource %q: %w",
		verb, resourceType, err,
	)
}

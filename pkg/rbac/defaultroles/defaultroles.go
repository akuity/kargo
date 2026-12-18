// Package defaultroles defines the Kargo roles that every Project receives:
// their names and the permissions each grants.
package defaultroles

import (
	"context"
	"fmt"
	"slices"

	rbacv1 "k8s.io/api/rbac/v1"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/kubernetes"
)

const (
	// AdminRoleName is the name of the default Kargo role for a Project's
	// administrators.
	AdminRoleName = "kargo-admin"
	// ViewerRoleName is the name of the default Kargo role for users who may
	// view, but not change, a Project's resources.
	ViewerRoleName = "kargo-viewer"
	// PromoterRoleName is the name of the default Kargo role for users who may
	// promote Freight, but not change a Project's pipelines.
	PromoterRoleName = "kargo-promoter"
)

// Names returns the names of the default roles.
func Names() []string {
	return []string{AdminRoleName, ViewerRoleName, PromoterRoleName}
}

// IsDefault returns true if name is the name of a default role.
func IsDefault(name string) bool {
	return slices.Contains(Names(), name)
}

// Rules returns the PolicyRules that the default role with the given name
// grants within a Project's namespace. It returns nil for any other name.
func Rules(_ context.Context, roleName string) ([]rbacv1.PolicyRule, error) {
	var rules []rbacv1.PolicyRule
	switch roleName {
	case AdminRoleName:
		rules = adminRules()
	case ViewerRoleName:
		rules = viewerRules()
	case PromoterRoleName:
		rules = promoterRules()
	default:
		return nil, nil
	}
	return rules, nil
}

// ProjectAdminClusterRoleName returns the name of the ClusterRole that is
// bound to the admin role of the named Project.
func ProjectAdminClusterRoleName(project string) string {
	return kubernetes.ShortenResourceName(
		fmt.Sprintf("kargo-project-admin-%s", project),
	)
}

// ProjectAdminClusterRules returns the cluster-scoped PolicyRules that the
// admin role of the named Project is granted in addition to Rules. Projects
// are cluster-scoped, so permission to update or delete one cannot be granted
// within its namespace.
func ProjectAdminClusterRules(project string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{{
		APIGroups:     []string{kargoapi.GroupVersion.Group},
		Resources:     []string{"projects"},
		ResourceNames: []string{project},
		Verbs:         []string{"delete", "update"},
	}}
}

// APITokensRule returns the rule that permits managing API tokens, which only
// the admin role has.
//
// API tokens are not a resource that Kubernetes serves. The API server asks
// for these permissions itself before it handles the Secret that holds a
// token, so that permissions on Secrets alone never suffice to manage one.
// Deliberately not "*": these are the only verbs the API server asks for.
//
// It is exported for the Project reconciler, which adds it to an admin Role
// that exists without it.
func APITokensRule() rbacv1.PolicyRule {
	return rbacv1.PolicyRule{
		APIGroups: []string{kargoapi.GroupVersion.Group},
		Resources: []string{rbacapi.ResourceAPITokens},
		Verbs:     []string{"create", "delete", "get", "list"},
	}
}

func adminRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{ // For viewing events; no need to create, edit, or delete them
			APIGroups: []string{""},
			Resources: []string{"events"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{ // For managing project-level credentials and other config
			APIGroups: []string{""},
			Resources: []string{"configmaps", "secrets"},
			Verbs:     []string{"*"},
		},
		{ // For managing project-level access
			// Deliberately not "*", which includes "impersonate".
			APIGroups: []string{""},
			Resources: []string{"serviceaccounts"},
			Verbs: []string{
				"create",
				"delete",
				"deletecollection",
				"get",
				"list",
				"patch",
				"update",
				"watch",
			},
		},
		{ // For managing project-level access
			// Deliberately not "*", which includes "escalate" and "bind".
			// Without those, Kubernetes refuses to let a holder of this Role
			// create or bind a Role granting permissions they don't hold.
			APIGroups: []string{rbacv1.SchemeGroupVersion.Group},
			Resources: []string{"rolebindings", "roles"},
			Verbs: []string{
				"create",
				"delete",
				"deletecollection",
				"get",
				"list",
				"patch",
				"update",
				"watch",
			},
		},
		APITokensRule(),
		{ // Full access to all mutable Kargo resource types
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"freights", "stages", "warehouses", "projectconfigs"},
			Verbs:     []string{"*"},
		},
		{ // Promote permission on all stages
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"stages"},
			Verbs:     []string{"promote"},
		},
		{ // Nearly full access to all Promotions, but they are immutable
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"promotions"},
			Verbs:     []string{"create", "delete", "get", "list", "watch", "patch"},
		},
		{ // Manual approvals involve patching Freight status
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"freights/status"},
			Verbs:     []string{"patch"},
		},
		{
			// View and delete AnalysisRuns
			APIGroups: []string{rolloutsapi.GroupVersion.Group},
			Resources: []string{"analysisruns"},
			Verbs:     []string{"delete", "get", "list", "watch"},
		},
		{ // Full access to AnalysisTemplates
			APIGroups: []string{rolloutsapi.GroupVersion.Group},
			Resources: []string{"analysistemplates"},
			Verbs:     []string{"*"},
		},
	}
}

func viewerRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "events", "serviceaccounts"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{
			APIGroups: []string{rbacv1.SchemeGroupVersion.Group},
			Resources: []string{"rolebindings", "roles"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"freights", "promotions", "stages", "warehouses", "projectconfigs"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{
			APIGroups: []string{rolloutsapi.GroupVersion.Group},
			Resources: []string{"analysisruns", "analysistemplates"},
			Verbs:     []string{"get", "list", "watch"},
		},
	}
}

func promoterRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{ // For viewing configmaps, events, and serviceaccounts
			APIGroups: []string{""},
			Resources: []string{"configmaps", "events", "serviceaccounts"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{ // For viewing project-level access
			APIGroups: []string{rbacv1.SchemeGroupVersion.Group},
			Resources: []string{"rolebindings", "roles"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{ // View access to Kargo resources
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"freights", "stages", "warehouses", "projectconfigs"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{ // Promote permission on all stages
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"stages"},
			Verbs:     []string{"promote"},
		},
		{ // Can create and view promotions
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"promotions"},
			Verbs:     []string{"create", "get", "list", "watch"},
		},
		{ // Manual approvals involve patching Freight status
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"freights/status"},
			Verbs:     []string{"patch"},
		},
		{ // View AnalysisRuns and AnalysisTemplates
			APIGroups: []string{rolloutsapi.GroupVersion.Group},
			Resources: []string{"analysisruns", "analysistemplates"},
			Verbs:     []string{"get", "list", "watch"},
		},
	}
}

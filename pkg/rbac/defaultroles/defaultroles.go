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
	"github.com/akuity/kargo/pkg/component"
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

type (
	// rulesContributorPredicate returns true if the contributor has PolicyRules
	// to contribute for the given role name.
	rulesContributorPredicate = func(context.Context, string) (bool, error)

	// rulesContributorFunc returns additional PolicyRules for a given role
	// name.
	rulesContributorFunc = func(roleName string) []rbacv1.PolicyRule

	// RulesContributorRegistration associates a predicate with a contributor
	// function.
	RulesContributorRegistration = component.PredicateBasedRegistration[
		string,
		rulesContributorPredicate,
		rulesContributorFunc,
		struct{},
	]
)

var rulesContributorRegistry = component.MustNewPredicateBasedRegistry[
	string,
	rulesContributorPredicate,
	rulesContributorFunc,
	struct{},
]()

// RegisterRulesContributor adds a contributor of PolicyRules for the default
// roles to the global registry that Rules consults. Every component that calls
// Rules must register the same contributors, at program startup, or the
// components will disagree about what the default roles grant.
func RegisterRulesContributor(reg RulesContributorRegistration) {
	rulesContributorRegistry.MustRegister(reg)
}

// Names returns the names of the default roles.
func Names() []string {
	return []string{AdminRoleName, ViewerRoleName, PromoterRoleName}
}

// IsDefault returns true if name is the name of a default role.
func IsDefault(name string) bool {
	return slices.Contains(Names(), name)
}

// Rules returns the PolicyRules that the default role with the given name
// grants within a Project's namespace: the built-in rules followed by any
// from registered contributors. It returns nil for any other name.
func Rules(ctx context.Context, roleName string) ([]rbacv1.PolicyRule, error) {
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
	contribs, err := rulesContributorRegistry.GetAll(ctx, roleName)
	if err != nil {
		return nil, fmt.Errorf(
			"error getting role rules contributors for role %q: %w",
			roleName, err,
		)
	}
	for _, contrib := range contribs {
		rules = append(rules, contrib.Value(roleName)...)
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
		{ // For managing API tokens
			// API tokens are not a resource that Kubernetes serves. The API
			// server asks for these permissions itself before it handles the
			// Secret that holds a token, so that permissions on Secrets alone
			// never suffice to manage one. Deliberately not "*": these are
			// the only verbs the API server asks for.
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{rbacapi.ResourceAPITokens},
			Verbs:     []string{"create", "delete", "get", "list"},
		},
		{ // Full access to all mutable Kargo resource types
			// PromotionRollouts and Targets are deliberately absent
			// here: only the API server creates a PromotionRollout,
			// and only the controller that manages
			// Targets creates, updates or deletes one, so no user
			// needs to write any of them. Read access is granted
			// separately, below.
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{
				"freights",
				"projectconfigs",
				"promotiontasks",
				"stages",
				"warehouses",
			},
			Verbs: []string{"*"},
		},
		{ // Read-only access to Targets
			// Targets are written through the API server by the
			// controller that manages them, with permissions of its
			// own. A user reads them to see what a Stage promotes to.
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"targets"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{ // Read-only access to PromotionRollouts
			// A user cannot create, edit, or delete one -- the API
			// server owns that, and a promotion to a target-aware Stage
			// is authorized by the promote verb on the Stage. They can
			// read one, because when a target-aware Stage stops
			// promoting, its status is where the reason lives.
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"promotionrollouts"},
			Verbs:     []string{"get", "list", "watch"},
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
			Resources: []string{
				"freights",
				"projectconfigs",
				"promotionrollouts",
				"promotions",
				"stages",
				"targets",
				"warehouses",
			},
			Verbs: []string{"get", "list", "watch"},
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
			Resources: []string{
				"freights",
				"projectconfigs",
				"promotionrollouts",
				"stages",
				"targets",
				"warehouses",
			},
			Verbs: []string{"get", "list", "watch"},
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
		{ // View AnalysisRuns and AnalysisTemplates
			APIGroups: []string{rolloutsapi.GroupVersion.Group},
			Resources: []string{"analysisruns", "analysistemplates"},
			Verbs:     []string{"get", "list", "watch"},
		},
	}
}

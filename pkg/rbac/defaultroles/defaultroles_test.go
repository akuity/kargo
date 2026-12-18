package defaultroles

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/component"
)

func TestIsDefault(t *testing.T) {
	for _, name := range Names() {
		require.True(t, IsDefault(name))
	}
	require.False(t, IsDefault("default"))
	require.False(t, IsDefault(""))
}

func TestRules(t *testing.T) {
	// Save and restore the global registry around each case.
	origRegistry := rulesContributorRegistry

	testContribution := []rbacv1.PolicyRule{{
		APIGroups: []string{"ee.kargo.akuity.io"},
		Resources: []string{"messagechannels"},
		Verbs:     []string{"*"},
	}}

	testCases := []struct {
		name     string
		setup    func()
		roleName string
		assert   func(*testing.T, []rbacv1.PolicyRule, error)
	}{
		{
			name:     "not a default role",
			roleName: "default",
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Nil(t, rules)
			},
		},
		{
			name:     "contributor predicate error propagates",
			roleName: AdminRoleName,
			setup: func() {
				rulesContributorRegistry = component.MustNewPredicateBasedRegistry[
					string,
					rulesContributorPredicate,
					rulesContributorFunc,
					struct{},
				](RulesContributorRegistration{
					Predicate: func(context.Context, string) (bool, error) {
						return false, errors.New("something went wrong")
					},
					Value: func(string) []rbacv1.PolicyRule { return nil },
				})
			},
			assert: func(t *testing.T, _ []rbacv1.PolicyRule, err error) {
				require.ErrorContains(t, err, "error getting role rules contributors")
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name:     "admin role",
			roleName: AdminRoleName,
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Equal(t, adminRules(), rules)
				requireGrants(t, rules, "", "secrets", "*")
				requireGrants(t, rules, kargoapi.GroupVersion.Group, "stages", "promote")
				for _, verb := range []string{"create", "delete", "get", "list"} {
					requireGrants(
						t,
						rules,
						kargoapi.GroupVersion.Group,
						rbacapi.ResourceAPITokens,
						verb,
					)
				}
			},
		},
		{
			name:     "viewer role",
			roleName: ViewerRoleName,
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Equal(t, viewerRules(), rules)
				for _, rule := range rules {
					require.Equal(t, []string{"get", "list", "watch"}, rule.Verbs)
					require.NotContains(t, rule.Resources, "secrets")
					require.NotContains(t, rule.Resources, rbacapi.ResourceAPITokens)
				}
			},
		},
		{
			name:     "promoter role",
			roleName: PromoterRoleName,
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Equal(t, promoterRules(), rules)
				requireGrants(t, rules, kargoapi.GroupVersion.Group, "stages", "promote")
				for _, rule := range rules {
					require.NotContains(t, rule.Resources, "secrets")
					require.NotContains(t, rule.Resources, rbacapi.ResourceAPITokens)
				}
			},
		},
		{
			name:     "contributor rules follow the built-in rules of matching roles",
			roleName: AdminRoleName,
			setup: func() {
				rulesContributorRegistry = component.MustNewPredicateBasedRegistry[
					string,
					rulesContributorPredicate,
					rulesContributorFunc,
					struct{},
				](RulesContributorRegistration{
					Predicate: func(_ context.Context, roleName string) (bool, error) {
						return roleName == AdminRoleName, nil
					},
					Value: func(string) []rbacv1.PolicyRule { return testContribution },
				})
			},
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Equal(t, append(adminRules(), testContribution...), rules)
			},
		},
		{
			name:     "contributor rules are not added to other roles",
			roleName: ViewerRoleName,
			setup: func() {
				rulesContributorRegistry = component.MustNewPredicateBasedRegistry[
					string,
					rulesContributorPredicate,
					rulesContributorFunc,
					struct{},
				](RulesContributorRegistration{
					Predicate: func(_ context.Context, roleName string) (bool, error) {
						return roleName == AdminRoleName, nil
					},
					Value: func(string) []rbacv1.PolicyRule { return testContribution },
				})
			},
			assert: func(t *testing.T, rules []rbacv1.PolicyRule, err error) {
				require.NoError(t, err)
				require.Equal(t, viewerRules(), rules)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Cleanup(func() { rulesContributorRegistry = origRegistry })
			if testCase.setup != nil {
				testCase.setup()
			}
			rules, err := Rules(t.Context(), testCase.roleName)
			testCase.assert(t, rules, err)
		})
	}
}

func TestRules_returnsFreshSlices(t *testing.T) {
	first, err := Rules(t.Context(), AdminRoleName)
	require.NoError(t, err)
	first[0].Verbs[0] = "tampered"
	second, err := Rules(t.Context(), AdminRoleName)
	require.NoError(t, err)
	require.NotEqual(t, "tampered", second[0].Verbs[0])
}

func TestProjectAdminClusterRules(t *testing.T) {
	require.Equal(
		t,
		[]rbacv1.PolicyRule{{
			APIGroups:     []string{kargoapi.GroupVersion.Group},
			Resources:     []string{"projects"},
			ResourceNames: []string{"test-project"},
			Verbs:         []string{"delete", "update"},
		}},
		ProjectAdminClusterRules("test-project"),
	)
	require.Equal(
		t,
		"kargo-project-admin-test-project",
		ProjectAdminClusterRoleName("test-project"),
	)
}

// requireGrants fails the test unless one of rules names the API group, the
// resource and the verb.
func requireGrants(
	t *testing.T,
	rules []rbacv1.PolicyRule,
	group string,
	resource string,
	verb string,
) {
	t.Helper()
	for _, rule := range rules {
		if contains(rule.APIGroups, group) &&
			contains(rule.Resources, resource) &&
			contains(rule.Verbs, verb) {
			return
		}
	}
	require.Failf(t, "missing grant", "%s %s/%s", verb, group, resource)
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

package defaultroles

import (
	"testing"

	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestIsDefault(t *testing.T) {
	for _, name := range Names() {
		require.True(t, IsDefault(name))
	}
	require.False(t, IsDefault("default"))
	require.False(t, IsDefault(""))
}

func TestRules(t *testing.T) {
	testCases := []struct {
		name     string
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
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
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

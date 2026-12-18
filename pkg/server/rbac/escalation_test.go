package rbac

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

// fakeAuthorizer is a test Authorizer. When allow is nil, everything is
// permitted; otherwise allow decides. Every call is recorded.
type fakeAuthorizer struct {
	allow func(verb string, gvr schema.GroupVersionResource, subresource string) bool
	calls []string
}

func (f *fakeAuthorizer) Authorize(
	_ context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	subresource string,
	key client.ObjectKey,
) error {
	res := gvr.Resource
	if subresource != "" {
		res += "/" + subresource
	}
	f.calls = append(f.calls, verb+" "+gvr.Group+"/"+res)
	if f.allow == nil || f.allow(verb, gvr, subresource) {
		return nil
	}
	return apierrors.NewForbidden(gvr.GroupResource(), key.Name, errors.New("not allowed"))
}

// authorizingFakeClient is both a controller-runtime client and an Authorizer,
// so NewKubernetesRolesDatabase wires the escalation check to it.
type authorizingFakeClient struct {
	client.Client
	authz *fakeAuthorizer
}

func (a *authorizingFakeClient) Authorize(
	ctx context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	subresource string,
	key client.ObjectKey,
) error {
	return a.authz.Authorize(ctx, verb, gvr, subresource, key)
}

func TestSplitResourceType(t *testing.T) {
	r, s := splitResourceType("secrets")
	require.Equal(t, "secrets", r)
	require.Empty(t, s)

	r, s = splitResourceType("freights/status")
	require.Equal(t, "freights", r)
	require.Equal(t, "status", s)
}

func TestVerifyRulesNotEscalating(t *testing.T) {
	rules := []rbacv1.PolicyRule{
		{
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"stages"},
			Verbs:     []string{"get", "promote"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{"get"},
		},
	}

	t.Run("permitted when user holds every rule", func(t *testing.T) {
		authz := &fakeAuthorizer{}
		_, err := verifyRulesNotEscalating(t.Context(), authz, testProject, rules)
		require.NoError(t, err)
		require.ElementsMatch(
			t,
			[]string{
				"get " + kargoapi.GroupVersion.Group + "/stages",
				"promote " + kargoapi.GroupVersion.Group + "/stages",
				"get /secrets",
			},
			authz.calls,
		)
	})

	t.Run("forbidden when user lacks one rule", func(t *testing.T) {
		authz := &fakeAuthorizer{
			allow: func(_ string, gvr schema.GroupVersionResource, _ string) bool {
				return gvr.Resource != "secrets" // user has no secrets access
			},
		}
		_, err := verifyRulesNotEscalating(t.Context(), authz, testProject, rules)
		require.Error(t, err)
		require.True(t, apierrors.IsForbidden(err))
		require.ErrorContains(t, err, `resource "secrets"`)
	})
}

func TestVerifyRulesAsWrittenNotEscalating(t *testing.T) {
	wildcard := func(group, resource string) []rbacv1.PolicyRule {
		return []rbacv1.PolicyRule{{
			APIGroups: []string{group},
			Resources: []string{resource},
			Verbs:     []string{"*"},
		}}
	}
	// holds returns an authorizer allowing the standard verbs on everything,
	// plus the given extra verbs.
	holds := func(extra ...string) *fakeAuthorizer {
		return &fakeAuthorizer{
			allow: func(verb string, _ schema.GroupVersionResource, _ string) bool {
				return slices.Contains(allVerbs, verb) || slices.Contains(extra, verb)
			},
		}
	}
	testCases := []struct {
		name   string
		authz  *fakeAuthorizer
		rules  []rbacv1.PolicyRule
		assert func(*testing.T, *fakeAuthorizer, error)
	}{
		{
			name:  "nil authorizer disables the check",
			rules: wildcard(rbacv1.GroupName, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "every resource type; requester holds everything",
			authz: holds("bind", "escalate", "impersonate"),
			rules: wildcard(rbacv1.GroupName, rbacv1.ResourceAll),
			assert: func(t *testing.T, a *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsBadRequest(err))
				require.ErrorContains(t, err, `every resource type ("*")`)
				require.ErrorContains(t, err, "must name the resource types")
				// Refused before anything is asked about the requester
				require.Empty(t, a.calls)
			},
		},
		{
			name:  "a subresource of every resource type",
			authz: holds(),
			rules: wildcard("", "*/status"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsBadRequest(err))
				require.ErrorContains(t, err, `every resource type ("*")`)
			},
		},
		{
			name:  "every resource type; nil authorizer",
			rules: wildcard("", rbacv1.ResourceAll),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsBadRequest(err))
			},
		},
		{
			name:  `"*" on Roles without escalate and bind`,
			authz: holds(),
			rules: wildcard(rbacv1.GroupName, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "bind" on resource "roles"`)
			},
		},
		{
			name:  `"*" on Roles with escalate and bind`,
			authz: holds("bind", "escalate"),
			rules: wildcard(rbacv1.GroupName, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  `"*" on ClusterRoles without escalate and bind`,
			authz: holds(),
			rules: wildcard(rbacv1.GroupName, "clusterroles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			name:  `"*" on ServiceAccounts without impersonate`,
			authz: holds(),
			rules: wildcard("", "serviceaccounts"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "impersonate" on resource "serviceaccounts"`)
			},
		},
		{
			name:  `"*" on ServiceAccounts with impersonate`,
			authz: holds("impersonate"),
			rules: wildcard("", "serviceaccounts"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  `"*" on Roles in every API group without escalate and bind`,
			authz: holds(),
			rules: wildcard(rbacv1.APIGroupAll, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "bind" on resource "roles"`)
			},
		},
		{
			name:  `"*" on Roles in every API group with escalate and bind`,
			authz: holds("bind", "escalate"),
			rules: wildcard(rbacv1.APIGroupAll, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  `"*" on ServiceAccounts in every API group without impersonate`,
			authz: holds(),
			rules: wildcard(rbacv1.APIGroupAll, "serviceaccounts"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "impersonate" on resource "serviceaccounts"`)
			},
		},
		{
			name:  `"*" on RoleBindings needs only the standard verbs`,
			authz: holds(),
			rules: wildcard(rbacv1.GroupName, "rolebindings"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  `"roles" in another API group needs only the standard verbs`,
			authz: holds(),
			rules: wildcard("example.com", "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "explicit verbs on Roles add nothing",
			authz: holds(),
			rules: []rbacv1.PolicyRule{{
				APIGroups: []string{rbacv1.GroupName},
				Resources: []string{"roles"},
				Verbs:     []string{"get", "update"},
			}},
			assert: func(t *testing.T, a *fakeAuthorizer, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					[]string{
						"get rbac.authorization.k8s.io/roles",
						"update rbac.authorization.k8s.io/roles",
					},
					a.calls,
				)
			},
		},
		{
			name:  "a missing standard verb is still caught",
			authz: &fakeAuthorizer{allow: func(string, schema.GroupVersionResource, string) bool { return false }},
			rules: wildcard(rbacv1.GroupName, "roles"),
			assert: func(t *testing.T, _ *fakeAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var authz kubernetes.Authorizer
			if testCase.authz != nil {
				authz = testCase.authz
			}
			err := verifyRulesAsWrittenNotEscalating(t.Context(), authz, testProject, testCase.rules)
			testCase.assert(t, testCase.authz, err)
		})
	}
}

func TestNewKubernetesRolesDatabaseWiresAuthorizer(t *testing.T) {
	plain := fake.NewClientBuilder().WithScheme(scheme).Build()

	db, ok := NewKubernetesRolesDatabase(plain, plain, RolesDatabaseConfig{}).(*rolesDatabase)
	require.True(t, ok)
	require.Nil(t, db.authorizer, "a plain client must leave the authorizer nil")

	authorizing := &authorizingFakeClient{Client: plain, authz: &fakeAuthorizer{}}
	db, ok = NewKubernetesRolesDatabase(authorizing, plain, RolesDatabaseConfig{}).(*rolesDatabase)
	require.True(t, ok)
	require.NotNil(t, db.authorizer, "a client implementing Authorizer must populate the authorizer")
}

// TestGrantRoleToUsersBlocksEscalation is the end-to-end guard: a user who
// cannot read secrets must not be able to bind an identity onto a Role that can.
func TestGrantRoleToUsersBlocksEscalation(t *testing.T) {
	secretsRole := []rbacv1.PolicyRule{{
		APIGroups: []string{""},
		Resources: []string{"secrets"},
		Verbs:     []string{"*"},
	}}
	claims := []rbacapi.Claim{{Name: "email", Values: []string{"attacker@evil.example"}}}

	newDB := func(authz *fakeAuthorizer) (RolesDatabase, client.Client) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			managedServiceAccount(nil),
			managedRole(secretsRole),
			managedRoleBinding(),
		).Build()
		return NewKubernetesRolesDatabase(
			&authorizingFakeClient{Client: c, authz: authz}, c, RolesDatabaseConfig{},
		), c
	}

	t.Run("blocked when requester lacks the role's permissions", func(t *testing.T) {
		db, c := newDB(&fakeAuthorizer{
			allow: func(_ string, gvr schema.GroupVersionResource, _ string) bool {
				return gvr.Resource != "secrets"
			},
		})
		_, err := db.GrantRoleToUsers(t.Context(), testProject, testKargoRoleName, claims)
		require.Error(t, err)
		require.True(t, apierrors.IsForbidden(err))

		// The claim must not have been written to the ServiceAccount.
		sa := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(t.Context(), objKey, sa))
		got, err := rbacapi.OIDCClaimsFromAnnotationValues(sa.Annotations)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("allowed when requester holds the role's permissions", func(t *testing.T) {
		db, c := newDB(&fakeAuthorizer{}) // permits everything
		_, err := db.GrantRoleToUsers(t.Context(), testProject, testKargoRoleName, claims)
		require.NoError(t, err)

		sa := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(t.Context(), objKey, sa))
		got, err := rbacapi.OIDCClaimsFromAnnotationValues(sa.Annotations)
		require.NoError(t, err)
		require.Equal(t, []string{"attacker@evil.example"}, got["email"])
	})
}

// TestGrantPermissionsToRoleBlocksEscalation is the end-to-end guard: a user who
// cannot read secrets must not be able to grant secrets access via a Role edit.
func TestGrantPermissionsToRoleBlocksEscalation(t *testing.T) {
	newDB := func(authz *fakeAuthorizer) (RolesDatabase, client.Client) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
			managedServiceAccount(nil),
		).Build()
		db := NewKubernetesRolesDatabase(
			&authorizingFakeClient{Client: c, authz: authz}, c, RolesDatabaseConfig{},
		)
		// A fake client has no discovery, so stub group resolution.
		rdb, ok := db.(*rolesDatabase)
		require.True(t, ok)
		rdb.resolveGroup = fakeGroupResolver
		return db, c
	}

	t.Run("blocked when requester lacks secrets", func(t *testing.T) {
		db, c := newDB(&fakeAuthorizer{
			allow: func(_ string, gvr schema.GroupVersionResource, _ string) bool {
				return gvr.Resource != "secrets"
			},
		})
		_, err := db.GrantPermissionsToRole(
			t.Context(), testProject, testKargoRoleName,
			&rbacapi.ResourceDetails{ResourceType: "secrets", Verbs: []string{"get", "list"}},
		)
		require.Error(t, err)
		require.True(t, apierrors.IsForbidden(err))
		require.ErrorContains(t, err, "may not grant permissions it does not hold")

		// The Role must not have been created as a side effect.
		err = c.Get(t.Context(), objKey, &rbacv1.Role{})
		require.True(t, apierrors.IsNotFound(err))
	})

	t.Run("allowed when requester holds the permission", func(t *testing.T) {
		db, c := newDB(&fakeAuthorizer{}) // permits everything
		_, err := db.GrantPermissionsToRole(
			t.Context(), testProject, testKargoRoleName,
			&rbacapi.ResourceDetails{ResourceType: "secrets", Verbs: []string{"get", "list"}},
		)
		require.NoError(t, err)

		role := &rbacv1.Role{}
		require.NoError(t, c.Get(t.Context(), objKey, role))
		require.Equal(
			t,
			[]rbacv1.PolicyRule{{
				APIGroups: []string{""},
				Resources: []string{"secrets"},
				Verbs:     []string{"get", "list"},
			}},
			role.Rules,
		)
	})

	// A "*" granted here is stored as the standard verbs, so the requester
	// needs only those, and the Role gains nothing more sensitive.
	for _, resourceType := range []string{"roles", "serviceaccounts"} {
		t.Run(`"*" on `+resourceType+" stores only the standard verbs", func(t *testing.T) {
			db, c := newDB(&fakeAuthorizer{
				allow: func(verb string, _ schema.GroupVersionResource, _ string) bool {
					return slices.Contains(allVerbs, verb)
				},
			})
			_, err := db.GrantPermissionsToRole(
				t.Context(), testProject, testKargoRoleName,
				&rbacapi.ResourceDetails{ResourceType: resourceType, Verbs: []string{"*"}},
			)
			require.NoError(t, err)

			role := &rbacv1.Role{}
			require.NoError(t, c.Get(t.Context(), objKey, role))
			require.Len(t, role.Rules, 1)
			require.Equal(t, allVerbs, role.Rules[0].Verbs)
		})
	}
}

// TestUpdateStoresWildcardAsStandardVerbs pins what Update accepts and stores
// for a "*" verb: the standard verbs, which are all the requester needs.
func TestUpdateStoresWildcardAsStandardVerbs(t *testing.T) {
	testCases := []struct {
		group        string
		resourceType string
	}{
		{group: rbacv1.GroupName, resourceType: "roles"},
		{group: "", resourceType: "serviceaccounts"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.resourceType, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				managedServiceAccount(nil),
			).Build()
			authz := &fakeAuthorizer{
				allow: func(verb string, _ schema.GroupVersionResource, _ string) bool {
					return slices.Contains(allVerbs, verb)
				},
			}
			db := NewKubernetesRolesDatabase(
				&authorizingFakeClient{Client: c, authz: authz}, c, RolesDatabaseConfig{},
			)
			_, err := db.Update(t.Context(), &rbacapi.Role{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: testProject,
					Name:      testKargoRoleName,
				},
				Rules: []rbacv1.PolicyRule{{
					APIGroups: []string{testCase.group},
					Resources: []string{testCase.resourceType},
					Verbs:     []string{"*"},
				}},
			})
			require.NoError(t, err)

			role := &rbacv1.Role{}
			require.NoError(t, c.Get(t.Context(), objKey, role))
			require.Len(t, role.Rules, 1)
			require.Equal(t, allVerbs, role.Rules[0].Verbs)
		})
	}
}

package rbac

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
)

// holdsAllBut returns a fakeAuthorizer decision that permits everything except
// the named resource.
func holdsAllBut(
	resource string,
) func(string, schema.GroupVersionResource, string) bool {
	return func(_ string, gvr schema.GroupVersionResource, _ string) bool {
		return gvr.Resource != resource
	}
}

func holdsNone(string, schema.GroupVersionResource, string) bool {
	return false
}

// claimMappingScheme knows Projects, which the default role half of the check
// reads.
func claimMappingScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(s))
	require.NoError(t, rbacv1.AddToScheme(s))
	require.NoError(t, kargoapi.AddToScheme(s))
	return s
}

func testProjectObj() *kargoapi.Project {
	return &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: testProject}}
}

func TestVerifyClaimMappingNotEscalating(t *testing.T) {
	const notAProject = "not-a-project"

	secretsRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "secrets"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{"get"},
		}},
	}
	bindingFor := func(saName string) *rbacv1.RoleBinding {
		return &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testProject,
				Name:      "any-name-" + saName,
			},
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     secretsRole.Name,
			},
			Subjects: []rbacv1.Subject{{
				Kind:      rbacv1.ServiceAccountKind,
				Namespace: testProject,
				Name:      saName,
			}},
		}
	}

	// A "*" verb on ServiceAccounts, conferred as written, includes
	// "impersonate".
	wildcardRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "wildcard"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""},
			Resources: []string{"serviceaccounts"},
			Verbs:     []string{rbacv1.VerbAll},
		}},
	}
	wildcardBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject,
			Name:      "wildcard",
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     wildcardRole.Name,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: testProject,
			Name:      testKargoRoleName,
		}},
	}

	testCases := []struct {
		name      string
		authz     *fakeAuthorizer
		noAuthz   bool
		objects   []client.Object
		scheme    *runtime.Scheme
		namespace string
		saName    string
		assert    func(*testing.T, error)
	}{
		{
			name:      "nil authorizer disables the check",
			noAuthz:   true,
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "ServiceAccount bound to nothing confers nothing",
			authz:     &fakeAuthorizer{allow: holdsNone},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "bound to a Role the requester lacks",
			authz: &fakeAuthorizer{allow: holdsAllBut("secrets")},
			objects: []client.Object{
				testProjectObj(), secretsRole, bindingFor(testKargoRoleName),
			},
			namespace: testProject,
			saName:    testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "secrets"`)
			},
		},
		{
			name:  "bound to a Role the requester holds",
			authz: &fakeAuthorizer{},
			objects: []client.Object{
				testProjectObj(), secretsRole, bindingFor(testKargoRoleName),
			},
			namespace: testProject,
			saName:    testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// The controller will restore the Role and RoleBinding, so their
			// absence must not let the mapping through.
			name:      "default role with nothing bound yet; requester holds nothing",
			authz:     &fakeAuthorizer{allow: holdsNone},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.ViewerRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			name:      "default role; requester lacks one of its permissions",
			authz:     &fakeAuthorizer{allow: holdsAllBut("secrets")},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "secrets"`)
			},
		},
		{
			// The admin role is also bound to a ClusterRole for its own Project.
			name:      "admin role; requester may not update or delete the Project",
			authz:     &fakeAuthorizer{allow: holdsAllBut("projects")},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "projects"`)
			},
		},
		{
			// The API server's authorizer considers the ServiceAccounts in a
			// Project's namespace only when asked about a Project by its full
			// group, version and resource.
			name: "admin role; the Project is asked about by API version",
			authz: &fakeAuthorizer{
				allow: func(_ string, gvr schema.GroupVersionResource, _ string) bool {
					return gvr.Resource != "projects" ||
						gvr == kargoapi.GroupVersion.WithResource("projects")
				},
			},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// The same holds for the ClusterRole the controller binds to the
			// admin role's ServiceAccount.
			name: "admin role; the Project's ClusterRole is asked about by API version",
			authz: &fakeAuthorizer{
				allow: func(_ string, gvr schema.GroupVersionResource, _ string) bool {
					return gvr.Resource != "projects" ||
						gvr == kargoapi.GroupVersion.WithResource("projects")
				},
			},
			objects: []client.Object{
				testProjectObj(),
				&rbacv1.ClusterRole{
					ObjectMeta: metav1.ObjectMeta{
						Name: defaultroles.ProjectAdminClusterRoleName(testProject),
					},
					Rules: defaultroles.ProjectAdminClusterRules(testProject),
				},
				&rbacv1.ClusterRoleBinding{
					ObjectMeta: metav1.ObjectMeta{
						Name: defaultroles.ProjectAdminClusterRoleName(testProject),
					},
					RoleRef: rbacv1.RoleRef{
						APIGroup: rbacv1.GroupName,
						Kind:     "ClusterRole",
						Name:     defaultroles.ProjectAdminClusterRoleName(testProject),
					},
					Subjects: []rbacv1.Subject{{
						Kind:      "ServiceAccount",
						Name:      defaultroles.AdminRoleName,
						Namespace: testProject,
					}},
				},
			},
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: `bound Role has "*" on ServiceAccounts; requester lacks impersonate`,
			authz: &fakeAuthorizer{
				allow: func(verb string, _ schema.GroupVersionResource, _ string) bool {
					return verb != "impersonate"
				},
			},
			objects:   []client.Object{wildcardRole, wildcardBinding},
			namespace: testProject,
			saName:    testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "impersonate"`)
			},
		},
		{
			name:      "viewer role does not require permissions on the Project",
			authz:     &fakeAuthorizer{allow: holdsAllBut("projects")},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.ViewerRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "default role; requester holds everything",
			authz:     &fakeAuthorizer{},
			objects:   []client.Object{testProjectObj()},
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// Extra bindings on a default role's ServiceAccount count too.
			name:  "default role with an extra binding the requester lacks",
			authz: &fakeAuthorizer{allow: holdsAllBut("secrets")},
			objects: []client.Object{
				testProjectObj(),
				secretsRole,
				bindingFor(defaultroles.ViewerRoleName),
			},
			namespace: testProject,
			saName:    defaultroles.ViewerRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "secrets"`)
			},
		},
		{
			// Nothing maintains default roles outside a Project's namespace.
			name:      "default role's name in a namespace that is not a Project's",
			authz:     &fakeAuthorizer{allow: holdsNone},
			namespace: notAProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "error looking up the Project fails closed",
			authz: &fakeAuthorizer{},
			// This scheme does not know Projects, so the lookup errors.
			scheme:    scheme,
			namespace: testProject,
			saName:    defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error getting Project")
				require.False(t, apierrors.IsForbidden(err))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s := testCase.scheme
			if s == nil {
				s = claimMappingScheme(t)
			}
			resolver := fake.NewClientBuilder().
				WithScheme(s).
				WithObjects(testCase.objects...).
				Build()
			var err error
			if testCase.noAuthz {
				err = VerifyClaimMappingNotEscalating(
					t.Context(), nil, resolver, nil,
					testCase.namespace, testCase.saName,
				)
			} else {
				err = VerifyClaimMappingNotEscalating(
					t.Context(), testCase.authz, resolver, nil,
					testCase.namespace, testCase.saName,
				)
			}
			testCase.assert(t, err)
		})
	}
}

func TestVerifyClaimMappingNotEscalating_nilResolver(t *testing.T) {
	err := VerifyClaimMappingNotEscalating(
		t.Context(), &fakeAuthorizer{}, nil, nil, testProject, testKargoRoleName,
	)
	require.ErrorContains(t, err, "no client available")
}

func TestClaimsAdded(t *testing.T) {
	testCases := []struct {
		name     string
		existing map[string][]string
		updated  map[string][]string
		expected bool
	}{
		{
			name: "both empty",
		},
		{
			name:     "claims removed",
			existing: map[string][]string{"email": {"a@example.com", "b@example.com"}},
			updated:  map[string][]string{"email": {"a@example.com"}},
		},
		{
			name:     "all claims removed",
			existing: map[string][]string{"email": {"a@example.com"}},
		},
		{
			name:     "unchanged, in another order and with whitespace",
			existing: map[string][]string{"email": {"a@example.com", "b@example.com"}},
			updated:  map[string][]string{"email": {" b@example.com", "a@example.com "}},
		},
		{
			name:     "empty values add nothing",
			existing: map[string][]string{"email": {"a@example.com"}},
			updated:  map[string][]string{"email": {"a@example.com", " "}, "groups": {""}},
		},
		{
			name:     "new value for an existing claim name",
			existing: map[string][]string{"email": {"a@example.com"}},
			updated:  map[string][]string{"email": {"a@example.com", "b@example.com"}},
			expected: true,
		},
		{
			name:     "new claim name",
			existing: map[string][]string{"email": {"a@example.com"}},
			updated:  map[string][]string{"email": {"a@example.com"}, "groups": {"devs"}},
			expected: true,
		},
		{
			name:     "same value under another claim name",
			existing: map[string][]string{"email": {"a@example.com"}},
			updated:  map[string][]string{"sub": {"a@example.com"}},
			expected: true,
		},
		{
			name:     "first claim",
			updated:  map[string][]string{"email": {"a@example.com"}},
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.expected,
				ClaimsAdded(testCase.existing, testCase.updated),
			)
		})
	}
}

// newEscalationTestDB returns a roles database whose requester is decided by
// authz, over a client holding objects and a Project named testProject.
func newEscalationTestDB(
	t *testing.T,
	authz *fakeAuthorizer,
	objects ...client.Object,
) (RolesDatabase, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().
		WithScheme(claimMappingScheme(t)).
		WithObjects(append(objects, testProjectObj())...).
		Build()
	db := NewKubernetesRolesDatabase(
		&authorizingFakeClient{Client: c, authz: authz}, RolesDatabaseConfig{},
	)
	rdb, ok := db.(*rolesDatabase)
	require.True(t, ok)
	rdb.resolveGroup = fakeGroupResolver
	return db, c
}

func claimsOf(t *testing.T, c client.Client, key client.ObjectKey) map[string][]string {
	t.Helper()
	sa := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(t.Context(), key, sa))
	claims, err := rbacapi.OIDCClaimsFromAnnotationValues(sa.Annotations)
	require.NoError(t, err)
	return claims
}

// emptiedAdminRoleObjects returns the kargo-admin role's resources with every
// rule removed from its Role.
func emptiedAdminRoleObjects() []client.Object {
	const name = defaultroles.AdminRoleName
	meta := metav1.ObjectMeta{
		Namespace: testProject,
		Name:      name,
		Annotations: map[string]string{
			rbacapi.AnnotationKeyManaged: rbacapi.AnnotationValueTrue,
		},
	}
	return []client.Object{
		&corev1.ServiceAccount{ObjectMeta: meta},
		&rbacv1.Role{ObjectMeta: meta},
		&rbacv1.RoleBinding{
			ObjectMeta: meta,
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     name,
			},
			Subjects: []rbacv1.Subject{{
				Kind:      rbacv1.ServiceAccountKind,
				Namespace: testProject,
				Name:      name,
			}},
		},
	}
}

func TestUpdateBlocksClaimMappingEscalation(t *testing.T) {
	secretsRules := []rbacv1.PolicyRule{{
		APIGroups: []string{""},
		Resources: []string{"secrets"},
		Verbs:     []string{"get"},
	}}
	attacker := []rbacapi.Claim{{Name: "email", Values: []string{"attacker@evil.example"}}}
	existing := map[string]string{
		rbacapi.AnnotationKeyOIDCClaims: `{"email":["someone@example.com"]}`,
	}

	t.Run("adding a user to a Role the requester does not hold", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("secrets")},
			managedServiceAccount(nil),
			managedRole(secretsRules),
			managedRoleBinding(),
		)
		// The update removes every rule, so the rules it sets are no obstacle.
		_, err := db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
		})
		require.True(t, apierrors.IsForbidden(err))
		// Nothing was written.
		require.Empty(t, claimsOf(t, c, objKey))
		role := &rbacv1.Role{}
		require.NoError(t, c.Get(t.Context(), objKey, role))
		require.Equal(t, secretsRules, role.Rules)
	})

	t.Run("adding a user to a Role the requester holds", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{},
			managedServiceAccount(nil),
			managedRole(secretsRules),
			managedRoleBinding(),
		)
		_, err := db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
			Rules:      secretsRules,
		})
		require.NoError(t, err)
		require.Equal(t, []string{"attacker@evil.example"}, claimsOf(t, c, objKey)["email"])
	})

	t.Run("changing rules without adding a user", func(t *testing.T) {
		// The requester does not hold the Role's existing rules, but maps no
		// one new and sets no rules it lacks.
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("secrets")},
			managedServiceAccount(existing),
			managedRole(secretsRules),
			managedRoleBinding(),
		)
		_, err := db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     []rbacapi.Claim{{Name: "email", Values: []string{"someone@example.com"}}},
		})
		require.NoError(t, err)
		require.Equal(t, []string{"someone@example.com"}, claimsOf(t, c, objKey)["email"])
		role := &rbacv1.Role{}
		require.NoError(t, c.Get(t.Context(), objKey, role))
		require.Empty(t, role.Rules)
	})

	t.Run("replacing claims that cannot be read", func(t *testing.T) {
		unreadable := map[string]string{rbacapi.AnnotationKeyOIDCClaims: "not json"}
		// Unreadable claims map no one, so every claim in the update is new.
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("secrets")},
			managedServiceAccount(unreadable),
			managedRole(secretsRules),
			managedRoleBinding(),
		)
		_, err := db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
		})
		require.True(t, apierrors.IsForbidden(err))
		sa := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(t.Context(), objKey, sa))
		require.Equal(t, unreadable, sa.Annotations)

		// A requester who holds what the Role grants can repair them.
		db, c = newEscalationTestDB(
			t,
			&fakeAuthorizer{},
			managedServiceAccount(unreadable),
			managedRole(secretsRules),
			managedRoleBinding(),
		)
		_, err = db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
			Rules:      secretsRules,
		})
		require.NoError(t, err)
		require.Equal(t, []string{"attacker@evil.example"}, claimsOf(t, c, objKey)["email"])
	})

	t.Run("adding a user to an emptied default role", func(t *testing.T) {
		// The Role has no rules left, but the controller will restore them.
		objects := emptiedAdminRoleObjects()
		db, c := newEscalationTestDB(
			t, &fakeAuthorizer{allow: holdsAllBut("secrets")}, objects...,
		)
		_, err := db.Update(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testProject,
				Name:      defaultroles.AdminRoleName,
			},
			Claims: attacker,
		})
		require.True(t, apierrors.IsForbidden(err))
		require.Empty(t, claimsOf(
			t, c,
			client.ObjectKey{Namespace: testProject, Name: defaultroles.AdminRoleName},
		))
	})
}

func TestCreateBlocksClaimMappingEscalation(t *testing.T) {
	attacker := []rbacapi.Claim{{Name: "email", Values: []string{"attacker@evil.example"}}}

	t.Run("recreating a default role with a user mapped", func(t *testing.T) {
		db, c := newEscalationTestDB(t, &fakeAuthorizer{allow: holdsAllBut("secrets")})
		_, err := db.Create(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testProject,
				Name:      defaultroles.AdminRoleName,
			},
			Claims: attacker,
		})
		require.True(t, apierrors.IsForbidden(err))
		err = c.Get(
			t.Context(),
			client.ObjectKey{Namespace: testProject, Name: defaultroles.AdminRoleName},
			&corev1.ServiceAccount{},
		)
		require.True(t, apierrors.IsNotFound(err))
	})

	t.Run("a binding already names the new Role's ServiceAccount", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("secrets")},
			&rbacv1.Role{
				ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "secrets"},
				Rules: []rbacv1.PolicyRule{{
					APIGroups: []string{""},
					Resources: []string{"secrets"},
					Verbs:     []string{"get"},
				}},
			},
			&rbacv1.RoleBinding{
				ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "waiting"},
				RoleRef: rbacv1.RoleRef{
					APIGroup: rbacv1.GroupName,
					Kind:     "Role",
					Name:     "secrets",
				},
				Subjects: []rbacv1.Subject{{
					Kind:      rbacv1.ServiceAccountKind,
					Namespace: testProject,
					Name:      testKargoRoleName,
				}},
			},
		)
		_, err := db.Create(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
		})
		require.True(t, apierrors.IsForbidden(err))
		require.True(t, apierrors.IsNotFound(
			c.Get(t.Context(), objKey, &corev1.ServiceAccount{}),
		))
	})

	t.Run("a new Role with a user mapped and nothing else bound", func(t *testing.T) {
		db, c := newEscalationTestDB(t, &fakeAuthorizer{allow: holdsNone})
		_, err := db.Create(t.Context(), &rbacapi.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testKargoRoleName},
			Claims:     attacker,
		})
		require.NoError(t, err)
		require.Equal(t, []string{"attacker@evil.example"}, claimsOf(t, c, objKey)["email"])
	})
}

func TestGrantRoleToUsersBlocksDefaultRoleEscalation(t *testing.T) {
	attacker := []rbacapi.Claim{{Name: "email", Values: []string{"attacker@evil.example"}}}
	adminKey := client.ObjectKey{Namespace: testProject, Name: defaultroles.AdminRoleName}

	t.Run("emptied default role", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("secrets")},
			emptiedAdminRoleObjects()...,
		)
		_, err := db.GrantRoleToUsers(
			t.Context(), testProject, defaultroles.AdminRoleName, attacker,
		)
		require.True(t, apierrors.IsForbidden(err))
		require.Empty(t, claimsOf(t, c, adminKey))
	})

	t.Run("admin role's permissions on the Project itself", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{allow: holdsAllBut("projects")},
			emptiedAdminRoleObjects()...,
		)
		_, err := db.GrantRoleToUsers(
			t.Context(), testProject, defaultroles.AdminRoleName, attacker,
		)
		require.True(t, apierrors.IsForbidden(err))
		require.Empty(t, claimsOf(t, c, adminKey))
	})

	t.Run("requester holds everything the default role grants", func(t *testing.T) {
		db, c := newEscalationTestDB(
			t,
			&fakeAuthorizer{},
			emptiedAdminRoleObjects()...,
		)
		_, err := db.GrantRoleToUsers(
			t.Context(), testProject, defaultroles.AdminRoleName, attacker,
		)
		require.NoError(t, err)
		require.Equal(t, []string{"attacker@evil.example"}, claimsOf(t, c, adminKey)["email"])
	})
}

// internalClientFake is a client that, like the API server's authorizing
// client, wraps another that is not subject to the requester's permissions.
type internalClientFake struct {
	client.Client
	internal client.WithWatch
}

func (i *internalClientFake) InternalClient() client.WithWatch {
	return i.internal
}

func TestRolesDatabase_resolver(t *testing.T) {
	internal := fake.NewClientBuilder().Build()
	outer := &internalClientFake{
		Client:   fake.NewClientBuilder().Build(),
		internal: internal,
	}
	db, ok := NewKubernetesRolesDatabase(outer, RolesDatabaseConfig{}).(*rolesDatabase)
	require.True(t, ok)
	require.Same(t, internal, db.resolver())

	plain := fake.NewClientBuilder().Build()
	db, ok = NewKubernetesRolesDatabase(plain, RolesDatabaseConfig{}).(*rolesDatabase)
	require.True(t, ok)
	require.Same(t, plain, db.resolver())
}

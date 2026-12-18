package rbac

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
)

func TestVerifyDefaultRoleBindingNotEscalating(t *testing.T) {
	const notAProject = "not-a-project"
	roleRef := func(kind, name string) rbacv1.RoleRef {
		return rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind, Name: name}
	}
	testCases := []struct {
		name       string
		authz      *fakeAuthorizer
		noAuthz    bool
		noResolver bool
		objects    []client.Object
		namespace  string
		roleRef    rbacv1.RoleRef
		assert     func(*testing.T, error)
	}{
		{
			name:      "nil authorizer disables the check",
			noAuthz:   true,
			namespace: testProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "ClusterRole sharing a default role's name",
			authz:     &fakeAuthorizer{allow: holdsNone},
			namespace: testProject,
			roleRef:   roleRef("ClusterRole", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "Role that is not a default role's",
			authz:     &fakeAuthorizer{allow: holdsNone},
			namespace: testProject,
			roleRef:   roleRef("Role", testKargoRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:       "no resolver fails closed",
			authz:      &fakeAuthorizer{},
			noResolver: true,
			namespace:  testProject,
			roleRef:    roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "no client available")
			},
		},
		{
			name:      "default role's name outside a Project",
			authz:     &fakeAuthorizer{allow: holdsNone},
			namespace: notAProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:  "default role's name in an unlabeled namespace",
			authz: &fakeAuthorizer{allow: holdsNone},
			objects: []client.Object{
				&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: notAProject}},
			},
			namespace: notAProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// A Project of the namespace's name would take the namespace over
			// as it is.
			name:  "default role's name in a namespace awaiting a Project",
			authz: &fakeAuthorizer{allow: holdsAllBut("secrets")},
			objects: []client.Object{&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: notAProject,
					Labels: map[string]string{
						kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
					},
				},
			}},
			namespace: notAProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			// No Role exists at all: what matters is what the controller will
			// put there.
			name:      "requester lacks something the controller grants the role",
			authz:     &fakeAuthorizer{allow: holdsAllBut("secrets")},
			namespace: testProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "secrets"`)
			},
		},
		{
			name:      "viewer role is checked against the viewer's rules",
			authz:     &fakeAuthorizer{allow: holdsAllBut("stages")},
			namespace: testProject,
			roleRef:   roleRef("Role", defaultroles.ViewerRoleName),
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			// Binding to the Role confers nothing cluster-wide, so permissions
			// on the Project itself are not required.
			name:      "requester holds everything the controller grants the role",
			authz:     &fakeAuthorizer{allow: holdsAllBut("projects")},
			namespace: testProject,
			roleRef:   roleRef("Role", defaultroles.AdminRoleName),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var resolver client.Reader
			if !testCase.noResolver {
				resolver = fake.NewClientBuilder().
					WithScheme(claimMappingScheme(t)).
					WithObjects(append(testCase.objects, testProjectObj())...).
					Build()
			}
			var err error
			if testCase.noAuthz {
				err = VerifyDefaultRoleBindingNotEscalating(
					t.Context(),
					nil,
					resolver,
					testCase.namespace,
					testCase.roleRef,
				)
			} else {
				err = VerifyDefaultRoleBindingNotEscalating(
					t.Context(),
					testCase.authz,
					resolver,
					testCase.namespace,
					testCase.roleRef,
				)
			}
			testCase.assert(t, err)
		})
	}
}

// TestVerifyResourceNotEscalating_defaultRoleBinding covers a RoleBinding that
// references the emptied Role of a default role: the Role confers nothing
// now, but will once the controller restores it.
func TestVerifyResourceNotEscalating_defaultRoleBinding(t *testing.T) {
	emptied := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject,
			Name:      defaultroles.AdminRoleName,
		},
	}
	binding := toUnstructured(t, &rbacv1.RoleBinding{
		TypeMeta: metav1.TypeMeta{
			APIVersion: rbacv1.SchemeGroupVersion.String(),
			Kind:       "RoleBinding",
		},
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "extra"},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     defaultroles.AdminRoleName,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: testProject,
			Name:      "attacker",
		}},
	})
	resolver := fake.NewClientBuilder().
		WithScheme(claimMappingScheme(t)).
		WithObjects(testProjectObj(), emptied).
		Build()

	err := VerifyResourceNotEscalating(
		t.Context(),
		&fakeAuthorizer{allow: holdsAllBut("secrets")},
		resolver,
		nil,
		binding,
	)
	require.True(t, apierrors.IsForbidden(err))

	require.NoError(t, VerifyResourceNotEscalating(
		t.Context(),
		&fakeAuthorizer{},
		resolver,
		nil,
		binding,
	))
}

func TestSubjectsReferenceServiceAccount_userSubject(t *testing.T) {
	testCases := []struct {
		name     string
		subject  rbacv1.Subject
		expected bool
	}{
		{
			name: "User bearing the ServiceAccount's username",
			subject: rbacv1.Subject{
				Kind: rbacv1.UserKind,
				Name: "system:serviceaccount:" + testProject + ":" + testKargoRoleName,
			},
			expected: true,
		},
		{
			name: "User bearing another ServiceAccount's username",
			subject: rbacv1.Subject{
				Kind: rbacv1.UserKind,
				Name: "system:serviceaccount:other:" + testKargoRoleName,
			},
		},
		{
			name: "User bearing the ServiceAccount's bare name",
			subject: rbacv1.Subject{
				Kind: rbacv1.UserKind,
				Name: testKargoRoleName,
			},
		},
		{
			name: "Group of the namespace's ServiceAccounts",
			subject: rbacv1.Subject{
				Kind: rbacv1.GroupKind,
				Name: "system:serviceaccounts:" + testProject,
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(
				t,
				testCase.expected,
				subjectsReferenceServiceAccount(
					[]rbacv1.Subject{testCase.subject},
					testProject,
					testProject,
					testKargoRoleName,
				),
			)
		})
	}
}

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
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
)

const (
	testAPITokenName  = "fake-token"
	apiTokensCallBase = " " + "kargo.akuity.io/apitokens"
)

// holdsOnly returns a fakeAuthorizer decision that permits nothing except the
// named resources.
func holdsOnly(
	resources ...string,
) func(string, schema.GroupVersionResource, string) bool {
	return func(_ string, gvr schema.GroupVersionResource, _ string) bool {
		return slices.Contains(resources, gvr.Resource)
	}
}

// requireNoSecretsAsked fails if the requester's permissions on Secrets were
// ever consulted: permission to manage API tokens must not turn on them.
func requireNoSecretsAsked(t *testing.T, authz *fakeAuthorizer) {
	t.Helper()
	for _, call := range authz.calls {
		require.NotContains(t, call, "/secrets")
	}
}

// apiTokenTestDatabase returns a rolesDatabase wired the way the API server
// wires it: client is an authorizing client and internalClient is the API
// server's own. Both see the same objects. The authorizing client fails any
// operation on a Secret, so a passing test proves that Secrets are handled
// with the API server's own client and that the requester's permissions on
// Secrets are never consulted.
func apiTokenTestDatabase(
	t *testing.T,
	authz *fakeAuthorizer,
	objects ...client.Object,
) (*rolesDatabase, client.Client) {
	t.Helper()
	internalClient := fake.NewClientBuilder().
		WithScheme(claimMappingScheme(t)).
		WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			// Kubernetes populates a token Secret asynchronously. The fake
			// client does not, so do it on read.
			Get: func(
				ctx context.Context,
				c client.WithWatch,
				key client.ObjectKey,
				obj client.Object,
				opts ...client.GetOption,
			) error {
				if err := c.Get(ctx, key, obj, opts...); err != nil {
					return err
				}
				if s, ok := obj.(*corev1.Secret); ok &&
					s.Type == corev1.SecretTypeServiceAccountToken &&
					len(s.Data) == 0 {
					s.Data = map[string][]byte{"token": []byte("fake-token-value")}
				}
				return nil
			},
		}).
		Build()
	errSecret := errors.New("Secrets must not be handled as the requester")
	asRequester := interceptor.NewClient(internalClient, interceptor.Funcs{
		Get: func(
			ctx context.Context,
			c client.WithWatch,
			key client.ObjectKey,
			obj client.Object,
			opts ...client.GetOption,
		) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return errSecret
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(
			ctx context.Context,
			c client.WithWatch,
			list client.ObjectList,
			opts ...client.ListOption,
		) error {
			if _, ok := list.(*corev1.SecretList); ok {
				return errSecret
			}
			return c.List(ctx, list, opts...)
		},
		Create: func(
			ctx context.Context,
			c client.WithWatch,
			obj client.Object,
			opts ...client.CreateOption,
		) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return errSecret
			}
			return c.Create(ctx, obj, opts...)
		},
		Delete: func(
			ctx context.Context,
			c client.WithWatch,
			obj client.Object,
			opts ...client.DeleteOption,
		) error {
			if _, ok := obj.(*corev1.Secret); ok {
				return errSecret
			}
			return c.Delete(ctx, obj, opts...)
		},
	})
	db, ok := NewKubernetesRolesDatabase(
		&internalFakeClient{
			authorizingFakeClient: &authorizingFakeClient{
				Client: asRequester,
				authz:  authz,
			},
			internal: internalClient,
		},
		RolesDatabaseConfig{KargoNamespace: testKargoNamespace},
	).(*rolesDatabase)
	require.True(t, ok)
	return db, internalClient
}

// internalFakeClient is an authorizingFakeClient that, like the API server's
// authorizing client, also gives access to the API server's own client.
type internalFakeClient struct {
	*authorizingFakeClient
	internal client.WithWatch
}

func (c *internalFakeClient) InternalClient() client.WithWatch {
	return c.internal
}

const testKargoNamespace = "fake-kargo-namespace"

func testRoleServiceAccount(namespace string) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace,
		Name:      testRoleName,
		UID:       types.UID("fake-sa-uid"),
		Annotations: map[string]string{
			rbacapi.AnnotationKeyManaged: rbacapi.AnnotationValueTrue,
		},
	}}
}

func testAPITokenSecret(namespace string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      testAPITokenName,
			Labels: map[string]string{
				rbacapi.LabelKeyAPIToken: rbacapi.LabelValueTrue,
			},
			Annotations: map[string]string{
				"kubernetes.io/service-account.name": testRoleName,
				rbacapi.AnnotationKeyManaged:         rbacapi.AnnotationValueTrue,
			},
		},
		Type: corev1.SecretTypeServiceAccountToken,
		Data: map[string][]byte{"token": []byte("fake-token-value")},
	}
}

// testOtherSecret is a Secret that is not an API token. No API token
// operation may touch it or reveal anything about it.
func testOtherSecret(name string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: name},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"password": []byte("fake-password")},
	}
}

func Test_rolesDatabase_apiTokenClient(t *testing.T) {
	asRequester := fake.NewClientBuilder().Build()
	internalClient := fake.NewClientBuilder().Build()
	testCases := []struct {
		name   string
		authz  *fakeAuthorizer
		assert func(*testing.T, *fakeAuthorizer, client.Client, error)
	}{
		{
			// Nothing stands between the requester and c.client, so there is
			// nothing to bypass.
			name: "no authorizer",
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				c client.Client,
				err error,
			) {
				require.NoError(t, err)
				require.Same(t, asRequester, c)
			},
		},
		{
			name:  "requester lacks the permission",
			authz: &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				c client.Client,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.Nil(t, c)
				require.Equal(t, []string{"create" + apiTokensCallBase}, authz.calls)
			},
		},
		{
			// Permissions on Secrets are neither necessary nor consulted.
			name:  "requester holds the permission and nothing else",
			authz: &fakeAuthorizer{allow: holdsOnly(rbacapi.ResourceAPITokens)},
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				c client.Client,
				err error,
			) {
				require.NoError(t, err)
				require.Same(t, internalClient, c)
				require.Equal(t, []string{"create" + apiTokensCallBase}, authz.calls)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := &rolesDatabase{client: asRequester}
			if testCase.authz != nil {
				db.client = &internalFakeClient{
					authorizingFakeClient: &authorizingFakeClient{
						Client: asRequester,
						authz:  testCase.authz,
					},
					internal: internalClient,
				}
				db.authorizer = testCase.authz
			}
			c, err := db.apiTokenClient(
				t.Context(),
				"create",
				testProject,
				testAPITokenName,
			)
			testCase.assert(t, testCase.authz, c, err)
		})
	}
}

func Test_rolesDatabase_CreateAPIToken_authorized(t *testing.T) {
	// A Role and RoleBinding giving the role's ServiceAccount something the
	// requester may or may not hold.
	stagesRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testRoleName},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{kargoapi.GroupVersion.Group},
			Resources: []string{"stages"},
			Verbs:     []string{"promote"},
		}},
	}
	stagesBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: testRoleName},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     stagesRole.Name,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: testProject,
			Name:      testRoleName,
		}},
	}
	testCases := []struct {
		name        string
		authz       *fakeAuthorizer
		systemLevel bool
		objects     []client.Object
		assert      func(*testing.T, *fakeAuthorizer, client.Client, *corev1.Secret, error)
	}{
		{
			// Everything short of the permission itself, permissions on
			// Secrets included
			name:  "requester lacks the permission",
			authz: &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			objects: []client.Object{
				testRoleServiceAccount(testProject), stagesRole, stagesBinding,
			},
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, rbacapi.ResourceAPITokens)
				require.Nil(t, tokenSecret)
				secrets := &corev1.SecretList{}
				require.NoError(t, internalClient.List(t.Context(), secrets))
				require.Empty(t, secrets.Items)
			},
		},
		{
			name: "role holds a permission the requester lacks",
			authz: &fakeAuthorizer{
				allow: func(verb string, _ schema.GroupVersionResource, _ string) bool {
					return verb != "promote"
				},
			},
			objects: []client.Object{
				testRoleServiceAccount(testProject), stagesRole, stagesBinding,
			},
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `verb "promote"`)
				require.Nil(t, tokenSecret)
				secrets := &corev1.SecretList{}
				require.NoError(t, internalClient.List(t.Context(), secrets))
				require.Empty(t, secrets.Items)
			},
		},
		{
			name:  "a Secret that is not an API token has the name",
			authz: &fakeAuthorizer{},
			objects: []client.Object{
				testRoleServiceAccount(testProject),
				testOtherSecret(testAPITokenName),
			},
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsAlreadyExists(err))
				require.Nil(t, tokenSecret)
				// The other Secret is as it was
				other := &corev1.Secret{}
				require.NoError(
					t,
					internalClient.Get(
						t.Context(),
						client.ObjectKey{Namespace: testProject, Name: testAPITokenName},
						other,
					),
				)
				require.Equal(t, corev1.SecretTypeOpaque, other.Type)
				require.Equal(t, []byte("fake-password"), other.Data["password"])
			},
		},
		{
			// Permissions on Secrets are neither necessary nor consulted.
			name: "requester holds the permission and the role's, but none on Secrets",
			authz: &fakeAuthorizer{
				allow: holdsAllBut("secrets"),
			},
			objects: []client.Object{
				testRoleServiceAccount(testProject), stagesRole, stagesBinding,
			},
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.NoError(t, err)
				require.Contains(t, authz.calls, "create"+apiTokensCallBase)
				requireNoSecretsAsked(t, authz)
				// The one time the token is not redacted
				require.Equal(t, []byte("fake-token-value"), tokenSecret.Data["token"])
				stored := &corev1.Secret{}
				require.NoError(
					t,
					internalClient.Get(
						t.Context(),
						client.ObjectKey{Namespace: testProject, Name: testAPITokenName},
						stored,
					),
				)
				require.True(t, isKargoAPIToken(stored))
				require.Equal(
					t,
					testRoleName,
					stored.Annotations["kubernetes.io/service-account.name"],
				)
			},
		},
		{
			name:        "system-level; requester lacks the permission",
			authz:       &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			systemLevel: true,
			objects: func() []client.Object {
				sa := testRoleServiceAccount(testKargoNamespace)
				sa.Labels = map[string]string{
					rbacapi.LabelKeySystemRole: rbacapi.LabelValueTrue,
				}
				return []client.Object{sa}
			}(),
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.Nil(t, tokenSecret)
				secrets := &corev1.SecretList{}
				require.NoError(t, internalClient.List(t.Context(), secrets))
				require.Empty(t, secrets.Items)
			},
		},
		{
			name:        "system-level; requester holds the permission",
			authz:       &fakeAuthorizer{allow: holdsAllBut("secrets")},
			systemLevel: true,
			objects: func() []client.Object {
				sa := testRoleServiceAccount(testKargoNamespace)
				sa.Labels = map[string]string{
					rbacapi.LabelKeySystemRole: rbacapi.LabelValueTrue,
				}
				return []client.Object{sa}
			}(),
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				internalClient client.Client,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.NoError(t, err)
				requireNoSecretsAsked(t, authz)
				require.Equal(t, testKargoNamespace, tokenSecret.Namespace)
				require.NoError(
					t,
					internalClient.Get(
						t.Context(),
						client.ObjectKey{
							Namespace: testKargoNamespace,
							Name:      testAPITokenName,
						},
						&corev1.Secret{},
					),
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db, internalClient := apiTokenTestDatabase(
				t,
				testCase.authz,
				testCase.objects...,
			)
			project := testProject
			if testCase.systemLevel {
				project = ""
			}
			tokenSecret, err := db.CreateAPIToken(
				t.Context(),
				testCase.systemLevel,
				project,
				testRoleName,
				testAPITokenName,
			)
			testCase.assert(t, testCase.authz, internalClient, tokenSecret, err)
		})
	}
}

func Test_rolesDatabase_waitForTokenData_replaced(t *testing.T) {
	// A different Secret has taken the name of the token Secret that was
	// created. Nothing about it may be returned.
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: testProject,
				Name:      testAPITokenName,
				UID:       types.UID("another-uid"),
			},
			Data: map[string][]byte{"token": []byte("not-yours")},
		},
	).Build()
	tokenSecret, err := (&rolesDatabase{}).waitForTokenData(
		t.Context(),
		c,
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: testProject,
			Name:      testAPITokenName,
			UID:       types.UID("created-uid"),
		}},
		2,
	)
	require.Error(t, err)
	require.Nil(t, tokenSecret)
}

func Test_rolesDatabase_GetAPIToken_authorized(t *testing.T) {
	const otherSecretName = "not-a-token"
	testCases := []struct {
		name      string
		authz     *fakeAuthorizer
		tokenName string
		assert    func(*testing.T, *fakeAuthorizer, *corev1.Secret, error)
	}{
		{
			name:      "requester lacks the permission",
			authz:     &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			tokenName: testAPITokenName,
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.Nil(t, tokenSecret)
			},
		},
		{
			// Indistinguishable from a name that nothing has
			name:      "Secret is not an API token",
			authz:     &fakeAuthorizer{},
			tokenName: otherSecretName,
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.Equal(t, errAPITokenNotFound(otherSecretName), err)
				require.Nil(t, tokenSecret)
			},
		},
		{
			name:      "nothing has the name",
			authz:     &fakeAuthorizer{},
			tokenName: "non-existent",
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.Equal(t, errAPITokenNotFound("non-existent"), err)
				require.Nil(t, tokenSecret)
			},
		},
		{
			name:      "requester holds the permission, but none on Secrets",
			authz:     &fakeAuthorizer{allow: holdsOnly(rbacapi.ResourceAPITokens)},
			tokenName: testAPITokenName,
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				tokenSecret *corev1.Secret,
				err error,
			) {
				require.NoError(t, err)
				require.Equal(t, []string{"get" + apiTokensCallBase}, authz.calls)
				require.Equal(t, []byte("*** REDACTED ***"), tokenSecret.Data["token"])
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db, _ := apiTokenTestDatabase(
				t,
				testCase.authz,
				testAPITokenSecret(testProject),
				testOtherSecret(otherSecretName),
			)
			tokenSecret, err := db.GetAPIToken(
				t.Context(),
				false,
				testProject,
				testCase.tokenName,
			)
			testCase.assert(t, testCase.authz, tokenSecret, err)
		})
	}
}

func Test_rolesDatabase_DeleteAPIToken_authorized(t *testing.T) {
	const otherSecretName = "not-a-token"
	exists := func(t *testing.T, c client.Client, name string) bool {
		t.Helper()
		err := c.Get(
			t.Context(),
			client.ObjectKey{Namespace: testProject, Name: name},
			&corev1.Secret{},
		)
		require.NoError(t, client.IgnoreNotFound(err))
		return err == nil
	}
	testCases := []struct {
		name      string
		authz     *fakeAuthorizer
		tokenName string
		assert    func(*testing.T, *fakeAuthorizer, client.Client, error)
	}{
		{
			name:      "requester lacks the permission",
			authz:     &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			tokenName: testAPITokenName,
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.True(t, exists(t, internalClient, testAPITokenName))
			},
		},
		{
			// Indistinguishable from a name that nothing has, and left alone
			name:      "Secret is not an API token",
			authz:     &fakeAuthorizer{},
			tokenName: otherSecretName,
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				internalClient client.Client,
				err error,
			) {
				require.Equal(t, errAPITokenNotFound(otherSecretName), err)
				require.True(t, exists(t, internalClient, otherSecretName))
			},
		},
		{
			name:      "nothing has the name",
			authz:     &fakeAuthorizer{},
			tokenName: "non-existent",
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				_ client.Client,
				err error,
			) {
				require.Equal(t, errAPITokenNotFound("non-existent"), err)
			},
		},
		{
			name:      "requester holds the permission, but none on Secrets",
			authz:     &fakeAuthorizer{allow: holdsOnly(rbacapi.ResourceAPITokens)},
			tokenName: testAPITokenName,
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				internalClient client.Client,
				err error,
			) {
				require.NoError(t, err)
				require.Equal(t, []string{"delete" + apiTokensCallBase}, authz.calls)
				require.False(t, exists(t, internalClient, testAPITokenName))
				require.True(t, exists(t, internalClient, otherSecretName))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db, internalClient := apiTokenTestDatabase(
				t,
				testCase.authz,
				testAPITokenSecret(testProject),
				testOtherSecret(otherSecretName),
			)
			err := db.DeleteAPIToken(
				t.Context(),
				false,
				testProject,
				testCase.tokenName,
			)
			testCase.assert(t, testCase.authz, internalClient, err)
		})
	}
}

func Test_rolesDatabase_ListAPITokens_authorized(t *testing.T) {
	// Labeled as an API token, but not a ServiceAccount token
	mislabeled := testOtherSecret("mislabeled")
	mislabeled.Labels = map[string]string{
		rbacapi.LabelKeyAPIToken: rbacapi.LabelValueTrue,
	}
	testCases := []struct {
		name   string
		authz  *fakeAuthorizer
		assert func(*testing.T, *fakeAuthorizer, []corev1.Secret, error)
	}{
		{
			name:  "requester lacks the permission",
			authz: &fakeAuthorizer{allow: holdsAllBut(rbacapi.ResourceAPITokens)},
			assert: func(
				t *testing.T,
				_ *fakeAuthorizer,
				tokenSecrets []corev1.Secret,
				err error,
			) {
				require.True(t, apierrors.IsForbidden(err))
				require.Empty(t, tokenSecrets)
			},
		},
		{
			name:  "requester holds the permission, but none on Secrets",
			authz: &fakeAuthorizer{allow: holdsOnly(rbacapi.ResourceAPITokens)},
			assert: func(
				t *testing.T,
				authz *fakeAuthorizer,
				tokenSecrets []corev1.Secret,
				err error,
			) {
				require.NoError(t, err)
				require.Equal(t, []string{"list" + apiTokensCallBase}, authz.calls)
				// Only the API token, and redacted
				require.Len(t, tokenSecrets, 1)
				require.Equal(t, testAPITokenName, tokenSecrets[0].Name)
				require.Equal(
					t,
					[]byte("*** REDACTED ***"),
					tokenSecrets[0].Data["token"],
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db, _ := apiTokenTestDatabase(
				t,
				testCase.authz,
				testAPITokenSecret(testProject),
				testOtherSecret("not-a-token"),
				mislabeled,
			)
			tokenSecrets, err := db.ListAPITokens(
				t.Context(),
				false,
				testProject,
				"", // Any role
			)
			testCase.assert(t, testCase.authz, tokenSecrets, err)
		})
	}
}

func TestVerifyAPITokenNotEscalating(t *testing.T) {
	const otherNamespace = "another-namespace"

	secretsRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: otherNamespace, Name: "secrets"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{""},
			Resources: []string{"secrets"},
			Verbs:     []string{"get"},
		}},
	}
	// A RoleBinding in another namespace that names the ServiceAccount
	elsewhereBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: otherNamespace, Name: "secrets"},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     secretsRole.Name,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: testProject,
			Name:      testKargoRoleName,
		}},
	}

	// A Role and a ClusterRole for every resource type in an API group, and
	// bindings of each to the ServiceAccount
	everythingRule := rbacv1.PolicyRule{
		APIGroups: []string{kargoapi.GroupVersion.Group},
		Resources: []string{rbacv1.ResourceAll},
		Verbs:     []string{"get"},
	}
	everythingRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "everything"},
		Rules:      []rbacv1.PolicyRule{everythingRule},
	}
	everythingBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "everything"},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     everythingRole.Name,
		},
		Subjects: []rbacv1.Subject{{
			Kind: rbacv1.ServiceAccountKind,
			Name: testKargoRoleName,
		}},
	}
	everythingClusterRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-everything"},
		Rules:      []rbacv1.PolicyRule{everythingRule},
	}
	everythingClusterBinding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-everything"},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     everythingClusterRole.Name,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: testProject,
			Name:      testKargoRoleName,
		}},
	}

	testCases := []struct {
		name    string
		authz   *fakeAuthorizer
		noAuthz bool
		objects []client.Object
		saName  string
		assert  func(*testing.T, error)
	}{
		{
			// What such a rule grants cannot be listed, so it is refused even
			// to a requester who holds everything, with an error that says
			// where the rule is.
			name:  "bound to a Role for every resource type",
			authz: &fakeAuthorizer{},
			objects: []client.Object{
				testProjectObj(), everythingRole, everythingBinding,
			},
			saName: testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsBadRequest(err))
				require.ErrorContains(
					t, err,
					`ServiceAccount "`+testKargoRoleName+`" in namespace "`+
						testProject+`" is bound to Role "everything"`,
				)
				require.ErrorContains(t, err, `every resource type ("*")`)
				require.ErrorContains(t, err, "must name the resource types")
			},
		},
		{
			name:  "bound to a ClusterRole for every resource type",
			authz: &fakeAuthorizer{},
			objects: []client.Object{
				testProjectObj(), everythingClusterRole, everythingClusterBinding,
			},
			saName: testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsBadRequest(err))
				require.ErrorContains(
					t, err, `is bound to ClusterRole "cluster-everything"`,
				)
			},
		},
		{
			name:    "nil authorizer disables the check",
			noAuthz: true,
			objects: []client.Object{testProjectObj()},
			saName:  defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "ServiceAccount bound to nothing confers nothing",
			authz:   &fakeAuthorizer{allow: holdsNone},
			objects: []client.Object{testProjectObj()},
			saName:  testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// A token is the ServiceAccount everywhere, so this binding counts,
			// though it would not for a claim mapping.
			name:  "bound in another namespace to a Role the requester lacks",
			authz: &fakeAuthorizer{allow: holdsAllBut("secrets")},
			objects: []client.Object{
				testProjectObj(), secretsRole, elsewhereBinding,
			},
			saName: testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "secrets"`)
			},
		},
		{
			name:  "bound in another namespace to a Role the requester holds",
			authz: &fakeAuthorizer{},
			objects: []client.Object{
				testProjectObj(), secretsRole, elsewhereBinding,
			},
			saName: testKargoRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// The controller will restore the Role and RoleBinding, so their
			// absence must not let the token through.
			name:    "default role with nothing bound yet; requester holds nothing",
			authz:   &fakeAuthorizer{allow: holdsNone},
			objects: []client.Object{testProjectObj()},
			saName:  defaultroles.ViewerRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			// The admin role is also bound to a ClusterRole for its own Project.
			name:    "admin role; requester may not update or delete the Project",
			authz:   &fakeAuthorizer{allow: holdsAllBut("projects")},
			objects: []client.Object{testProjectObj()},
			saName:  defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.ErrorContains(t, err, `resource "projects"`)
			},
		},
		{
			name:    "admin role; requester holds everything",
			authz:   &fakeAuthorizer{},
			objects: []client.Object{testProjectObj()},
			saName:  defaultroles.AdminRoleName,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			resolver := fake.NewClientBuilder().
				WithScheme(claimMappingScheme(t)).
				WithObjects(testCase.objects...).
				Build()
			var err error
			if testCase.noAuthz {
				err = VerifyAPITokenNotEscalating(
					t.Context(), nil, resolver, testProject, testCase.saName,
				)
			} else {
				err = VerifyAPITokenNotEscalating(
					t.Context(), testCase.authz, resolver, testProject, testCase.saName,
				)
			}
			testCase.assert(t, err)
		})
	}

	t.Run("a claim mapping does not count the same binding", func(t *testing.T) {
		resolver := fake.NewClientBuilder().
			WithScheme(claimMappingScheme(t)).
			WithObjects(testProjectObj(), secretsRole, elsewhereBinding).
			Build()
		require.NoError(
			t,
			VerifyClaimMappingNotEscalating(
				t.Context(),
				&fakeAuthorizer{allow: holdsAllBut("secrets")},
				resolver,
				nil, // No global namespaces
				testProject,
				testKargoRoleName,
			),
		)
	})
}

// namespaceAuthorizer is a test Authorizer that decides by the namespace a
// question is asked about, which fakeAuthorizer does not look at. Everything
// is permitted in the namespaces named by allowed and nothing anywhere else.
// The empty namespace is the cluster as a whole.
type namespaceAuthorizer struct {
	allowed []string
	asked   []string
}

func (a *namespaceAuthorizer) Authorize(
	_ context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	_ string,
	key client.ObjectKey,
) error {
	a.asked = append(a.asked, verb+" "+gvr.Resource+" in "+key.Namespace)
	if slices.Contains(a.allowed, key.Namespace) {
		return nil
	}
	return apierrors.NewForbidden(
		gvr.GroupResource(),
		key.Name,
		errors.New("not allowed"),
	)
}

// Permission to manage the API tokens of one namespace must not be permission
// to manage those of another.
func Test_rolesDatabase_apiTokens_namespace(t *testing.T) {
	const otherProject = "another-project"
	testCases := []struct {
		name   string
		do     func(*rolesDatabase) error
		assert func(*testing.T, *namespaceAuthorizer, error)
	}{
		{
			name: "create in the namespace where the permission is held",
			do: func(db *rolesDatabase) error {
				_, err := db.CreateAPIToken(
					t.Context(), false, testProject, testRoleName, testAPITokenName,
				)
				return err
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.NoError(t, err)
				require.Contains(t, authz.asked, "create apitokens in "+testProject)
			},
		},
		{
			name: "create in another Project",
			do: func(db *rolesDatabase) error {
				_, err := db.CreateAPIToken(
					t.Context(), false, otherProject, testRoleName, testAPITokenName,
				)
				return err
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"create apitokens in " + otherProject},
					authz.asked,
				)
			},
		},
		{
			name: "create at the system level",
			do: func(db *rolesDatabase) error {
				_, err := db.CreateAPIToken(
					t.Context(), true, "", testRoleName, testAPITokenName,
				)
				return err
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"create apitokens in " + testKargoNamespace},
					authz.asked,
				)
			},
		},
		{
			name: "get in another Project",
			do: func(db *rolesDatabase) error {
				_, err := db.GetAPIToken(
					t.Context(), false, otherProject, testAPITokenName,
				)
				return err
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"get apitokens in " + otherProject},
					authz.asked,
				)
			},
		},
		{
			name: "list in another Project",
			do: func(db *rolesDatabase) error {
				_, err := db.ListAPITokens(t.Context(), false, otherProject, "")
				return err
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"list apitokens in " + otherProject},
					authz.asked,
				)
			},
		},
		{
			name: "delete in another Project",
			do: func(db *rolesDatabase) error {
				return db.DeleteAPIToken(
					t.Context(), false, otherProject, testAPITokenName,
				)
			},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"delete apitokens in " + otherProject},
					authz.asked,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			otherToken := testAPITokenSecret(otherProject)
			db, internalClient := apiTokenTestDatabase(
				t,
				&fakeAuthorizer{},
				testRoleServiceAccount(testProject),
				testRoleServiceAccount(otherProject),
				testRoleServiceAccount(testKargoNamespace),
				otherToken,
			)
			authz := &namespaceAuthorizer{allowed: []string{testProject}}
			db.authorizer = authz
			testCase.assert(t, authz, testCase.do(db))
			// Whatever happened, the other Project's token is untouched.
			require.NoError(
				t,
				internalClient.Get(
					t.Context(),
					client.ObjectKeyFromObject(otherToken),
					&corev1.Secret{},
				),
			)
		})
	}
}

// Each permission of the role is asked about where the role holds it: in the
// namespace of the RoleBinding that confers it, or cluster-wide for a
// ClusterRoleBinding.
func TestVerifyAPITokenNotEscalating_whereAsked(t *testing.T) {
	const otherNamespace = "another-namespace"
	subjects := []rbacv1.Subject{{
		Kind:      rbacv1.ServiceAccountKind,
		Namespace: testProject,
		Name:      testKargoRoleName,
	}}
	secretsRules := []rbacv1.PolicyRule{{
		APIGroups: []string{""},
		Resources: []string{"secrets"},
		Verbs:     []string{"get"},
	}}
	elsewhere := []client.Object{
		testProjectObj(),
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: otherNamespace, Name: "secrets"},
			Rules:      secretsRules,
		},
		&rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Namespace: otherNamespace, Name: "secrets"},
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     "secrets",
			},
			Subjects: subjects,
		},
	}
	clusterWide := []client.Object{
		testProjectObj(),
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: "secrets"},
			Rules:      secretsRules,
		},
		&rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "secrets"},
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "ClusterRole",
				Name:     "secrets",
			},
			Subjects: subjects,
		},
	}
	testCases := []struct {
		name    string
		objects []client.Object
		allowed []string
		assert  func(*testing.T, *namespaceAuthorizer, error)
	}{
		{
			name:    "bound in another namespace; requester holds it only in the role's own",
			objects: elsewhere,
			allowed: []string{testProject},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(
					t,
					[]string{"get secrets in " + otherNamespace},
					authz.asked,
				)
			},
		},
		{
			name:    "bound in another namespace; requester holds it there",
			objects: elsewhere,
			allowed: []string{otherNamespace},
			assert: func(t *testing.T, _ *namespaceAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:    "bound cluster-wide; requester holds it only in namespaces",
			objects: clusterWide,
			allowed: []string{testProject, otherNamespace},
			assert: func(t *testing.T, authz *namespaceAuthorizer, err error) {
				require.True(t, apierrors.IsForbidden(err))
				require.Equal(t, []string{"get secrets in "}, authz.asked)
			},
		},
		{
			name:    "bound cluster-wide; requester holds it cluster-wide",
			objects: clusterWide,
			allowed: []string{""},
			assert: func(t *testing.T, _ *namespaceAuthorizer, err error) {
				require.NoError(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			authz := &namespaceAuthorizer{allowed: testCase.allowed}
			err := VerifyAPITokenNotEscalating(
				t.Context(),
				authz,
				fake.NewClientBuilder().
					WithScheme(claimMappingScheme(t)).
					WithObjects(testCase.objects...).
					Build(),
				testProject,
				testKargoRoleName,
			)
			testCase.assert(t, authz, err)
		})
	}
}

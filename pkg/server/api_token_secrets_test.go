package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

// The generic resource endpoints must not be a way to manage the Secret of an
// API token: permissions on Secrets are all they ask for.

const testTokenSecretName = "fake-token"

func testProjectNamespace() *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "fake-project"}}
}

// tokenSecretManifest is a manifest that would have Kubernetes issue a token
// for the Project's admin role.
func tokenSecretManifest() map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"namespace": "fake-project",
			"name":      testTokenSecretName,
			"annotations": map[string]any{
				"kubernetes.io/service-account.name": "kargo-admin",
			},
		},
		"type": string(corev1.SecretTypeServiceAccountToken),
	}
}

// untypedSecretManifest names the same Secret without stating its type, as a
// manifest written to update or delete an existing Secret may.
func untypedSecretManifest() map[string]any {
	return map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]any{
			"namespace": "fake-project",
			"name":      testTokenSecretName,
			"annotations": map[string]any{
				"kubernetes.io/service-account.name": "kargo-admin",
			},
		},
	}
}

func existingTokenSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "fake-project",
			Name:      testTokenSecretName,
			UID:       types.UID("fake-uid"),
			Annotations: map[string]string{
				"kubernetes.io/service-account.name": "kargo-viewer",
			},
		},
		Type: corev1.SecretTypeServiceAccountToken,
		Data: map[string][]byte{"token": []byte("fake-token-value")},
	}
}

func existingOpaqueSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "fake-project",
			Name:      testTokenSecretName,
			UID:       types.UID("fake-uid"),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"password": []byte("fake-password")},
	}
}

func getTestTokenSecret(t *testing.T, c client.Client) (*corev1.Secret, error) {
	t.Helper()
	secret := &corev1.Secret{}
	err := c.Get(
		t.Context(),
		client.ObjectKey{Namespace: "fake-project", Name: testTokenSecretName},
		secret,
	)
	return secret, err
}

func Test_server_createResources_apiTokenSecret(t *testing.T) {
	testRESTEndpoint(
		t, &config.ServerConfig{SecretManagementEnabled: true},
		http.MethodPost, "/v1beta1/resources",
		[]restTestCase{
			{
				name:          "Secret of an API token is refused",
				body:          mustJSONBody(tokenSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(testProjectNamespace()),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "use the API token endpoints")
					_, err := getTestTokenSecret(t, c)
					require.True(t, apierrors.IsNotFound(err))
				},
			},
			{
				name: "any other Secret is created",
				body: mustJSONBody(map[string]any{
					"apiVersion": "v1",
					"kind":       "Secret",
					"metadata": map[string]any{
						"namespace": "fake-project",
						"name":      testTokenSecretName,
					},
					"type": string(corev1.SecretTypeOpaque),
				}),
				clientBuilder: fake.NewClientBuilder().WithObjects(testProjectNamespace()),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusCreated, w.Code)
					_, err := getTestTokenSecret(t, c)
					require.NoError(t, err)
				},
			},
		},
	)
}

func Test_server_updateResources_apiTokenSecret(t *testing.T) {
	testRESTEndpoint(
		t, &config.ServerConfig{SecretManagementEnabled: true},
		http.MethodPut, "/v1beta1/resources",
		[]restTestCase{
			{
				name:          "creating the Secret of an API token is refused",
				url:           "/v1beta1/resources?upsert=true",
				body:          mustJSONBody(tokenSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(testProjectNamespace()),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "use the API token endpoints")
					_, err := getTestTokenSecret(t, c)
					require.True(t, apierrors.IsNotFound(err))
				},
			},
			{
				// This is how a token for one role would be turned into a token
				// for another.
				name: "updating the Secret of an API token is refused",
				body: mustJSONBody(tokenSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProjectNamespace(),
					existingTokenSecret(),
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "use the API token endpoints")
					secret, err := getTestTokenSecret(t, c)
					require.NoError(t, err)
					require.Equal(t, existingTokenSecret().Annotations, secret.Annotations)
				},
			},
			{
				// The manifest does not say what the existing Secret is.
				name: "updating the Secret of an API token is refused whatever the manifest says",
				body: mustJSONBody(untypedSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProjectNamespace(),
					existingTokenSecret(),
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "use the API token endpoints")
					secret, err := getTestTokenSecret(t, c)
					require.NoError(t, err)
					require.Equal(t, existingTokenSecret().Annotations, secret.Annotations)
				},
			},
			{
				name: "any other Secret is updated",
				body: mustJSONBody(untypedSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProjectNamespace(),
					existingOpaqueSecret(),
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					secret, err := getTestTokenSecret(t, c)
					require.NoError(t, err)
					require.Contains(
						t,
						secret.Annotations,
						"kubernetes.io/service-account.name",
					)
				},
			},
		},
	)
}

func Test_server_deleteResources_apiTokenSecret(t *testing.T) {
	testRESTEndpoint(
		t, &config.ServerConfig{SecretManagementEnabled: true},
		http.MethodDelete, "/v1beta1/resources",
		[]restTestCase{
			{
				// The manifest does not say what the existing Secret is.
				name: "Secret of an API token is refused whatever the manifest says",
				body: mustJSONBody(untypedSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProjectNamespace(),
					existingTokenSecret(),
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "use the API token endpoints")
					_, err := getTestTokenSecret(t, c)
					require.NoError(t, err)
				},
			},
			{
				name: "any other Secret is deleted",
				body: mustJSONBody(untypedSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(
					testProjectNamespace(),
					existingOpaqueSecret(),
				),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, c client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					_, err := getTestTokenSecret(t, c)
					require.True(t, apierrors.IsNotFound(err))
				},
			},
			{
				name:          "Secret does not exist",
				body:          mustJSONBody(untypedSecretManifest()),
				clientBuilder: fake.NewClientBuilder().WithObjects(testProjectNamespace()),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
		},
	)
}

// secretDeleteTestClient is a kubernetes.Client of which only the two methods
// that secretDeleteOptions uses are implemented.
type secretDeleteTestClient struct {
	kubernetes.Client
	authorizeErr   error
	authorized     []string
	internalClient client.WithWatch
	internalReads  int
}

func (c *secretDeleteTestClient) Authorize(
	_ context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	_ string,
	key client.ObjectKey,
) error {
	c.authorized = append(
		c.authorized,
		verb+" "+gvr.Resource+" "+key.String(),
	)
	return c.authorizeErr
}

func (c *secretDeleteTestClient) InternalClient() client.WithWatch {
	c.internalReads++
	return c.internalClient
}

func Test_server_secretDeleteOptions(t *testing.T) {
	obj := &unstructured.Unstructured{Object: untypedSecretManifest()}
	testCases := []struct {
		name         string
		authorizeErr error
		existing     *corev1.Secret
		assert       func(*testing.T, *secretDeleteTestClient, []client.DeleteOption, error)
	}{
		{
			// Someone who may not delete the Secret must learn nothing about
			// it, so it is not even read.
			name:         "requester may not delete the Secret",
			authorizeErr: errors.New("not allowed"),
			existing:     existingTokenSecret(),
			assert: func(
				t *testing.T,
				c *secretDeleteTestClient,
				opts []client.DeleteOption,
				err error,
			) {
				require.ErrorContains(t, err, "not allowed")
				require.Empty(t, opts)
				require.Zero(t, c.internalReads)
			},
		},
		{
			// Reported here: a delete that went ahead would be tied to no
			// Secret that was examined.
			name: "Secret does not exist",
			assert: func(
				t *testing.T,
				_ *secretDeleteTestClient,
				opts []client.DeleteOption,
				err error,
			) {
				require.True(t, apierrors.IsNotFound(err))
				require.Empty(t, opts)
			},
		},
		{
			name:     "Secret of an API token",
			existing: existingTokenSecret(),
			assert: func(
				t *testing.T,
				_ *secretDeleteTestClient,
				opts []client.DeleteOption,
				err error,
			) {
				require.Equal(t, errAPITokenSecret, err)
				require.Empty(t, opts)
			},
		},
		{
			name:     "any other Secret",
			existing: existingOpaqueSecret(),
			assert: func(
				t *testing.T,
				c *secretDeleteTestClient,
				opts []client.DeleteOption,
				err error,
			) {
				require.NoError(t, err)
				require.Equal(
					t,
					[]string{"delete secrets fake-project/" + testTokenSecretName},
					c.authorized,
				)
				// The delete is tied to the Secret that was examined.
				deleteOpts := &client.DeleteOptions{}
				deleteOpts.ApplyOptions(opts)
				require.NotNil(t, deleteOpts.Preconditions)
				require.Equal(t, existingOpaqueSecret().UID, *deleteOpts.Preconditions.UID)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			builder := fake.NewClientBuilder()
			if testCase.existing != nil {
				builder = builder.WithObjects(testCase.existing)
			}
			c := &secretDeleteTestClient{
				authorizeErr:   testCase.authorizeErr,
				internalClient: builder.Build(),
			}
			opts, err := (&server{client: c}).secretDeleteOptions(t.Context(), obj)
			testCase.assert(t, c, opts, err)
		})
	}
}

func Test_isServiceAccountTokenSecret(t *testing.T) {
	testCases := []struct {
		name     string
		obj      *unstructured.Unstructured
		expected bool
	}{
		{name: "nil"},
		{
			name: "not a Secret",
			obj: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": kargoapi.GroupVersion.String(),
				"kind":       "Stage",
				"type":       string(corev1.SecretTypeServiceAccountToken),
			}},
		},
		{
			name: "Secret with no type",
			obj:  &unstructured.Unstructured{Object: untypedSecretManifest()},
		},
		{
			name: "Secret of another type",
			obj: &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"type":       string(corev1.SecretTypeOpaque),
			}},
		},
		{
			name:     "ServiceAccount token Secret",
			obj:      &unstructured.Unstructured{Object: tokenSecretManifest()},
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.expected,
				isServiceAccountTokenSecret(testCase.obj),
			)
		})
	}
}

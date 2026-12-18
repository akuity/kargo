package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	svcv1alpha1 "github.com/akuity/kargo/api/service/v1alpha1"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

// The legacy Connect-RPC generic resource endpoints refuse the Secret of an
// API token just as their REST counterparts do. See the tests of those for
// the full set of cases; these confirm that each RPC reaches the same checks.
func TestGenericResourceRPCs_apiTokenSecret(t *testing.T) {
	const refusal = "use the API token endpoints"

	newServer := func(
		t *testing.T,
		objects ...client.Object,
	) (*server, client.Client) {
		t.Helper()
		scheme := newTestScheme(t)
		internalClient := fake.NewClientBuilder().
			WithScheme(scheme).
			WithRESTMapper(testRESTMapper(scheme)).
			WithObjects(objects...).
			Build()
		c, err := kubernetes.NewClient(
			t.Context(),
			&rest.Config{},
			kubernetes.ClientOptions{
				SkipAuthorization: true,
				NewInternalClient: func(
					context.Context,
					*rest.Config,
					*runtime.Scheme,
				) (client.WithWatch, error) {
					return internalClient, nil
				},
			},
		)
		require.NoError(t, err)
		return &server{
			client: c,
			cfg:    config.ServerConfig{SecretManagementEnabled: true},
		}, internalClient
	}

	// requireUntouched fails unless the existing token Secret is still there
	// and still names the ServiceAccount it named to begin with.
	requireUntouched := func(t *testing.T, c client.Client) {
		t.Helper()
		secret, err := getTestTokenSecret(t, c)
		require.NoError(t, err)
		require.Equal(
			t,
			"kargo-viewer",
			secret.Annotations["kubernetes.io/service-account.name"],
		)
	}

	t.Run("CreateResource", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace())
		_, err := s.CreateResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.CreateResourceRequest{
				Manifest: mustManifest(t, tokenSecretManifest()),
			}),
		)
		require.ErrorContains(t, err, refusal)
		_, err = getTestTokenSecret(t, c)
		require.True(t, apierrors.IsNotFound(err))
	})

	t.Run("CreateOrUpdateResource; nothing has the name", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace())
		_, err := s.CreateOrUpdateResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.CreateOrUpdateResourceRequest{
				Manifest: mustManifest(t, tokenSecretManifest()),
			}),
		)
		require.ErrorContains(t, err, refusal)
		_, err = getTestTokenSecret(t, c)
		require.True(t, apierrors.IsNotFound(err))
	})

	t.Run("CreateOrUpdateResource; manifest states no type", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace(), existingTokenSecret())
		_, err := s.CreateOrUpdateResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.CreateOrUpdateResourceRequest{
				Manifest: mustManifest(t, untypedSecretManifest()),
			}),
		)
		require.ErrorContains(t, err, refusal)
		requireUntouched(t, c)
	})

	t.Run("UpdateResource", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace(), existingTokenSecret())
		_, err := s.UpdateResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.UpdateResourceRequest{
				Manifest: mustManifest(t, tokenSecretManifest()),
			}),
		)
		require.ErrorContains(t, err, refusal)
		requireUntouched(t, c)
	})

	t.Run("UpdateResource; manifest states no type", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace(), existingTokenSecret())
		_, err := s.UpdateResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.UpdateResourceRequest{
				Manifest: mustManifest(t, untypedSecretManifest()),
			}),
		)
		require.ErrorContains(t, err, refusal)
		requireUntouched(t, c)
	})

	t.Run("DeleteResource", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace(), existingTokenSecret())
		resp, err := s.DeleteResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.DeleteResourceRequest{
				Manifest: mustManifest(t, untypedSecretManifest()),
			}),
		)
		// This RPC reports every failure in its results.
		require.NoError(t, err)
		require.Len(t, resp.Msg.Results, 1)
		require.Contains(t, resp.Msg.Results[0].GetError(), refusal)
		requireUntouched(t, c)
	})

	t.Run("DeleteResource; any other Secret is deleted", func(t *testing.T) {
		s, c := newServer(t, testProjectNamespace(), existingOpaqueSecret())
		resp, err := s.DeleteResource(
			t.Context(),
			connect.NewRequest(&svcv1alpha1.DeleteResourceRequest{
				Manifest: mustManifest(t, untypedSecretManifest()),
			}),
		)
		require.NoError(t, err)
		require.Len(t, resp.Msg.Results, 1)
		require.Empty(t, resp.Msg.Results[0].GetError())
		_, err = getTestTokenSecret(t, c)
		require.True(t, apierrors.IsNotFound(err))
	})
}

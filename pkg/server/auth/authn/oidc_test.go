package authn

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/dex"
	libOIDC "github.com/akuity/kargo/pkg/server/oidc"
	"github.com/akuity/kargo/pkg/server/user"
)

func TestGetKeySet(t *testing.T) {
	const discoPath = "/.well-known/openid-configuration"
	const dexDiscoPath = "/dex/.well-known/openid-configuration"
	testCases := []struct {
		name  string
		setup func() (*httptest.Server, config.ServerConfig)
	}{
		{
			name: "basic case",
			setup: func() (*httptest.Server, config.ServerConfig) {
				mux := http.NewServeMux()
				srv := httptest.NewServer(mux)
				t.Cleanup(srv.Close)
				mux.HandleFunc(discoPath, func(w http.ResponseWriter, _ *http.Request) {
					_, err := w.Write([]byte(`{
						"issuer": "` + srv.URL + `",
						"jwks_uri": "` + srv.URL + `/keys"
					}`))
					require.NoError(t, err)
				})
				return srv, config.ServerConfig{
					OIDCConfig: &libOIDC.Config{
						IssuerURL: srv.URL,
					},
				}
			},
		},
		{
			name: "with Dex proxy",
			setup: func() (*httptest.Server, config.ServerConfig) {
				mux := http.NewServeMux()
				srv := httptest.NewServer(mux)
				t.Cleanup(srv.Close)
				issuerURL := srv.URL + "/dex"
				mux.HandleFunc(
					dexDiscoPath,
					func(w http.ResponseWriter, _ *http.Request) {
						_, err := w.Write([]byte(`{
						"issuer": "` + issuerURL + `",
						"jwks_uri": "` + issuerURL + `/keys"
					}`))
						require.NoError(t, err)
					},
				)
				return srv, config.ServerConfig{
					DexProxyConfig: &dex.ProxyConfig{
						ServerAddr: srv.URL,
					},
					OIDCConfig: &libOIDC.Config{
						IssuerURL: issuerURL,
					},
				}
			},
		},
		{
			name: "with Dex proxy under basePath",
			setup: func() (*httptest.Server, config.ServerConfig) {
				mux := http.NewServeMux()
				srv := httptest.NewServer(mux)
				t.Cleanup(srv.Close)
				issuerURL := srv.URL + "/kargo/dex"
				mux.HandleFunc(
					"/kargo/dex/.well-known/openid-configuration",
					func(w http.ResponseWriter, _ *http.Request) {
						_, err := w.Write([]byte(`{
						"issuer": "` + issuerURL + `",
						"jwks_uri": "` + issuerURL + `/keys"
					}`))
						require.NoError(t, err)
					},
				)
				return srv, config.ServerConfig{
					DexProxyConfig: &dex.ProxyConfig{
						ServerAddr: srv.URL,
					},
					OIDCConfig: &libOIDC.Config{
						IssuerURL: issuerURL,
					},
				}
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			svr, cfg := testCase.setup()
			t.Cleanup(svr.Close)
			keyset, err := getKeySet(t.Context(), cfg)
			require.NoError(t, err)
			require.NotNil(t, keyset)
		})
	}
}

func TestGetKeySet_UnusableDiscoveryResponse(t *testing.T) {
	testCases := []struct {
		name   string
		status int
		body   string
		assert func(*testing.T, error)
	}{
		{
			// Keycloak answers this way while its database is unavailable
			name:   "error status with JSON body",
			status: http.StatusInternalServerError,
			body:   `{"error":"unknown_error"}`,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "unexpected status 500")
			},
		},
		{
			name:   "no jwks_uri",
			status: http.StatusOK,
			body:   `{"issuer":"https://example.com"}`,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "has no jwks_uri")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(testCase.status)
					_, err := w.Write([]byte(testCase.body))
					require.NoError(t, err)
				},
			))
			t.Cleanup(srv.Close)
			keyset, err := getKeySet(
				t.Context(),
				config.ServerConfig{
					OIDCConfig: &libOIDC.Config{IssuerURL: srv.URL},
				},
			)
			require.Nil(t, keyset)
			testCase.assert(t, err)
		})
	}
}

func TestGetKeySet_DiscoveryIssuerMismatch(t *testing.T) {
	const issuerURL = "https://kargo.example.com/dex"
	testCases := []struct {
		name     string
		dexProxy bool
		issuer   string
		assert   func(*testing.T, oidc.KeySet, error)
	}{
		{
			// A Dex Pod that predates a change to the API server's host
			name:     "Dex still serving previous host",
			dexProxy: true,
			issuer:   "https://localhost/dex",
			assert: func(t *testing.T, keyset oidc.KeySet, err error) {
				require.ErrorContains(t, err, `has issuer "https://localhost/dex"`)
				require.Nil(t, keyset)
			},
		},
		{
			// A Dex Pod that predates TLS being enabled
			name:     "Dex still serving previous scheme",
			dexProxy: true,
			issuer:   "http://kargo.example.com/dex",
			assert: func(t *testing.T, keyset oidc.KeySet, err error) {
				require.ErrorContains(t, err, `has issuer "http://kargo.example.com/dex"`)
				require.Nil(t, keyset)
			},
		},
		{
			name:     "Dex serving current issuer",
			dexProxy: true,
			issuer:   issuerURL,
			assert: func(t *testing.T, keyset oidc.KeySet, err error) {
				require.NoError(t, err)
				require.NotNil(t, keyset)
			},
		},
		{
			name:   "mismatch is tolerated without Dex proxy",
			issuer: "https://idp.example.com",
			assert: func(t *testing.T, keyset oidc.KeySet, err error) {
				require.NoError(t, err)
				require.NotNil(t, keyset)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, _ *http.Request) {
					_, err := w.Write([]byte(`{
						"issuer": "` + testCase.issuer + `",
						"jwks_uri": "` + testCase.issuer + `/keys"
					}`))
					require.NoError(t, err)
				},
			))
			t.Cleanup(srv.Close)
			cfg := config.ServerConfig{
				OIDCConfig: &libOIDC.Config{IssuerURL: srv.URL},
			}
			if testCase.dexProxy {
				cfg.DexProxyConfig = &dex.ProxyConfig{ServerAddr: srv.URL}
				cfg.OIDCConfig.IssuerURL = issuerURL
			}
			keyset, err := getKeySet(t.Context(), cfg)
			testCase.assert(t, keyset, err)
		})
	}
}

func TestOIDC_Authenticate(t *testing.T) {
	t.Parallel()
	const issuer = "https://idp.example.com"
	cfg := config.ServerConfig{OIDCConfig: &libOIDC.Config{
		IssuerURL:                      issuer,
		UsernameClaim:                  "preferred_username",
		GlobalServiceAccountNamespaces: []string{"kargo"},
	}}
	verified := func(context.Context, string) (*oidc.IDToken, error) {
		return &oidc.IDToken{Subject: "ironman"}, nil
	}
	fullClaims := Claims{
		"preferred_username": "foo",
		"sub":                "ironman",
		"email":              "tony@starkindustries.com",
		"groups":             []string{"avengers", "shield"},
	}
	noAccounts := func(context.Context, Claims) (map[string]map[types.NamespacedName]struct{}, error) {
		return nil, nil
	}
	testCases := []struct {
		name          string
		authenticator *oidcAuthenticator
		token         string
		assert        func(*testing.T, user.Identity, bool, error)
	}{
		{
			name:          "another issuer is not this kind of token",
			authenticator: &oidcAuthenticator{cfg: cfg},
			token:         tokenFrom(t, "someone-else"),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.NoError(t, err)
				require.False(t, ok)
			},
		},
		{
			// The identity provider's keys could not be fetched at startup and
			// still cannot be.
			name:          "verifier unavailable",
			authenticator: &oidcAuthenticator{cfg: cfg},
			token:         tokenFrom(t, issuer),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.True(t, ok)
				require.ErrorContains(t, err, "could not validate token")
				require.NotErrorIs(t, err, ErrInvalidToken)
			},
		},
		{
			name: "token cannot be verified",
			authenticator: &oidcAuthenticator{
				cfg: cfg,
				verify: func(context.Context, string) (*oidc.IDToken, error) {
					return nil, errors.New("bad signature")
				},
			},
			token: tokenFrom(t, issuer),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.True(t, ok)
				require.ErrorIs(t, err, ErrInvalidToken)
				require.ErrorContains(t, err, "bad signature")
			},
		},
		{
			name: "claims cannot be read",
			authenticator: &oidcAuthenticator{
				cfg:    cfg,
				verify: verified,
				extractClaimsFn: func(*oidc.IDToken) (Claims, error) {
					return nil, errors.New("something went wrong")
				},
			},
			token: tokenFrom(t, issuer),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.True(t, ok)
				require.ErrorContains(t, err, "something went wrong")
				require.NotErrorIs(t, err, ErrInvalidToken)
			},
		},
		{
			// The API server's own request was refused. The refusal's 403 must
			// not reach the client as if it described their request.
			name: "ServiceAccounts cannot be listed",
			authenticator: &oidcAuthenticator{
				cfg:             cfg,
				verify:          verified,
				extractClaimsFn: func(*oidc.IDToken) (Claims, error) { return fullClaims, nil },
				listServiceAccountsFn: func(context.Context, Claims) (map[string]map[types.NamespacedName]struct{}, error) {
					return nil, apierrors.NewForbidden(
						schema.GroupResource{Resource: "serviceaccounts"},
						"",
						errors.New("not permitted"),
					)
				},
			},
			token: tokenFrom(t, issuer),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.True(t, ok)
				require.ErrorContains(t, err, "list service accounts for user")
				require.NotErrorIs(t, err, ErrInvalidToken)
				requireErrorStatus(t, err, http.StatusInternalServerError)
			},
		},
		{
			name: "username claim is not a string",
			authenticator: &oidcAuthenticator{
				cfg:    cfg,
				verify: verified,
				extractClaimsFn: func(*oidc.IDToken) (Claims, error) {
					return Claims{"preferred_username": 42}, nil
				},
				listServiceAccountsFn: noAccounts,
			},
			token: tokenFrom(t, issuer),
			assert: func(t *testing.T, _ user.Identity, ok bool, err error) {
				require.True(t, ok)
				require.ErrorContains(t, err, `claim "preferred_username" must be a string`)
			},
		},
		{
			name: "token verified",
			authenticator: &oidcAuthenticator{
				cfg:             cfg,
				verify:          verified,
				extractClaimsFn: func(*oidc.IDToken) (Claims, error) { return fullClaims, nil },
				listServiceAccountsFn: func(context.Context, Claims) (map[string]map[types.NamespacedName]struct{}, error) {
					return map[string]map[types.NamespacedName]struct{}{
						"demo": {{Namespace: "demo", Name: "viewer"}: {}},
					}, nil
				},
			},
			token: tokenFrom(t, issuer),
			assert: func(t *testing.T, id user.Identity, ok bool, err error) {
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, user.OIDCUser{
					Claims:        fullClaims,
					UsernameClaim: "preferred_username",
					Username:      "foo",
					ServiceAccountsByNamespace: map[string]map[types.NamespacedName]struct{}{
						"demo": {{Namespace: "demo", Name: "viewer"}: {}},
					},
					GlobalServiceAccountNamespaces: []string{"kargo"},
				}, id)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			id, ok, err := testCase.authenticator.Authenticate(t.Context(), testCase.token)
			testCase.assert(t, id, ok, err)
		})
	}
}

package helm

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/akuity/kargo/pkg/x/version"
)

func TestRegistryConfigFromEnv(t *testing.T) {
	testCases := []struct {
		name     string
		env      string
		expected []string
	}{
		{
			name:     "unset",
			expected: []string{},
		},
		{
			name:     "entries are trimmed and blanks dropped",
			env:      " registry:5000, charts.internal ,,",
			expected: []string{"registry:5000", "charts.internal"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("PLAIN_HTTP_CHART_REGISTRIES", testCase.env)
			require.Equal(
				t,
				testCase.expected,
				RegistryConfigFromEnv().PlainHTTPHosts,
			)
		})
	}
}

func TestNewRegistryClient(t *testing.T) {
	tests := []struct {
		name       string
		authorizer auth.Client
		assertions func(t *testing.T, client any, err error)
	}{
		{
			name:       "successful creation with ephemeral authorizer",
			authorizer: NewEphemeralAuthorizer(false, RegistryConfig{}).Client,
			assertions: func(t *testing.T, client any, err error) {
				assert.NoError(t, err)
				assert.NotNil(t, client)
			},
		},
		{
			name: "successful creation with custom authorizer",
			authorizer: auth.Client{
				Client:     http.DefaultClient,
				Cache:      auth.NewCache(),
				Credential: credentials.Credential(credentials.NewMemoryStore()),
			},
			assertions: func(t *testing.T, client any, err error) {
				assert.NoError(t, err)
				assert.NotNil(t, client)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, err := NewRegistryClient(tt.authorizer, false)
			tt.assertions(t, client, err)
		})
	}
}

func TestNewEphemeralAuthorizer(t *testing.T) {
	t.Run("skipping tls cert verification", func(t *testing.T) {
		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})

		assert.NotNil(t, authorizer)
		assert.NotNil(t, authorizer.Client)
		assert.NotNil(t, authorizer.Store)
		assert.NotNil(t, authorizer.Client.Client)
		assert.NotNil(t, authorizer.Cache)
		assert.NotNil(t, authorizer.Credential)

		// Verify the user agent is set correctly
		expectedUserAgent := "Kargo/" + version.GetVersion().Version
		assert.Contains(t, authorizer.Header.Get("User-Agent"), expectedUserAgent)
	})

	t.Run("insecure", func(t *testing.T) {
		authorizer := NewEphemeralAuthorizer(true, RegistryConfig{})

		assert.NotNil(t, authorizer)
		assert.NotNil(t, authorizer.Client.Client)

		// Unwrap the transport chain: retry.Transport -> *http.Transport to
		// verify InsecureSkipVerify is set.
		retryT, retryOK := authorizer.Client.Client.Transport.(*retry.Transport)
		assert.True(t, retryOK, "expected outermost transport to be *retry.Transport")
		if retryOK {
			httpT, httpOK := retryT.Base.(*http.Transport)
			assert.True(t, httpOK, "expected base transport to be *http.Transport")
			if httpOK {
				assert.NotNil(t, httpT.TLSClientConfig)
				assert.True(t, httpT.TLSClientConfig.InsecureSkipVerify)
			}
		}

		assert.True(t, authorizer.insecure)
	})
}

func TestEphemeralAuthorizer_IsPlainHTTP(t *testing.T) {
	t.Run("plain HTTP registry is detected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
		))
		t.Cleanup(server.Close)

		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})
		assert.True(t, authorizer.IsPlainHTTP(t.Context(), hostOf(t, server.URL)))
	})

	t.Run("HTTPS registry is not plain HTTP", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
		))
		t.Cleanup(server.Close)

		// insecure is required to accept the server's self-signed certificate.
		authorizer := NewEphemeralAuthorizer(true, RegistryConfig{})
		assert.False(t, authorizer.IsPlainHTTP(t.Context(), hostOf(t, server.URL)))
	})

	t.Run("non-loopback host is not probed when TLS is verified", func(t *testing.T) {
		conns := &atomic.Int32{}
		server := newConnCountingServer(conns)
		t.Cleanup(server.Close)

		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})
		require.False(t, authorizer.IsPlainHTTP(t.Context(), localhostOf(t, server.URL)))
		require.Zero(t, conns.Load())
	})

	t.Run("non-loopback host is not probed when TLS is not verified", func(t *testing.T) {
		conns := &atomic.Int32{}
		server := newConnCountingServer(conns)
		t.Cleanup(server.Close)

		authorizer := NewEphemeralAuthorizer(true, RegistryConfig{})
		require.False(t, authorizer.IsPlainHTTP(t.Context(), localhostOf(t, server.URL)))
		require.Zero(t, conns.Load())
	})

	t.Run("allowlisted plain HTTP registry is detected when TLS is verified", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
		))
		t.Cleanup(server.Close)

		host := localhostOf(t, server.URL)
		authorizer := NewEphemeralAuthorizer(
			false,
			RegistryConfig{PlainHTTPHosts: []string{host}},
		)
		require.True(t, authorizer.IsPlainHTTP(t.Context(), host))
	})

	t.Run("host is probed once and the result remembered", func(t *testing.T) {
		conns := &atomic.Int32{}
		server := newConnCountingServer(conns)
		t.Cleanup(server.Close)

		host := hostOf(t, server.URL)
		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})
		require.True(t, authorizer.IsPlainHTTP(t.Context(), host))
		require.True(t, authorizer.IsPlainHTTP(t.Context(), host))
		require.EqualValues(t, 1, conns.Load())
	})

	t.Run("unreachable host defaults to HTTPS", func(t *testing.T) {
		// Reserve a port and immediately release it so nothing is listening.
		server := httptest.NewServer(http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) {},
		))
		host := hostOf(t, server.URL)
		server.Close()

		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})
		assert.False(t, authorizer.IsPlainHTTP(t.Context(), host))
	})
}

func TestEphemeralAuthorizer_Login(t *testing.T) {
	const (
		testUsername = "user"
		testPassword = "pass"
	)

	for _, insecure := range []bool{false, true} {
		t.Run(
			fmt.Sprintf(
				"credentials are not sent over plain HTTP to a non-loopback host (insecure=%t)",
				insecure,
			),
			func(t *testing.T) {
				var credsReceived atomic.Bool
				server := httptest.NewServer(http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("Authorization") != "" {
							credsReceived.Store(true)
						}
						w.WriteHeader(http.StatusOK)
					},
				))
				t.Cleanup(server.Close)

				err := NewEphemeralAuthorizer(insecure, RegistryConfig{}).Login(
					t.Context(),
					localhostOf(t, server.URL),
					testUsername,
					testPassword,
				)
				require.ErrorContains(t, err, "HTTP response to HTTPS client")
				require.False(t, credsReceived.Load())
			},
		)
	}

	t.Run("credentials are sent over plain HTTP to a loopback host", func(t *testing.T) {
		server := newAuthRegistryServer(testUsername, testPassword)
		server.Start()
		t.Cleanup(server.Close)

		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{})
		require.NoError(t, authorizer.Login(
			t.Context(),
			hostOf(t, server.URL),
			testUsername,
			testPassword,
		))
		cred, err := authorizer.Get(t.Context(), hostOf(t, server.URL))
		require.NoError(t, err)
		require.Equal(t, testUsername, cred.Username)
	})

	t.Run("credentials are sent over plain HTTP to an allowlisted host", func(t *testing.T) {
		server := newAuthRegistryServer(testUsername, testPassword)
		server.Start()
		t.Cleanup(server.Close)

		host := localhostOf(t, server.URL)
		authorizer := NewEphemeralAuthorizer(
			false,
			RegistryConfig{PlainHTTPHosts: []string{host}},
		)
		require.NoError(t, authorizer.Login(
			t.Context(),
			host,
			testUsername,
			testPassword,
		))
		cred, err := authorizer.Get(t.Context(), host)
		require.NoError(t, err)
		require.Equal(t, testUsername, cred.Username)
	})

	t.Run("credentials are sent over HTTPS", func(t *testing.T) {
		server := newAuthRegistryServer(testUsername, testPassword)
		server.StartTLS()
		t.Cleanup(server.Close)

		// insecure is required to accept the server's self-signed certificate.
		authorizer := NewEphemeralAuthorizer(true, RegistryConfig{})
		require.NoError(t, authorizer.Login(
			t.Context(),
			localhostOf(t, server.URL),
			testUsername,
			testPassword,
		))
	})
}

func TestEphemeralAuthorizer_plainHTTPAllowed(t *testing.T) {
	authorizer := NewEphemeralAuthorizer(
		false,
		RegistryConfig{PlainHTTPHosts: []string{
			"registry.example.com:5000",
			"charts.internal",
		}},
	)
	testCases := []struct {
		host    string
		allowed bool
	}{
		{host: "registry.example.com:5000", allowed: true},
		{host: "Registry.Example.com:5000", allowed: true},
		{host: "charts.internal", allowed: true},
		// A listed host must match the port, or its absence, too.
		{host: "registry.example.com", allowed: false},
		{host: "registry.example.com:5001", allowed: false},
		{host: "charts.internal:443", allowed: false},
		{host: "charts.internal.", allowed: false},
		{host: "sub.charts.internal", allowed: false},
		{host: "ghcr.io", allowed: false},
		// Loopback IP literals are always allowed.
		{host: "127.0.0.1", allowed: true},
		{host: "127.0.0.1:5000", allowed: true},
		{host: "127.1.2.3:5000", allowed: true},
		{host: "[::1]:5000", allowed: true},
		{host: "::1", allowed: true},
		// Names are not resolved, and other addresses are not loopback.
		{host: "localhost", allowed: false},
		{host: "localhost:5000", allowed: false},
		{host: "127.0.0.1.example.com", allowed: false},
		{host: "10.0.0.1:5000", allowed: false},
		{host: "0.0.0.0:5000", allowed: false},
	}
	for _, testCase := range testCases {
		t.Run(testCase.host, func(t *testing.T) {
			require.Equal(
				t,
				testCase.allowed,
				authorizer.plainHTTPAllowed(testCase.host),
			)
		})
	}
}

// newConnCountingServer starts a plain HTTP server that counts the connections
// it accepts. Connections are counted, not requests, because a TLS handshake
// sent to a plain HTTP server never reaches its handler.
func newConnCountingServer(conns *atomic.Int32) *httptest.Server {
	server := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	server.Start()
	return server
}

// localhostOf returns the host of serverURL with its loopback IP replaced by
// the name "localhost", which is not a loopback IP literal.
func localhostOf(t *testing.T, serverURL string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(hostOf(t, serverURL))
	require.NoError(t, err)
	return net.JoinHostPort("localhost", port)
}

func hostOf(t *testing.T, serverURL string) string {
	t.Helper()
	return strings.TrimPrefix(strings.TrimPrefix(serverURL, "https://"), "http://")
}

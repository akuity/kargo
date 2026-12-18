package helm

import (
	"crypto/tls"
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
			client, err := NewRegistryClient(tt.authorizer)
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

		// Unwrap the transport chain: retry.Transport -> fallbackTransport ->
		// *http.Transport to verify InsecureSkipVerify is set.
		retryT, ok := authorizer.Client.Client.Transport.(*retry.Transport)
		assert.True(t, ok, "expected outermost transport to be *retry.Transport")
		if ok {
			fallbackT, ok := retryT.Base.(*fallbackTransport)
			assert.True(t, ok, "expected inner transport to be *fallbackTransport")
			if ok {
				httpT, ok := fallbackT.Base.(*http.Transport)
				assert.True(t, ok, "expected base transport to be *http.Transport")
				if ok {
					assert.NotNil(t, httpT.TLSClientConfig)
					assert.True(t, httpT.TLSClientConfig.InsecureSkipVerify)
				}
			}
		}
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
		authorizer := NewEphemeralAuthorizer(false, RegistryConfig{PlainHTTPHosts: []string{host}})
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
}

func Test_fallbackTransport_RoundTrip(t *testing.T) {
	// A plain HTTP server only invokes its handler for a plain HTTP request,
	// so this counts exactly those.
	var plainHTTPRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			plainHTTPRequests.Add(1)
			w.WriteHeader(http.StatusOK)
		},
	))
	t.Cleanup(server.Close)

	get := func(t *testing.T, transport *fallbackTransport, host string) error {
		req, err := http.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			"https://"+host+"/v2/",
			nil,
		)
		require.NoError(t, err)
		resp, err := transport.RoundTrip(req)
		if err == nil {
			require.NoError(t, resp.Body.Close())
		}
		return err
	}

	t.Run("host that may not serve plain HTTP is not retried", func(t *testing.T) {
		plainHTTPRequests.Store(0)
		host := localhostOf(t, server.URL)
		transport := newTransport(http.DefaultTransport, RegistryConfig{})
		var tlsErr tls.RecordHeaderError
		require.ErrorAs(t, get(t, transport, host), &tlsErr)
		require.Zero(t, plainHTTPRequests.Load())
		_, switched := transport.httpHosts.Load(host)
		require.False(t, switched)
	})

	t.Run("allowlisted host is retried and remembered", func(t *testing.T) {
		plainHTTPRequests.Store(0)
		host := localhostOf(t, server.URL)
		transport := newTransport(
			http.DefaultTransport,
			RegistryConfig{PlainHTTPHosts: []string{host}},
		)
		require.NoError(t, get(t, transport, host))
		require.NoError(t, get(t, transport, host))
		require.EqualValues(t, 2, plainHTTPRequests.Load())
		switched, ok := transport.httpHosts.Load(host)
		require.True(t, ok)
		require.Equal(t, true, switched)
	})

	t.Run("loopback IP is retried", func(t *testing.T) {
		plainHTTPRequests.Store(0)
		transport := newTransport(http.DefaultTransport, RegistryConfig{})
		require.NoError(t, get(t, transport, hostOf(t, server.URL)))
		require.EqualValues(t, 1, plainHTTPRequests.Load())
	})
}

func Test_fallbackTransport_plainHTTPAllowed(t *testing.T) {
	transport := newTransport(
		nil,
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
				transport.plainHTTPAllowed(testCase.host),
			)
		})
	}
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

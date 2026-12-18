package chart

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/helm"
)

func TestNewOCISelector(t *testing.T) {
	testCases := []struct {
		name       string
		sub        kargoapi.ChartSubscription
		assertions func(*testing.T, Selector, error)
	}{
		{
			name: "error building base selector",
			sub: kargoapi.ChartSubscription{
				SemverConstraint: "invalid", // This will force an error
			},
			assertions: func(t *testing.T, _ Selector, err error) {
				require.ErrorContains(t, err, "error building base selector")
			},
		},
		{
			name: "error parsing repo url",
			sub: kargoapi.ChartSubscription{
				RepoURL: "https://charts.example.com", // Not OCI
			},
			assertions: func(t *testing.T, _ Selector, err error) {
				require.ErrorContains(t, err, "error parsing repository URL")
			},
		},
		{
			name: "success",
			sub: kargoapi.ChartSubscription{
				RepoURL: "oci://charts.example.com/repo",
				Name:    "my-chart",
			},
			assertions: func(t *testing.T, s Selector, err error) {
				require.NoError(t, err)
				o, ok := s.(*ociSelector)
				require.True(t, ok)
				require.NotNil(t, o.baseSelector)
				require.NotNil(t, o.repo)
			},
		},
		{
			name: "insecureSkipTLSVerify propagated to authorizer",
			sub: kargoapi.ChartSubscription{
				RepoURL:               "oci://charts.example.com/repo",
				InsecureSkipTLSVerify: true,
			},
			assertions: func(t *testing.T, s Selector, err error) {
				require.NoError(t, err)
				o, ok := s.(*ociSelector)
				require.True(t, ok)
				require.True(t, o.insecureSkipTLSVerify)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s, err := newOCISelector(t.Context(), testCase.sub, nil, helm.RegistryConfig{})
			testCase.assertions(t, s, err)
		})
	}
}

func TestNewOCISelector_plainHTTPRegistry(t *testing.T) {
	testCreds := &helm.Credentials{Username: "user", Password: "pass"}
	testCases := []struct {
		name        string
		insecure    bool
		allowlisted bool
		creds       *helm.Credentials
		assertions  func(t *testing.T, s Selector, err error, credsReceived bool)
	}{
		{
			name:  "HTTPS is used when TLS is verified",
			creds: testCreds,
			assertions: func(t *testing.T, _ Selector, err error, credsReceived bool) {
				require.ErrorContains(t, err, "HTTP response to HTTPS client")
				require.False(t, credsReceived)
			},
		},
		{
			name:     "HTTPS is used when TLS is not verified",
			insecure: true,
			creds:    testCreds,
			assertions: func(t *testing.T, _ Selector, err error, credsReceived bool) {
				require.ErrorContains(t, err, "HTTP response to HTTPS client")
				require.False(t, credsReceived)
			},
		},
		{
			name:     "HTTPS is used anonymously when TLS is not verified",
			insecure: true,
			assertions: func(t *testing.T, s Selector, err error, credsReceived bool) {
				require.NoError(t, err)
				o, ok := s.(*ociSelector)
				require.True(t, ok)
				require.False(t, o.repo.PlainHTTP)
				require.False(t, credsReceived)
			},
		},
		{
			name:        "credentials are sent over plain HTTP to an allowlisted host",
			allowlisted: true,
			creds:       testCreds,
			assertions: func(t *testing.T, s Selector, err error, credsReceived bool) {
				require.NoError(t, err)
				o, ok := s.(*ociSelector)
				require.True(t, ok)
				require.True(t, o.repo.PlainHTTP)
				require.True(t, credsReceived)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var credsReceived atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "" {
						credsReceived.Store(true)
						w.WriteHeader(http.StatusOK)
						return
					}
					w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
					w.WriteHeader(http.StatusUnauthorized)
				},
			))
			t.Cleanup(server.Close)

			// "localhost" is not a loopback IP literal, so it gets no
			// plain HTTP exemption unless allowlisted.
			_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
			require.NoError(t, err)
			host := net.JoinHostPort("localhost", port)
			var registryCfg helm.RegistryConfig
			if testCase.allowlisted {
				registryCfg.PlainHTTPHosts = []string{host}
			}
			s, err := newOCISelector(
				t.Context(),
				kargoapi.ChartSubscription{
					RepoURL:               "oci://" + host + "/repo",
					InsecureSkipTLSVerify: testCase.insecure,
				},
				testCase.creds,
				registryCfg,
			)
			testCase.assertions(t, s, err, credsReceived.Load())
		})
	}
}

func Test_ociSelector_Select(t *testing.T) {
	// Instead of mocking out an OCI registry, it's more expedient to use Kargo's
	// own chart repo on ghcr.io to test this.
	s, err := newOCISelector(
		t.Context(),
		kargoapi.ChartSubscription{
			RepoURL: "oci://ghcr.io/akuity/kargo-charts/kargo",
		},
		nil,
		helm.RegistryConfig{},
	)
	require.NoError(t, err)
	versions, err := s.Select(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, versions)
}

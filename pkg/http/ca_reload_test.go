package http

import (
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/http/tlstest"
)

func TestNewCAReloadingTransport(t *testing.T) {
	testCases := []struct {
		name   string
		setup  func(*testing.T) string
		assert func(*testing.T, http.RoundTripper, error)
	}{
		{
			name:  "no CA cert file specified",
			setup: func(*testing.T) string { return "" },
			assert: func(t *testing.T, rt http.RoundTripper, err error) {
				require.NoError(t, err)
				require.NotNil(t, rt)
			},
		},
		{
			name:  "CA cert file does not exist",
			setup: func(*testing.T) string { return "/bogus/path" },
			assert: func(t *testing.T, _ http.RoundTripper, err error) {
				require.ErrorContains(t, err, "error reading CA cert file")
				require.ErrorContains(t, err, "/bogus/path")
			},
		},
		{
			name: "CA cert file has invalid contents",
			setup: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "ca.crt")
				require.NoError(t, os.WriteFile(path, []byte("invalid"), 0o600))
				return path
			},
			assert: func(t *testing.T, _ http.RoundTripper, err error) {
				require.ErrorContains(t, err, "error building CA cert pool")
				require.ErrorContains(t, err, "invalid CA cert data")
			},
		},
		{
			name: "CA cert file has valid contents",
			setup: func(t *testing.T) string {
				_, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
				path := filepath.Join(t.TempDir(), "ca.crt")
				require.NoError(t, os.WriteFile(path, certPEM, 0o600))
				return path
			},
			assert: func(t *testing.T, rt http.RoundTripper, err error) {
				require.NoError(t, err)
				require.NotNil(t, rt)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			rt, err := NewCAReloadingTransport(testCase.setup(t), 0)
			testCase.assert(t, rt, err)
		})
	}
}

func TestCAReloadingTransportReload(t *testing.T) {
	testCases := []struct {
		name     string
		interval time.Duration
		// run receives a server whose current certificate is already trusted
		// via the CA cert file at caCertPath, and a transport built from it.
		run func(
			t *testing.T,
			srv *tlstest.RotatingTLSServer,
			caCertPath string,
			rt http.RoundTripper,
		)
	}{
		{
			name: "trusts the server's new cert once the CA cert file is updated",
			run: func(
				t *testing.T,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				newCertPEM := srv.Rotate(t)
				requireUnknownAuthority(t, get(t, rt, srv.URL))
				tlstest.ReplaceFile(t, caCertPath, newCertPEM)
				require.NoError(t, get(t, rt, srv.URL))
			},
		},
		{
			name:     "rereads the CA cert file only once the interval elapses",
			interval: time.Hour,
			run: func(
				t *testing.T,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				tlstest.ReplaceFile(t, caCertPath, srv.Rotate(t))
				requireUnknownAuthority(t, get(t, rt, srv.URL))
				// Let the interval elapse without sleeping through it.
				reloadingTransport, ok := rt.(*caReloadingTransport)
				require.True(t, ok)
				reloadingTransport.mu.Lock()
				reloadingTransport.lastChecked = time.Now().Add(-time.Hour)
				reloadingTransport.mu.Unlock()
				require.NoError(t, get(t, rt, srv.URL))
			},
		},
		{
			name: "keeps the current CA cert when the file becomes invalid",
			run: func(
				t *testing.T,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				tlstest.ReplaceFile(t, caCertPath, []byte("invalid"))
				require.NoError(t, get(t, rt, srv.URL))
			},
		},
		{
			name: "keeps the current CA cert when the file disappears",
			run: func(
				t *testing.T,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				require.NoError(t, os.Remove(caCertPath))
				require.NoError(t, get(t, rt, srv.URL))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			srv, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
			caCertPath := filepath.Join(t.TempDir(), "ca.crt")
			tlstest.ReplaceFile(t, caCertPath, certPEM)
			rt, err := NewCAReloadingTransport(caCertPath, testCase.interval)
			require.NoError(t, err)
			require.NoError(t, get(t, rt, srv.URL))
			testCase.run(t, srv, caCertPath, rt)
		})
	}
}

func TestCAReloadingTransportConcurrentReload(t *testing.T) {
	t.Parallel()

	const (
		numGoroutines = 20
		numRequests   = 10
		numRotations  = 5
	)
	srv, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
	caCertPath := filepath.Join(t.TempDir(), "ca.crt")
	tlstest.ReplaceFile(t, caCertPath, certPEM)
	rt, err := NewCAReloadingTransport(caCertPath, 0)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errCh := make(chan error, numGoroutines*numRequests)
	for range numGoroutines {
		wg.Go(func() {
			for range numRequests {
				req, reqErr := http.NewRequestWithContext(
					t.Context(),
					http.MethodGet,
					srv.URL,
					nil,
				)
				if reqErr != nil {
					errCh <- reqErr
					continue
				}
				resp, reqErr := rt.RoundTrip(req)
				if reqErr == nil {
					_ = resp.Body.Close()
				}
				errCh <- reqErr
			}
		})
	}
	var lastCertPEM []byte
	for range numRotations {
		lastCertPEM = srv.Rotate(t)
		tlstest.ReplaceFile(t, caCertPath, lastCertPEM)
	}
	wg.Wait()
	close(errCh)

	for reqErr := range errCh {
		if reqErr != nil {
			requireUnknownAuthority(t, reqErr)
		}
	}
	require.NoError(t, get(t, rt, srv.URL))
}

func TestBuildCACertPool(t *testing.T) {
	t.Parallel()

	_, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
	testCases := []struct {
		name        string
		caCertBytes []byte
		assertions  func(*testing.T, *x509.CertPool, error)
	}{
		{
			name:        "invalid cert bytes provided",
			caCertBytes: []byte("junk"),
			assertions: func(t *testing.T, _ *x509.CertPool, err error) {
				require.Error(t, err)
				require.Equal(t, "invalid CA cert data", err.Error())
			},
		},
		{
			name:        "valid cert bytes provided",
			caCertBytes: certPEM,
			assertions: func(t *testing.T, caCertPool *x509.CertPool, err error) {
				require.NoError(t, err)
				require.NotNil(t, caCertPool)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			caCertPool, err := buildCACertPool(testCase.caCertBytes)
			testCase.assertions(t, caCertPool, err)
		})
	}
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

// get makes a GET request to url using rt and returns any transport error.
func get(t *testing.T, rt http.RoundTripper, url string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return nil
}

func requireUnknownAuthority(t *testing.T, err error) {
	t.Helper()
	var unknownAuthorityErr x509.UnknownAuthorityError
	require.ErrorAs(t, err, &unknownAuthorityErr)
}

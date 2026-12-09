package tls

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/tls/tlstest"
)

func TestNewCATransport(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name            string
		setup           func(*testing.T) string
		refreshInterval time.Duration
		assert          func(*testing.T, http.RoundTripper, error)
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
			name:            "refresh interval not positive",
			setup:           func(*testing.T) string { return "/bogus/path" },
			refreshInterval: 0,
			assert: func(t *testing.T, _ http.RoundTripper, err error) {
				require.ErrorContains(t, err, "invalid CA cert refresh interval")
			},
		},
		{
			name:            "CA cert file does not exist",
			setup:           func(*testing.T) string { return "/bogus/path" },
			refreshInterval: time.Hour,
			assert: func(t *testing.T, _ http.RoundTripper, err error) {
				require.ErrorContains(t, err, "error reading CA cert file")
				require.ErrorContains(t, err, "/bogus/path")
			},
		},
		{
			name: "CA cert file has invalid contents",
			setup: func(t *testing.T) string {
				path := filepath.Join(t.TempDir(), "ca.crt")
				tlstest.ReplaceFile(t, path, []byte("invalid"))
				return path
			},
			refreshInterval: time.Hour,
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
				tlstest.ReplaceFile(t, path, certPEM)
				return path
			},
			refreshInterval: time.Hour,
			assert: func(t *testing.T, rt http.RoundTripper, err error) {
				require.NoError(t, err)
				require.NotNil(t, rt)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			rt, err := NewCATransport(
				t.Context(),
				testCase.setup(t),
				testCase.refreshInterval,
			)
			testCase.assert(t, rt, err)
		})
	}
}

func TestCATransportRefresh(t *testing.T) {
	t.Parallel()
	const refreshInterval = 10 * time.Millisecond
	testCases := []struct {
		name string
		// run receives a server whose current certificate is already trusted
		// via the CA cert file at caCertPath, and a transport built from it.
		run func(
			t *testing.T,
			cancel context.CancelFunc,
			srv *tlstest.RotatingTLSServer,
			caCertPath string,
			rt http.RoundTripper,
		)
	}{
		{
			name: "trusts the server's new cert once the CA cert file is updated",
			run: func(
				t *testing.T,
				_ context.CancelFunc,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				newCertPEM := srv.Rotate(t)
				requireUnknownAuthority(t, get(t, rt, srv.URL))
				tlstest.ReplaceFile(t, caCertPath, newCertPEM)
				require.Eventually(
					t,
					func() bool { return get(t, rt, srv.URL) == nil },
					5*time.Second,
					refreshInterval,
				)
			},
		},
		{
			name: "keeps the current CA cert when the file becomes invalid",
			run: func(
				t *testing.T,
				_ context.CancelFunc,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				tlstest.ReplaceFile(t, caCertPath, []byte("invalid"))
				require.Never(
					t,
					func() bool { return get(t, rt, srv.URL) != nil },
					20*refreshInterval,
					refreshInterval,
				)
			},
		},
		{
			name: "keeps the current CA cert when the file disappears",
			run: func(
				t *testing.T,
				_ context.CancelFunc,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				require.NoError(t, os.Remove(caCertPath))
				require.Never(
					t,
					func() bool { return get(t, rt, srv.URL) != nil },
					20*refreshInterval,
					refreshInterval,
				)
			},
		},
		{
			name: "stops refreshing when ctx is canceled",
			run: func(
				t *testing.T,
				cancel context.CancelFunc,
				srv *tlstest.RotatingTLSServer,
				caCertPath string,
				rt http.RoundTripper,
			) {
				cancel()
				// Let a reread already under way when ctx was canceled finish.
				time.Sleep(10 * refreshInterval)
				tlstest.ReplaceFile(t, caCertPath, srv.Rotate(t))
				require.Never(
					t,
					func() bool { return get(t, rt, srv.URL) == nil },
					20*refreshInterval,
					refreshInterval,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			srv, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
			caCertPath := filepath.Join(t.TempDir(), "ca.crt")
			tlstest.ReplaceFile(t, caCertPath, certPEM)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rt, err := NewCATransport(ctx, caCertPath, refreshInterval)
			require.NoError(t, err)
			require.NoError(t, get(t, rt, srv.URL))
			testCase.run(t, cancel, srv, caCertPath, rt)
		})
	}
}

func TestCATransportClosesIdleConnectionsWhenCanceled(t *testing.T) {
	t.Parallel()
	// Unlike tlstest's server, this one keeps connections alive, so the
	// transport has an idle connection to close.
	var closed atomic.Bool
	srv := httptest.NewUnstartedServer(okHandler())
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed.Store(true)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	caCertPath := filepath.Join(t.TempDir(), "ca.crt")
	tlstest.ReplaceFile(
		t,
		caCertPath,
		pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: srv.Certificate().Raw,
		}),
	)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rt, err := NewCATransport(ctx, caCertPath, time.Hour)
	require.NoError(t, err)
	require.NoError(t, get(t, rt, srv.URL))
	require.False(t, closed.Load())

	cancel()
	require.Eventually(t, closed.Load, 5*time.Second, 10*time.Millisecond)
}

func TestCATransportConcurrentRefresh(t *testing.T) {
	t.Parallel()
	const (
		refreshInterval = time.Millisecond
		numGoroutines   = 20
		numRequests     = 10
		numRotations    = 5
	)
	srv, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
	caCertPath := filepath.Join(t.TempDir(), "ca.crt")
	tlstest.ReplaceFile(t, caCertPath, certPEM)
	rt, err := NewCATransport(t.Context(), caCertPath, refreshInterval)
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
	for range numRotations {
		tlstest.ReplaceFile(t, caCertPath, srv.Rotate(t))
		time.Sleep(2 * refreshInterval)
	}
	wg.Wait()
	close(errCh)

	// A request may race a rotation and see a cert its CA does not trust yet,
	// but nothing else may go wrong.
	for reqErr := range errCh {
		if reqErr != nil {
			requireUnknownAuthority(t, reqErr)
		}
	}
	require.Eventually(
		t,
		func() bool { return get(t, rt, srv.URL) == nil },
		5*time.Second,
		refreshInterval,
	)
}

func TestBuildCACertPool(t *testing.T) {
	t.Parallel()
	_, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
	testCases := []struct {
		name        string
		caCertBytes []byte
		assert      func(*testing.T, *x509.CertPool, error)
	}{
		{
			name:        "invalid cert bytes provided",
			caCertBytes: []byte("junk"),
			assert: func(t *testing.T, _ *x509.CertPool, err error) {
				require.EqualError(t, err, "invalid CA cert data")
			},
		},
		{
			name:        "valid cert bytes provided",
			caCertBytes: certPEM,
			assert: func(t *testing.T, caCertPool *x509.CertPool, err error) {
				require.NoError(t, err)
				require.NotNil(t, caCertPool)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			caCertPool, err := buildCACertPool(testCase.caCertBytes)
			testCase.assert(t, caCertPool, err)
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

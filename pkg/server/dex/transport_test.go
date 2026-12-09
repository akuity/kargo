package dex

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/tls/tlstest"
)

func TestNewTransport(t *testing.T) {
	t.Parallel()
	srv, certPEM := tlstest.NewRotatingTLSServer(t, okHandler())
	caCertPath := filepath.Join(t.TempDir(), "ca.crt")
	tlstest.ReplaceFile(t, caCertPath, certPEM)
	rt, err := NewTransport(
		t.Context(),
		ProxyConfig{
			CACertPath:           caCertPath,
			CACertReloadInterval: time.Hour,
		},
	)
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodGet,
		srv.URL,
		nil,
	)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

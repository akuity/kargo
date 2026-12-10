package tls

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-cleanhttp"

	"github.com/akuity/kargo/pkg/logging"
)

// NewCATransport returns an http.RoundTripper that trusts only the CA cert in
// the file at caCertPath. It rereads the file every refreshInterval until ctx
// is canceled, so a reissued CA cert (e.g. one renewed by cert-manager and
// updated in a mounted Secret) is trusted without a restart, and then closes
// its idle connections. A failed reread leaves the current CA cert in place.
// If caCertPath is empty, the returned transport trusts the system roots and
// reads no file.
func NewCATransport(
	ctx context.Context,
	caCertPath string,
	refreshInterval time.Duration,
) (http.RoundTripper, error) {
	if caCertPath == "" {
		return newTLSTransport(nil), nil
	}
	if refreshInterval <= 0 {
		return nil, fmt.Errorf(
			"invalid CA cert refresh interval %s: must be positive",
			refreshInterval,
		)
	}
	t := &caTransport{
		caCertPath:      caCertPath,
		refreshInterval: refreshInterval,
	}
	if _, err := t.load(); err != nil {
		return nil, err
	}
	go t.refresh(ctx)
	return t, nil
}

// caTransport is an http.RoundTripper that delegates to an *http.Transport
// trusting the CA cert in a file, and replaces that *http.Transport whenever
// the file's contents change. A transport's trusted CAs cannot change once it
// is in use, so a new CA cert needs a new transport.
type caTransport struct {
	caCertPath      string
	refreshInterval time.Duration
	// caCertBytes is the content of the CA cert file last loaded. Only load
	// reads or writes it, and calls to load never overlap.
	caCertBytes []byte
	transport   atomic.Pointer[http.Transport]
}

// RoundTrip implements http.RoundTripper.
func (c *caTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return c.transport.Load().RoundTrip(req)
}

// refresh rereads the CA cert file every refreshInterval until ctx is
// canceled, then closes the transport's idle connections.
func (c *caTransport) refresh(ctx context.Context) {
	logger := logging.LoggerFromContext(ctx).WithValues("path", c.caCertPath)
	ticker := time.NewTicker(c.refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Nothing will refresh this transport now, and an abandoned one
			// would otherwise hold its idle connections open until they time
			// out.
			c.transport.Load().CloseIdleConnections()
			return
		case <-ticker.C:
			changed, err := c.load()
			if err != nil {
				logger.Error(err, "error refreshing CA cert; keeping current CA cert")
			} else if changed {
				logger.Info("refreshed CA cert")
			}
		}
	}
}

// load reads the CA cert file and, if its contents have changed, replaces the
// transport with one that trusts the new CA cert. It reports whether it
// replaced the transport.
func (c *caTransport) load() (bool, error) {
	caCertBytes, err := os.ReadFile(c.caCertPath)
	if err != nil {
		return false, fmt.Errorf("error reading CA cert file %q: %w", c.caCertPath, err)
	}
	if c.caCertBytes != nil && bytes.Equal(caCertBytes, c.caCertBytes) {
		return false, nil
	}
	caCertPool, err := buildCACertPool(caCertBytes)
	if err != nil {
		return false, fmt.Errorf("error building CA cert pool: %w", err)
	}
	c.caCertBytes = caCertBytes
	if previous := c.transport.Swap(newTLSTransport(caCertPool)); previous != nil {
		// Idle connections were verified against the previous CA cert.
		previous.CloseIdleConnections()
	}
	return true, nil
}

// newTLSTransport returns a pooled *http.Transport that verifies servers
// against caCertPool, or against the system roots if caCertPool is nil.
func newTLSTransport(caCertPool *x509.CertPool) *http.Transport {
	transport := cleanhttp.DefaultPooledTransport()
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    caCertPool,
	}
	return transport
}

// buildCACertPool returns a *x509.CertPool built from the provided bytes, which
// are assumed to represent a PEM-encoded CA certificate.
func buildCACertPool(caCertBytes []byte) (*x509.CertPool, error) {
	caCertPool := x509.NewCertPool()
	if ok := caCertPool.AppendCertsFromPEM(caCertBytes); !ok {
		return nil, errors.New("invalid CA cert data")
	}
	return caCertPool, nil
}

package tls

import (
	"context"
	"crypto/tls"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/akuity/kargo/pkg/logging"
)

// certRefreshInterval is how often a CertCache returned by NewCertCache rereads
// its certificate and key files.
const certRefreshInterval = time.Minute

// CertCache holds a TLS certificate read from a certificate file and key file,
// and keeps it current as those files change.
type CertCache interface {
	// GetCertificate returns the cached certificate. It is suitable for use as
	// a tls.Config's GetCertificate.
	GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error)
}

// NewCertCache returns a CertCache holding the certificate read from certPath
// and keyPath. It rereads the files periodically until ctx is canceled, so a
// renewed certificate is served without a restart. A failed reread leaves the
// cached certificate in place.
func NewCertCache(
	ctx context.Context,
	certPath string,
	keyPath string,
) (CertCache, error) {
	return newCertCache(ctx, certPath, keyPath, certRefreshInterval)
}

// newCertCache is NewCertCache with the interval between rereads of the files
// as a parameter.
func newCertCache(
	ctx context.Context,
	certPath string,
	keyPath string,
	refreshInterval time.Duration,
) (CertCache, error) {
	c := &certCache{
		certPath:        certPath,
		keyPath:         keyPath,
		refreshInterval: refreshInterval,
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	go c.refresh(ctx)
	return c, nil
}

type certCache struct {
	certPath        string
	keyPath         string
	refreshInterval time.Duration
	cert            atomic.Pointer[tls.Certificate]
}

// GetCertificate implements CertCache.
func (c *certCache) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return c.cert.Load(), nil
}

// refresh rereads the certificate every refreshInterval until ctx is canceled.
func (c *certCache) refresh(ctx context.Context) {
	logger := logging.LoggerFromContext(ctx).WithValues(
		"cert", c.certPath,
		"key", c.keyPath,
	)
	ticker := time.NewTicker(c.refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.load(); err != nil {
				logger.Error(err, "error refreshing TLS certificate")
			}
		}
	}
}

// load reads the certificate and key files and caches the result.
func (c *certCache) load() error {
	cert, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		return fmt.Errorf("error loading TLS certificate: %w", err)
	}
	c.cert.Store(&cert)
	return nil
}

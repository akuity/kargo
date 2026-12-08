package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/akuity/kargo/pkg/logging"
)

// certPollInterval is how often the certificate and key files are reread.
const certPollInterval = 10 * time.Second

// ServeTLS is like srv.ServeTLS, except that it rereads the certificate and
// key files periodically, so a renewed certificate (e.g. one reissued by
// cert-manager and updated in a mounted Secret) is served without a restart.
// It stops rereading the files when ctx is canceled or serving stops.
func ServeTLS(
	ctx context.Context,
	srv *http.Server,
	l net.Listener,
	certPath string,
	keyPath string,
) error {
	return serveTLS(ctx, srv, l, certPath, keyPath, certPollInterval)
}

func serveTLS(
	ctx context.Context,
	srv *http.Server,
	l net.Listener,
	certPath string,
	keyPath string,
	pollInterval time.Duration,
) error {
	reloader := &certReloader{certPath: certPath, keyPath: keyPath}
	if err := reloader.load(); err != nil {
		return fmt.Errorf("error loading TLS certificate: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go reloader.poll(ctx, pollInterval)
	// The TLS settings belong to this listener rather than to srv, so one
	// *http.Server can serve several listeners, each with its own
	// certificate.
	return srv.Serve(tls.NewListener(l, &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: reloader.getCertificate,
		NextProtos:     nextProtos(srv.Protocols),
	}))
}

// nextProtos returns the ALPN protocols to offer over TLS for a server with the
// given protocols, the way http.Server.ServeTLS does: HTTP/2 first when it is
// enabled, then HTTP/1.1. A nil protocols enables both, as it does for
// http.Server.
func nextProtos(protocols *http.Protocols) []string {
	var protos []string
	if protocols == nil || protocols.HTTP2() {
		protos = append(protos, "h2")
	}
	if protocols == nil || protocols.HTTP1() {
		protos = append(protos, "http/1.1")
	}
	return protos
}

// certReloader holds a certificate loaded from a certificate file and key
// file, and reloads it from those files on demand. Polling is used rather
// than filesystem notifications so that reloading cannot be broken by the
// node running out of inotify watches or instances.
type certReloader struct {
	certPath string
	keyPath  string
	cert     atomic.Pointer[tls.Certificate]
}

// load reads the certificate and key files and, if they form a valid key
// pair, makes it the certificate to serve. Otherwise, the certificate being
// served is left unchanged.
func (c *certReloader) load() error {
	cert, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		return err
	}
	c.cert.Store(&cert)
	return nil
}

// poll reloads the certificate every interval until ctx is canceled.
func (c *certReloader) poll(ctx context.Context, interval time.Duration) {
	logger := logging.LoggerFromContext(ctx).WithValues(
		"cert", c.certPath,
		"key", c.keyPath,
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := c.load(); err != nil {
				logger.Error(err, "error reloading TLS certificate; serving the current one")
			}
		}
	}
}

// getCertificate implements tls.Config.GetCertificate.
func (c *certReloader) getCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return c.cert.Load(), nil
}

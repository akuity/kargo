package http

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/certwatcher"

	"github.com/akuity/kargo/pkg/logging"
)

// certPollInterval is how often the certificate files are reread, in
// addition to rereading them whenever they change on disk.
const certPollInterval = 10 * time.Second

// ServeTLS is like srv.ServeTLS, except that it rereads the certificate and
// key files when they change, so a renewed certificate (e.g. one reissued by
// cert-manager and updated in a mounted Secret) is served without a restart.
// It stops watching the files when ctx is canceled.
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
	watcher, err := certwatcher.New(certPath, keyPath)
	if err != nil {
		return fmt.Errorf("error loading TLS certificate: %w", err)
	}
	watcher.WithWatchInterval(pollInterval)
	go func() {
		if err := watcher.Start(ctx); err != nil {
			logging.LoggerFromContext(ctx).Error(
				err,
				"error watching TLS certificate; renewed certificates will not be served until restart",
				"cert", certPath,
				"key", keyPath,
			)
		}
	}()
	srv.TLSConfig = &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: watcher.GetCertificate,
	}
	// The certificate comes from srv.TLSConfig, so no paths are passed here.
	return srv.ServeTLS(l, "", "")
}

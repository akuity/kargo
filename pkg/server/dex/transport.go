package dex

import (
	"context"
	"net/http"

	kargotls "github.com/akuity/kargo/pkg/tls"
)

// NewTransport returns an http.RoundTripper for making requests to the Dex
// server described by cfg. If cfg specifies a CA cert file, the returned
// transport trusts only that CA and rereads the file every
// cfg.CACertReloadInterval until ctx is canceled, so that a reissued CA cert
// (e.g. one renewed by cert-manager and updated in a mounted Secret) is
// trusted without a restart.
func NewTransport(ctx context.Context, cfg ProxyConfig) (http.RoundTripper, error) {
	return kargotls.NewCATransport(
		ctx,
		cfg.CACertPath,
		cfg.CACertReloadInterval,
	)
}

package dex

import (
	"net/http"

	xhttp "github.com/akuity/kargo/pkg/http"
)

// NewTransport returns an http.RoundTripper for making requests to the Dex
// server described by cfg. If cfg specifies a CA cert file, the returned
// transport trusts only that CA and rereads the file, at most once per
// cfg.CACertReloadInterval, so that a reissued CA cert (e.g. one renewed by
// cert-manager and updated in a mounted Secret) is picked up without a
// restart.
func NewTransport(cfg ProxyConfig) (http.RoundTripper, error) {
	return xhttp.NewCAReloadingTransport(
		cfg.CACertPath,
		cfg.CACertReloadInterval,
	)
}

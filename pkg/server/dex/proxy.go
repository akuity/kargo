package dex

import (
	"crypto/tls"
	"fmt"
	"net/http/httputil"
	"net/url"

	"github.com/hashicorp/go-cleanhttp"
	"github.com/kelseyhightower/envconfig"
)

// ProxyConfig represents configuration for a reverse proxy to a Dex server.
type ProxyConfig struct {
	// ServerAddr is the address of the target Dex server, beginning with https://
	ServerAddr string `envconfig:"DEX_SERVER_ADDRESS" required:"true"`
}

// ProxyConfigFromEnv returns a ProxyConfig populated from environment
// variables.
func ProxyConfigFromEnv() ProxyConfig {
	cfg := ProxyConfig{}
	envconfig.MustProcess("", &cfg)
	return cfg
}

// NewProxy returns an *httputil.ReverseProxy that proxies requests to a Dex
// server.
func NewProxy(cfg ProxyConfig) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(cfg.ServerAddr)
	if err != nil {
		return nil, fmt.Errorf("error parsing URL %q: %w", cfg.ServerAddr, err)
	}

	transport := cleanhttp.DefaultPooledTransport()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport

	return proxy, nil
}

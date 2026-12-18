package helm

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-cleanhttp"
	"github.com/kelseyhightower/envconfig"
	"helm.sh/helm/v4/pkg/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/akuity/kargo/pkg/x/version"
)

// responseHeaderTimeout bounds how long a request to a registry may wait for
// response headers after the request is fully written. Registries answer in
// milliseconds; prolonged header silence means the connection is effectively
// dead. This bounds only time-to-first-header per request and imposes no
// limit on the total duration of a response transfer.
const responseHeaderTimeout = 30 * time.Second

// RegistryConfig is configuration for access to OCI chart registries.
type RegistryConfig struct {
	// PlainHTTPHosts lists hosts that may serve plain HTTP in addition to
	// loopback IP literals. Each must match host[:port] in the oci:// URL
	// exactly.
	PlainHTTPHosts []string `envconfig:"PLAIN_HTTP_CHART_REGISTRIES"`
}

// RegistryConfigFromEnv returns a RegistryConfig populated from environment
// variables. Blank entries are dropped and the rest trimmed.
func RegistryConfigFromEnv() RegistryConfig {
	cfg := RegistryConfig{}
	envconfig.MustProcess("", &cfg)
	hosts := make([]string, 0, len(cfg.PlainHTTPHosts))
	for _, h := range cfg.PlainHTTPHosts {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	cfg.PlainHTTPHosts = hosts
	return cfg
}

// NewRegistryClient creates a new registry client using the provided authorizer.
// This can be combined with an EphemeralAuthorizer to create a client that
// does not persist credentials to disk. The authorizer is used to authenticate
// requests to the registry, and the client is configured to write logs to
// io.Discard, meaning that it will not output any logs to the console or
// standard output.
//
// When plainHTTP is true, the client communicates with the registry over plain
// HTTP instead of HTTPS.
func NewRegistryClient(authorizer auth.Client, plainHTTP bool) (*registry.Client, error) {
	opts := []registry.ClientOption{
		registry.ClientOptWriter(io.Discard),
		registry.ClientOptAuthorizer(authorizer),
		// NB: Options like ClientOptCache and ClientOptHTTPClient do not have
		// an effect on the registry client when using the authorizer, as they
		// are only set when NewClient constructs a new authorizer internally.
	}
	if plainHTTP {
		opts = append(opts, registry.ClientOptPlainHTTP())
	}
	return registry.NewClient(opts...)
}

// EphemeralAuthorizer provides a temporary authorizer for registry operations.
// It uses an in-memory credentials store and does not persist any credentials
// to disk. This is useful for ephemeral operations where you do not want to
// store credentials permanently. For example, because you are working with
// multiple tenants in a single process.
type EphemeralAuthorizer struct {
	auth.Client
	credentials.Store

	// insecure records whether TLS verification is skipped.
	insecure bool
	cfg      RegistryConfig

	// plainHTTPHosts maps each probed host to whether it uses plain HTTP, so
	// that a host is probed at most once and every request this authorizer
	// serves for that host uses the same scheme.
	plainHTTPHosts   map[string]bool
	plainHTTPHostsMu sync.Mutex
}

// NewEphemeralAuthorizer creates a new EphemeralAuthorizer with an in-memory
// credentials store. This authorizer does not persist credentials to disk and
// is suitable for temporary operations where you do not want to store
// credentials permanently. When insecure is true, TLS certificate verification
// errors are ignored. This should be enabled only with great caution. cfg
// controls which hosts may serve plain HTTP.
func NewEphemeralAuthorizer(
	insecure bool,
	cfg RegistryConfig,
) *EphemeralAuthorizer {
	httpClient := &http.Client{
		Transport: retry.NewTransport(newRegistryTransport(insecure)),
	}

	store := credentials.NewMemoryStore()

	client := auth.Client{
		Client:     httpClient,
		Cache:      auth.NewCache(),
		Credential: credentials.Credential(store),
	}
	client.SetUserAgent("Kargo/" + version.GetVersion().Version)

	return &EphemeralAuthorizer{
		Client:         client,
		Store:          store,
		insecure:       insecure,
		cfg:            cfg,
		plainHTTPHosts: map[string]bool{},
	}
}

// Login logs in to the specified registry using the provided username and
// password. It uses the in-memory credentials store to save the credentials
// for the registry host. This method does not persist credentials to disk, so
// it is suitable for ephemeral operations where you do not want to store
// credentials permanently. Credentials are sent over plain HTTP only when
// IsPlainHTTP reports true for host.
func (a *EphemeralAuthorizer) Login(ctx context.Context, host, username, password string) error {
	reg, err := remote.NewRegistry(host)
	if err != nil {
		return err
	}
	reg.PlainHTTP = a.IsPlainHTTP(ctx, host)
	// NB: We set the authorizer on the registry client to ensure that the
	// HTTP transport is used by the login operation below.
	reg.Client = &a.Client

	return credentials.Login(ctx, a.Store, reg, auth.Credential{
		Username: username,
		Password: password,
	})
}

// newRegistryTransport returns an HTTP transport for talking to a registry.
// When insecure is true, TLS certificate verification is skipped.
func newRegistryTransport(insecure bool) *http.Transport {
	transport := cleanhttp.DefaultTransport()
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	if insecure {
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // #nosec G402 -- explicitly allowed by insecureSkipTLSVerify
		}
	}
	return transport
}

// IsPlainHTTP reports whether the OCI registry at host is to be contacted over
// plain HTTP rather than HTTPS. Only a loopback IP literal or a host listed in
// the authorizer's RegistryConfig can use plain HTTP. For any other host it
// returns false without contacting the host, so an endpoint answering in
// plaintext can never select plain HTTP for that host. Skipping TLS
// verification does not change this: it accepts any certificate, but still
// requires TLS.
//
// A host that may use plain HTTP is probed, once, and the result is remembered
// for the life of the authorizer, so that login and every later request agree
// on the scheme. The probe requests https://<host>/v2/ and treats evidence that
// the server spoke HTTP to an HTTPS request -- http.ErrSchemeMismatch, or a TLS
// record-header error whose first bytes spell "HTTP/" -- as conclusive. It
// uses the authorizer's TLS posture so it behaves like real registry traffic.
//
// On an inconclusive result (for example, an unreachable host) it returns
// false, so callers default to HTTPS and surface the real error on the actual
// request.
//
// Detecting the scheme up front is necessary because oras-go, since v2.6.1,
// refuses to silently downgrade HTTPS to HTTP: it compares the scheme of the
// request it builds against the registry's responses, so the scheme must be
// chosen before the request is built.
func (a *EphemeralAuthorizer) IsPlainHTTP(ctx context.Context, host string) bool {
	if !a.plainHTTPAllowed(host) {
		return false
	}
	a.plainHTTPHostsMu.Lock()
	defer a.plainHTTPHostsMu.Unlock()
	plainHTTP, ok := a.plainHTTPHosts[host]
	if !ok {
		plainHTTP = a.probePlainHTTP(ctx, host)
		a.plainHTTPHosts[host] = plainHTTP
	}
	return plainHTTP
}

// probePlainHTTP requests https://<host>/v2/ and reports whether the server
// answered in plain HTTP.
func (a *EphemeralAuthorizer) probePlainHTTP(
	ctx context.Context,
	host string,
) bool {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		"https://"+host+"/v2/",
		nil,
	)
	if err != nil {
		return false
	}

	client := &http.Client{Transport: newRegistryTransport(a.insecure)}
	// #nosec G704 -- host identifies the operator-configured registry the caller
	// is already about to contact; this probe only determines its scheme and
	// introduces no new SSRF surface.
	resp, err := client.Do(req)
	if err != nil {
		var tlsErr tls.RecordHeaderError
		return errors.Is(err, http.ErrSchemeMismatch) ||
			(errors.As(err, &tlsErr) && string(tlsErr.RecordHeader[:]) == "HTTP/")
	}
	_ = resp.Body.Close()
	return false
}

// plainHTTPAllowed reports whether host is listed in cfg.PlainHTTPHosts or is
// a loopback IP literal. Names are not resolved.
func (a *EphemeralAuthorizer) plainHTTPAllowed(host string) bool {
	if slices.ContainsFunc(a.cfg.PlainHTTPHosts, func(h string) bool {
		return strings.EqualFold(h, host)
	}) {
		return true
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && addr.IsLoopback()
}

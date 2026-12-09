package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	fakeevent "github.com/akuity/kargo/pkg/event/fake"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/rbac"
)

func TestNewServer(t *testing.T) {
	testServerConfig := config.ServerConfig{}
	testClient, err := kubernetes.NewClient(
		t.Context(),
		&rest.Config{},
		kubernetes.ClientOptions{
			NewInternalClient: func(
				context.Context,
				*rest.Config,
				*runtime.Scheme,
				string,
			) (client.WithWatch, error) {
				return fake.NewClientBuilder().Build(), nil
			},
		},
	)
	require.NoError(t, err)
	testSender := &fakeevent.Sender{}

	s, ok := NewServer(
		testServerConfig,
		testClient,
		rbac.NewKubernetesRolesDatabase(
			testClient,
			testClient,
			rbac.RolesDatabaseConfigFromEnv(),
		),
		testSender,
		nil,
		nil,
	).(*server)

	require.True(t, ok)
	require.NotNil(t, s)
	require.Same(t, testClient, s.client)
	require.Nil(t, s.db)
	require.Nil(t, s.events)
	require.NotNil(t, testClient, s.rolesDB)
	require.Same(t, testSender, s.sender)
	require.Equal(t, testServerConfig, s.cfg)
	require.NotNil(t, s.getStageFn)
	require.NotNil(t, s.getFreightByNameOrAliasFn)
	require.NotNil(t, s.isFreightAvailableFn)
	require.NotNil(t, s.createPromotionFn)
	require.NotNil(t, s.findDownstreamStagesFn)
	require.NotNil(t, s.listFreightFn)
	require.NotNil(t, s.getAvailableFreightForStageFn)
	require.NotNil(t, s.getFreightFromWarehousesFn)
	require.NotNil(t, s.getVerifiedFreightFn)
	require.NotNil(t, s.patchFreightAliasFn)
	require.NotNil(t, s.patchFreightStatusFn)
	require.NotNil(t, s.authorizeFn)
	require.NotNil(t, s.getAnalysisRunFn)
}

func TestNewServer_rolloutCreator(t *testing.T) {
	testClient, err := kubernetes.NewClient(
		t.Context(),
		&rest.Config{},
		kubernetes.ClientOptions{
			NewInternalClient: func(
				context.Context,
				*rest.Config,
				*runtime.Scheme,
				string,
			) (client.WithWatch, error) {
				return fake.NewClientBuilder().Build(), nil
			},
		},
	)
	require.NoError(t, err)

	errHeldBack := errors.New("held back")

	testCases := []struct {
		name string
		cfg  config.ServerConfig
		db   *database.Queries
		// wired is whether the promote endpoints create PromotionRollouts.
		wired bool
	}{
		{
			name: "without a database",
		},
		{
			name:  "with a database",
			db:    database.New(nil),
			wired: true,
		},
		{
			name: "a server that checks before it creates rollouts",
			cfg: config.ServerConfig{
				PromotionRolloutCheck: func(context.Context, *kargoapi.Stage) error {
					return errHeldBack
				},
			},
			db:    database.New(nil),
			wired: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			s, ok := NewServer(
				testCase.cfg,
				testClient,
				nil,
				nil,
				testCase.db,
				nil,
			).(*server)
			require.True(t, ok)
			require.Equal(t, testCase.wired, s.rolloutCreator != nil)
			if testCase.cfg.PromotionRolloutCheck != nil {
				// The Creator asks the configured check before it reads or
				// writes anything, so the check's refusal is what comes back.
				_, err = s.rolloutCreator.Create(
					t.Context(),
					&kargoapi.Stage{},
					&kargoapi.Freight{},
					nil,
					nil,
				)
				require.Equal(t, errHeldBack, err)
			}
		})
	}
}

func TestServeHTTP(t *testing.T) {
	publicCert := writeTestCert(t)
	internalCert := writeTestCert(t)

	testCases := []struct {
		name   string
		cfg    config.ServerConfig
		assert func(t *testing.T, public, internal string, stop, wait func() error)
	}{
		{
			name: "plain HTTP on both listeners",
			assert: func(t *testing.T, public, internal string, stop, _ func() error) {
				requireStatusOK(t, "http://"+public, nil)
				requireStatusOK(t, "http://"+internal, nil)
				require.NoError(t, stop())
			},
		},
		{
			name: "TLS on the public listener only",
			cfg:  config.ServerConfig{TLSConfig: &publicCert.cfg},
			assert: func(t *testing.T, public, internal string, stop, _ func() error) {
				requireStatusOK(t, "https://"+public, publicCert.pool)
				requireStatusOK(t, "http://"+internal, nil)
				require.NoError(t, stop())
			},
		},
		{
			name: "TLS on the internal listener only",
			cfg:  config.ServerConfig{InternalTLSConfig: &internalCert.cfg},
			assert: func(t *testing.T, public, internal string, stop, _ func() error) {
				requireStatusOK(t, "http://"+public, nil)
				requireStatusOK(t, "https://"+internal, internalCert.pool)
				require.NoError(t, stop())
			},
		},
		{
			name: "each listener presents its own cert",
			cfg: config.ServerConfig{
				TLSConfig:         &publicCert.cfg,
				InternalTLSConfig: &internalCert.cfg,
			},
			assert: func(t *testing.T, public, internal string, stop, _ func() error) {
				requireStatusOK(t, "https://"+public, publicCert.pool)
				requireStatusOK(t, "https://"+internal, internalCert.pool)
				_, err := get("https://"+internal, publicCert.pool)
				require.ErrorContains(t, err, "certificate")
				require.NoError(t, stop())
			},
		},
		{
			name: "a listener that fails stops the other",
			cfg: config.ServerConfig{
				InternalTLSConfig: &config.TLSConfig{
					CertPath: "/nonexistent/tls.crt",
					KeyPath:  "/nonexistent/tls.key",
				},
			},
			assert: func(t *testing.T, public, _ string, _, wait func() error) {
				require.ErrorContains(t, wait(), "/nonexistent/tls.crt")
				_, err := net.Dial("tcp", public)
				require.Error(t, err)
			},
		},
		{
			name: "both listeners' failures are reported",
			cfg: config.ServerConfig{
				TLSConfig: &config.TLSConfig{
					CertPath: "/nonexistent/public.crt",
					KeyPath:  "/nonexistent/public.key",
				},
				InternalTLSConfig: &config.TLSConfig{
					CertPath: "/nonexistent/internal.crt",
					KeyPath:  "/nonexistent/internal.key",
				},
			},
			assert: func(t *testing.T, _, _ string, _, wait func() error) {
				err := wait()
				require.ErrorContains(t, err, "/nonexistent/public.crt")
				require.ErrorContains(t, err, "/nonexistent/internal.crt")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			public, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			internal, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- (&server{cfg: testCase.cfg}).serveHTTP(
					ctx,
					http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusOK)
					}),
					public,
					internal,
				)
			}()
			// wait waits for the server to stop on its own; stop stops it.
			wait := sync.OnceValue(func() error {
				select {
				case err := <-done:
					return err
				case <-time.After(10 * time.Second):
					return errors.New("server did not stop")
				}
			})
			stop := func() error {
				cancel()
				return wait()
			}
			testCase.assert(
				t,
				public.Addr().String(),
				internal.Addr().String(),
				stop,
				wait,
			)
		})
	}
}

func TestWrapWithBasePath(t *testing.T) {
	// Inner mux registers handlers at root paths; the wrap moves them under
	// basePath with the carve-out for the health check endpoint.
	innerMux := http.NewServeMux()
	innerMux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("health-ok"))
	})
	innerMux.HandleFunc("/v1beta1/projects", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("projects-at-" + r.URL.Path))
	})

	testCases := []struct {
		name         string
		basePath     string
		requestPath  string
		wantStatus   int
		wantBodyHas  string
		wantLocation string
	}{
		{
			name:        "no basePath: root request reaches inner handler",
			basePath:    "",
			requestPath: "/v1beta1/projects",
			wantStatus:  http.StatusOK,
			wantBodyHas: "projects-at-/v1beta1/projects",
		},
		{
			name:        "no basePath: health at root reaches handler",
			basePath:    "",
			requestPath: "/healthz",
			wantStatus:  http.StatusOK,
			wantBodyHas: "health-ok",
		},
		{
			name:        "basePath set: prefixed request strips prefix and reaches inner handler",
			basePath:    "/kargo",
			requestPath: "/kargo/v1beta1/projects",
			wantStatus:  http.StatusOK,
			wantBodyHas: "projects-at-/v1beta1/projects",
		},
		{
			name:        "basePath set: unprefixed v1beta1 returns 404",
			basePath:    "/kargo",
			requestPath: "/v1beta1/projects",
			wantStatus:  http.StatusNotFound,
		},
		{
			name:        "basePath set: health at root still reaches handler (probes don't traverse ingress)",
			basePath:    "/kargo",
			requestPath: "/healthz",
			wantStatus:  http.StatusOK,
			wantBodyHas: "health-ok",
		},
		{
			name:        "basePath set: health under basePath also works",
			basePath:    "/kargo",
			requestPath: "/kargo/healthz",
			wantStatus:  http.StatusOK,
			wantBodyHas: "health-ok",
		},
		{
			name:        "multi-segment basePath: prefixed request reaches inner handler",
			basePath:    "/teams/kargo",
			requestPath: "/teams/kargo/v1beta1/projects",
			wantStatus:  http.StatusOK,
			wantBodyHas: "projects-at-/v1beta1/projects",
		},
		{
			name:         "bare basePath without trailing slash redirects to slashed form",
			basePath:     "/kargo",
			requestPath:  "/kargo",
			wantStatus:   http.StatusMovedPermanently,
			wantLocation: "/kargo/",
		},
		{
			name:         "bare multi-segment basePath also redirects",
			basePath:     "/teams/kargo",
			requestPath:  "/teams/kargo",
			wantStatus:   http.StatusMovedPermanently,
			wantLocation: "/teams/kargo/",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			handler := wrapWithBasePath(innerMux, tc.basePath)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.requestPath, nil)
			handler.ServeHTTP(rec, req)
			require.Equal(t, tc.wantStatus, rec.Code)
			if tc.wantBodyHas != "" {
				require.Contains(t, rec.Body.String(), tc.wantBodyHas)
			}
			if tc.wantLocation != "" {
				require.Equal(t, tc.wantLocation, rec.Header().Get("Location"))
			}
		})
	}
}

func TestRenderIndexHTML(t *testing.T) {
	const indexBody = `<!DOCTYPE html>
<html>
<head>
  <base href="__BASE_HREF__">
  <script>window.__KARGO_BASE_PATH__ = "__BASE_PATH__";</script>
  <link rel="icon" href="favicon.png">
</head>
<body><div id="root"></div></body>
</html>`

	testCases := []struct {
		name          string
		basePath      string
		indexContents string
		fileName      string
		wantBaseHref  string
		wantBasePath  string
		wantBodyEmpty bool
	}{
		{
			name:          "empty basePath substitutes root href and empty global",
			basePath:      "",
			indexContents: indexBody,
			fileName:      "index.html",
			wantBaseHref:  `<base href="/">`,
			wantBasePath:  `window.__KARGO_BASE_PATH__ = "";`,
		},
		{
			name:          "non-empty basePath substitutes prefix",
			basePath:      "/kargo",
			indexContents: indexBody,
			fileName:      "index.html",
			wantBaseHref:  `<base href="/kargo/">`,
			wantBasePath:  `window.__KARGO_BASE_PATH__ = "/kargo";`,
		},
		{
			name:          "multi-segment basePath",
			basePath:      "/teams/kargo",
			indexContents: indexBody,
			fileName:      "index.html",
			wantBaseHref:  `<base href="/teams/kargo/">`,
			wantBasePath:  `window.__KARGO_BASE_PATH__ = "/teams/kargo";`,
		},
		{
			name:          "html without placeholders is served unchanged",
			basePath:      "/kargo",
			indexContents: `<html><body>no placeholders</body></html>`,
			fileName:      "index.html",
			wantBaseHref:  "",
			wantBasePath:  "",
		},
		{
			name:          "missing file returns empty body",
			basePath:      "/kargo",
			indexContents: indexBody,
			fileName:      "does-not-exist.html",
			wantBodyEmpty: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"index.html": &fstest.MapFile{Data: []byte(tc.indexContents)},
			}
			body, ts := renderIndexHTML(fsys, tc.fileName, tc.basePath)
			if tc.wantBodyEmpty {
				require.Empty(t, body)
				require.True(t, ts.IsZero())
				return
			}
			require.False(t, ts.IsZero())
			rendered := string(body)
			require.NotContains(t, rendered, indexHTMLBasePlaceholder,
				"placeholder __BASE_HREF__ should have been substituted")
			require.NotContains(t, rendered, indexHTMLBasePathPlaceholder,
				"placeholder __BASE_PATH__ should have been substituted")
			if tc.wantBaseHref != "" {
				require.Contains(t, rendered, tc.wantBaseHref)
			}
			if tc.wantBasePath != "" {
				require.Contains(t, rendered, tc.wantBasePath)
			}
		})
	}
}

// testCert is a self-signed cert for 127.0.0.1, written to disk for a server
// to load, along with a pool that trusts it.
type testCert struct {
	cfg  config.TLSConfig
	pool *x509.CertPool
}

func writeTestCert(t *testing.T) testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	certDER, err := x509.CreateCertificate(
		rand.Reader,
		template,
		template,
		&key.PublicKey,
		key,
	)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(certDER)
	require.NoError(t, err)

	dir := t.TempDir()
	c := testCert{
		cfg: config.TLSConfig{
			CertPath: filepath.Join(dir, "tls.crt"),
			KeyPath:  filepath.Join(dir, "tls.key"),
		},
		pool: x509.NewCertPool(),
	}
	c.pool.AddCert(cert)
	require.NoError(t, os.WriteFile(
		c.cfg.CertPath,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		c.cfg.KeyPath,
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		0o600,
	))
	return c
}

// get requests url, trusting only the certs in pool for HTTPS, and returns
// the response's status code.
func get(url string, pool *x509.CertPool) (int, error) {
	c := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}
	res, err := c.Get(url)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	return res.StatusCode, nil
}

func requireStatusOK(t *testing.T, url string, pool *x509.CertPool) {
	t.Helper()
	var status int
	var err error
	// The listener may not be accepting yet.
	require.Eventually(
		t,
		func() bool {
			status, err = get(url, pool)
			return err == nil
		},
		5*time.Second,
		50*time.Millisecond,
		fmt.Sprintf("GET %s", url),
	)
	require.Equal(t, http.StatusOK, status)
}

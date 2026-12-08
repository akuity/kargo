package http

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
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestServeTLS(t *testing.T) {
	testCases := []struct {
		name string
		run  func(t *testing.T, certPath, keyPath string, addr string)
	}{
		{
			name: "serves the certificate on disk",
			run: func(t *testing.T, certPath, _ string, addr string) {
				certPEM := readFile(t, certPath)
				require.NoError(t, dialTrusting(addr, certPEM))
			},
		},
		{
			name: "serves a renewed certificate without a restart",
			run: func(t *testing.T, certPath, keyPath string, addr string) {
				// The handshake blocks until the server has loaded the
				// original certificate, so the rotation below is a renewal.
				require.NoError(t, dialTrusting(addr, readFile(t, certPath)))
				newCertPEM := writeServingCert(t, certPath, keyPath)
				require.Eventually(
					t,
					func() bool { return dialTrusting(addr, newCertPEM) == nil },
					10*time.Second,
					50*time.Millisecond,
				)
			},
		},
		{
			name: "keeps serving the current certificate when the files become invalid",
			run: func(t *testing.T, certPath, _ string, addr string) {
				certPEM := readFile(t, certPath)
				require.NoError(t, dialTrusting(addr, certPEM))
				replaceFile(t, certPath, []byte("invalid"))
				require.Never(
					t,
					func() bool { return dialTrusting(addr, certPEM) != nil },
					time.Second,
					50*time.Millisecond,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			certPath := filepath.Join(dir, "tls.crt")
			keyPath := filepath.Join(dir, "tls.key")
			writeServingCert(t, certPath, keyPath)

			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			srv := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				}),
				ReadHeaderTimeout: time.Second,
			}
			ctx, cancel := context.WithCancel(t.Context())
			errCh := make(chan error, 1)
			go func() {
				errCh <- serveTLS(ctx, srv, l, certPath, keyPath, 100*time.Millisecond)
			}()
			t.Cleanup(func() {
				cancel()
				require.NoError(t, srv.Shutdown(context.Background()))
				require.ErrorIs(t, <-errCh, http.ErrServerClosed)
			})

			testCase.run(t, certPath, keyPath, l.Addr().String())
		})
	}
}

func TestServeTLS_SharedServer(t *testing.T) {
	t.Parallel()
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: time.Second,
	}
	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 2)
	// Counts the serving goroutines started, so cleanup waits only for those.
	var serving int
	t.Cleanup(func() {
		cancel()
		require.NoError(t, srv.Shutdown(context.Background()))
		for range serving {
			require.ErrorIs(t, <-errCh, http.ErrServerClosed)
		}
	})

	// Two listeners on one server, each with its own certificate, the way
	// the API server serves its public and internal ports.
	serve := func() (string, []byte) {
		dir := t.TempDir()
		certPath := filepath.Join(dir, "tls.crt")
		keyPath := filepath.Join(dir, "tls.key")
		certPEM := writeServingCert(t, certPath, keyPath)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		serving++
		go func() {
			errCh <- serveTLS(ctx, srv, l, certPath, keyPath, 100*time.Millisecond)
		}()
		return l.Addr().String(), certPEM
	}
	addrA, certA := serve()
	addrB, certB := serve()

	require.NoError(t, dialTrusting(addrA, certA))
	require.NoError(t, dialTrusting(addrB, certB))
	require.Error(t, dialTrusting(addrA, certB))
	require.Error(t, dialTrusting(addrB, certA))
}

func TestServeTLS_NegotiatesProtocols(t *testing.T) {
	testCases := []struct {
		name      string
		protocols func() *http.Protocols
		expected  string
	}{
		{
			name:      "HTTP/2 by default",
			protocols: func() *http.Protocols { return nil },
			expected:  "h2",
		},
		{
			name: "HTTP/2 when the server enables it",
			protocols: func() *http.Protocols {
				p := new(http.Protocols)
				p.SetHTTP1(true)
				p.SetHTTP2(true)
				p.SetUnencryptedHTTP2(true)
				return p
			},
			expected: "h2",
		},
		{
			name: "HTTP/1.1 when the server enables only that",
			protocols: func() *http.Protocols {
				p := new(http.Protocols)
				p.SetHTTP1(true)
				return p
			},
			expected: "http/1.1",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			certPath := filepath.Join(dir, "tls.crt")
			keyPath := filepath.Join(dir, "tls.key")
			certPEM := writeServingCert(t, certPath, keyPath)
			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			srv := &http.Server{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				}),
				ReadHeaderTimeout: time.Second,
				Protocols:         testCase.protocols(),
			}
			errCh := make(chan error, 1)
			go func() {
				errCh <- serveTLS(t.Context(), srv, l, certPath, keyPath, time.Hour)
			}()
			t.Cleanup(func() {
				require.NoError(t, srv.Shutdown(context.Background()))
				require.ErrorIs(t, <-errCh, http.ErrServerClosed)
			})

			pool := x509.NewCertPool()
			require.True(t, pool.AppendCertsFromPEM(certPEM))
			client := &http.Client{Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool},
				ForceAttemptHTTP2: true,
			}}
			resp, err := client.Get("https://" + l.Addr().String())
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, testCase.expected, resp.TLS.NegotiatedProtocol)
		})
	}
}

func TestNextProtos(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name      string
		protocols func() *http.Protocols
		godebug   string
		expected  []string
	}{
		{
			name:      "HTTP/2 and HTTP/1.1 by default",
			protocols: func() *http.Protocols { return nil },
			expected:  []string{"h2", "http/1.1"},
		},
		{
			name:      "HTTP/1.1 only when GODEBUG turns HTTP/2 off",
			protocols: func() *http.Protocols { return nil },
			godebug:   "x=1,http2server=0",
			expected:  []string{"http/1.1"},
		},
		{
			name:      "last GODEBUG setting wins",
			protocols: func() *http.Protocols { return nil },
			godebug:   "http2server=0,http2server=1",
			expected:  []string{"h2", "http/1.1"},
		},
		{
			name:      "HTTP/1.1 only for empty protocols",
			protocols: func() *http.Protocols { return new(http.Protocols) },
			expected:  []string{"http/1.1"},
		},
		{
			name: "configured protocols ignore GODEBUG",
			protocols: func() *http.Protocols {
				p := new(http.Protocols)
				p.SetHTTP2(true)
				return p
			},
			godebug:  "http2server=0",
			expected: []string{"h2"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(
				t,
				testCase.expected,
				nextProtos(testCase.protocols(), testCase.godebug),
			)
		})
	}
}

func TestServeTLS_MissingCertificate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	err = ServeTLS(
		t.Context(),
		&http.Server{ReadHeaderTimeout: time.Second},
		l,
		filepath.Join(dir, "tls.crt"),
		filepath.Join(dir, "tls.key"),
	)
	require.ErrorContains(t, err, "error loading TLS certificate")
	require.False(t, errors.Is(err, http.ErrServerClosed))
}

// dialTrusting completes a TLS handshake with the server at addr, trusting
// only the given PEM-encoded certificate. It returns an error if the server
// presents any other certificate.
func dialTrusting(addr string, certPEM []byte) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		return errors.New("invalid certificate")
	}
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	})
	if err != nil {
		return err
	}
	return conn.Close()
}

// writeServingCert writes a new self-signed certificate for 127.0.0.1 and its
// key to the given paths, replacing any existing files the way the kubelet
// does (by swapping in new files), and returns the certificate PEM-encoded.
func writeServingCert(t *testing.T, certPath, keyPath string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "kargo"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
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
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	replaceFile(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	replaceFile(t, certPath, certPEM)
	return certPEM
}

func replaceFile(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".tmp"
	require.NoError(t, os.WriteFile(tmp, data, 0o600))
	require.NoError(t, os.Rename(tmp, path))
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

package tls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNewCertCache(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		// setup writes the files, returning the DER encoding of the
		// certificate written, if any.
		setup  func(t *testing.T, certPath, keyPath string) []byte
		assert func(t *testing.T, written []byte, cache CertCache, err error)
	}{
		{
			name:  "files missing",
			setup: func(*testing.T, string, string) []byte { return nil },
			assert: func(t *testing.T, _ []byte, cache CertCache, err error) {
				require.ErrorContains(t, err, "error loading TLS certificate")
				require.Nil(t, cache)
			},
		},
		{
			name: "files invalid",
			setup: func(t *testing.T, certPath, keyPath string) []byte {
				replaceFile(t, certPath, []byte("invalid"))
				replaceFile(t, keyPath, []byte("invalid"))
				return nil
			},
			assert: func(t *testing.T, _ []byte, cache CertCache, err error) {
				require.ErrorContains(t, err, "error loading TLS certificate")
				require.Nil(t, cache)
			},
		},
		{
			name:  "files valid",
			setup: writeCert,
			assert: func(t *testing.T, written []byte, cache CertCache, err error) {
				require.NoError(t, err)
				require.Equal(t, written, servedDER(cache))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			certPath, keyPath := certPaths(t)
			written := testCase.setup(t, certPath, keyPath)
			cache, err := NewCertCache(t.Context(), certPath, keyPath)
			testCase.assert(t, written, cache, err)
		})
	}
}

func TestCertCacheRefresh(t *testing.T) {
	t.Parallel()
	const refreshInterval = 10 * time.Millisecond
	testCases := []struct {
		name string
		run  func(
			t *testing.T,
			cancel context.CancelFunc,
			certPath string,
			keyPath string,
			cache CertCache,
			original []byte,
		)
	}{
		{
			name: "serves a renewed certificate",
			run: func(
				t *testing.T,
				_ context.CancelFunc,
				certPath string,
				keyPath string,
				cache CertCache,
				_ []byte,
			) {
				renewed := writeCert(t, certPath, keyPath)
				require.Eventually(
					t,
					func() bool { return string(servedDER(cache)) == string(renewed) },
					5*time.Second,
					refreshInterval,
				)
			},
		},
		{
			name: "keeps the cached certificate when the files become invalid",
			run: func(
				t *testing.T,
				_ context.CancelFunc,
				certPath string,
				_ string,
				cache CertCache,
				original []byte,
			) {
				replaceFile(t, certPath, []byte("invalid"))
				require.Never(
					t,
					func() bool { return string(servedDER(cache)) != string(original) },
					20*refreshInterval,
					refreshInterval,
				)
			},
		},
		{
			name: "stops refreshing when ctx is canceled",
			run: func(
				t *testing.T,
				cancel context.CancelFunc,
				certPath string,
				keyPath string,
				cache CertCache,
				original []byte,
			) {
				cancel()
				// Let a reread already under way when ctx was canceled finish.
				time.Sleep(10 * refreshInterval)
				writeCert(t, certPath, keyPath)
				require.Never(
					t,
					func() bool { return string(servedDER(cache)) != string(original) },
					20*refreshInterval,
					refreshInterval,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			certPath, keyPath := certPaths(t)
			original := writeCert(t, certPath, keyPath)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cache, err := newCertCache(ctx, certPath, keyPath, refreshInterval)
			require.NoError(t, err)
			testCase.run(t, cancel, certPath, keyPath, cache, original)
		})
	}
}

// certPaths returns paths for a certificate file and key file in a new
// temporary directory. Neither file exists yet.
func certPaths(t *testing.T) (string, string) {
	dir := t.TempDir()
	return filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
}

// writeCert writes a new self-signed certificate and its key to the given
// paths, replacing any files already there, and returns the certificate's DER
// encoding.
func writeCert(t *testing.T, certPath, keyPath string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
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
	replaceFile(
		t,
		keyPath,
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	replaceFile(
		t,
		certPath,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}),
	)
	return certDER
}

// replaceFile replaces the file at path by renaming a new file over it, so a
// concurrent reader never sees it partly written.
func replaceFile(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".tmp"
	require.NoError(t, os.WriteFile(tmp, data, 0o600))
	require.NoError(t, os.Rename(tmp, path))
}

// servedDER returns the DER encoding of the certificate cache serves, or nil
// if it serves none.
func servedDER(cache CertCache) []byte {
	cert, err := cache.GetCertificate(nil)
	if err != nil || cert == nil {
		return nil
	}
	return cert.Certificate[0]
}

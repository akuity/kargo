package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	tlsutils "github.com/akuity/kargo/pkg/tls"
)

func TestTLSListener(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name   string
		cfg    func(t *testing.T) *tlsutils.Config
		assert func(t *testing.T, l net.Listener, result net.Listener, err error)
	}{
		{
			name: "nil config",
			cfg:  func(*testing.T) *tlsutils.Config { return nil },
			assert: func(t *testing.T, l net.Listener, result net.Listener, err error) {
				require.NoError(t, err)
				require.Same(t, l, result)
			},
		},
		{
			name: "non-nil config",
			cfg:  writeCert,
			assert: func(t *testing.T, l net.Listener, result net.Listener, err error) {
				require.NoError(t, err)
				require.NotNil(t, result)
				require.NotSame(t, l, result)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = l.Close() })
			result, err := tlsListener(t.Context(), l, testCase.cfg(t))
			testCase.assert(t, l, result, err)
		})
	}
}

// writeCert writes a new self-signed certificate and its key to a new
// temporary directory, and returns a Config locating them.
func writeCert(t *testing.T) *tlsutils.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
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
	dir := t.TempDir()
	cfg := &tlsutils.Config{
		CertPath: filepath.Join(dir, "tls.crt"),
		KeyPath:  filepath.Join(dir, "tls.key"),
	}
	require.NoError(t, os.WriteFile(
		cfg.CertPath,
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		cfg.KeyPath,
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		0o600,
	))
	return cfg
}

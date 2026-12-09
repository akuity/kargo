package tls

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestConfigFromEnv cannot run its cases in parallel, because t.Setenv
// does not allow it.
func TestConfigFromEnv(t *testing.T) {
	testCases := []struct {
		name   string
		prefix string
		env    map[string]string
		assert func(t *testing.T, configFromEnv func() *Config)
	}{
		{
			name: "TLS_ENABLED unset",
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.Nil(t, configFromEnv())
			},
		},
		{
			name: "TLS_ENABLED false",
			env: map[string]string{
				"TLS_ENABLED":   "false",
				"TLS_CERT_PATH": "/tls.crt",
				"TLS_KEY_PATH":  "/tls.key",
			},
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.Nil(t, configFromEnv())
			},
		},
		{
			name: "TLS_ENABLED true",
			env: map[string]string{
				"TLS_ENABLED":   "true",
				"TLS_CERT_PATH": "/tls.crt",
				"TLS_KEY_PATH":  "/tls.key",
			},
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.Equal(
					t,
					&Config{CertPath: "/tls.crt", KeyPath: "/tls.key"},
					configFromEnv(),
				)
			},
		},
		{
			name: "TLS_ENABLED true without a cert path",
			env: map[string]string{
				"TLS_ENABLED":  "true",
				"TLS_KEY_PATH": "/tls.key",
			},
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.PanicsWithError(
					t,
					"required key TLS_CERT_PATH missing value",
					func() { configFromEnv() },
				)
			},
		},
		{
			name:   "prefixed TLS_ENABLED true",
			prefix: "INTERNAL",
			env: map[string]string{
				"TLS_ENABLED":            "true",
				"TLS_CERT_PATH":          "/tls.crt",
				"TLS_KEY_PATH":           "/tls.key",
				"INTERNAL_TLS_ENABLED":   "true",
				"INTERNAL_TLS_CERT_PATH": "/internal-tls.crt",
				"INTERNAL_TLS_KEY_PATH":  "/internal-tls.key",
			},
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.Equal(
					t,
					&Config{
						CertPath: "/internal-tls.crt",
						KeyPath:  "/internal-tls.key",
					},
					configFromEnv(),
				)
			},
		},
		{
			name:   "prefixed TLS_ENABLED unset while TLS_ENABLED is true",
			prefix: "INTERNAL",
			env: map[string]string{
				"TLS_ENABLED":   "true",
				"TLS_CERT_PATH": "/tls.crt",
				"TLS_KEY_PATH":  "/tls.key",
			},
			assert: func(t *testing.T, configFromEnv func() *Config) {
				require.Nil(t, configFromEnv())
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			for k, v := range testCase.env {
				t.Setenv(k, v)
			}
			testCase.assert(t, func() *Config {
				return ConfigFromEnv(testCase.prefix)
			})
		})
	}
}

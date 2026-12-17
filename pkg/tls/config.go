package tls

import (
	"github.com/kelseyhightower/envconfig"

	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/types"
)

// Config locates the certificate and key served over TLS.
type Config struct {
	CertPath string `envconfig:"TLS_CERT_PATH" required:"true"`
	KeyPath  string `envconfig:"TLS_KEY_PATH" required:"true"`
}

// ConfigFromEnv returns the Config specified by the environment variables
// TLS_CERT_PATH and TLS_KEY_PATH, or nil if TLS_ENABLED is not true. A
// non-empty prefix is prepended to each name, joined by an underscore: prefix
// INTERNAL reads INTERNAL_TLS_ENABLED, and so on.
func ConfigFromEnv(prefix string) *Config {
	enabledVar := "TLS_ENABLED"
	if prefix != "" {
		enabledVar = prefix + "_" + enabledVar
	}
	if !types.MustParseBool(os.GetEnv(enabledVar, "false")) {
		return nil
	}
	cfg := &Config{}
	envconfig.MustProcess(prefix, cfg)
	return cfg
}

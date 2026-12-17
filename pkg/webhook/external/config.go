package external

import (
	"time"

	"github.com/kelseyhightower/envconfig"

	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/telemetry"
)

type StandardConfig struct {
	GracefulShutdownTimeout time.Duration `envconfig:"GRACEFUL_SHUTDOWN_TIMEOUT" default:"30s"`
}

type ServerConfig struct {
	StandardConfig
	BaseURL                  string
	SystemResourcesNamespace string
	// TracingEnabled indicates whether the server should record a span for each
	// request it handles. It should be true only when the process has set up an
	// OpenTelemetry tracer provider to export those spans.
	TracingEnabled bool
}

func ServerConfigFromEnv() ServerConfig {
	cfg := ServerConfig{
		BaseURL:                  os.GetEnv("EXTERNAL_WEBHOOK_SERVER_BASE_URL", ""),
		SystemResourcesNamespace: os.GetEnv("SYSTEM_RESOURCES_NAMESPACE", "kargo-system-resources"),
	}
	if cfg.BaseURL == "" {
		panic("EXTERNAL_WEBHOOK_SERVER_BASE_URL must be set")
	}
	envconfig.MustProcess("", &cfg.StandardConfig)
	cfg.TracingEnabled = telemetry.ConfigFromEnv().Enabled
	return cfg
}

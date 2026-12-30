package main

import (
	"context"
	"fmt"
	"net"
	"runtime"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/event"
	natsevent "github.com/akuity/kargo/pkg/event/nats"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/password"
	reconcilernats "github.com/akuity/kargo/pkg/reconciler/nats"
	"github.com/akuity/kargo/pkg/server"
	"github.com/akuity/kargo/pkg/server/auth/authz"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/rbac"
	"github.com/akuity/kargo/pkg/telemetry"
	tlsutils "github.com/akuity/kargo/pkg/tls"
	"github.com/akuity/kargo/pkg/types"
	versionpkg "github.com/akuity/kargo/pkg/x/version"
)

type apiOptions struct {
	Database   database.Config
	KubeConfig string
	QPS        float32
	Burst      int

	BindAddress  string
	Port         string
	InternalPort string
	TLS          *tlsutils.Config
	InternalTLS  *tlsutils.Config

	MetricsBindAddress string

	Logger *logging.Logger
}

func newAPICommand() *cobra.Command {
	_, format := getLogVars()
	cmdOpts := &apiOptions{
		// During startup, we enforce use of an info-level logger to ensure that
		// no important startup messages are missed.
		Logger: logging.NewLoggerOrDie(logging.InfoLevel, format),
	}

	cmd := &cobra.Command{
		Use:               "api",
		DisableAutoGenTag: true,
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			version := versionpkg.GetVersion()
			cmdOpts.Logger.Info(
				"Starting Kargo API Server",
				"version", version.Version,
				"commit", version.GitCommit,
				"GOMAXPROCS", runtime.GOMAXPROCS(0),
				"GOMEMLIMIT", os.GetEnv("GOMEMLIMIT", ""),
			)
			cmdOpts.complete()

			return cmdOpts.run(cmd.Context())
		},
	}

	return cmd
}

func (o *apiOptions) complete() {
	o.Database = database.ConfigFromEnv()
	o.KubeConfig = os.GetEnv("KUBECONFIG", "")
	o.QPS = types.MustParseFloat32(os.GetEnv("KUBE_API_QPS", "50.0"))
	o.Burst = types.MustParseInt(os.GetEnv("KUBE_API_BURST", "300"))

	o.BindAddress = os.GetEnv("BIND_ADDRESS", "0.0.0.0")
	o.Port = os.GetEnv("PORT", "8080")
	o.InternalPort = os.GetEnv("INTERNAL_PORT", "8081")
	o.TLS = tlsutils.ConfigFromEnv("")
	o.InternalTLS = tlsutils.ConfigFromEnv("INTERNAL")

	o.MetricsBindAddress = os.GetEnv("METRICS_BIND_ADDRESS", "0")

	logLevel, logFormat := getLogVars()

	o.Logger = logging.NewLoggerOrDie(logLevel, logFormat)
}

func (o *apiOptions) run(ctx context.Context) error {
	shutdownTelemetry, err := telemetry.SetupFromEnv(
		logging.ContextWithLogger(ctx, o.Logger),
		"api",
	)
	if err != nil {
		return err
	}
	defer shutdownTelemetry()

	serverCfg := config.ServerConfigFromEnv()
	if serverCfg.AdminConfig != nil {
		if err = password.Validate(serverCfg.AdminConfig.HashedPassword); err != nil {
			return fmt.Errorf(
				"invalid admin account password hash (generate one with `kargo hash-password`): %w",
				err,
			)
		}
	}

	natsConn, err := connectNATS(logging.ContextWithLogger(ctx, o.Logger))
	if err != nil {
		return err
	}
	defer natsConn.Close()

	restCfg, err := kubernetes.GetRestConfig(ctx, o.KubeConfig)
	if err != nil {
		return fmt.Errorf("error getting Kubernetes client REST config: %w", err)
	}
	kubernetes.ConfigureQPSBurst(ctx, restCfg, o.QPS, o.Burst)

	kubeClientOptions := kubernetes.ClientOptions{
		KargoNamespace: serverCfg.KargoNamespace,
		NewAuthorizer: func(kube client.Client) authz.Authorizer {
			return authz.WithDecisionCache(
				authz.NewAuthorizer(kube),
				serverCfg.AuthCacheConfig.DecisionAllowTTL,
				serverCfg.AuthCacheConfig.DecisionDenyTTL,
			)
		},
	}
	kubeClient, err := kubernetes.NewClient(ctx, restCfg, kubeClientOptions)
	if err != nil {
		return fmt.Errorf("error creating Kubernetes client for Kargo API server: %w", err)
	}

	if serverCfg.RolloutsIntegrationEnabled {
		var exists bool
		if exists, err = argoRolloutsExists(ctx, restCfg); !exists || err != nil {
			// If we are unable to determine if Argo Rollouts is installed, we
			// will return an error and fail to start the server. Note this
			// will only happen if we get an inconclusive response from the API
			// server (e.g. due to network issues), and not if Argo Rollouts is
			// not installed.
			if err != nil {
				return fmt.Errorf("unable to determine if Argo Rollouts is installed: %w", err)
			}

			o.Logger.Info(
				"Argo Rollouts integration was enabled, but no Argo Rollouts " +
					"CRDs were found. Proceeding without Argo Rollouts integration.",
			)
			serverCfg.RolloutsIntegrationEnabled = false
		} else {
			o.Logger.Debug("Argo Rollouts integration is enabled")
		}
	} else {
		o.Logger.Debug("Argo Rollouts integration is disabled")
	}

	if serverCfg.AdminConfig != nil {
		o.Logger.Info("admin account is enabled")
	}
	if serverCfg.OIDCConfig != nil {
		o.Logger.Info(
			"SSO via OpenID Connect is enabled",
			"issuerURL", serverCfg.OIDCConfig.IssuerURL,
			"clientID", serverCfg.OIDCConfig.ClientID,
			"cliClientID", serverCfg.OIDCConfig.CLIClientID,
		)
	}

	sender := natsevent.NewDefaultingEventSender(
		natsConn,
		event.EventsSubjectPrefix,
		"api",
	)
	defer sender.Shutdown()

	// Writes to the resources in the database are announced to the
	// controllers that drive them.
	internalEvents := reconcilernats.NewPublisher(natsConn, "api")
	defer internalEvents.Shutdown()

	// The database holds Targets. It is optional: without it, the endpoints
	// that serve them respond 501.
	var db *database.Queries
	if o.Database.Configured() {
		pool, poolErr := database.Open(ctx, o.Database, "kargo-api")
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		db = database.New(pool)
		if o.Database.MuxConns > 0 {
			connString, connErr := o.Database.ConnString()
			if connErr != nil {
				return connErr
			}
			mux, muxErr := database.NewMux(ctx, connString, "kargo-api", o.Database.MuxConns,
				database.WithMuxTimeouts(o.Database.MuxStatementTimeout, o.Database.MuxLockTimeout),
				database.WithMuxMaxLifetime(o.Database.MuxMaxLifetime),
			)
			if muxErr != nil {
				return muxErr
			}
			defer mux.Close()
			db = database.New(mux)
			if o.Database.MuxWritesOnPool {
				db = database.New(database.NewReadSplit(mux, pool))
			}
		}
	} else {
		o.Logger.Info("no database is configured; Targets are unavailable")
	}

	// The HTTP client is only for filters, and there are none.
	metricsServer, err := metricsserver.NewServer(
		metricsserver.Options{BindAddress: o.MetricsBindAddress},
		restCfg,
		nil,
	)
	if err != nil {
		return fmt.Errorf("error creating metrics server: %w", err)
	}

	l, err := net.Listen("tcp", fmt.Sprintf("%s:%s", o.BindAddress, o.Port))
	if err != nil {
		return fmt.Errorf("error creating listener: %w", err)
	}
	defer l.Close()
	if l, err = tlsListener(ctx, l, o.TLS); err != nil {
		return fmt.Errorf("error setting up TLS: %w", err)
	}

	internalL, err := net.Listen(
		"tcp",
		fmt.Sprintf("%s:%s", o.BindAddress, o.InternalPort),
	)
	if err != nil {
		return fmt.Errorf("error creating internal listener: %w", err)
	}
	defer internalL.Close()
	if internalL, err = tlsListener(ctx, internalL, o.InternalTLS); err != nil {
		return fmt.Errorf("error setting up internal TLS: %w", err)
	}

	o.Logger.Info(
		"Server is listening",
		"tls", o.TLS != nil,
		"address", l.Addr().String(),
		"internalTLS", o.InternalTLS != nil,
		"internalAddress", internalL.Addr().String(),
	)

	srv := server.NewServer(
		serverCfg,
		kubeClient,
		rbac.NewKubernetesRolesDatabase(
			kubeClient,
			kubeClient.InternalClient(),
			rbac.RolesDatabaseConfigFromEnv(),
		),
		sender,
		db,
		internalEvents,
	)

	// Either server failing stops the other.
	g, gCtx := errgroup.WithContext(ctx)
	// nil when metrics are disabled.
	if metricsServer != nil {
		g.Go(func() error {
			if err := metricsServer.Start(gCtx); err != nil {
				return fmt.Errorf("error serving metrics: %w", err)
			}
			return nil
		})
	}
	g.Go(func() error {
		if err := srv.Serve(gCtx, l, internalL); err != nil {
			return fmt.Errorf("error serving API: %w", err)
		}
		return nil
	})
	return g.Wait()
}

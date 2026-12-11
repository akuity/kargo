package main

import (
	"context"
	"fmt"
	"net"
	"runtime"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	libCluster "sigs.k8s.io/controller-runtime/pkg/cluster"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/telemetry"
	tlsutils "github.com/akuity/kargo/pkg/tls"
	"github.com/akuity/kargo/pkg/types"
	"github.com/akuity/kargo/pkg/webhook/external"
	versionpkg "github.com/akuity/kargo/pkg/x/version"
)

type externalWebhooksServerOptions struct {
	KubeConfig string
	QPS        float32
	Burst      int

	BindAddress string
	Port        string
	TLS         *tlsutils.Config

	MetricsBindAddress string

	Logger *logging.Logger
}

func newExternalWebhooksServerCommand() *cobra.Command {
	_, format := getLogVars()
	cmdOpts := &externalWebhooksServerOptions{
		// During startup, we enforce use of an info-level logger to ensure that
		// no important startup messages are missed.
		Logger: logging.NewLoggerOrDie(logging.InfoLevel, format),
	}

	cmd := &cobra.Command{
		Use:               "external-webhooks-server",
		DisableAutoGenTag: true,
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			version := versionpkg.GetVersion()
			cmdOpts.Logger.Info(
				"Starting Kargo External Webhooks Server",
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

func (o *externalWebhooksServerOptions) complete() {
	o.KubeConfig = os.GetEnv("KUBECONFIG", "")
	o.QPS = types.MustParseFloat32(os.GetEnv("KUBE_API_QPS", "50.0"))
	o.Burst = types.MustParseInt(os.GetEnv("KUBE_API_BURST", "300"))

	o.BindAddress = os.GetEnv("BIND_ADDRESS", "0.0.0.0")
	o.Port = os.GetEnv("PORT", "8080")
	o.TLS = tlsutils.ConfigFromEnv("")

	o.MetricsBindAddress = os.GetEnv("METRICS_BIND_ADDRESS", "0")

	logLevel, logFormat := getLogVars()

	o.Logger = logging.NewLoggerOrDie(logLevel, logFormat)
}

func (o *externalWebhooksServerOptions) run(ctx context.Context) error {
	shutdownTelemetry, err := telemetry.SetupFromEnv(
		logging.ContextWithLogger(ctx, o.Logger),
		"external-webhooks-server",
	)
	if err != nil {
		return err
	}
	defer shutdownTelemetry()

	serverCfg := external.ServerConfigFromEnv()

	restCfg, err := kubernetes.GetRestConfig(ctx, o.KubeConfig)
	if err != nil {
		return fmt.Errorf("error getting Kubernetes client REST config: %w", err)
	}
	kubernetes.ConfigureQPSBurst(ctx, restCfg, o.QPS, o.Burst)

	cluster, err := libCluster.New(
		restCfg,
		func(clusterOptions *libCluster.Options) {
			clusterOptions.Cache = cache.Options{
				// Kargo never reads managedFields, so drop them from cached objects.
				DefaultTransform: cache.TransformStripManagedFields(),
			}
			clusterOptions.Client = client.Options{
				Cache: &client.CacheOptions{
					DisableFor: []client.Object{
						&corev1.Secret{},
					},
				},
			}
		},
	)
	if err != nil {
		return fmt.Errorf("error creating Kubernetes client: %w", err)
	}

	if err = kargoapi.AddToScheme(cluster.GetClient().Scheme()); err != nil {
		return fmt.Errorf("error adding Kargo API to scheme: %w", err)
	}

	err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Warehouse{},
		indexer.WarehousesBySubscribedURLsField,
		indexer.WarehousesBySubscribedURLs,
	)
	if err != nil {
		return fmt.Errorf("error registering warehouse by repo url indexer: %w", err)
	}

	err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.ProjectConfig{},
		indexer.ProjectConfigsByWebhookReceiverPathsField,
		indexer.ProjectConfigsByWebhookReceiverPaths,
	)
	if err != nil {
		return fmt.Errorf("error registering project configs by webhook receiver path indexer: %w", err)
	}

	err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.RunningPromotionsByPullRequestURLField,
		indexer.RunningPromotionsByPullRequestURL,
	)
	if err != nil {
		return fmt.Errorf("error indexing running Promotions by pull request: %w", err)
	}

	go func() {
		err = cluster.Start(ctx)
	}()
	if !cluster.GetCache().WaitForCacheSync(ctx) {
		return fmt.Errorf("error waiting for cache to sync: %w", err)
	}
	if err != nil {
		return fmt.Errorf("error starting cluster: %w", err)
	}

	metricsServer, err := server.NewServer(
		server.Options{BindAddress: o.MetricsBindAddress},
		restCfg,
		cluster.GetHTTPClient(),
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

	o.Logger.Info(
		"Server is listening",
		"tls", o.TLS != nil,
		"address", l.Addr().String(),
	)

	srv := external.NewServer(serverCfg, cluster.GetClient(), cluster.GetAPIReader())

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
		if err := srv.Serve(gCtx, l); err != nil {
			return fmt.Errorf("error serving API: %w", err)
		}
		return nil
	})
	return g.Wait()
}

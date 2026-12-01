package main

import (
	"context"
	"errors"
	"fmt"
	stdruntime "runtime"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dbstorage"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/garbage"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/types"
	versionpkg "github.com/akuity/kargo/pkg/x/version"
)

type garbageCollectorOptions struct {
	Database   database.Config
	KubeConfig string
	QPS        float32
	Burst      int

	MetricsBindAddress string
	PprofBindAddress   string

	Logger *logging.Logger
}

func newGarbageCollectorCommand() *cobra.Command {
	_, format := getLogVars()
	cmdOpts := &garbageCollectorOptions{
		// During startup, we enforce use of an info-level logger to ensure that
		// no important startup messages are missed.
		Logger: logging.NewLoggerOrDie(logging.InfoLevel, format),
	}

	cmd := &cobra.Command{
		Use:               "garbage-collector",
		DisableAutoGenTag: true,
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			version := versionpkg.GetVersion()

			cmdOpts.Logger.Info(
				"Starting Kargo Garbage Collector",
				"version", version.Version,
				"commit", version.GitCommit,
				"GOMAXPROCS", stdruntime.GOMAXPROCS(0),
				"GOMEMLIMIT", os.GetEnv("GOMEMLIMIT", ""),
			)

			cmdOpts.complete()

			return cmdOpts.run(cmd.Context())
		},
	}

	return cmd
}

func (o *garbageCollectorOptions) complete() {
	o.Database = database.ConfigFromEnv()
	o.KubeConfig = os.GetEnv("KUBECONFIG", "")
	o.QPS = types.MustParseFloat32(os.GetEnv("KUBE_API_QPS", "50.0"))
	o.Burst = types.MustParseInt(os.GetEnv("KUBE_API_BURST", "300"))

	o.MetricsBindAddress = os.GetEnv("METRICS_BIND_ADDRESS", "0")
	o.PprofBindAddress = os.GetEnv("PPROF_BIND_ADDRESS", "")

	logLevel, logFormat := getLogVars()

	o.Logger = logging.NewLoggerOrDie(logLevel, logFormat)
}

func (o *garbageCollectorOptions) run(ctx context.Context) error {
	shutdownTelemetry, err := telemetry.SetupFromEnv(
		logging.ContextWithLogger(ctx, o.Logger),
		"garbage-collector",
	)
	if err != nil {
		return err
	}
	defer shutdownTelemetry()

	mgr, err := o.setupManager(ctx)
	if err != nil {
		return fmt.Errorf("error setting up controller manager: %w", err)
	}

	var db *database.Queries
	if o.Database.Configured() {
		pool, poolErr := database.Open(ctx, o.Database, "kargo-webhooks")
		if poolErr != nil {
			return poolErr
		}
		defer pool.Close()
		db = database.New(pool)
	} else {
		return fmt.Errorf("no database is configured")
	}

	// TODO: add DB access here
	storageClient := dbstorage.NewStorageClient(mgr.GetClient(), nil, db, nil)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		if err := mgr.Start(ctx); err != nil {
			panic(fmt.Errorf("start manager: %w", err))
		}
	}()

	if !mgr.GetCache().WaitForCacheSync(ctx) {
		return errors.New("error waiting for cache sync")
	}

	cfg := garbage.CollectorConfigFromEnv()
	return garbage.NewCollector(mgr.GetClient(), cfg, storageClient).Run(ctx)
}

func (o *garbageCollectorOptions) setupManager(ctx context.Context) (manager.Manager, error) {
	restCfg, err := kubernetes.GetRestConfig(ctx, o.KubeConfig)
	if err != nil {
		return nil, fmt.Errorf("error loading REST config: %w", err)
	}
	kubernetes.ConfigureQPSBurst(ctx, restCfg, o.QPS, o.Burst)

	scheme := runtime.NewScheme()
	if err = corev1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("error adding Kubernetes core API to scheme: %w", err)
	}
	if err = kargoapi.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("error adding Kargo API to scheme: %w", err)
	}

	mgr, err := ctrl.NewManager(
		restCfg,
		ctrl.Options{
			Scheme: scheme,
			Metrics: server.Options{
				BindAddress: o.MetricsBindAddress,
			},
			PprofBindAddress: o.PprofBindAddress,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("error initializing controller manager: %w", err)
	}

	// Index Promotions by Stage
	if err = mgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.PromotionsByStageField,
		indexer.PromotionsByStage,
	); err != nil {
		return nil, fmt.Errorf("error indexing Promotions by Stage: %w", err)
	}

	// Index Freight by Warehouse
	// if err = mgr.GetFieldIndexer().IndexField(
	// 	ctx,
	// 	&kargoapi.Freight{},
	// 	indexer.FreightByWarehouseField,
	// 	indexer.FreightByWarehouse,
	// ); err != nil {
	// 	return nil, fmt.Errorf("error indexing Freight by Warehouse: %w", err)
	// }

	// Index Stages by Freight
	if err = mgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Stage{},
		indexer.StagesByFreightField,
		indexer.StagesByFreight,
	); err != nil {
		return nil, fmt.Errorf("error indexing Stages by Freight: %w", err)
	}
	return mgr, nil
}

package main

import (
	"context"
	"errors"
	"fmt"
	stdruntime "runtime"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/freightstore"
	"github.com/akuity/kargo/pkg/event"
	natsevent "github.com/akuity/kargo/pkg/event/nats"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/os"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/types"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/clusterconfig"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/clusterpromotiontask"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/freight"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/project"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/projectconfig"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/promotion"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/promotiontask"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/replicatedresource"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/rolebinding"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/serviceaccount"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/stage"
	"github.com/akuity/kargo/pkg/webhook/kubernetes/warehouse"
	versionpkg "github.com/akuity/kargo/pkg/x/version"
)

type kubernetesWebhooksServerOptions struct {
	Database   database.Config
	KubeConfig string
	QPS        float32
	Burst      int

	WebhookServerPort int

	MetricsBindAddress string
	PprofBindAddress   string

	Logger *logging.Logger
}

func newKubernetesWebhooksServerCommand() *cobra.Command {
	_, format := getLogVars()
	cmdOpts := &kubernetesWebhooksServerOptions{
		// During startup, we enforce use of an info-level logger to ensure that
		// no important startup messages are missed.
		Logger: logging.NewLoggerOrDie(logging.InfoLevel, format),
	}

	cmd := &cobra.Command{
		Use:               "kubernetes-webhooks-server",
		DisableAutoGenTag: true,
		SilenceErrors:     true,
		SilenceUsage:      true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			version := versionpkg.GetVersion()
			cmdOpts.Logger.Info(
				"Starting Kargo Kubernetes Webhooks Server",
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

func (o *kubernetesWebhooksServerOptions) complete() {
	o.Database = database.ConfigFromEnv()
	o.KubeConfig = os.GetEnv("KUBECONFIG", "")
	o.QPS = types.MustParseFloat32(os.GetEnv("KUBE_API_QPS", "50.0"))
	o.Burst = types.MustParseInt(os.GetEnv("KUBE_API_BURST", "300"))

	o.WebhookServerPort = types.MustParseInt(os.GetEnv("WEBHOOK_SERVER_PORT", "9443"))

	o.MetricsBindAddress = os.GetEnv("METRICS_BIND_ADDRESS", "0")
	o.PprofBindAddress = os.GetEnv("PPROF_BIND_ADDRESS", "")

	logLevel, logFormat := getLogVars()

	o.Logger = logging.NewLoggerOrDie(logLevel, logFormat)
}

func (o *kubernetesWebhooksServerOptions) run(ctx context.Context) error {
	shutdownTelemetry, err := telemetry.SetupFromEnv(
		logging.ContextWithLogger(ctx, o.Logger),
		"kubernetes-webhooks-server",
	)
	if err != nil {
		return err
	}
	defer shutdownTelemetry()

	webhookCfg := libWebhook.ConfigFromEnv()

	natsConn, err := connectNATS(logging.ContextWithLogger(ctx, o.Logger))
	if err != nil {
		return err
	}
	defer natsConn.Close()

	// The webhooks share one sender for user-facing events. Each wraps it to
	// stamp its own source on the events it sends.
	eventSender := natsevent.NewEventSender(natsConn, event.EventsSubjectPrefix)
	defer eventSender.Shutdown()

	restCfg, err := kubernetes.GetRestConfig(ctx, o.KubeConfig)
	if err != nil {
		return fmt.Errorf("error getting REST config: %w", err)
	}
	kubernetes.ConfigureQPSBurst(ctx, restCfg, o.QPS, o.Burst)

	scheme := runtime.NewScheme()
	if err = corev1.AddToScheme(scheme); err != nil {
		return fmt.Errorf("add corev1 to scheme: %w", err)
	}
	if err = rbacv1.AddToScheme(scheme); err != nil {
		return fmt.Errorf("add rbacv1 to scheme: %w", err)
	}
	if err = authzv1.AddToScheme(scheme); err != nil {
		return fmt.Errorf("add authzv1 to scheme: %w", err)
	}
	if err = kargoapi.AddToScheme(scheme); err != nil {
		return fmt.Errorf("add kargo api to scheme: %w", err)
	}

	var db *database.Queries
	if !o.Database.Configured() {
		return fmt.Errorf("no database is configured")
	}
	pool, poolErr := database.Open(ctx, o.Database, "kargo-webhooks")
	if poolErr != nil {
		return poolErr
	}
	defer pool.Close()
	db = database.New(pool)

	mgr, err := ctrl.NewManager(
		restCfg,
		ctrl.Options{
			Scheme: scheme,
			WebhookServer: webhook.NewServer(
				webhook.Options{
					Port: o.WebhookServerPort,
				},
			),
			Metrics: server.Options{
				BindAddress: o.MetricsBindAddress,
			},
			PprofBindAddress: o.PprofBindAddress,
		},
	)
	if err != nil {
		return fmt.Errorf("new manager: %w", err)
	}

	// Index Stages by Freight
	if err = mgr.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Stage{},
		indexer.StagesByFreightField,
		indexer.StagesByFreight,
	); err != nil {
		return fmt.Errorf("index Stages by Freight: %w", err)
	}

	if err = clusterconfig.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("setup ClusterConfig webhook: %w", err)
	}
	if err = clusterpromotiontask.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("setup ClusterPromotionTask webhook: %w", err)
	}
	// Freight webhook get db access directly because it needs to check if freight exists in the DB
	if err = freight.SetupWebhookWithManager(
		mgr,
		func(ctx context.Context, project, name string) (bool, error) {
			_, getFreightErr := db.GetFreight(ctx, database.GetFreightParams{ProjectName: project, Name: name})
			if errors.Is(getFreightErr, pgx.ErrNoRows) {
				return false, nil
			}
			if getFreightErr != nil {
				return false, getFreightErr
			}
			return true, nil
		},
	); err != nil {
		return fmt.Errorf("setup Freight webhook: %w", err)
	}
	if err = project.SetupWebhookWithManager(mgr, webhookCfg); err != nil {
		return fmt.Errorf("setup Project webhook: %w", err)
	}
	if err = projectconfig.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("setup ProjectConfig webhook: %w", err)
	}
	// TODO: we create a store with event sender for specific use.
	// We might want to rework that to use a single store per process.
	promoEventSender := event.NewDefaultingSender(eventSender, "promotion-webhook")
	promoFreightStore := freightstore.NewWaitingForMigrationStore(mgr.GetClient(), promoEventSender, db, nil)
	if err != nil {
		return fmt.Errorf("setup freight store for promotions: %w", err)
	}
	if err = promotion.SetupWebhookWithManager(
		webhookCfg,
		mgr,
		promoEventSender,
		promoFreightStore,
	); err != nil {
		return fmt.Errorf("setup Promotion webhook: %w", err)
	}
	if err = promotiontask.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("setup PromotionTask webhook: %w", err)
	}
	if err = replicatedresource.SetupWebhookWithManager(webhookCfg, mgr); err != nil {
		return fmt.Errorf("setup replicated resource webhook: %w", err)
	}
	if err = rolebinding.SetupWebhookWithManager(webhookCfg, mgr); err != nil {
		return fmt.Errorf("setup RoleBinding webhook: %w", err)
	}
	if err = serviceaccount.SetupWebhookWithManager(webhookCfg, mgr); err != nil {
		return fmt.Errorf("setup ServiceAccount webhook: %w", err)
	}
	if err = stage.SetupWebhookWithManager(webhookCfg, mgr); err != nil {
		return fmt.Errorf("setup Stage webhook: %w", err)
	}
	if err = warehouse.SetupWebhookWithManager(mgr); err != nil {
		return fmt.Errorf("setup Warehouse webhook: %w", err)
	}

	if err := mgr.Start(ctx); err != nil {
		return fmt.Errorf("start Kargo Kubernetes webhook manager: %w", err)
	}
	return nil
}

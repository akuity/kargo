package freight_db_migration

import (
	"context"
	"embed"
	"testing"
	"time"

	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"github.com/akuity/kargo/hack/test/e2e/framework/freightmigration"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
)

//go:embed testdata/*
var fixtures embed.FS

// Local ports the Kargo API is forwarded to before and after the upgrade.
// Port-forwards are never stopped, so they must be distinct.
const (
	fromPort = 3001
	toPort   = 3002
)

// feature upgrades Kargo from the released version set in the test env,
// storing Freight as Kubernetes resources, to the local chart storing Freight
// in the database. It runs on a fresh cluster and leaves Kargo installed.
func feature() features.Feature {
	feature := features.New("freight DB migration")
	freightmigration.AddSetup(feature, fromPort, fixtures)

	feature.Assess("build freight state on old version", freightmigration.BuildFreightState)
	feature.Assess("capture freight before upgrade", freightmigration.CaptureFreight)
	feature.Assess("upgrade to local chart", upgradeKargo)
	feature.Assess("freight migration completes", freightmigration.WaitForMigration)
	feature.Assess("migrated freight is identical", freightmigration.CompareFreight)
	feature.Assess("kargo resources settle after upgrade", freightmigration.RequireSettled)

	// Keep the state of failed tests for inspection, before the cluster is
	// destroyed
	feature.Teardown(freightmigration.DumpKargoOnFailure(utils.LocalKargoChart(toPort)))

	return feature.Feature()
}

func upgradeKargo(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	// Old pods may still be terminating when helm returns; make sure the API
	// port-forward reaches the new version only.
	return utils.InstallKargo(
		utils.LocalKargoChart(toPort),
		utils.WaitForKargoPodsRemoved(
			freightmigration.Namespace,
			freightmigration.FromVersion(ctx, t),
			2*time.Minute,
		),
	)(ctx, t, cfg)
}

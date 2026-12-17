//go:build e2e

package freight_db_migration_slow

// This test upgrades Kargo like suites/freight_db_migration, but keeps writing
// and promoting Freight through the old version while the upgrade waits for
// Freight writes via the Kubernetes API to be blocked, and checks that every
// write which succeeded is migrated, that every Promotion created succeeds and
// that no pod of the old version is left. Its fixtures do not auto-promote, so
// that only the test changes which Freight the Stages hold.
//
// The upgrade is held back by leaving the binding of the policy blocking
// Freight writes out of the helm upgrade (a post-renderer plugin, Helm v4
// only) and creating it after context.slow_upgrade_window. Building the plugin
// requires the Go toolchain.
//
// It installs Kargo itself, so it must run with an env file that provisions a
// cluster without installing Kargo, once per version to upgrade from, e.g.:
//
//	go test -tags e2e ./hack/test/e2e/suites/freight_db_migration_slow/ \
//	  -timeout 60m -args -env-file=upgrade_slow_config.yaml
//	go test -tags e2e ./hack/test/e2e/suites/freight_db_migration_slow/ \
//	  -timeout 60m -args -env-file=upgrade_slow_1.11_config.yaml
//
// See framework/freightmigration for the other settings required in the env
// file.

import (
	"testing"

	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
)

// This file provides necessary setup for a test package to run environment setup for e2e test.
// Because golang doesn't allow import of test code, this code needs to be added to each test package.
// The temp dir, with the freight snapshots, is kept when a test fails.
func TestMain(m *testing.M) {
	utils.NewEnvBuilder().
		KeepTempDir(envfuncs.KeepTempDirOnFailure).
		WithAfterEachTest(envfuncs.RecordTestFailure).
		Run(m)
}

func TestFreightDBMigrationSlow(t *testing.T) {
	utils.TestEnv.Test(t, feature())
}

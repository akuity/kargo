//go:build e2e

package freight_db_migration

// This test upgrades Kargo from a version storing Freight as Kubernetes
// resources to the local chart, which stores Freight in the database, and
// checks that all Freight is migrated unchanged.
//
// It installs Kargo itself, so it must run with an env file that provisions a
// cluster without installing Kargo. The env file sets the version to upgrade
// from; run once per version, e.g.:
//
//	go test -tags e2e ./hack/test/e2e/suites/freight_db_migration/ \
//	  -timeout 60m -args -env-file=upgrade_config.yaml
//	go test -tags e2e ./hack/test/e2e/suites/freight_db_migration/ \
//	  -timeout 60m -args -env-file=upgrade_1.11_config.yaml
//
// See framework/freightmigration for the settings required in the env file.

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

func TestFreightDBMigration(t *testing.T) {
	utils.TestEnv.Test(t, feature())
}

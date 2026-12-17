// Package freightmigration is the scenario shared by the suites upgrading
// Kargo from a version storing Freight as Kubernetes resources to the local
// chart storing Freight in the database: it installs the old version with
// the suite's fixtures, builds Freight state, captures it and, after the
// suite upgrades Kargo, checks that it is migrated unchanged.
//
// The test env must set:
//   - context.upgrade_from_version to the released version to upgrade from,
//     e.g. v1.12.8,
//   - context.kargo_demo_gitops_repo to a Git repository with test and test1
//     branches, which the fixtures subscribe to.
package freightmigration

import (
	"context"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
	"github.com/akuity/kargo/pkg/x/client/generated"
)

const (
	// Timeout of each wait of the scenario.
	Timeout = 10 * time.Minute

	// Namespace of the Kargo release.
	Namespace = "kargo"

	OriginGits  = "gits"
	OriginGits1 = "gits1"

	// BranchGits is the branch the gits Warehouse subscribes to.
	BranchGits = "test"

	StageTest      = "test"
	StageProd      = "prod"
	StageProdMatch = "prod-match"

	// FreightWritesBinding is the ValidatingAdmissionPolicyBinding installed
	// by the new chart. The migrator waits for it before migrating Freight.
	FreightWritesBinding = "kargo-block-freight-writes"

	// snapshotKey holds the FreightSnapshot captured before the upgrade.
	snapshotKey envfuncs.ContextKey = "freight_snapshot"
)

// Projects are seeded from the same fixture template (testdata/kargo).
var Projects = []string{"freight-test", "freight-test-1"}

// FromVersion returns the released Kargo version to upgrade from, set by
// context.upgrade_from_version in the test env.
func FromVersion(ctx context.Context, t *testing.T) string {
	return utils.RequireEnvString(ctx, t, "context", "upgrade_from_version")
}

// GitRepo returns the URL of the Git repository the Warehouses subscribe to,
// set by context.kargo_demo_gitops_repo in the test env.
func GitRepo(ctx context.Context, t *testing.T) string {
	return utils.RequireEnvString(ctx, t, "context", "kargo_demo_gitops_repo")
}

// AddSetup adds the setup of the scenario to the feature: it installs the
// version to upgrade from, with its API forwarded to localPort, logs in and
// creates the fixtures (testdata/kargo of the given FS) in all
// Projects.
func AddSetup(feature *features.FeatureBuilder, localPort int, fixtures fs.FS) {
	feature.Setup(utils.TestData(fixtures))

	feature.Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		fromVersion := FromVersion(ctx, t)
		t.Logf("upgrading from Kargo %s", fromVersion)
		return utils.InstallKargo(utils.ReleasedKargoChart(fromVersion, localPort))(ctx, t, cfg)
	})

	// Both Warehouses and the Stages' gitRepo var point at the repository from
	// the test env, on different branches (see the suites' testdata)
	for _, project := range Projects {
		feature.Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			repo := GitRepo(ctx, t)
			return utils.NewSetupKargoFixtures(
				utils.MutateProject(project),
				utils.UpdateWarehouseGitRepoURL("", repo),
				utils.UpdateStagePromotionVar("", "gitRepo", repo),
			)(ctx, t, cfg)
		})
	}
}

// BuildFreightState promotes Freight in every project so that it is
// currently in, verified in and approved for several Stages, and has soaked
// in test. It relies on the auto-promotion in the fixtures of the
// freight_db_migration suite. It ends with prod and prod-match holding
// different gits Freight.
func BuildFreightState(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
	for _, project := range Projects {
		gitsFreight, err := utils.WaitForLatestFreight(ctx, project, OriginGits, Timeout)
		require.NoError(t, err)
		gits1Freight, err := utils.WaitForLatestFreight(ctx, project, OriginGits1, Timeout)
		require.NoError(t, err)

		// prod and prod-match are auto-promoted (ProjectConfig) gits1 Freight
		// first, as their promotions use its commit
		for _, stage := range []string{StageProd, StageProdMatch} {
			utils.WaitForStageFreight(ctx, t, project, stage, map[string]string{
				OriginGits1: gits1Freight,
			}, Timeout)
		}

		// Manual promotion to test: currentlyIn[test], verifiedIn[test]
		promoteToTest(ctx, t, project, gitsFreight)

		// prod and prod-match are auto-promoted gits Freight once it is
		// verified in test: currentlyIn for multiple stages and origins.
		for _, stage := range []string{StageProd, StageProdMatch} {
			utils.WaitForStageFreight(ctx, t, project, stage, map[string]string{
				OriginGits:  gitsFreight,
				OriginGits1: gits1Freight,
			}, Timeout)
		}

		// approvedFor[prod-match]
		utils.ApproveFreight(ctx, t, project, gits1Freight, StageProdMatch)

		// verifiedIn[test].longestCompletedSoak
		soakFreight := ReplaceFreightInTest(ctx, t, project, gitsFreight)

		// prod and prod-match are auto-promoted the new Freight, the newest
		// one verified in test
		for _, stage := range []string{StageProd, StageProdMatch} {
			utils.WaitForStageFreight(ctx, t, project, stage, map[string]string{
				OriginGits:  soakFreight,
				OriginGits1: gits1Freight,
			}, Timeout)
		}

		// Promoting the older gits Freight back to test: prod keeps the newest
		// Freight verified in test, while prod-match (MatchUpstream) follows
		// test
		promoteToTest(ctx, t, project, gitsFreight)
		utils.WaitForStageFreight(ctx, t, project, StageProdMatch, map[string]string{
			OriginGits:  gitsFreight,
			OriginGits1: gits1Freight,
		}, Timeout)
		utils.WaitForStageFreight(ctx, t, project, StageProd, map[string]string{
			OriginGits:  soakFreight,
			OriginGits1: gits1Freight,
		}, Timeout)
	}
	return ctx
}

// promoteToTest promotes the gits Freight to the test Stage and waits until it
// is verified there. It first waits for the Stage to hold the Freight: until
// then, the verification of the Stage's previous Freight is the current one.
func promoteToTest(ctx context.Context, t *testing.T, project, freight string) {
	_, err := utils.PromoteAndWaitForPhase(
		ctx, t,
		project, StageTest, freight,
		kargoapi.PromotionPhaseSucceeded,
		Timeout,
	)
	require.NoError(t, err)
	utils.WaitForStageFreight(ctx, t, project, StageTest, map[string]string{OriginGits: freight}, Timeout)
	utils.WaitForStageVerified(ctx, t, project, StageTest, Timeout)
}

// ReplaceFreightInTest makes the gits Freight in the test Stage, verified
// there, leave it, so that the old version sets its
// verifiedIn[test].longestCompletedSoak: it creates new gits Freight through
// the Kargo API and promotes it to test. It returns the new Freight.
func ReplaceFreightInTest(ctx context.Context, t *testing.T, project, freightInTest string) string {
	apiClient, ok := ctx.Value(utils.KargoCLIKey).(generated.APIClient)
	require.True(t, ok, "no Kargo API client")
	freight, err := utils.CreateGitFreight(ctx, apiClient, project, OriginGits, GitRepo(ctx, t), BranchGits)
	require.NoError(t, err)
	promoteToTest(ctx, t, project, freight.Name)

	require.Eventually(t, func() bool {
		left, err := utils.GetFreightObject(ctx, project, freightInTest)
		if err != nil {
			t.Logf("error getting freight %q: %v", freightInTest, err)
			return false
		}
		_, in := left.Status.CurrentlyIn[StageTest]
		return !in && left.Status.VerifiedIn[StageTest].LongestCompletedSoak != nil
	}, Timeout, 2*time.Second, "freight %q has no longest soak in %q", freightInTest, StageTest)
	return freight.Name
}

// CaptureFreight stores the Freight of all Projects in the context, to be
// compared by CompareFreight after the upgrade.
func CaptureFreight(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	snapshot := utils.FreightSnapshot{}
	for _, project := range Projects {
		snapshot[project] = utils.QueryFreight(ctx, t, project)
		require.NotEmpty(t, snapshot[project], "no freight in project %q", project)
	}

	// The old version stores Freight as Kubernetes resources
	require.NotEmpty(t, utils.ListK8sFreight(ctx, t, cfg))

	utils.DumpJSON(ctx, t, "freight-before-upgrade.json", snapshot)
	return context.WithValue(ctx, snapshotKey, snapshot)
}

func requireSnapshot(ctx context.Context, t *testing.T) utils.FreightSnapshot {
	snapshot, ok := ctx.Value(snapshotKey).(utils.FreightSnapshot)
	require.True(t, ok, "no freight captured before the upgrade")
	return snapshot
}

// WaitForMigration waits for the API server to serve the captured Freight
// from the database; until migration finishes the freight store is
// unavailable. Then it checks that no Freight is left in Kubernetes and that
// Freight writes via the Kubernetes API are blocked.
func WaitForMigration(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	snapshot := requireSnapshot(ctx, t)

	for _, project := range Projects {
		require.Eventually(t, func() bool {
			freight, err := utils.TryQueryFreight(ctx, project)
			if err != nil {
				t.Logf("freight in project %q not available yet: %v", project, err)
				return false
			}
			return len(freight) >= len(snapshot[project])
		}, Timeout, 5*time.Second)
	}

	// All Kubernetes Freight resources are migrated and deleted
	require.Empty(t, utils.ListK8sFreight(ctx, t, cfg))

	// Freight writes via the Kubernetes API are blocked
	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	require.NoError(t, cfg.Client().Resources().Get(ctx, FreightWritesBinding, "", binding))

	return ctx
}

// CompareFreight checks that every piece of Freight captured before the
// upgrade exists and is unchanged, apart from the fields dropped by
// utils.NormalizeMigratedFreight. Freight created after the snapshot is
// allowed.
func CompareFreight(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	return CompareFreightWith(utils.NormalizeMigratedFreight)(ctx, t, cfg)
}

// CompareFreightWith is CompareFreight comparing the Freight as normalized by
// normalize, which must not modify its argument.
func CompareFreightWith(normalize func(kargoapi.Freight) kargoapi.Freight) features.Func {
	return func(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
		return compareFreight(ctx, t, normalize)
	}
}

func compareFreight(
	ctx context.Context,
	t *testing.T,
	normalize func(kargoapi.Freight) kargoapi.Freight,
) context.Context {
	snapshot := requireSnapshot(ctx, t)

	after := utils.FreightSnapshot{}
	for _, project := range Projects {
		after[project] = utils.QueryFreight(ctx, t, project)
	}
	utils.DumpJSON(ctx, t, "freight-after-upgrade.json", after)

	for project, freight := range snapshot {
		for name, before := range freight {
			t.Run(fmt.Sprintf("%s/%s", project, name), func(t *testing.T) {
				migrated, err := utils.GetFreightObject(ctx, project, name)
				require.NoError(t, err)
				require.Equal(t, normalize(before), normalize(*migrated))
			})
		}
	}
	return ctx
}

// RequireSettled checks that the Warehouses, Stages and Promotions of all
// Projects settle in a good state after the upgrade, without triggering
// anything (see utils.RequireProjectsSettled).
func RequireSettled(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	return utils.RequireProjectsSettled(Timeout, Projects...)(ctx, t, cfg)
}

// DumpKargoOnFailure dumps the Kargo installation of the chart and the
// Freight of all Projects when the test failed (see utils.DumpKargoOnFailure).
func DumpKargoOnFailure(chart utils.KargoChart) features.Func {
	return utils.DumpKargoOnFailure(chart, utils.DumpFreight(Projects...))
}

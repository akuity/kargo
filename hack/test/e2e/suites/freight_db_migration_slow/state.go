package freight_db_migration_slow

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/pkg/envconf"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/hack/test/e2e/framework/freightmigration"
	"github.com/akuity/kargo/hack/test/e2e/framework/utils"
)

// buildFreightState promotes Freight manually in every project so that it is
// currently in, verified in and approved for several Stages, and has soaked
// in test.
func buildFreightState(ctx context.Context, t *testing.T, _ *envconf.Config) context.Context {
	prodGits1Freight := map[string]string{}
	for _, project := range freightmigration.Projects {
		gitsFreight, err := utils.WaitForLatestFreight(
			ctx,
			project,
			freightmigration.OriginGits,
			freightmigration.Timeout,
		)
		require.NoError(t, err)
		gits1Freight, err := utils.WaitForLatestFreight(
			ctx,
			project,
			freightmigration.OriginGits1,
			freightmigration.Timeout,
		)
		require.NoError(t, err)

		// Promotions to prod use the gits1 commit, so gits1 Freight goes first
		promote(ctx, t, project, freightmigration.StageProd, gits1Freight)

		// currentlyIn[test], verifiedIn[test]
		promote(ctx, t, project, freightmigration.StageTest, gitsFreight)
		utils.WaitForStageVerified(ctx, t, project, freightmigration.StageTest, freightmigration.Timeout)

		// currentlyIn and verifiedIn for multiple stages and origins
		promote(ctx, t, project, freightmigration.StageProd, gitsFreight)
		utils.WaitForStageFreight(ctx, t, project, freightmigration.StageProd, map[string]string{
			freightmigration.OriginGits:  gitsFreight,
			freightmigration.OriginGits1: gits1Freight,
		}, freightmigration.Timeout)

		// approvedFor[prod]
		utils.ApproveFreight(ctx, t, project, gits1Freight, freightmigration.StageProd)

		// verifiedIn[test].longestCompletedSoak
		freightmigration.ReplaceFreightInTest(ctx, t, project, gitsFreight)

		prodGits1Freight[project] = gits1Freight
	}
	return context.WithValue(ctx, prodGits1FreightKey, prodGits1Freight)
}

func promote(ctx context.Context, t *testing.T, project, stage, freight string) {
	_, err := utils.PromoteAndWaitForPhase(
		ctx, t,
		project, stage, freight,
		kargoapi.PromotionPhaseSucceeded,
		freightmigration.Timeout,
	)
	require.NoError(t, err)
}

// checkPromotions checks that every Promotion created through the old version
// during the upgrade succeeds once Freight is migrated, and that prod ends up
// with the gits Freight promoted last and the gits1 Freight promoted by
// buildFreightState.
func checkPromotions(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	writer, ok := ctx.Value(writerKey).(*freightWriter)
	require.True(t, ok, "no freight writer")
	prodGits1Freight, ok := ctx.Value(prodGits1FreightKey).(map[string]string)
	require.True(t, ok, "no gits1 freight promoted to prod")
	k8sClient, err := utils.NewKargoK8sClient(cfg)
	require.NoError(t, err)

	promotions := writer.createdPromotions()
	t.Logf("promotions created during upgrade: %d", len(promotions))
	lastPromoted := map[string]string{}
	for _, p := range promotions {
		t.Run(p.Project+"/"+p.Name, func(t *testing.T) {
			promotion := &kargoapi.Promotion{}
			require.Eventually(t, func() bool {
				key := client.ObjectKey{Namespace: p.Project, Name: p.Name}
				if err := k8sClient.Get(ctx, key, promotion); err != nil {
					t.Logf("error getting promotion: %v", err)
					return false
				}
				return promotion.Status.Phase.IsTerminal()
			}, freightmigration.Timeout, 2*time.Second, "promotion did not complete")
			require.Equal(
				t,
				kargoapi.PromotionPhaseSucceeded,
				promotion.Status.Phase,
				promotion.Status.Message,
			)
		})
		lastPromoted[p.Project] = p.Freight
	}

	for _, project := range freightmigration.Projects {
		expected := map[string]string{
			freightmigration.OriginGits1: prodGits1Freight[project],
		}
		if freight, ok := lastPromoted[project]; ok {
			expected[freightmigration.OriginGits] = freight
		}
		utils.WaitForStageFreight(ctx, t, project, freightmigration.StageProd, expected, freightmigration.Timeout)
	}
	return ctx
}

// normalizeIgnoringProd normalizes Freight like
// utils.NormalizeMigratedFreight, ignoring whether it is currently in prod and
// how long it soaked there: the gits Freight promoted to prod during the
// upgrade replaces the one captured before, once migrated. checkPromotions
// checks what prod holds instead.
func normalizeIgnoringProd(freight kargoapi.Freight) kargoapi.Freight {
	normalized := utils.NormalizeMigratedFreight(freight)
	normalized.Status.CurrentlyIn = maps.Clone(normalized.Status.CurrentlyIn)
	delete(normalized.Status.CurrentlyIn, freightmigration.StageProd)
	if len(normalized.Status.CurrentlyIn) == 0 {
		normalized.Status.CurrentlyIn = nil
	}
	if verified, ok := normalized.Status.VerifiedIn[freightmigration.StageProd]; ok {
		normalized.Status.VerifiedIn = maps.Clone(normalized.Status.VerifiedIn)
		verified.LongestCompletedSoak = nil
		normalized.Status.VerifiedIn[freightmigration.StageProd] = verified
	}
	return normalized
}

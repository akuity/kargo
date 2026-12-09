package api

import (
	"errors"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// GenerateVerificationRolloutName generates a name for a VerificationRollout
// by combining the Stage name, a ULID, and a short hash of the ID of the
// FreightCollection it verifies, in the same format used for the names of
// Promotions and of the AnalysisRuns that verify a Stage as a whole. Callers
// that need a VerificationRollout name should always use this function.
func GenerateVerificationRolloutName(stageName, freightCollectionID string) string {
	return generatePromotionStyleName(stageName, freightCollectionID)
}

// GenerateVerificationRolloutAnalysisRunName generates the name of the
// AnalysisRun a VerificationRollout creates to verify its Freight on one of
// its Targets.
//
// The name has the format of:
//
//	<stage-name>.<target-name>.<verification-rollout-id>
//
// It is built exactly as GenerateRolloutChildPromotionName builds the name of
// a PromotionRollout's child Promotion, and for the same reason: a
// VerificationRollout creates at most one AnalysisRun per Target, so its id
// and the Target's name identify the AnalysisRun completely, and creating it
// a second time fails with AlreadyExists instead of verifying the Target
// twice. A name too long for a Kubernetes resource is shortened the same
// way: cut short and closed with a short hash of the whole, so two long
// names that share a beginning still differ.
//
// A shortened name is not reserved, though. A Target could be named for
// another's shortened name, hash and all, and the two would share an
// AnalysisRun name. So whatever creates these AnalysisRuns must also record
// on each the Target it is for, and check that before taking an AnalysisRun
// it finds under this name as its own.
//
// WARNING: Do not change how these names are generated. A VerificationRollout
// recognizes an AnalysisRun it has already created by this name.
func GenerateVerificationRolloutAnalysisRunName(
	stageName string,
	targetName string,
	verificationRolloutID string,
) string {
	return GenerateRolloutChildPromotionName(stageName, targetName, verificationRolloutID)
}

// VerificationRolloutLimits resolves the limits a VerificationRollout of
// the Stage's Freight runs under: how many of its AnalysisRuns may be in
// flight at once, and how many may fail before it stops creating more. Zero
// concurrent means no limit.
//
// targetCount is how many Targets the Stage governs. The limits are the
// Stage's own update strategy, the one its PromotionRollouts are paced by,
// and any percentage in it is resolved against that count. A caller records
// the numbers when it creates the VerificationRollout, like the Targets they
// were resolved against, so its threshold and terminal state are computed
// against a fixed set.
//
// The Stage MUST be target-aware. Callers should gate on IsTargetAware.
func VerificationRolloutLimits(
	stage *kargoapi.Stage,
	targetCount int,
) (int64, int64, error) {
	if stage == nil {
		return 0, 0, errors.New("cannot resolve verification rollout limits without a stage")
	}
	if stage.Spec.Targets == nil {
		return 0, 0, errors.New(
			"cannot resolve verification rollout limits for a stage without targets",
		)
	}
	updateStrategy, err := calculateRolloutUpdateStrategy(
		stage.Spec.Targets.UpdateStrategy,
		targetCount,
	)
	if err != nil {
		return 0, 0, err
	}
	return updateStrategy.MaxConcurrent, updateStrategy.MaxFailures, nil
}

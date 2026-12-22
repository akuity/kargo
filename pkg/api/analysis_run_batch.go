package api

import (
	"errors"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// GenerateAnalysisRunBatchName generates a name for an AnalysisRunBatch in
// the format used for Promotions: the Stage name, a ULID, and a short hash of
// the ID of the FreightCollection it verifies.
func GenerateAnalysisRunBatchName(stageName, freightCollectionID string) string {
	return generatePromotionStyleName(stageName, freightCollectionID)
}

// GenerateAnalysisRunBatchRunName generates the name of the AnalysisRun an
// AnalysisRunBatch creates for one of its Targets:
//
//	<stage-name>.<target-name>.<analysis-run-batch-id>
//
// The name is fixed by its inputs, so creating a Target's AnalysisRun a
// second time fails with AlreadyExists instead of verifying the Target twice.
// A name that is too long is shortened as GenerateRolloutChildPromotionName
// describes.
func GenerateAnalysisRunBatchRunName(
	stageName string,
	targetName string,
	analysisRunBatchID string,
) string {
	return generateTargetChildName(stageName, targetName, analysisRunBatchID)
}

// AnalysisRunBatchLimits returns how many of a Stage's AnalysisRuns may be in
// flight at once (zero is no limit) and how many may fail before no more are
// created. Both come from the Stage's update strategy, with any percentage
// resolved against targetCount.
//
// The Stage MUST be target-aware. Callers should gate on IsTargetAware.
func AnalysisRunBatchLimits(
	stage *kargoapi.Stage,
	targetCount int,
) (int64, int64, error) {
	if stage == nil {
		return 0, 0, errors.New("cannot resolve analysis run batch limits without a stage")
	}
	if stage.Spec.Targets == nil {
		return 0, 0, errors.New(
			"cannot resolve analysis run batch limits for a stage without targets",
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

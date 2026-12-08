package api

import (
	"errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
// twice. A name too long for a Kubernetes resource is shortened the same way,
// keeping the names of distinct Targets distinct.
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

// NewVerificationRollout builds a VerificationRollout that verifies the
// Stage's FreightCollection with the given ID on the Stage's Targets.
//
// targetCount is how many Targets the Stage governs. The VerificationRollout
// is paced by the Stage's own update strategy, the one its PromotionRollouts
// are paced by, and any percentage in it is resolved against that count. The
// numbers are fixed when the VerificationRollout is created, like the Targets
// they were resolved against, so its threshold and terminal state are
// computed against a fixed set.
//
// The result carries no owner references: a VerificationRollout is not a
// Kubernetes resource. Its Stage is recorded in its spec, and the store it is
// written to records its Project and its Targets.
//
// The Stage MUST be target-aware. Callers should gate on IsTargetAware.
func NewVerificationRollout(
	stage *kargoapi.Stage,
	freightCollectionID string,
	targetCount int,
) (*kargoapi.VerificationRollout, error) {
	if stage == nil {
		return nil, errors.New("cannot create verification rollout without a stage")
	}
	if stage.Spec.Targets == nil {
		return nil, errors.New("cannot create verification rollout for a stage without targets")
	}
	if freightCollectionID == "" {
		return nil, errors.New("cannot create verification rollout without a freight collection")
	}
	updateStrategy, err := calculateRolloutUpdateStrategy(
		stage.Spec.Targets.UpdateStrategy,
		targetCount,
	)
	if err != nil {
		return nil, err
	}
	return &kargoapi.VerificationRollout{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: stage.Namespace,
			Name:      GenerateVerificationRolloutName(stage.Name, freightCollectionID),
		},
		Spec: kargoapi.VerificationRolloutSpec{
			Stage:             stage.Name,
			FreightCollection: freightCollectionID,
			UpdateStrategy: kargoapi.VerificationRolloutUpdateStrategy{
				MaxConcurrent: updateStrategy.MaxConcurrent,
				MaxFailures:   updateStrategy.MaxFailures,
			},
		},
	}, nil
}

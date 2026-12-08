package verificationrolloutstore

import (
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

// ToAPI presents a stored VerificationRollout as the resource the API serves.
// The row's id is the UID and its last update, which every write advances,
// the resource version. The targets, if given, are the rows of ListTargets
// and become status.targets, in the order given. Without them status.targets
// is absent: a VerificationRollout may verify a great many Targets, so they
// are read and served only when asked for.
func ToAPI(
	row database.VerificationRolloutRow,
	targets []database.VerificationRolloutTargetRow,
) *kargoapi.VerificationRollout {
	// Who asked for the verification is served the way a Promotion says it,
	// so one reader serves both.
	var annotations map[string]string
	if row.CreatedBy != "" {
		annotations = map[string]string{kargoapi.AnnotationKeyCreateActor: row.CreatedBy}
	}
	var abortRequest *kargoapi.VerificationRolloutAbortRequest
	if row.AbortRequestedAt != nil {
		abortRequest = &kargoapi.VerificationRolloutAbortRequest{
			RequestedAt: metav1.NewTime(*row.AbortRequestedAt),
			RequestedBy: row.AbortRequestedBy,
		}
	}
	var targetStatuses []kargoapi.VerificationRolloutTargetStatus
	if len(targets) > 0 {
		targetStatuses = make([]kargoapi.VerificationRolloutTargetStatus, len(targets))
		for i, target := range targets {
			targetStatuses[i] = kargoapi.VerificationRolloutTargetStatus{
				Name:        target.TargetName,
				AnalysisRun: target.AnalysisRunName,
				Phase:       kargoapi.VerificationPhase(target.Phase),
				Message:     target.Message,
				StartedAt:   timeOrNil(target.StartedAt),
				FinishedAt:  timeOrNil(target.FinishedAt),
			}
		}
	}
	return &kargoapi.VerificationRollout{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         row.ProjectName,
			Name:              row.Name,
			UID:               types.UID(row.ID.String()),
			ResourceVersion:   resourceVersion(row.UpdatedAt),
			CreationTimestamp: metav1.NewTime(row.CreatedAt),
			Labels: map[string]string{
				kargoapi.LabelKeyStage:             row.StageName,
				kargoapi.LabelKeyFreightCollection: row.FreightCollectionID,
			},
			Annotations: annotations,
		},
		Spec: kargoapi.VerificationRolloutSpec{
			Stage:                        row.StageName,
			FreightCollection:            row.FreightCollectionID,
			Promotion:                    row.PromotionName,
			RolloutsControllerInstanceID: row.RolloutsControllerInstanceID,
			UpdateStrategy: kargoapi.VerificationRolloutUpdateStrategy{
				MaxConcurrent: row.MaxConcurrent,
				MaxFailures:   row.MaxFailures,
			},
		},
		Status: kargoapi.VerificationRolloutStatus{
			Phase:        kargoapi.VerificationPhase(row.StatusPhase),
			Message:      row.StatusMessage,
			Targets:      targetStatuses,
			StartedAt:    timeOrNil(row.StatusStartedAt),
			FinishedAt:   timeOrNil(row.StatusFinishedAt),
			AbortRequest: abortRequest,
		},
	}
}

// FromSpec takes what the database stores from a VerificationRollout's spec,
// under the given name. Which Targets it verifies is given to Create
// separately, by id.
func FromSpec(name string, spec kargoapi.VerificationRolloutSpec) database.VerificationRolloutRow {
	return database.VerificationRolloutRow{
		Name:                         name,
		StageName:                    spec.Stage,
		FreightCollectionID:          spec.FreightCollection,
		PromotionName:                spec.Promotion,
		RolloutsControllerInstanceID: spec.RolloutsControllerInstanceID,
		MaxConcurrent:                spec.UpdateStrategy.MaxConcurrent,
		MaxFailures:                  spec.UpdateStrategy.MaxFailures,
	}
}

// resourceVersion renders a row's last update as the resource version of
// the object the API serves: microseconds since the epoch, which the
// database keeps unique per row.
func resourceVersion(updatedAt time.Time) string {
	return strconv.FormatInt(updatedAt.UnixMicro(), 10)
}

func timeOrNil(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	mt := metav1.NewTime(*t)
	return &mt
}

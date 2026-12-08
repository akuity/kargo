package verificationrolloutstore

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

func TestToAPI(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	created := time.UnixMicro(1623053350000000)
	updated := time.UnixMicro(1623053350123456)
	started := created.Add(time.Second)
	finished := created.Add(time.Minute)
	requested := created.Add(30 * time.Second)
	row := database.VerificationRolloutRow{
		ID:                  id,
		ProjectName:         "demo",
		Name:                "prod.01A.abc1234",
		StageName:           "prod",
		FreightCollectionID: "abc1234def",
		CreatedAt:           created,
		UpdatedAt:           updated,
		StatusPhase:         "Pending",
	}

	testCases := []struct {
		name    string
		row     func() database.VerificationRolloutRow
		targets []database.VerificationRolloutTargetRow
		assert  func(*testing.T, *kargoapi.VerificationRollout)
	}{
		{
			name: "a row as created",
			row:  func() database.VerificationRolloutRow { return row },
			assert: func(t *testing.T, rollout *kargoapi.VerificationRollout) {
				require.Equal(
					t,
					&kargoapi.VerificationRollout{
						ObjectMeta: metav1.ObjectMeta{
							Namespace:         "demo",
							Name:              "prod.01A.abc1234",
							UID:               types.UID(id.String()),
							ResourceVersion:   "1623053350123456",
							CreationTimestamp: metav1.NewTime(created),
							Labels: map[string]string{
								kargoapi.LabelKeyStage:             "prod",
								kargoapi.LabelKeyFreightCollection: "abc1234def",
							},
						},
						Spec: kargoapi.VerificationRolloutSpec{
							Stage:             "prod",
							FreightCollection: "abc1234def",
						},
						Status: kargoapi.VerificationRolloutStatus{
							Phase: kargoapi.VerificationPhasePending,
						},
					},
					rollout,
				)
			},
		},
		{
			name: "everything a row can say",
			row: func() database.VerificationRolloutRow {
				full := row
				full.PromotionName = "prod.01A.def5678"
				full.RolloutsControllerInstanceID = "shard-a"
				full.MaxConcurrent = 2
				full.MaxFailures = 1
				full.CreatedBy = "controller"
				full.StatusPhase = "Aborted"
				full.StatusMessage = "Aborted by admin"
				full.StatusStartedAt = &started
				full.StatusFinishedAt = &finished
				full.AbortRequestedAt = &requested
				full.AbortRequestedBy = "admin"
				return full
			},
			assert: func(t *testing.T, rollout *kargoapi.VerificationRollout) {
				require.Equal(
					t,
					map[string]string{kargoapi.AnnotationKeyCreateActor: "controller"},
					rollout.Annotations,
				)
				require.Equal(
					t,
					kargoapi.VerificationRolloutSpec{
						Stage:                        "prod",
						FreightCollection:            "abc1234def",
						Promotion:                    "prod.01A.def5678",
						RolloutsControllerInstanceID: "shard-a",
						UpdateStrategy: kargoapi.VerificationRolloutUpdateStrategy{
							MaxConcurrent: 2,
							MaxFailures:   1,
						},
					},
					rollout.Spec,
				)
				require.Equal(
					t,
					kargoapi.VerificationRolloutStatus{
						Phase:      kargoapi.VerificationPhaseAborted,
						Message:    "Aborted by admin",
						StartedAt:  new(metav1.NewTime(started)),
						FinishedAt: new(metav1.NewTime(finished)),
						AbortRequest: &kargoapi.VerificationRolloutAbortRequest{
							RequestedAt: metav1.NewTime(requested),
							RequestedBy: "admin",
						},
					},
					rollout.Status,
				)
			},
		},
		{
			name: "Targets become status.targets, in the order given",
			row:  func() database.VerificationRolloutRow { return row },
			targets: []database.VerificationRolloutTargetRow{
				{
					VerificationRolloutID: id,
					TargetName:            "us-east",
					AnalysisRunName:       "prod.us-east." + id.String(),
					Phase:                 "Failed",
					Message:               "metric assessed Failed",
					StartedAt:             &started,
					FinishedAt:            &finished,
				},
				{VerificationRolloutID: id, TargetName: "us-west"},
			},
			assert: func(t *testing.T, rollout *kargoapi.VerificationRollout) {
				require.Equal(
					t,
					[]kargoapi.VerificationRolloutTargetStatus{
						{
							Name:        "us-east",
							AnalysisRun: "prod.us-east." + id.String(),
							Phase:       kargoapi.VerificationPhaseFailed,
							Message:     "metric assessed Failed",
							StartedAt:   new(metav1.NewTime(started)),
							FinishedAt:  new(metav1.NewTime(finished)),
						},
						{Name: "us-west"},
					},
					rollout.Status.Targets,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assert(t, ToAPI(testCase.row(), testCase.targets))
		})
	}
}

func TestFromSpec(t *testing.T) {
	t.Parallel()
	require.Equal(
		t,
		database.VerificationRolloutRow{
			Name:                         "prod.01A.abc1234",
			StageName:                    "prod",
			FreightCollectionID:          "abc1234def",
			PromotionName:                "prod.01A.def5678",
			RolloutsControllerInstanceID: "shard-a",
			MaxConcurrent:                2,
			MaxFailures:                  1,
		},
		FromSpec("prod.01A.abc1234", kargoapi.VerificationRolloutSpec{
			Stage:                        "prod",
			FreightCollection:            "abc1234def",
			Promotion:                    "prod.01A.def5678",
			RolloutsControllerInstanceID: "shard-a",
			UpdateStrategy: kargoapi.VerificationRolloutUpdateStrategy{
				MaxConcurrent: 2,
				MaxFailures:   1,
			},
		}),
	)
}

package freightstore

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

// execRecorder records the arguments of each Exec.
type execRecorder struct {
	database.DBTX
	args [][]any
}

func (r *execRecorder) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.args = append(r.args, args)
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestImportFreightStagesKeepsEveryRecord(t *testing.T) {
	t.Parallel()

	const stage = "dev"
	verifiedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	currentSince := verifiedAt.Add(time.Hour)
	approvedAt := verifiedAt.Add(2 * time.Hour)
	const soak = 30 * time.Minute

	verifiedIn := map[string]kargoapi.VerifiedStage{stage: {
		VerifiedAt:           &metav1.Time{Time: verifiedAt},
		LongestCompletedSoak: &metav1.Duration{Duration: soak},
	}}
	currentlyIn := map[string]kargoapi.CurrentStage{stage: {Since: &metav1.Time{Time: currentSince}}}
	approvedFor := map[string]kargoapi.ApprovedStage{stage: {ApprovedAt: &metav1.Time{Time: approvedAt}}}

	testCases := map[string]struct {
		status kargoapi.FreightStatus
		want   database.ImportFreightStageParams
	}{
		"verified and current": {
			status: kargoapi.FreightStatus{VerifiedIn: verifiedIn, CurrentlyIn: currentlyIn},
			want: database.ImportFreightStageParams{
				VerifiedAt: &verifiedAt, LongestSoak: soak, CurrentSince: &currentSince,
			},
		},
		"verified and approved": {
			status: kargoapi.FreightStatus{VerifiedIn: verifiedIn, ApprovedFor: approvedFor},
			want: database.ImportFreightStageParams{
				VerifiedAt: &verifiedAt, LongestSoak: soak, ApprovedAt: &approvedAt,
			},
		},
		"current and approved": {
			status: kargoapi.FreightStatus{CurrentlyIn: currentlyIn, ApprovedFor: approvedFor},
			want:   database.ImportFreightStageParams{CurrentSince: &currentSince, ApprovedAt: &approvedAt},
		},
		"verified, current and approved": {
			status: kargoapi.FreightStatus{
				VerifiedIn: verifiedIn, CurrentlyIn: currentlyIn, ApprovedFor: approvedFor,
			},
			want: database.ImportFreightStageParams{
				VerifiedAt: &verifiedAt, LongestSoak: soak, CurrentSince: &currentSince, ApprovedAt: &approvedAt,
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := &execRecorder{}
			migrator := &MigratingStore{db: database.New(rec)}
			require.NoError(t, migrator.importFreightStages(t.Context(), &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "fake-project", Name: "fake-freight"},
				Status:     tc.status,
			}))
			require.Equal(t, [][]any{{
				stage,
				tc.want.CurrentSince,
				tc.want.ApprovedAt,
				tc.want.VerifiedAt,
				tc.want.LongestSoak,
				"fake-project",
				"fake-freight",
			}}, rec.args)
		})
	}
}

package freight_db_migration_slow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestNormalizeIgnoringProd(t *testing.T) {
	soak := &metav1.Duration{Duration: time.Minute}
	testCases := []struct {
		name     string
		freight  kargoapi.Freight
		expected kargoapi.FreightStatus
	}{
		{
			name: "not in prod",
			freight: kargoapi.Freight{
				Status: kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{"test": {}},
					VerifiedIn:  map[string]kargoapi.VerifiedStage{"test": {LongestCompletedSoak: soak}},
				},
			},
			expected: kargoapi.FreightStatus{
				CurrentlyIn: map[string]kargoapi.CurrentStage{"test": {}},
				VerifiedIn:  map[string]kargoapi.VerifiedStage{"test": {LongestCompletedSoak: soak}},
			},
		},
		{
			name: "in prod and test",
			freight: kargoapi.Freight{
				Status: kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{"test": {}, "prod": {}},
					VerifiedIn: map[string]kargoapi.VerifiedStage{
						"test": {LongestCompletedSoak: soak},
						"prod": {LongestCompletedSoak: soak},
					},
				},
			},
			expected: kargoapi.FreightStatus{
				CurrentlyIn: map[string]kargoapi.CurrentStage{"test": {}},
				VerifiedIn: map[string]kargoapi.VerifiedStage{
					"test": {LongestCompletedSoak: soak},
					"prod": {},
				},
			},
		},
		{
			name: "only in prod",
			freight: kargoapi.Freight{
				Status: kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{"prod": {}},
				},
			},
			expected: kargoapi.FreightStatus{},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			original := testCase.freight.DeepCopy()
			normalized := normalizeIgnoringProd(testCase.freight)
			require.Equal(t, testCase.expected, normalized.Status)
			// The argument is not modified
			require.Equal(t, *original, testCase.freight)
		})
	}
}

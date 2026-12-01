package dbstorage

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
)

func TestMatchesListOptions(t *testing.T) {
	t.Parallel()
	now := &metav1.Time{}
	freight := &kargoapi.Freight{
		Status: kargoapi.FreightStatus{
			CurrentlyIn: map[string]kargoapi.CurrentStage{"dev": {Since: now}},
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"dev": {VerifiedAt: now},
				"qa":  {VerifiedAt: now},
			},
			ApprovedFor: map[string]kargoapi.ApprovedStage{"prod": {ApprovedAt: now}},
		},
	}
	testCases := []struct {
		name string
		opts freightclient.ListFreightFromOriginOptions
		want bool
	}{
		{
			name: "no options selects everything",
			want: true,
		},
		{
			name: "currently in another Stage",
			opts: freightclient.ListFreightFromOriginOptions{CurrentlyIn: "qa"},
			want: false,
		},
		{
			name: "currently in the Stage",
			opts: freightclient.ListFreightFromOriginOptions{CurrentlyIn: "dev"},
			want: true,
		},
		{
			name: "approved for the Stage",
			opts: freightclient.ListFreightFromOriginOptions{ApprovedFor: "prod"},
			want: true,
		},
		{
			name: "not approved for the Stage",
			opts: freightclient.ListFreightFromOriginOptions{ApprovedFor: "uat"},
			want: false,
		},
		{
			name: "approved but not currently in the Stage",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor: "prod",
				CurrentlyIn: "qa",
			},
			want: false,
		},
		{
			name: "verified in one of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{VerifiedIn: []string{"uat", "qa"}},
			want: true,
		},
		{
			name: "verified in none of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{VerifiedIn: []string{"uat"}},
			want: false,
		},
		{
			name: "verified in all of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"dev", "qa"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: true,
		},
		{
			name: "not verified in all of the Stages",
			opts: freightclient.ListFreightFromOriginOptions{
				VerifiedIn:           []string{"dev", "uat"},
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: false,
		},
		{
			name: "approval stands in for verification",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor: "prod",
				VerifiedIn:  []string{"uat"},
			},
			want: true,
		},
		{
			name: "all of no Stages selects everything",
			opts: freightclient.ListFreightFromOriginOptions{
				ApprovedFor:          "uat",
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
			},
			want: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.want, matchesListOptions(freight, &testCase.opts))
		})
	}
}

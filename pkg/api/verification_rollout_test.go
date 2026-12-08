package api

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func TestGenerateVerificationRolloutName(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                string
		stageName           string
		freightCollectionID string
		assertions          func(*testing.T, string)
	}{
		{
			name:                "empty Stage name",
			freightCollectionID: "abcdef1234567890",
			assertions: func(t *testing.T, name string) {
				require.Empty(t, name)
			},
		},
		{
			name:      "empty FreightCollection ID",
			stageName: "prod",
			assertions: func(t *testing.T, name string) {
				require.Empty(t, name)
			},
		},
		{
			name:                "Stage name and short FreightCollection hash",
			stageName:           "prod",
			freightCollectionID: "abcdef1234567890",
			assertions: func(t *testing.T, name string) {
				parts := strings.Split(name, ".")
				require.Len(t, parts, 3)
				require.Equal(t, "prod", parts[0])
				require.Equal(t, "abcdef1", parts[2])
				require.Empty(t, validation.IsDNS1123Subdomain(name))
			},
		},
		{
			name:                "over-long Stage name is truncated",
			stageName:           strings.Repeat("a", 300),
			freightCollectionID: "abcdef1234567890",
			assertions: func(t *testing.T, name string) {
				require.LessOrEqual(t, len(name), 253)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assertions(
				t,
				GenerateVerificationRolloutName(
					testCase.stageName,
					testCase.freightCollectionID,
				),
			)
		})
	}
}

func TestGenerateVerificationRolloutAnalysisRunName(t *testing.T) {
	t.Parallel()

	const rolloutID = "0B9F4A3E-6c1d-4a8e-9f2b-3c4d5e6f7a8b"

	testCases := []struct {
		name       string
		stageName  string
		targetName string
		rolloutID  string
		assertions func(*testing.T, string)
	}{
		{
			name:       "empty Stage name",
			targetName: "us-east",
			rolloutID:  rolloutID,
			assertions: func(t *testing.T, name string) {
				require.Empty(t, name)
			},
		},
		{
			name:      "empty Target name",
			stageName: "prod",
			rolloutID: rolloutID,
			assertions: func(t *testing.T, name string) {
				require.Empty(t, name)
			},
		},
		{
			name:       "empty VerificationRollout id",
			stageName:  "prod",
			targetName: "us-east",
			assertions: func(t *testing.T, name string) {
				require.Empty(t, name)
			},
		},
		{
			name:       "Stage, Target and VerificationRollout id, lowercased",
			stageName:  "prod",
			targetName: "us-east",
			rolloutID:  rolloutID,
			assertions: func(t *testing.T, name string) {
				require.Equal(t, "prod.us-east."+strings.ToLower(rolloutID), name)
			},
		},
		{
			name:       "the same inputs give the same name",
			stageName:  "prod",
			targetName: "us-east",
			rolloutID:  rolloutID,
			assertions: func(t *testing.T, name string) {
				require.Equal(
					t,
					GenerateVerificationRolloutAnalysisRunName("prod", "us-east", rolloutID),
					name,
				)
			},
		},
		{
			name:       "an over-long name is shortened to a valid one",
			stageName:  "prod",
			targetName: strings.Repeat("a", 300),
			rolloutID:  rolloutID,
			assertions: func(t *testing.T, name string) {
				require.LessOrEqual(t, len(name), 253)
				require.Empty(t, validation.IsDNS1123Subdomain(name))
				require.True(t, strings.HasSuffix(name, "."+strings.ToLower(rolloutID)))
				// Targets whose names differ only past the cut stay distinct.
				other := GenerateVerificationRolloutAnalysisRunName(
					"prod",
					strings.Repeat("a", 299)+"b",
					rolloutID,
				)
				require.NotEqual(t, other, name)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			testCase.assertions(
				t,
				GenerateVerificationRolloutAnalysisRunName(
					testCase.stageName,
					testCase.targetName,
					testCase.rolloutID,
				),
			)
		})
	}
}

func TestNewVerificationRollout(t *testing.T) {
	t.Parallel()

	const (
		project             = "fake-project"
		stageName           = "fake-stage"
		freightCollectionID = "abcdef1234567890"
	)

	newStage := func(strategy kargoapi.TargetUpdateStrategy) *kargoapi.Stage {
		return &kargoapi.Stage{
			ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: stageName},
			Spec: kargoapi.StageSpec{
				Targets: &kargoapi.StageTargets{
					Selectors:      []metav1.LabelSelector{{}},
					UpdateStrategy: strategy,
				},
			},
		}
	}

	testCases := []struct {
		name                string
		stage               *kargoapi.Stage
		freightCollectionID string
		targetCount         int
		assertions          func(*testing.T, *kargoapi.VerificationRollout, error)
	}{
		{
			name:                "no Stage",
			freightCollectionID: freightCollectionID,
			assertions: func(t *testing.T, _ *kargoapi.VerificationRollout, err error) {
				require.ErrorContains(t, err, "without a stage")
			},
		},
		{
			name: "a Stage that governs no Targets",
			stage: &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: stageName},
			},
			freightCollectionID: freightCollectionID,
			assertions: func(t *testing.T, _ *kargoapi.VerificationRollout, err error) {
				require.ErrorContains(t, err, "a stage without targets")
			},
		},
		{
			name:  "no FreightCollection",
			stage: newStage(kargoapi.TargetUpdateStrategy{}),
			assertions: func(t *testing.T, _ *kargoapi.VerificationRollout, err error) {
				require.ErrorContains(t, err, "without a freight collection")
			},
		},
		{
			name: "an update strategy that cannot be resolved",
			stage: newStage(kargoapi.TargetUpdateStrategy{
				MaxConcurrent: new(intstr.FromString("half")),
			}),
			freightCollectionID: freightCollectionID,
			targetCount:         4,
			assertions: func(t *testing.T, _ *kargoapi.VerificationRollout, err error) {
				require.Error(t, err)
			},
		},
		{
			name:                "no update strategy means no limit and no tolerated failures",
			stage:               newStage(kargoapi.TargetUpdateStrategy{}),
			freightCollectionID: freightCollectionID,
			targetCount:         4,
			assertions: func(t *testing.T, rollout *kargoapi.VerificationRollout, err error) {
				require.NoError(t, err)
				require.Equal(t, project, rollout.Namespace)
				require.True(t, strings.HasPrefix(rollout.Name, stageName+"."))
				require.True(t, strings.HasSuffix(rollout.Name, ".abcdef1"))
				require.Equal(
					t,
					kargoapi.VerificationRolloutSpec{
						Stage:             stageName,
						FreightCollection: freightCollectionID,
					},
					rollout.Spec,
				)
				require.Empty(t, rollout.Status)
			},
		},
		{
			name: "the Stage's update strategy is resolved against its Targets",
			stage: newStage(kargoapi.TargetUpdateStrategy{
				MaxConcurrent: new(intstr.FromString("50%")),
				MaxFailures:   new(intstr.FromInt32(1)),
			}),
			freightCollectionID: freightCollectionID,
			targetCount:         5,
			assertions: func(t *testing.T, rollout *kargoapi.VerificationRollout, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					kargoapi.VerificationRolloutUpdateStrategy{
						// 50% of 5 Targets, rounded up.
						MaxConcurrent: 3,
						MaxFailures:   1,
					},
					rollout.Spec.UpdateStrategy,
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			rollout, err := NewVerificationRollout(
				testCase.stage,
				testCase.freightCollectionID,
				testCase.targetCount,
			)
			testCase.assertions(t, rollout, err)
		})
	}
}

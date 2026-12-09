package v1alpha1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFreightAvailabilityStrategy_OrDefault(t *testing.T) {
	testCases := []struct {
		name     string
		strategy FreightAvailabilityStrategy
		expected FreightAvailabilityStrategy
	}{
		{
			name:     "unset",
			strategy: "",
			expected: FreightAvailabilityStrategyAll,
		},
		{
			name:     "All",
			strategy: FreightAvailabilityStrategyAll,
			expected: FreightAvailabilityStrategyAll,
		},
		{
			name:     "OneOf",
			strategy: FreightAvailabilityStrategyOneOf,
			expected: FreightAvailabilityStrategyOneOf,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, testCase.strategy.OrDefault())
		})
	}
}

func TestStage_IsFreightAvailable(t *testing.T) {
	const testNamespace = "fake-namespace"
	const testWarehouse = "fake-warehouse"
	const testStage = "fake-stage"
	const testFreight = "fake-freight"
	testStageMeta := metav1.ObjectMeta{
		Namespace: testNamespace,
		Name:      testStage,
	}
	testFreightMeta := metav1.ObjectMeta{
		Namespace: testNamespace,
		Name:      testFreight,
	}
	testOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: testWarehouse,
	}

	testCases := []struct {
		name     string
		stage    *Stage
		freight  *Freight
		expected bool
	}{
		{
			name:     "stage is nil",
			freight:  &Freight{ObjectMeta: testFreightMeta},
			expected: false,
		},
		{
			name:     "freight is nil",
			stage:    &Stage{ObjectMeta: testStageMeta},
			expected: false,
		},
		{
			name:  "stage and freight are in different namespaces",
			stage: &Stage{ObjectMeta: testStageMeta},
			freight: &Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "wrong-namespace"},
			},
			expected: false,
		},
		{
			name:  "freight is approved for stage but stage does not request freight from its origin",
			stage: &Stage{ObjectMeta: testStageMeta},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					ApprovedFor: map[string]ApprovedStage{
						testStage: {},
					},
				},
			},
			expected: false,
		},
		{
			name: "freight is approved for stage and stage requests freight from its origin",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages: []string{"upstream-stage"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					ApprovedFor: map[string]ApprovedStage{
						testStage: {},
					},
				},
			},
			expected: true,
		},
		{
			name: "stage accepts freight direct from origin",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Direct: true,
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
			},
			expected: true,
		},
		{
			name: "stage requests freight from neither origin nor upstream stages; availability strategy unset",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{Origin: testOrigin}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
			},
			expected: false,
		},
		{
			name: "stage requests freight from neither origin nor upstream stages; availability strategy all",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							AvailabilityStrategy: FreightAvailabilityStrategyAll,
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
			},
			expected: false,
		},
		{
			name: "freight is verified in an upstream; soak not required",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages: []string{"upstream-stage"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage": {},
					},
				},
			},
			expected: true,
		},
		{
			name: "freight is verified in an upstream stage with no longestCompletedSoak; soak required",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages:           []string{"upstream-stage"},
							RequiredSoakTime: &metav1.Duration{Duration: time.Hour},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage": {},
					},
				},
			},
			expected: false,
		},
		{
			name: "freight is verified in an upstream stage with longestCompletedSoak; soak required but not elapsed",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages:           []string{"upstream-stage"},
							RequiredSoakTime: &metav1.Duration{Duration: 2 * time.Hour},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage": {
							LongestCompletedSoak: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "freight is verified in an upstream stage with longestCompletedSoak; soak required and is elapsed",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages:           []string{"upstream-stage"},
							RequiredSoakTime: &metav1.Duration{Duration: time.Hour},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage": {
							LongestCompletedSoak: &metav1.Duration{Duration: time.Hour},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "availability strategy all + freight is verified and soaked in one upstream stage, but not all",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							AvailabilityStrategy: FreightAvailabilityStrategyAll,
							Stages:               []string{"upstream-stage-1", "upstream-stage-2"},
							RequiredSoakTime:     &metav1.Duration{Duration: time.Hour},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage-1": {
							LongestCompletedSoak: &metav1.Duration{Duration: 2 * time.Hour},
						},
					},
				},
			},
			expected: false,
		},
		{
			name: "availability strategy all + freight is verified and soaked in all upstream stages",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							AvailabilityStrategy: FreightAvailabilityStrategyAll,
							Stages:               []string{"upstream-stage-1", "upstream-stage-2"},
							RequiredSoakTime:     &metav1.Duration{Duration: time.Hour},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage-1": {
							LongestCompletedSoak: &metav1.Duration{Duration: 2 * time.Hour},
						},
						"upstream-stage-2": {
							LongestCompletedSoak: &metav1.Duration{Duration: 2 * time.Hour},
						},
					},
				},
			},
			expected: true,
		},
		{
			name: "availability strategy unset + freight is verified in one upstream stage, but not all",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages: []string{"upstream-stage-1", "upstream-stage-2"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{"upstream-stage-1": {}},
				},
			},
			expected: false,
		},
		{
			name: "availability strategy unset + freight is verified in all upstream stages",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages: []string{"upstream-stage-1", "upstream-stage-2"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage-1": {},
						"upstream-stage-2": {},
					},
				},
			},
			expected: true,
		},
		{
			name: "availability strategy one of + freight is verified in one upstream stage, but not all",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							AvailabilityStrategy: FreightAvailabilityStrategyOneOf,
							Stages:               []string{"upstream-stage-1", "upstream-stage-2"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin:     testOrigin,
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{"upstream-stage-1": {}},
				},
			},
			expected: true,
		},
		{
			name: "freight from origin not requested",
			stage: &Stage{
				ObjectMeta: testStageMeta,
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: testOrigin,
						Sources: FreightSources{
							Stages: []string{"upstream-stage"},
						},
					}},
				},
			},
			freight: &Freight{
				ObjectMeta: testFreightMeta,
				Origin: FreightOrigin{
					Kind: FreightOriginKindWarehouse,
					Name: "wrong-warehouse",
				},
				Status: FreightStatus{
					VerifiedIn: map[string]VerifiedStage{
						"upstream-stage": {},
					},
				},
			},
			expected: false,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.expected,
				testCase.stage.IsFreightAvailable(testCase.freight),
			)
		})
	}
}

func TestStage_VerifiesPerTarget(t *testing.T) {
	withTargets := func(verification *TargetVerificaitonSpec) *Stage {
		return &Stage{Spec: StageSpec{Targets: &StageTargets{Verification: verification}}}
	}
	testCases := []struct {
		name     string
		stage    *Stage
		expected bool
	}{
		{name: "nil Stage"},
		{name: "Stage that is not target-aware", stage: &Stage{}},
		{
			name:     "target-aware Stage that says nothing of verification",
			stage:    withTargets(nil),
			expected: true,
		},
		{
			name:     "target-aware Stage with no run mode",
			stage:    withTargets(&TargetVerificaitonSpec{}),
			expected: true,
		},
		{
			name: "target-aware Stage that verifies per Target",
			stage: withTargets(&TargetVerificaitonSpec{
				VerificationRunMode: VerificationRunModePerTarget,
			}),
			expected: true,
		},
		{
			name: "target-aware Stage that verifies per Stage",
			stage: withTargets(&TargetVerificaitonSpec{
				VerificationRunMode: VerificationRunModePerStage,
			}),
		},
		{
			name:  "target-aware Stage with a run mode nothing knows",
			stage: withTargets(&TargetVerificaitonSpec{VerificationRunMode: "PerCluster"}),
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, testCase.stage.VerifiesPerTarget())
		})
	}
}

func TestStage_PromotionInProgress(t *testing.T) {
	testCases := []struct {
		name     string
		stage    *Stage
		expected bool
	}{
		{
			name: "stage is nil",
		},
		{
			name:  "nothing current",
			stage: &Stage{},
		},
		{
			name: "only last references",
			stage: &Stage{
				Status: StageStatus{
					LastPromotion:        &PromotionReference{Name: "fake-promotion"},
					LastPromotionRollout: &PromotionRolloutReference{Name: "fake-rollout"},
				},
			},
		},
		{
			name: "current Promotion",
			stage: &Stage{
				Status: StageStatus{
					CurrentPromotion: &PromotionReference{Name: "fake-promotion"},
				},
			},
			expected: true,
		},
		{
			name: "current PromotionRollout that has started",
			stage: &Stage{
				Status: StageStatus{
					CurrentPromotionRollout: &PromotionRolloutReference{
						Name:  "fake-rollout",
						Phase: PromotionRolloutPhaseRunning,
					},
				},
			},
			expected: true,
		},
		{
			name: "current PromotionRollout that has yet to start",
			stage: &Stage{
				Status: StageStatus{
					CurrentPromotionRollout: &PromotionRolloutReference{
						Name:  "fake-rollout",
						Phase: PromotionRolloutPhasePending,
					},
				},
			},
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, testCase.stage.PromotionInProgress())
		})
	}
}

func TestStage_LastPromotionName(t *testing.T) {
	testCases := []struct {
		name     string
		stage    *Stage
		expected string
	}{
		{
			name: "stage is nil",
		},
		{
			name:  "nothing recorded",
			stage: &Stage{},
		},
		{
			name: "last Promotion",
			stage: &Stage{
				Status: StageStatus{
					LastPromotion:        &PromotionReference{Name: "fake-promotion"},
					LastPromotionRollout: &PromotionRolloutReference{Name: "fake-rollout"},
				},
			},
			expected: "fake-promotion",
		},
		{
			name: "last PromotionRollout",
			stage: &Stage{
				Status: StageStatus{
					LastPromotionRollout: &PromotionRolloutReference{Name: "fake-rollout"},
				},
			},
			expected: "fake-rollout",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, testCase.stage.LastPromotionName())
		})
	}
}

func TestStage_RequestsFreightFromOrigin(t *testing.T) {
	testOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "fake-warehouse",
	}

	testCases := []struct {
		name     string
		stage    *Stage
		origin   FreightOrigin
		expected bool
	}{
		{
			name:     "stage is nil",
			origin:   testOrigin,
			expected: false,
		},
		{
			name:     "stage requests no freight",
			stage:    &Stage{},
			origin:   testOrigin,
			expected: false,
		},
		{
			name: "no request names the origin",
			stage: &Stage{
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{{
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "other-warehouse",
						},
					}},
				},
			},
			origin:   testOrigin,
			expected: false,
		},
		{
			name: "a request names the origin",
			stage: &Stage{
				Spec: StageSpec{
					RequestedFreight: []FreightRequest{
						{
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "other-warehouse",
							},
						},
						{Origin: testOrigin},
					},
				},
			},
			origin:   testOrigin,
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(
				t,
				testCase.expected,
				testCase.stage.RequestsFreightFromOrigin(testCase.origin),
			)
		})
	}
}

func TestVerificationInfo_HasAnalysisRun(t *testing.T) {
	testCases := []struct {
		name           string
		info           *VerificationInfo
		expectedResult bool
	}{
		{
			name:           "VerificationInfo is nil",
			info:           nil,
			expectedResult: false,
		},
		{
			name:           "AnalysisRun is nil",
			info:           &VerificationInfo{},
			expectedResult: false,
		},
		{
			name: "AnalysisRun is not nil",
			info: &VerificationInfo{
				AnalysisRun: &AnalysisRunReference{},
			},
			expectedResult: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.info.HasAnalysisRun())
		})
	}
}

func TestFreightCollectionIncludes(t *testing.T) {
	const testFreight = "test-freight"
	testCases := []struct {
		name       string
		collection *FreightCollection
		expected   bool
	}{
		{
			name:       "collection is nil",
			collection: nil,
			expected:   false,
		},
		{
			name:       "collection.Freight is nil",
			collection: &FreightCollection{},
			expected:   false,
		},
		{
			name: "collection does not include Freight",
			collection: &FreightCollection{
				Freight: map[string]FreightReference{
					"fake-warehouse":         {Name: "wrong-freight"},
					"another-fake-warehouse": {Name: "another-wrong-freight"},
				},
			},
			expected: false,
		},
		{
			name: "collection includes Freight",
			collection: &FreightCollection{
				Freight: map[string]FreightReference{
					"fake-warehouse": {Name: testFreight},
				},
			},
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expected, testCase.collection.Includes(testFreight))
		})
	}
}

func TestFreightCollectionUpdateOrPush(t *testing.T) {
	fooOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "foo",
	}
	barOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "bar",
	}
	bazOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "baz",
	}
	testCases := []struct {
		name            string
		freight         map[string]FreightReference
		newFreight      []FreightReference
		expectedFreight map[string]FreightReference
	}{
		{
			name:    "initial list is nil",
			freight: nil,
			newFreight: []FreightReference{
				{Origin: fooOrigin},
				{Origin: bazOrigin},
			},
			expectedFreight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
				bazOrigin.String(): {Origin: bazOrigin},
			},
		},
		{
			name: "update existing FreightReference from same Warehouse",
			freight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
				barOrigin.String(): {Origin: barOrigin},
			},
			newFreight: []FreightReference{
				{Origin: fooOrigin},
				{Origin: barOrigin, Name: "update"},
			},
			expectedFreight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
				barOrigin.String(): {Origin: barOrigin, Name: "update"},
			},
		},
		{
			name: "append new FreightReference",
			freight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
			},
			newFreight: []FreightReference{
				{Origin: barOrigin},
				{Origin: bazOrigin},
			},
			expectedFreight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
				barOrigin.String(): {Origin: barOrigin},
				bazOrigin.String(): {Origin: bazOrigin},
			},
		},
		{
			name: "update existing FreightReference and append new FreightReference",
			freight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin},
				barOrigin.String(): {Origin: barOrigin},
			},
			newFreight: []FreightReference{
				{Origin: fooOrigin, Name: "update"},
				{Origin: bazOrigin},
			},
			expectedFreight: map[string]FreightReference{
				fooOrigin.String(): {Origin: fooOrigin, Name: "update"},
				barOrigin.String(): {Origin: barOrigin},
				bazOrigin.String(): {Origin: bazOrigin},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			entry := &FreightCollection{Freight: testCase.freight}
			entry.UpdateOrPush(testCase.newFreight...)
			require.Equal(t, testCase.expectedFreight, entry.Freight)
		})
	}
}

func TestFreightCollectionReferences(t *testing.T) {
	fooOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "foo",
	}
	barOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "bar",
	}
	bazOrigin := FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "baz",
	}

	testCases := []struct {
		name           string
		freight        FreightCollection
		expectedResult []FreightReference
	}{
		{
			name: "freight is nil",
			freight: FreightCollection{
				Freight: nil,
			},
			expectedResult: nil,
		},
		{
			name: "freight is empty",
			freight: FreightCollection{
				Freight: map[string]FreightReference{},
			},
		},
		{
			name: "freight has one element",
			freight: FreightCollection{
				Freight: map[string]FreightReference{
					fooOrigin.String(): {Origin: fooOrigin},
				},
			},
			expectedResult: []FreightReference{{Origin: fooOrigin}},
		},
		{
			name: "freight has multiple elements",
			freight: FreightCollection{
				Freight: map[string]FreightReference{
					fooOrigin.String(): {Origin: fooOrigin},
					barOrigin.String(): {Origin: barOrigin},
					bazOrigin.String(): {Origin: bazOrigin},
				},
			},
			expectedResult: []FreightReference{
				{Origin: barOrigin},
				{Origin: bazOrigin},
				{Origin: fooOrigin},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Run the test multiple times to ensure the result is consistent.
			for i := 0; i < 100; i++ {
				require.Equal(t, testCase.expectedResult, testCase.freight.References())
			}
		})
	}
}

func TestFreightHistoryCurrent(t *testing.T) {
	testCases := []struct {
		name           string
		history        FreightHistory
		expectedResult *FreightCollection
	}{
		{
			name:           "history is nil",
			history:        nil,
			expectedResult: nil,
		},
		{
			name:           "history is empty",
			history:        FreightHistory{},
			expectedResult: nil,
		},
		{
			name: "history has one element",
			history: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
			},
			expectedResult: &FreightCollection{
				Freight: map[string]FreightReference{
					"foo": {
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "foo",
						},
					},
				},
			},
		},
		{
			name: "history has multiple elements",
			history: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"baz": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "baz",
							},
						},
					},
				},
				{
					Freight: map[string]FreightReference{
						"bar": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "bar",
							},
						},
					},
				},
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
			},
			expectedResult: &FreightCollection{
				Freight: map[string]FreightReference{
					"baz": {
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "baz",
						},
					},
				},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.history.Current())
		})
	}
}

func TestFreightHistoryRecord(t *testing.T) {
	testCases := []struct {
		name            string
		history         FreightHistory
		newEntry        FreightCollection
		expectedHistory FreightHistory
	}{
		{
			name:    "initial history is nil",
			history: nil,
			newEntry: FreightCollection{
				Freight: map[string]FreightReference{
					"foo": {
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "foo",
						},
					},
				},
			},
			expectedHistory: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
			},
		},
		{
			name: "initial history is not nil",
			history: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
			},
			newEntry: FreightCollection{
				Freight: map[string]FreightReference{
					"bar": {
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "bar",
						},
					},
				},
			},
			expectedHistory: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"bar": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "bar",
							},
						},
					},
				},
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
			},
		},
		{
			name: "initial history is full",
			history: FreightHistory{
				{}, {}, {}, {}, {}, {}, {}, {}, {}, {},
			},
			newEntry: FreightCollection{
				Freight: map[string]FreightReference{
					"foo": {
						Origin: FreightOrigin{
							Kind: FreightOriginKindWarehouse,
							Name: "foo",
						},
					},
				},
			},
			expectedHistory: FreightHistory{
				{
					Freight: map[string]FreightReference{
						"foo": {
							Origin: FreightOrigin{
								Kind: FreightOriginKindWarehouse,
								Name: "foo",
							},
						},
					},
				},
				{}, {}, {}, {}, {}, {}, {}, {}, {},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.history.Record(testCase.newEntry.DeepCopy())
			require.Equal(t, testCase.expectedHistory, testCase.history)
		})
	}
}

func TestVerificationInfoStack_Current(t *testing.T) {
	testCases := []struct {
		name           string
		stack          VerificationInfoStack
		expectedResult *VerificationInfo
	}{
		{
			name:           "stack is nil",
			stack:          nil,
			expectedResult: nil,
		},
		{
			name:           "stack is empty",
			stack:          VerificationInfoStack{},
			expectedResult: nil,
		},
		{
			name: "stack has one element",
			stack: VerificationInfoStack{
				{ID: "foo"},
			},
			expectedResult: &VerificationInfo{ID: "foo"},
		},
		{
			name: "stack has multiple elements",
			stack: VerificationInfoStack{
				{ID: "foo"},
				{ID: "bar"},
				{ID: "baz"},
			},
			expectedResult: &VerificationInfo{ID: "foo"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.stack.Current())
		})
	}
}

func TestVerificationInfoStack_UpdateOrPush(t *testing.T) {
	testCases := []struct {
		name          string
		stack         VerificationInfoStack
		newInfo       []VerificationInfo
		expectedStack VerificationInfoStack
	}{
		{
			name:          "initial stack is nil",
			stack:         nil,
			newInfo:       []VerificationInfo{{ID: "foo"}, {ID: "bar"}},
			expectedStack: VerificationInfoStack{{ID: "foo"}, {ID: "bar"}},
		},
		{
			name:          "initial stack is not nil",
			stack:         VerificationInfoStack{{ID: "foo"}},
			newInfo:       []VerificationInfo{{ID: "bar"}, {ID: "baz"}},
			expectedStack: VerificationInfoStack{{ID: "bar"}, {ID: "baz"}, {ID: "foo"}},
		},
		{
			name:    "initial stack has matching IDs",
			stack:   VerificationInfoStack{{ID: "foo"}, {ID: "bar"}},
			newInfo: []VerificationInfo{{ID: "bar", Phase: VerificationPhaseFailed}, {ID: "baz"}, {ID: "zab"}},
			expectedStack: VerificationInfoStack{
				{ID: "baz"},
				{ID: "zab"},
				{ID: "foo"},
				{ID: "bar", Phase: VerificationPhaseFailed},
			},
		},
		{
			name: "initial stack is full",
			stack: VerificationInfoStack{
				{}, {}, {}, {}, {}, {}, {}, {}, {}, {},
			},
			newInfo: []VerificationInfo{{ID: "foo"}},
			expectedStack: VerificationInfoStack{
				{ID: "foo"}, {}, {}, {}, {}, {}, {}, {}, {}, {},
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.stack.UpdateOrPush(testCase.newInfo...)
			require.Equal(t, testCase.expectedStack, testCase.stack)
		})
	}
}

func TestImageDeepEquals(t *testing.T) {
	testCases := []struct {
		name           string
		a              *Image
		b              *Image
		expectedResult bool
	}{
		{
			name:           "a and b both nil",
			expectedResult: true,
		},
		{
			name:           "only a is nil",
			b:              &Image{},
			expectedResult: false,
		},
		{
			name:           "only b is nil",
			a:              &Image{},
			expectedResult: false,
		},
		{
			name: "repo URLs differ",
			a: &Image{
				RepoURL: "foo",
			},
			b: &Image{
				RepoURL: "bar",
			},
			expectedResult: false,
		},
		{
			name: "image tags differ",
			a: &Image{
				RepoURL: "fake-url",
				Tag:     "foo",
			},
			b: &Image{
				RepoURL: "fake-url",
				Tag:     "bar",
			},
			expectedResult: false,
		},
		{
			name: "image digests differ",
			a: &Image{
				RepoURL: "fake-url",
				Digest:  "foo",
			},
			b: &Image{
				RepoURL: "fake-url",
				Digest:  "bar",
			},
			expectedResult: false,
		},
		{
			name: "perfect match",
			a: &Image{
				RepoURL: "fake-url",
				Tag:     "fake-tag",
				Digest:  "fake-digest",
			},
			b: &Image{
				RepoURL: "fake-url",
				Tag:     "fake-tag",
				Digest:  "fake-digest",
			},
			expectedResult: true,
		},
		{
			name: "subscription names differ",
			a: &Image{
				RepoURL:          "fake-url",
				Tag:              "fake-tag",
				SubscriptionName: "sub-a",
			},
			b: &Image{
				RepoURL:          "fake-url",
				Tag:              "fake-tag",
				SubscriptionName: "sub-b",
			},
			expectedResult: false,
		},
		{
			name: "perfect match with subscription name",
			a: &Image{
				RepoURL:          "fake-url",
				Tag:              "fake-tag",
				SubscriptionName: "img-sub",
			},
			b: &Image{
				RepoURL:          "fake-url",
				Tag:              "fake-tag",
				SubscriptionName: "img-sub",
			},
			expectedResult: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.a.DeepEquals(testCase.b))
			require.Equal(t, testCase.expectedResult, testCase.b.DeepEquals(testCase.a))
		})
	}
}

func TestChartDeepEquals(t *testing.T) {
	testCases := []struct {
		name           string
		a              *Chart
		b              *Chart
		expectedResult bool
	}{
		{
			name:           "a and b both nil",
			expectedResult: true,
		},
		{
			name:           "only a is nil",
			b:              &Chart{},
			expectedResult: false,
		},
		{
			name:           "only b is nil",
			a:              &Chart{},
			expectedResult: false,
		},
		{
			name: "repo URLs differ",
			a: &Chart{
				RepoURL: "foo",
			},
			b: &Chart{
				RepoURL: "bar",
			},
			expectedResult: false,
		},
		{
			name: "chart names differ",
			a: &Chart{
				RepoURL: "fake-url",
				Name:    "foo",
			},
			b: &Chart{
				RepoURL: "fake-url",
				Name:    "bar",
			},
			expectedResult: false,
		},
		{
			name: "chart versions differ",
			a: &Chart{
				RepoURL: "fake-url",
				Name:    "fake-name",
				Version: "v1.0.0",
			},
			b: &Chart{
				RepoURL: "fake-url",
				Name:    "fake-name",
				Version: "v2.0.0",
			},
			expectedResult: false,
		},
		{
			name: "perfect match",
			a: &Chart{
				RepoURL: "fake-url",
				Name:    "fake-name",
				Version: "v1.0.0",
			},
			b: &Chart{
				RepoURL: "fake-url",
				Name:    "fake-name",
				Version: "v1.0.0",
			},
			expectedResult: true,
		},
		{
			name: "subscription names differ",
			a: &Chart{
				RepoURL:          "fake-url",
				Name:             "fake-name",
				Version:          "v1.0.0",
				SubscriptionName: "sub-a",
			},
			b: &Chart{
				RepoURL:          "fake-url",
				Name:             "fake-name",
				Version:          "v1.0.0",
				SubscriptionName: "sub-b",
			},
			expectedResult: false,
		},
		{
			name: "perfect match with subscription name",
			a: &Chart{
				RepoURL:          "fake-url",
				Name:             "fake-name",
				Version:          "v1.0.0",
				SubscriptionName: "chart-sub",
			},
			b: &Chart{
				RepoURL:          "fake-url",
				Name:             "fake-name",
				Version:          "v1.0.0",
				SubscriptionName: "chart-sub",
			},
			expectedResult: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.expectedResult, testCase.a.DeepEquals(testCase.b))
			require.Equal(t, testCase.expectedResult, testCase.b.DeepEquals(testCase.a))
		})
	}
}

func TestFreightOrigin_String(t *testing.T) {
	origin := &FreightOrigin{
		Kind: FreightOriginKindWarehouse,
		Name: "fake-warehouse",
	}

	require.Equal(t, "Warehouse/fake-warehouse", origin.String())
	require.Empty(t, (*FreightOrigin)(nil).String())
}

func TestParseFreightOrigin(t *testing.T) {
	testCases := []struct {
		name           string
		str            string
		expectedOrigin FreightOrigin
		expectErr      bool
	}{
		{
			name: "valid warehouse origin",
			str:  "Warehouse/fake-warehouse",
			expectedOrigin: FreightOrigin{
				Kind: FreightOriginKindWarehouse,
				Name: "fake-warehouse",
			},
		},
		{
			name:      "missing slash",
			str:       "Warehouse",
			expectErr: true,
		},
		{
			name:      "missing kind",
			str:       "/fake-warehouse",
			expectErr: true,
		},
		{
			name:      "missing name",
			str:       "Warehouse/",
			expectErr: true,
		},
		{
			name:      "too many parts",
			str:       "Warehouse/fake-warehouse/extra",
			expectErr: true,
		},
		{
			name:      "unknown kind",
			str:       "Stage/fake-stage",
			expectErr: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			origin, err := ParseFreightOrigin(testCase.str)
			if testCase.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, testCase.expectedOrigin, origin)
		})
	}
}

func TestStageStatus_UpsertMetadata(t *testing.T) {
	testCases := []struct {
		name         string
		initialState map[string]apiextensionsv1.JSON
		key          string
		data         any
		expectError  bool
		expectedJSON string
	}{
		{
			name:         "upsert string into empty metadata",
			key:          "test-key",
			data:         "test-string",
			expectedJSON: `"test-string"`,
		},
		{
			name:         "upsert int into empty metadata",
			key:          "test-key",
			data:         42,
			expectedJSON: `42`,
		},
		{
			name:         "upsert bool into empty metadata",
			key:          "test-key",
			data:         true,
			expectedJSON: `true`,
		},
		{
			name:         "upsert slice into empty metadata",
			key:          "test-key",
			data:         []int{1, 2, 3},
			expectedJSON: `[1,2,3]`,
		},
		{
			name: "upsert complex struct into empty metadata",
			key:  "test-key",
			data: struct {
				Name   string   `json:"name"`
				Age    int      `json:"age"`
				Active bool     `json:"active"`
				Tags   []string `json:"tags"`
			}{
				Name:   "test-user",
				Age:    30,
				Active: true,
				Tags:   []string{"admin", "dev"},
			},
			expectedJSON: `{"name":"test-user","age":30,"active":true,"tags":["admin","dev"]}`,
		},
		{
			name: "update existing metadata",
			initialState: map[string]apiextensionsv1.JSON{
				"test-key": {Raw: []byte(`"old-value"`)},
			},
			key:          "test-key",
			data:         "new-value",
			expectedJSON: `"new-value"`,
		},
		{
			name:        "empty key",
			key:         "",
			data:        "value",
			expectError: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			status := StageStatus{
				Metadata: tc.initialState,
			}

			err := status.UpsertMetadata(tc.key, tc.data)

			if tc.expectError {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, status.Metadata)
			require.Contains(t, status.Metadata, tc.key)
			if tc.expectedJSON != "" {
				require.JSONEq(t, tc.expectedJSON, string(status.Metadata[tc.key].Raw))
			}
		})
	}
}

func TestStageStatus_GetMetadata(t *testing.T) {
	status := StageStatus{
		Metadata: map[string]apiextensionsv1.JSON{
			"string-key": {Raw: []byte(`"test-value"`)},
			"int-key":    {Raw: []byte(`42`)},
			"bool-key":   {Raw: []byte(`true`)},
			"slice-key":  {Raw: []byte(`[1,2,3]`)},
			"struct-key": {Raw: []byte(`{"name":"test-user","age":30,"active":true}`)},
		},
	}

	t.Run("get string value", func(t *testing.T) {
		var value string
		found, err := status.GetMetadata("string-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-value", value)
	})

	t.Run("get int value", func(t *testing.T) {
		var value int
		found, err := status.GetMetadata("int-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, 42, value)
	})

	t.Run("get bool value", func(t *testing.T) {
		var value bool
		found, err := status.GetMetadata("bool-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, true, value)
	})

	t.Run("get slice value", func(t *testing.T) {
		var value []int
		found, err := status.GetMetadata("slice-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, []int{1, 2, 3}, value)
	})

	t.Run("get struct value", func(t *testing.T) {
		var value struct {
			Name   string `json:"name"`
			Age    int    `json:"age"`
			Active bool   `json:"active"`
		}
		found, err := status.GetMetadata("struct-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-user", value.Name)
		require.Equal(t, 30, value.Age)
		require.Equal(t, true, value.Active)
	})

	t.Run("get any value -- string", func(t *testing.T) {
		var value any
		found, err := status.GetMetadata("string-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test-value", value)
	})

	t.Run("get any value -- map", func(t *testing.T) {
		var value any
		found, err := status.GetMetadata("struct-key", &value)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(
			t,
			map[string]any{
				"name":   "test-user",
				"age":    float64(30),
				"active": true,
			},
			value,
		)
	})

	t.Run("key not found", func(t *testing.T) {
		var value string
		found, err := status.GetMetadata("nonexistent-key", &value)
		require.NoError(t, err)
		require.False(t, found)
	})

	t.Run("nil target", func(t *testing.T) {
		found, err := status.GetMetadata("string-key", nil)
		require.Error(t, err)
		require.False(t, found)
	})

	t.Run("wrong target type", func(t *testing.T) {
		var value int
		found, err := status.GetMetadata("string-key", &value)
		require.Error(t, err)
		require.False(t, found)
	})
}

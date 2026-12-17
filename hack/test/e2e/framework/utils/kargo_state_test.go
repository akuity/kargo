package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

func readyCondition(status metav1.ConditionStatus) metav1.Condition {
	return metav1.Condition{
		Type:    kargoapi.ConditionTypeReady,
		Status:  status,
		Reason:  "Reason",
		Message: "message",
	}
}

func TestWarehouseProblems(t *testing.T) {
	testCases := []struct {
		name      string
		warehouse kargoapi.Warehouse
		expected  []string
	}{
		{
			name: "ready",
			warehouse: kargoapi.Warehouse{
				ObjectMeta: metav1.ObjectMeta{Name: "w", Generation: 2},
				Status: kargoapi.WarehouseStatus{
					ObservedGeneration: 2,
					Conditions:         []metav1.Condition{readyCondition(metav1.ConditionTrue)},
				},
			},
		},
		{
			name: "generation not observed",
			warehouse: kargoapi.Warehouse{
				ObjectMeta: metav1.ObjectMeta{Name: "w", Generation: 2},
				Status: kargoapi.WarehouseStatus{
					ObservedGeneration: 1,
					Conditions:         []metav1.Condition{readyCondition(metav1.ConditionTrue)},
				},
			},
			expected: []string{`Warehouse "w": observed generation 1, current 2`},
		},
		{
			name: "no conditions",
			warehouse: kargoapi.Warehouse{
				ObjectMeta: metav1.ObjectMeta{Name: "w"},
			},
			expected: []string{`Warehouse "w": no Ready condition`},
		},
		{
			name: "not ready and stalled",
			warehouse: kargoapi.Warehouse{
				ObjectMeta: metav1.ObjectMeta{Name: "w"},
				Status: kargoapi.WarehouseStatus{
					Conditions: []metav1.Condition{
						readyCondition(metav1.ConditionFalse),
						{
							Type:   kargoapi.ConditionTypeStalled,
							Status: metav1.ConditionTrue,
							Reason: "Error",
						},
						{
							Type:   kargoapi.ConditionTypeReconciling,
							Status: metav1.ConditionFalse,
							Reason: "Done",
						},
					},
				},
			},
			expected: []string{
				`Warehouse "w": Ready=False (Reason): message`,
				`Warehouse "w": Stalled=True (Error)`,
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, warehouseProblems(&testCase.warehouse))
		})
	}
}

func TestStageProblems(t *testing.T) {
	testCases := []struct {
		name     string
		stage    kargoapi.Stage
		expected []string
	}{
		{
			name: "ready",
			stage: kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{Name: "s"},
				Status: kargoapi.StageStatus{
					Conditions: []metav1.Condition{readyCondition(metav1.ConditionTrue)},
				},
			},
		},
		{
			name: "promoting",
			stage: kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{Name: "s"},
				Status: kargoapi.StageStatus{
					Conditions: []metav1.Condition{
						readyCondition(metav1.ConditionFalse),
						{
							Type:   kargoapi.ConditionTypePromoting,
							Status: metav1.ConditionTrue,
							Reason: "ActivePromotion",
						},
						{
							Type:   kargoapi.ConditionTypeReconciling,
							Status: metav1.ConditionTrue,
							Reason: "Promoting",
						},
					},
					CurrentPromotion: &kargoapi.PromotionReference{Name: "p"},
				},
			},
			expected: []string{
				`Stage "s": Ready=False (Reason): message`,
				`Stage "s": Reconciling=True (Promoting)`,
				`Stage "s": running Promotion "p"`,
				`Stage "s": Promoting=True (ActivePromotion)`,
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, stageProblems(&testCase.stage))
		})
	}
}

func TestPromotionProblem(t *testing.T) {
	testCases := []struct {
		name      string
		promotion kargoapi.Promotion
		expected  string
	}{
		{
			name: "succeeded",
			promotion: kargoapi.Promotion{
				Status: kargoapi.PromotionStatus{Phase: kargoapi.PromotionPhaseSucceeded},
			},
		},
		{
			name: "not started",
			promotion: kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Spec:       kargoapi.PromotionSpec{Stage: "s", Freight: "f"},
			},
			expected: `Promotion "p" of Freight "f" to Stage "s": phase <none>`,
		},
		{
			name: "failed",
			promotion: kargoapi.Promotion{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Spec:       kargoapi.PromotionSpec{Stage: "s", Freight: "f"},
				Status: kargoapi.PromotionStatus{
					Phase:   kargoapi.PromotionPhaseFailed,
					Message: "step failed",
				},
			},
			expected: `Promotion "p" of Freight "f" to Stage "s": phase Failed: step failed`,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, promotionProblem(&testCase.promotion))
		})
	}
}

func TestProjectProblems(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&kargoapi.Warehouse{
			ObjectMeta: metav1.ObjectMeta{Namespace: "project", Name: "w"},
			Status: kargoapi.WarehouseStatus{
				Conditions: []metav1.Condition{readyCondition(metav1.ConditionTrue)},
			},
		},
		&kargoapi.Stage{
			ObjectMeta: metav1.ObjectMeta{Namespace: "project", Name: "s"},
		},
		&kargoapi.Promotion{
			ObjectMeta: metav1.ObjectMeta{Namespace: "project", Name: "p"},
			Status:     kargoapi.PromotionStatus{Phase: kargoapi.PromotionPhaseRunning},
		},
		// Other projects are not checked
		&kargoapi.Stage{
			ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "s"},
		},
	).Build()

	problems, err := projectProblems(t.Context(), c, "project")
	require.NoError(t, err)
	require.Equal(
		t,
		[]string{
			`Stage "s": no Ready condition`,
			`Promotion "p" of Freight "" to Stage "": phase Running`,
		},
		problems,
	)
}

func TestWaitFor(t *testing.T) {
	calls := 0
	require.True(t, waitFor(func() bool {
		calls++
		return calls == 2
	}, time.Second, time.Millisecond))
	require.Equal(t, 2, calls)

	calls = 0
	require.False(t, waitFor(func() bool {
		calls++
		return false
	}, 0, time.Millisecond))
	require.Equal(t, 1, calls)
}

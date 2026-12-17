package utils

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/conditions"
)

// RequireProjectsSettled waits for the Warehouses, Stages and Promotions of
// the projects to settle in a good state, failing with what is wrong with
// them after the timeout. It only observes them, without triggering any
// reconciliation, e.g. to check that the state left by an upgrade is healthy:
//   - Warehouses and Stages have their current generation observed, are Ready
//     and are neither reconciling nor stalled,
//   - Stages are not promoting,
//   - Promotions have all succeeded.
func RequireProjectsSettled(timeout time.Duration, projects ...string) features.Func {
	return func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
		c, err := NewKargoK8sClient(cfg)
		require.NoError(t, err)
		for _, project := range projects {
			var problems []string
			settled := func() bool {
				problems, err = projectProblems(ctx, c, project)
				if err != nil {
					t.Logf("error checking project %q: %v", project, err)
					return false
				}
				return len(problems) == 0
			}
			// Evaluated once more after the timeout, to report the problems
			if !waitFor(settled, timeout, 5*time.Second) {
				require.NoError(t, err)
				require.Empty(t, problems, "project %q did not settle", project)
			}
		}
		return ctx
	}
}

// waitFor polls condition until it is true or the timeout passes, and returns
// its last result.
func waitFor(condition func() bool, timeout, interval time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(interval)
	}
}

// projectProblems returns what is wrong with the Warehouses, Stages and
// Promotions of the project.
func projectProblems(ctx context.Context, c client.Client, project string) ([]string, error) {
	var problems []string

	warehouses := &kargoapi.WarehouseList{}
	if err := c.List(ctx, warehouses, client.InNamespace(project)); err != nil {
		return nil, fmt.Errorf("error listing Warehouses: %w", err)
	}
	for _, warehouse := range warehouses.Items {
		problems = append(problems, warehouseProblems(&warehouse)...)
	}

	stages := &kargoapi.StageList{}
	if err := c.List(ctx, stages, client.InNamespace(project)); err != nil {
		return nil, fmt.Errorf("error listing Stages: %w", err)
	}
	for _, stage := range stages.Items {
		problems = append(problems, stageProblems(&stage)...)
	}

	promotions := &kargoapi.PromotionList{}
	if err := c.List(ctx, promotions, client.InNamespace(project)); err != nil {
		return nil, fmt.Errorf("error listing Promotions: %w", err)
	}
	for _, promotion := range promotions.Items {
		if problem := promotionProblem(&promotion); problem != "" {
			problems = append(problems, problem)
		}
	}
	return problems, nil
}

// reconciledProblems returns what shows that the object is not reconciled
// into a good state: its generation not observed yet, a Ready condition other
// than True or a Reconciling or Stalled condition. status holds the
// conditions of the object.
func reconciledProblems(
	kind string,
	obj client.Object,
	observedGeneration int64,
	status conditions.Getter,
) []string {
	name := fmt.Sprintf("%s %q", kind, obj.GetName())
	var problems []string
	if observedGeneration != obj.GetGeneration() {
		problems = append(problems, fmt.Sprintf(
			"%s: observed generation %d, current %d",
			name, observedGeneration, obj.GetGeneration(),
		))
	}
	ready := conditions.Get(status, kargoapi.ConditionTypeReady)
	if ready == nil {
		problems = append(problems, name+": no Ready condition")
	} else if ready.Status != metav1.ConditionTrue {
		problems = append(problems, fmt.Sprintf("%s: %s", name, describeCondition(ready)))
	}
	for _, conditionType := range []string{
		kargoapi.ConditionTypeReconciling,
		kargoapi.ConditionTypeStalled,
	} {
		if condition := conditions.Get(status, conditionType); condition != nil &&
			condition.Status == metav1.ConditionTrue {
			problems = append(problems, fmt.Sprintf("%s: %s", name, describeCondition(condition)))
		}
	}
	return problems
}

func warehouseProblems(warehouse *kargoapi.Warehouse) []string {
	return reconciledProblems(
		"Warehouse",
		warehouse,
		warehouse.Status.ObservedGeneration,
		&warehouse.Status,
	)
}

func stageProblems(stage *kargoapi.Stage) []string {
	problems := reconciledProblems("Stage", stage, stage.Status.ObservedGeneration, &stage.Status)
	if current := stage.Status.CurrentPromotion; current != nil {
		problems = append(problems, fmt.Sprintf("Stage %q: running Promotion %q", stage.Name, current.Name))
	}
	if condition := conditions.Get(&stage.Status, kargoapi.ConditionTypePromoting); condition != nil {
		problems = append(problems, fmt.Sprintf(
			"Stage %q: %s", stage.Name, describeCondition(condition),
		))
	}
	return problems
}

// promotionProblem returns what is wrong with the Promotion unless it
// succeeded.
func promotionProblem(promotion *kargoapi.Promotion) string {
	phase := promotion.Status.Phase
	if phase == kargoapi.PromotionPhaseSucceeded {
		return ""
	}
	if phase == "" {
		phase = "<none>"
	}
	problem := fmt.Sprintf(
		"Promotion %q of Freight %q to Stage %q: phase %s",
		promotion.Name, promotion.Spec.Freight, promotion.Spec.Stage, phase,
	)
	if promotion.Status.Message != "" {
		problem += ": " + promotion.Status.Message
	}
	return problem
}

func describeCondition(condition *metav1.Condition) string {
	description := fmt.Sprintf("%s=%s (%s)", condition.Type, condition.Status, condition.Reason)
	if condition.Message != "" {
		description += ": " + condition.Message
	}
	return description
}

package stages

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/controller/metrics"
	"github.com/akuity/kargo/pkg/indexer"
)

func TestSyncFreight_metrics(t *testing.T) {
	t.Parallel()

	// The histogram is process-wide; a unique Project isolates this test.
	const project = "fake-project-sync-freight-metrics"
	created := time.Now().Add(-time.Hour).Truncate(time.Second)
	verified := metav1.Time{Time: created.Add(90 * time.Second)}

	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         project,
			Name:              "test-freight",
			CreationTimestamp: metav1.Time{Time: created},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(freight).WithStatusSubresource(freight).
		WithIndex(&kargoapi.Freight{}, indexer.FreightByCurrentStagesField, indexer.FreightByCurrentStages).
		Build()
	stage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: "test-stage"},
		Status: kargoapi.StageStatus{
			Health: &kargoapi.Health{Status: kargoapi.HealthStateHealthy},
			FreightHistory: kargoapi.FreightHistory{{
				Freight: map[string]kargoapi.FreightReference{
					"warehouse": {Name: "test-freight"},
				},
				VerificationHistory: []kargoapi.VerificationInfo{{
					Phase:      kargoapi.VerificationPhaseSuccessful,
					FinishTime: &verified,
				}},
			}},
		},
	}

	sample := func() *dto.Histogram {
		observer, ok := metrics.NewFreightMetrics().VerificationLeadTime.
			WithLabelValues(project).(prometheus.Metric)
		require.True(t, ok)
		var m dto.Metric
		require.NoError(t, observer.Write(&m))
		return m.GetHistogram()
	}

	require.NoError(t, SyncFreight(t.Context(), c, nil, stage))
	require.Equal(t, uint64(1), sample().GetSampleCount())
	require.Equal(t, 90.0, sample().GetSampleSum())

	// Freight already verified in the Stage is not observed again.
	require.NoError(t, SyncFreight(t.Context(), c, nil, stage))
	require.Equal(t, uint64(1), sample().GetSampleCount())
}

func TestSyncFreight_stageLeadTimeMetrics(t *testing.T) {
	t.Parallel()

	// The gauges are process-wide; a unique Project isolates this test.
	const project = "fake-project-sync-freight-stage-lead-times"
	created := time.Now().Add(-time.Hour).Truncate(time.Second)
	verifiedUpstream := metav1.Time{Time: created.Add(30 * time.Second)}
	verified := metav1.Time{Time: created.Add(90 * time.Second)}
	origin := kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "warehouse"}

	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         project,
			Name:              "test-freight",
			CreationTimestamp: metav1.Time{Time: created},
		},
		Origin: origin,
		Status: kargoapi.FreightStatus{
			VerifiedIn: map[string]kargoapi.VerifiedStage{
				"test": {VerifiedAt: &verifiedUpstream},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(freight).WithStatusSubresource(freight).
		WithIndex(&kargoapi.Freight{}, indexer.FreightByCurrentStagesField, indexer.FreightByCurrentStages).
		Build()
	stage := &kargoapi.Stage{
		ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: "uat"},
		Spec: kargoapi.StageSpec{
			RequestedFreight: []kargoapi.FreightRequest{{
				Origin:  origin,
				Sources: kargoapi.FreightSources{Stages: []string{"test"}},
			}},
		},
		Status: kargoapi.StageStatus{
			Health: &kargoapi.Health{Status: kargoapi.HealthStateHealthy},
			FreightHistory: kargoapi.FreightHistory{{
				Freight: map[string]kargoapi.FreightReference{
					"warehouse": {Name: "test-freight", Origin: origin},
				},
				VerificationHistory: []kargoapi.VerificationInfo{{
					Phase:      kargoapi.VerificationPhaseSuccessful,
					FinishTime: &verified,
				}},
			}},
		},
	}

	m := metrics.NewFreightMetrics()
	require.NoError(t, SyncFreight(t.Context(), c, nil, stage))
	require.Equal(t, 90.0, testutil.ToFloat64(m.StageVerificationLeadTime.WithLabelValues(project, "uat")))
	require.Equal(t, map[string]float64{"test": 60}, upstreamSeries(t, project, "uat"))
}

// upstreamSeries returns the upstream lead time series of the given Stage,
// keyed by upstream Stage.
func upstreamSeries(t *testing.T, project, stage string) map[string]float64 {
	t.Helper()
	ch := make(chan prometheus.Metric)
	go func() {
		metrics.NewFreightMetrics().StageUpstreamLeadTime.Collect(ch)
		close(ch)
	}()
	series := map[string]float64{}
	for m := range ch {
		var d dto.Metric
		require.NoError(t, m.Write(&d))
		labels := map[string]string{}
		for _, l := range d.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		if labels["project"] == project && labels["stage"] == stage {
			series[labels["upstream_stage"]] = d.GetGauge().GetValue()
		}
	}
	return series
}

func Test_setStageLeadTimes(t *testing.T) {
	t.Parallel()

	created := time.Now().Add(-time.Hour).Truncate(time.Second)
	verifiedAt := created.Add(90 * time.Second)
	at := func(d time.Duration) *metav1.Time {
		return &metav1.Time{Time: created.Add(d)}
	}
	whA := kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "a"}
	whB := kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "b"}
	newFreight := func(
		name string,
		origin kargoapi.FreightOrigin,
		age time.Duration,
		verifiedIn map[string]kargoapi.VerifiedStage,
	) *kargoapi.Freight {
		return &kargoapi.Freight{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				CreationTimestamp: metav1.Time{Time: verifiedAt.Add(-age)},
			},
			Origin: origin,
			Status: kargoapi.FreightStatus{VerifiedIn: verifiedIn},
		}
	}

	testCases := []struct {
		name         string
		requested    []kargoapi.FreightRequest
		freight      []*kargoapi.Freight
		newly        []string
		existing     map[string]float64
		wantStage    float64
		wantUpstream map[string]float64
	}{
		{
			name: "direct from Warehouse sets no upstream series",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Direct: true}},
			},
			freight:      []*kargoapi.Freight{newFreight("a1", whA, 90*time.Second, nil)},
			newly:        []string{"a1"},
			wantStage:    90,
			wantUpstream: map[string]float64{},
		},
		{
			name: "one series per upstream Stage the Freight was verified in",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test", "qa"}}},
			},
			freight: []*kargoapi.Freight{newFreight("a1", whA, 90*time.Second, map[string]kargoapi.VerifiedStage{
				"test": {VerifiedAt: at(30 * time.Second)},
				"qa":   {VerifiedAt: at(75 * time.Second)},
			})},
			newly:        []string{"a1"},
			wantStage:    90,
			wantUpstream: map[string]float64{"test": 60, "qa": 15},
		},
		{
			name: "upstream Stage without a verification time is skipped",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test", "qa"}}},
			},
			freight: []*kargoapi.Freight{newFreight("a1", whA, 90*time.Second, map[string]kargoapi.VerifiedStage{
				"test": {VerifiedAt: at(30 * time.Second)},
				"qa":   {},
			})},
			newly:        []string{"a1"},
			wantStage:    90,
			wantUpstream: map[string]float64{"test": 60},
		},
		{
			name: "request for another origin is ignored",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
			},
			freight: []*kargoapi.Freight{newFreight("b1", whB, 90*time.Second, map[string]kargoapi.VerifiedStage{
				"test": {VerifiedAt: at(30 * time.Second)},
			})},
			newly:        []string{"b1"},
			wantStage:    90,
			wantUpstream: map[string]float64{},
		},
		{
			name: "several Freight verified at once report the longest times",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
				{Origin: whB, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
			},
			freight: []*kargoapi.Freight{
				newFreight("a1", whA, 300*time.Second, map[string]kargoapi.VerifiedStage{
					"test": {VerifiedAt: at(75 * time.Second)},
				}),
				newFreight("b1", whB, 90*time.Second, map[string]kargoapi.VerifiedStage{
					"test": {VerifiedAt: at(30 * time.Second)},
				}),
			},
			newly:        []string{"a1", "b1"},
			wantStage:    300,
			wantUpstream: map[string]float64{"test": 60},
		},
		{
			name: "earlier verified Freight of another origin keeps its upstream series",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
				{Origin: whB, Sources: kargoapi.FreightSources{Stages: []string{"qa"}}},
			},
			freight: []*kargoapi.Freight{
				newFreight("a1", whA, 90*time.Second, map[string]kargoapi.VerifiedStage{
					"test": {VerifiedAt: at(30 * time.Second)},
				}),
				newFreight("b1", whB, 600*time.Second, map[string]kargoapi.VerifiedStage{
					"qa":  {VerifiedAt: at(-600 * time.Second)},
					"uat": {VerifiedAt: at(-555 * time.Second)},
				}),
			},
			newly:        []string{"a1"},
			wantStage:    90,
			wantUpstream: map[string]float64{"test": 60, "qa": 45},
		},
		{
			name: "newly verified Freight takes precedence for a shared upstream Stage",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
				{Origin: whB, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
			},
			freight: []*kargoapi.Freight{
				newFreight("a1", whA, 90*time.Second, map[string]kargoapi.VerifiedStage{
					"test": {VerifiedAt: at(30 * time.Second)},
				}),
				newFreight("b1", whB, 600*time.Second, map[string]kargoapi.VerifiedStage{
					"test": {VerifiedAt: at(-600 * time.Second)},
					"uat":  {VerifiedAt: at(-300 * time.Second)},
				}),
			},
			newly:        []string{"a1"},
			wantStage:    90,
			wantUpstream: map[string]float64{"test": 60},
		},
		{
			name: "series of a Stage no longer requested from is removed",
			requested: []kargoapi.FreightRequest{
				{Origin: whA, Sources: kargoapi.FreightSources{Stages: []string{"test"}}},
			},
			freight: []*kargoapi.Freight{newFreight("a1", whA, 90*time.Second, map[string]kargoapi.VerifiedStage{
				"test": {VerifiedAt: at(30 * time.Second)},
			})},
			newly:        []string{"a1"},
			existing:     map[string]float64{"old-upstream": 45},
			wantStage:    90,
			wantUpstream: map[string]float64{"test": 60},
		},
	}
	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The gauges are process-wide; a unique Project isolates each case.
			project := fmt.Sprintf("fake-project-set-stage-lead-times-%d", i)
			m := metrics.NewFreightMetrics()
			for upstream, v := range tc.existing {
				m.StageUpstreamLeadTime.WithLabelValues(project, "uat", upstream).Set(v)
			}
			stage := &kargoapi.Stage{
				ObjectMeta: metav1.ObjectMeta{Namespace: project, Name: "uat"},
				Spec:       kargoapi.StageSpec{RequestedFreight: tc.requested},
			}
			newly := map[string]struct{}{}
			for _, name := range tc.newly {
				newly[name] = struct{}{}
			}

			setStageLeadTimes(stage, tc.freight, newly, verifiedAt)

			require.Equal(
				t,
				tc.wantStage,
				testutil.ToFloat64(m.StageVerificationLeadTime.WithLabelValues(project, "uat")),
			)
			require.Equal(t, tc.wantUpstream, upstreamSeries(t, project, "uat"))
		})
	}
}

package metrics

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

func TestNewFreightMetrics(t *testing.T) {
	t.Parallel()
	m := NewFreightMetrics()
	require.Same(t, m, NewFreightMetrics())
	m.VerificationLeadTime.WithLabelValues("project-a").Observe(60)
	count, err := testutil.GatherAndCount(
		ctrlmetrics.Registry,
		"kargo_freight_verification_lead_time_seconds",
	)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

// gaugeSeries returns the series of vec in the given Project, keyed by the
// values of their remaining labels joined with "/".
func gaugeSeries(t *testing.T, vec *prometheus.GaugeVec, project string) map[string]float64 {
	t.Helper()
	ch := make(chan prometheus.Metric)
	go func() {
		vec.Collect(ch)
		close(ch)
	}()
	series := map[string]float64{}
	for m := range ch {
		var d dto.Metric
		require.NoError(t, m.Write(&d))
		var key []string
		inProject := false
		for _, l := range d.GetLabel() {
			if l.GetName() == "project" {
				inProject = l.GetValue() == project
				continue
			}
			key = append(key, l.GetValue())
		}
		if inProject {
			series[strings.Join(key, "/")] = d.GetGauge().GetValue()
		}
	}
	return series
}

func TestFreightMetrics_ResetStageUpstreamLeadTimes(t *testing.T) {
	t.Parallel()
	// The gauges are process-wide; a unique Project isolates this test.
	const project = "fake-project-reset-upstream-lead-times"
	m := NewFreightMetrics()
	m.StageVerificationLeadTime.WithLabelValues(project, "uat").Set(90)
	m.StageUpstreamLeadTime.WithLabelValues(project, "uat", "test").Set(60)
	m.StageUpstreamLeadTime.WithLabelValues(project, "uat", "qa").Set(30)
	m.StageUpstreamLeadTime.WithLabelValues(project, "prod", "uat").Set(120)

	m.ResetStageUpstreamLeadTimes(project, "uat")

	require.Equal(
		t,
		map[string]float64{"prod/uat": 120},
		gaugeSeries(t, m.StageUpstreamLeadTime, project),
	)
	require.Equal(
		t,
		map[string]float64{"uat": 90},
		gaugeSeries(t, m.StageVerificationLeadTime, project),
	)
}

func TestFreightMetrics_DeleteStage(t *testing.T) {
	t.Parallel()
	// The gauges are process-wide; a unique Project isolates this test.
	const project = "fake-project-delete-stage"
	const otherProject = "fake-project-delete-stage-other"
	m := NewFreightMetrics()
	for _, p := range []string{project, otherProject} {
		m.StageVerificationLeadTime.WithLabelValues(p, "test").Set(30)
		m.StageVerificationLeadTime.WithLabelValues(p, "uat").Set(90)
		m.StageVerificationLeadTime.WithLabelValues(p, "prod").Set(210)
		m.StageUpstreamLeadTime.WithLabelValues(p, "uat", "test").Set(60)
		m.StageUpstreamLeadTime.WithLabelValues(p, "prod", "uat").Set(120)
	}

	// Deleting uat removes its own series and those naming it as upstream.
	m.DeleteStage(project, "uat")

	require.Equal(
		t,
		map[string]float64{"test": 30, "prod": 210},
		gaugeSeries(t, m.StageVerificationLeadTime, project),
	)
	require.Empty(t, gaugeSeries(t, m.StageUpstreamLeadTime, project))

	// A Stage of the same name in another Project is untouched.
	require.Len(t, gaugeSeries(t, m.StageVerificationLeadTime, otherProject), 3)
	require.Len(t, gaugeSeries(t, m.StageUpstreamLeadTime, otherProject), 2)
}

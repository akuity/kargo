package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/akuity/kargo/pkg/metrics"
)

const (
	// stageLabel is the label under which a Stage's name is recorded.
	stageLabel = "stage"
	// upstreamStageLabel is the label under which the name of a Stage
	// upstream of the one being measured is recorded.
	upstreamStageLabel = "upstream_stage"
)

// verificationLeadTimeBuckets are the buckets for Freight verification lead
// time, half a minute to a day.
var verificationLeadTimeBuckets = []float64{30, 60, 120, 300, 600, 1800, 3600, 7200, 21600, 86400}

var (
	freightMetricsOnce = sync.Once{}
	freightMetrics     *FreightMetrics
)

// FreightMetrics describes Freight activity, labeled by Project.
type FreightMetrics struct {
	// VerificationLeadTime observes, in seconds, the time from a Freight's
	// creation until it was verified in a Stage, once per Stage.
	VerificationLeadTime *prometheus.HistogramVec
	// StageVerificationLeadTime is, per Stage, the time in seconds from the
	// creation of the Freight most recently verified in the Stage until its
	// verification there.
	StageVerificationLeadTime *prometheus.GaugeVec
	// StageUpstreamLeadTime is, per Stage and upstream Stage, the time in
	// seconds from the verification of the Freight most recently verified in
	// the Stage in the upstream Stage until its verification in the Stage.
	StageUpstreamLeadTime *prometheus.GaugeVec
}

// NewFreightMetrics returns the FreightMetrics singleton, registering its
// collectors with the controller-runtime registry on first call.
func NewFreightMetrics() *FreightMetrics {
	freightMetricsOnce.Do(func() {
		freightMetrics = &FreightMetrics{
			VerificationLeadTime: prometheus.NewHistogramVec(
				prometheus.HistogramOpts{
					Namespace: metrics.Namespace,
					Name:      "freight_verification_lead_time_seconds",
					Help: "Time from a Freight's creation until it was verified in a Stage, " +
						"observed once per Stage.",
					Buckets:                         verificationLeadTimeBuckets,
					NativeHistogramBucketFactor:     metrics.NativeHistogramBucketFactor,
					NativeHistogramMaxBucketNumber:  metrics.NativeHistogramMaxBucketNumber,
					NativeHistogramMinResetDuration: metrics.NativeHistogramMinResetDuration,
				},
				[]string{metrics.ProjectLabel},
			),
			StageVerificationLeadTime: prometheus.NewGaugeVec(
				prometheus.GaugeOpts{
					Namespace: metrics.Namespace,
					Name:      "stage_last_verification_lead_time_seconds",
					Help: "Time from the creation of the Freight most recently verified in a " +
						"Stage until its verification there, the longest if several were verified " +
						"at once. Empty until the Stage's first verification after the " +
						"controller starts.",
				},
				[]string{metrics.ProjectLabel, stageLabel},
			),
			StageUpstreamLeadTime: prometheus.NewGaugeVec(
				prometheus.GaugeOpts{
					Namespace: metrics.Namespace,
					Name:      "stage_last_upstream_lead_time_seconds",
					Help: "Time from the verification of the Freight most recently verified " +
						"in a Stage in an upstream Stage until its verification in the Stage, the " +
						"longest if several were verified at once. Empty until the Stage's first " +
						"verification after the controller starts.",
				},
				[]string{metrics.ProjectLabel, stageLabel, upstreamStageLabel},
			),
		}
		registerLifecycle(
			ctrlmetrics.Registry,
			freightMetrics.VerificationLeadTime,
			freightMetrics.StageVerificationLeadTime,
			freightMetrics.StageUpstreamLeadTime,
		)
	})
	return freightMetrics
}

// ResetStageUpstreamLeadTimes deletes the upstream lead time series of the
// given Stage. It is called before they are set again, so an upstream Stage
// that is no longer one leaves no series behind.
func (m *FreightMetrics) ResetStageUpstreamLeadTimes(project, stage string) {
	m.StageUpstreamLeadTime.DeletePartialMatch(prometheus.Labels{
		metrics.ProjectLabel: project,
		stageLabel:           stage,
	})
}

// DeleteStage deletes every per-Stage series of the given Stage, including
// those in which it is the upstream Stage.
func (m *FreightMetrics) DeleteStage(project, stage string) {
	m.StageVerificationLeadTime.DeletePartialMatch(prometheus.Labels{
		metrics.ProjectLabel: project,
		stageLabel:           stage,
	})
	m.ResetStageUpstreamLeadTimes(project, stage)
	m.StageUpstreamLeadTime.DeletePartialMatch(prometheus.Labels{
		metrics.ProjectLabel: project,
		upstreamStageLabel:   stage,
	})
}

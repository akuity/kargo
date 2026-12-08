package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// VerificationRollout is not a Kubernetes resource. Like PromotionRollout, it
// lives in Kargo's database and is served by the Kargo API server, which is
// why this file carries no CRD markers and the type is not registered with
// the scheme. It keeps the shape of a Kubernetes resource, metadata and all,
// so that clients and the UI can treat it like one. It deliberately embeds no
// TypeMeta: controller-gen takes any type with both TypeMeta and ObjectMeta
// for a kind and would emit a CRD for it.

// VerificationRollout expresses the intent to verify the Freight a Stage
// holds on each of the Targets the Stage governed when the VerificationRollout
// was created. It rolls one verification out across those Targets, as a
// PromotionRollout rolls one promotion out across them: one AnalysisRun per
// Target, and one result summarizing them all.
//
// What is verified is the Stage's Freight, identified by the ID of the
// Stage's FreightCollection, not the PromotionRollout that put it there. Its
// Stage, FreightCollection and Targets are fixed for its lifetime.
type VerificationRollout struct {
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec describes the Stage and the Freight the VerificationRollout
	// verifies.
	Spec VerificationRolloutSpec `json:"spec"`

	// Status describes the per-Target progress and the aggregate result of
	// the VerificationRollout's AnalysisRuns.
	Status VerificationRolloutStatus `json:"status,omitempty"`
}

// GetStatus returns the VerificationRollout's status.
func (v *VerificationRollout) GetStatus() *VerificationRolloutStatus {
	return &v.Status
}

// VerificationRolloutSpec describes the Stage and the Freight a
// VerificationRollout verifies.
type VerificationRolloutSpec struct {
	// Stage specifies the name of the Stage whose Freight is verified. The
	// Stage is in the same Project as the VerificationRollout.
	Stage string `json:"stage"`

	// FreightCollection is the ID of the Stage's FreightCollection that is
	// verified. It is where the Stage records the result.
	FreightCollection string `json:"freightCollection"`

	// Promotion optionally names the Promotion or PromotionRollout that last
	// put the Freight in the Stage. It is a note for readers; nothing about
	// the verification depends on it.
	//
	// +optional
	Promotion string `json:"promotion,omitempty"`

	// RolloutsControllerInstanceID is the instance ID of the Argo Rollouts
	// controller that is to execute the VerificationRollout's AnalysisRuns.
	// It is recorded when the VerificationRollout is created because only
	// its creator knows it.
	//
	// +optional
	RolloutsControllerInstanceID string `json:"rolloutsControllerInstanceID,omitempty"`

	// UpdateStrategy configures the pace of verifying the Targets.
	UpdateStrategy VerificationRolloutUpdateStrategy `json:"updateStrategy,omitempty"`
}

// VerificationRolloutUpdateStrategy is a Stage's TargetUpdateStrategy as a
// VerificationRollout records it when it is created: as numbers of Targets,
// with any percentage the Stage gives resolved against the Stage's Targets.
type VerificationRolloutUpdateStrategy struct {
	// MaxConcurrent specifies a number of Targets which can be verified at
	// the same time. Zero means there is no limit (default).
	//
	// +optional
	MaxConcurrent int64 `json:"maxConcurrent,omitempty"`
	// MaxFailures specifies a number of Targets whose verification can fail
	// before the VerificationRollout is considered failed: N failing Targets
	// with maxFailures: N is a success, N+1 is a failure. Defaults to 0,
	// meaning no failures tolerated.
	//
	// +optional
	MaxFailures int64 `json:"maxFailures,omitempty"`
}

// VerificationRolloutStatus describes the observed aggregate state of a
// VerificationRollout's AnalysisRuns.
type VerificationRolloutStatus struct {
	// Phase summarizes the VerificationRollout's AnalysisRuns in the terms a
	// Stage records a verification's result in.
	Phase VerificationPhase `json:"phase,omitempty"`

	// Message is a display message explaining the current Phase: what the
	// VerificationRollout is waiting on, how far its fan-out has progressed,
	// or why it did not succeed.
	Message string `json:"message,omitempty"`

	// Targets records the Targets the VerificationRollout verifies, in name
	// order, with what has become of each. It is a resolved list, not a
	// selector: the Stage's Target selectors are evaluated once, when the
	// VerificationRollout is created, and an entry outlives the Target it
	// names. The list may be long, so it is served only on request.
	Targets []VerificationRolloutTargetStatus `json:"targets,omitempty"`

	// StartedAt is the time at which the VerificationRollout started.
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt is the time at which the VerificationRollout completed.
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// AbortRequest records the request to abort the VerificationRollout, if
	// there has been one.
	AbortRequest *VerificationRolloutAbortRequest `json:"abortRequest,omitempty"`
}

// VerificationRolloutAbortRequest records a request to abort a
// VerificationRollout.
type VerificationRolloutAbortRequest struct {
	// RequestedAt is the time at which the abort was first requested.
	RequestedAt metav1.Time `json:"requestedAt"`

	// RequestedBy names who requested the abort.
	RequestedBy string `json:"requestedBy,omitempty"`
}

// VerificationRolloutTargetStatus records the state of a single Target a
// VerificationRollout verifies.
type VerificationRolloutTargetStatus struct {
	// Name is the name of the Target.
	Name string `json:"name"`

	// AnalysisRun is the name of the AnalysisRun verifying the Freight on
	// this Target. It is empty until one has been created. The AnalysisRun is
	// in the same Project as the VerificationRollout.
	AnalysisRun string `json:"analysisRun,omitempty"`

	// Phase is the phase of that AnalysisRun. It is empty until one has been
	// created, unless the Target's verification ended without one.
	Phase VerificationPhase `json:"phase,omitempty"`

	// Message explains the Phase when there is something to explain, such as
	// why an AnalysisRun could not be created or did not succeed.
	Message string `json:"message,omitempty"`

	// StartedAt is the time at which the Target's AnalysisRun was recorded.
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// FinishedAt is the time at which the Target's verification was recorded
	// as having ended.
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
}

// VerificationRolloutList contains a list of VerificationRollouts.
type VerificationRolloutList struct {
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []VerificationRollout `json:"items"`
}

package telemetry

import (
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

// Attribute keys shared by Kargo's spans. Keeping them here, rather than
// spelled out at each call site, keeps the attributes consistent so that they
// can be queried across components.
const (
	// ProjectKey is the attribute under which the name of the Kargo Project
	// (i.e. Kubernetes namespace) a span concerns is recorded.
	ProjectKey = attribute.Key("kargo.project")
	// ShardKey is the attribute under which the name of a controller's shard
	// is recorded.
	ShardKey = attribute.Key("kargo.shard")
	// DefaultControllerKey is the attribute under which whether a controller
	// is the default controller, i.e. the one responsible for resources not
	// assigned to a specific shard, is recorded. A controller with no shard
	// name is always the default controller; one with a shard name is the
	// default controller only if explicitly designated as such.
	DefaultControllerKey = attribute.Key("kargo.controller.default")
	// StageKey is the attribute under which the name of a Stage is recorded.
	StageKey = attribute.Key("kargo.stage")
	// WarehouseKey is the attribute under which the name of a Warehouse is
	// recorded.
	WarehouseKey = attribute.Key("kargo.warehouse")
	// PromotionKey is the attribute under which the name of a Promotion is
	// recorded.
	PromotionKey = attribute.Key("kargo.promotion")
	// PromotionRequestKey is the attribute under which the name of a
	// PromotionRequest is recorded.
	PromotionRequestKey = attribute.Key("kargo.promotion_request")
	// RefreshCountKey is the attribute under which the number of objects a
	// request selected for refresh is recorded.
	RefreshCountKey = attribute.Key("kargo.refresh.count")
	// FreightKey is the attribute under which the name of a Freight is
	// recorded.
	FreightKey = attribute.Key("kargo.freight")
	// FreightOriginKey is the attribute under which a Freight's origin is
	// recorded as kind/name, e.g. "Warehouse/smoke".
	FreightOriginKey = attribute.Key("kargo.freight.origin")
	// VCSCommitKey is the attribute under which a Git commit ID is recorded
	// (OTel semconv).
	VCSCommitKey = semconv.VCSRefHeadRevisionKey
	// FreightCreatedKey is the attribute under which whether a create call
	// made a new Freight is recorded.
	FreightCreatedKey = attribute.Key("kargo.freight.created")

	// KindKey is the attribute under which the kind of a Kubernetes object a
	// span concerns is recorded.
	KindKey = attribute.Key("kargo.object.kind")
	// NameKey is the attribute under which the name of the Kubernetes object
	// a span concerns is recorded.
	NameKey = attribute.Key("kargo.object.name")

	// SubscriptionsKey is the attribute under which the number of a
	// Warehouse's subscriptions is recorded.
	SubscriptionsKey = attribute.Key("kargo.subscriptions")
	// SubscriptionKindKey is the attribute under which a subscription's kind
	// (git, image, chart, other) is recorded.
	SubscriptionKindKey = attribute.Key("kargo.subscription.kind")
	// SubscriptionRepoKey is the attribute under which a subscription's
	// repository URL, without userinfo or query, is recorded.
	SubscriptionRepoKey = attribute.Key("kargo.subscription.repo_url")
	// DiscoveredKey is the attribute under which the number of commits, image
	// references or chart versions a subscription discovered is recorded.
	DiscoveredKey = attribute.Key("kargo.discovery.count")
	// DiscoveredNewestKey is the attribute under which the newest commit ID,
	// image tag or chart version a subscription discovered is recorded.
	DiscoveredNewestKey = attribute.Key("kargo.discovery.newest")
	// CloneSkippedKey is the attribute under which whether Git discovery
	// skipped its clone is recorded.
	CloneSkippedKey = attribute.Key("kargo.discovery.clone_skipped")

	// ResourceKey is the attribute under which a Kubernetes API request's
	// resource (e.g. "freights") is recorded.
	ResourceKey = attribute.Key("kargo.k8s.resource")
	// SubresourceKey is the attribute under which a Kubernetes API request's
	// subresource (e.g. "status") is recorded.
	SubresourceKey = attribute.Key("kargo.k8s.subresource")
	// VerbKey is the attribute under which a Kubernetes API request's verb
	// (e.g. "patch") is recorded.
	VerbKey = attribute.Key("kargo.k8s.verb")

	// PatchNoopKey is the attribute under which whether a status patch was
	// skipped as a no-op is recorded.
	PatchNoopKey = attribute.Key("kargo.patch.noop")
	// PatchFieldsKey is the attribute under which the top-level status fields
	// a status patch changes are recorded.
	PatchFieldsKey = attribute.Key("kargo.patch.fields")
	// PatchBytesKey is the attribute under which a status patch's size is
	// recorded.
	PatchBytesKey = attribute.Key("kargo.patch.bytes")

	// AdmissionOperationKey is the attribute under which an admission
	// request's operation (CREATE, UPDATE, DELETE) is recorded.
	AdmissionOperationKey = attribute.Key("kargo.admission.operation")
	// AdmissionAllowedKey is the attribute under which whether an admission
	// request was allowed is recorded.
	AdmissionAllowedKey = attribute.Key("kargo.admission.allowed")
	// AdmissionReasonKey is the attribute under which a denial's reason is
	// recorded.
	AdmissionReasonKey = attribute.Key("kargo.admission.reason")
	// AdmissionMessageKey is the attribute under which a denial's message,
	// unless it lists an invalid object's causes, is recorded.
	AdmissionMessageKey = attribute.Key("kargo.admission.message")
	// AdmissionCausesKey is the attribute under which an invalid object's
	// causes ("<field>: <type>") are recorded.
	AdmissionCausesKey = attribute.Key("kargo.admission.causes")
	// AdmissionCodeKey is the attribute under which a denial's HTTP code is
	// recorded.
	AdmissionCodeKey = attribute.Key("kargo.admission.code")
	// AdmissionPatchedKey is the attribute under which whether a mutating
	// webhook returned a patch is recorded.
	AdmissionPatchedKey = attribute.Key("kargo.admission.patched")
	// AdmissionDryRunKey is the attribute under which whether an admission
	// request was a dry run is recorded.
	AdmissionDryRunKey = attribute.Key("kargo.admission.dry_run")

	// StepAliasKey is the attribute under which a promotion step's alias is
	// recorded.
	StepAliasKey = attribute.Key("kargo.promotion.step.alias")
	// StepKindKey is the attribute under which a promotion step's kind is
	// recorded, e.g. "git-clone".
	StepKindKey = attribute.Key("kargo.promotion.step.kind")
	// StepStatusKey is the attribute under which the status a promotion step
	// finished in is recorded.
	StepStatusKey = attribute.Key("kargo.promotion.step.status")
)

// NamespaceAttribute returns the attribute recording the namespace of a
// Kubernetes object that is not a Kargo object (OTel semconv).
func NamespaceAttribute(namespace string) attribute.KeyValue {
	return semconv.K8SNamespaceName(namespace)
}

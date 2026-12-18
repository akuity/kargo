package serviceaccount

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/rbac"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

// webhook validates writes to ServiceAccounts in Project namespaces. Kargo
// maps a user onto a ServiceAccount through OIDC claims recorded in the
// ServiceAccount's annotations, which hands the user everything bound to it.
// Kubernetes sees only an annotation, so it applies none of the checks it
// applies to a RoleBinding. This webhook supplies one: whoever adds a claim
// must already hold everything the ServiceAccount confers.
type webhook struct {
	cfg libWebhook.Config
	// reader reads the bindings, Roles and Project the check needs, straight
	// from the Kubernetes API.
	reader client.Reader
	// createSubjectAccessReviewFn submits a SubjectAccessReview.
	createSubjectAccessReviewFn func(
		context.Context,
		client.Object,
		...client.CreateOption,
	) error
	isRequestFromKargoControlplaneFn libWebhook.IsRequestFromKargoControlplaneFn
}

// SetupWebhookWithManager registers the ServiceAccount validating webhook
// with the given manager.
func SetupWebhookWithManager(
	cfg libWebhook.Config,
	mgr ctrl.Manager,
) error {
	mgr.GetWebhookServer().Register(
		"/validate-v1-serviceaccount",
		&admission.Webhook{
			// The check must not act on a stale view of what is bound to a
			// ServiceAccount, so it reads without the manager's cache.
			Handler: newWebhook(cfg, mgr.GetAPIReader(), mgr.GetClient()),
		},
	)
	return nil
}

func newWebhook(
	cfg libWebhook.Config,
	reader client.Reader,
	kubeClient client.Client,
) *webhook {
	return &webhook{
		cfg:                         cfg,
		reader:                      reader,
		createSubjectAccessReviewFn: kubeClient.Create,
		isRequestFromKargoControlplaneFn: libWebhook.IsRequestFromKargoControlplane(
			cfg.ControlplaneUserRegex,
		),
	}
}

// Handle implements admission.Handler.
func (w *webhook) Handle(
	ctx context.Context,
	req admission.Request,
) admission.Response {
	if req.Operation != admissionv1.Create && req.Operation != admissionv1.Update {
		return admission.Allowed("operation maps no users")
	}

	updated, err := annotationsOf(req.Object.Raw)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	var existing map[string]string
	if req.Operation == admissionv1.Update {
		if existing, err = annotationsOf(req.OldObject.Raw); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
	}
	// Nearly every write to a ServiceAccount leaves its claim annotations
	// alone. Those need no further thought, whatever the annotations hold.
	if maps.Equal(claimAnnotations(existing), claimAnnotations(updated)) {
		return admission.Allowed("claim annotations are unchanged")
	}

	updatedClaims, err := rbacapi.OIDCClaimsFromAnnotationValues(updated)
	if err != nil {
		return admission.Denied(
			fmt.Sprintf("error reading claim annotations: %s", err),
		)
	}
	// Annotations that cannot be read map no one, so if the existing ones
	// cannot be read, every claim in the update is treated as added.
	existingClaims, err := rbacapi.OIDCClaimsFromAnnotationValues(existing)
	if err != nil {
		existingClaims = nil
	}
	if !rbac.ClaimsAdded(existingClaims, updatedClaims) {
		return admission.Allowed("no claims are added")
	}

	// The API server writes ServiceAccounts on behalf of users, and verifies
	// what each user may confer before it does. The management controller maps
	// a Project's creator onto the Project's default roles.
	if w.isRequestFromKargoControlplaneFn(req) ||
		(w.cfg.ManagementControllerUsername != "" &&
			req.UserInfo.Username == w.cfg.ManagementControllerUsername) {
		return admission.Allowed("request from Kargo control plane")
	}

	err = rbac.VerifyClaimMappingNotEscalating(
		ctx,
		libWebhook.NewRequesterAuthorizer(
			w.createSubjectAccessReviewFn,
			req.UserInfo,
		),
		w.reader,
		// This webhook is called only for ServiceAccounts in Project
		// namespaces, which are consulted only within their own namespace.
		nil,
		req.Namespace,
		req.Name,
	)
	if err == nil {
		return admission.Allowed("requester holds everything the claims confer")
	}
	if apierrors.IsForbidden(err) {
		return admission.Denied(fmt.Sprintf(
			"mapping users to ServiceAccount %q in namespace %q would grant them "+
				"permissions the requester does not hold: %s",
			req.Name, req.Namespace, err,
		))
	}
	logging.LoggerFromContext(ctx).Error(
		err, "error verifying claim mapping; refusing ServiceAccount write",
		"namespace", req.Namespace,
		"name", req.Name,
	)
	return admission.Denied(fmt.Sprintf(
		"could not verify that mapping users to ServiceAccount %q in namespace "+
			"%q grants them nothing the requester does not hold: %s",
		req.Name, req.Namespace, err,
	))
}

// annotationsOf returns the annotations of the object encoded in raw.
func annotationsOf(raw []byte) (map[string]string, error) {
	obj := &metav1.PartialObjectMetadata{}
	if err := json.Unmarshal(raw, obj); err != nil {
		return nil, fmt.Errorf("error decoding ServiceAccount: %w", err)
	}
	return obj.Annotations, nil
}

// claimAnnotations returns the subset of annotations that map users onto a
// ServiceAccount.
func claimAnnotations(annotations map[string]string) map[string]string {
	claims := map[string]string{}
	for key, value := range annotations {
		if key == rbacapi.AnnotationKeyOIDCClaims ||
			strings.HasPrefix(key, rbacapi.AnnotationKeyOIDCClaimNamePrefix) {
			claims[key] = value
		}
	}
	return claims
}

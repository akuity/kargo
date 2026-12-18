package rolebinding

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	admissionv1 "k8s.io/api/admission/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/rbac"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

// webhook validates writes to RoleBindings in Project namespaces. Kubernetes
// lets a user bind a subject to a Role only if the user already holds
// everything the Role grants, but it can only look at what the Role grants at
// that moment. The Roles of a Project's default roles are restored by the
// management controller whenever they are missing or differ, so what one
// grants at any moment says nothing about what it will grant shortly. This
// webhook supplies the missing check: whoever binds a subject to the Role of a
// default role must already hold everything Kargo gives that role.
type webhook struct {
	cfg libWebhook.Config
	// reader reads the Project the check needs, straight from the Kubernetes
	// API.
	reader client.Reader
	// createSubjectAccessReviewFn submits a SubjectAccessReview.
	createSubjectAccessReviewFn func(
		context.Context,
		client.Object,
		...client.CreateOption,
	) error
	isRequestFromKargoControlplaneFn libWebhook.IsRequestFromKargoControlplaneFn
}

// SetupWebhookWithManager registers the RoleBinding validating webhook with
// the given manager.
func SetupWebhookWithManager(
	cfg libWebhook.Config,
	mgr ctrl.Manager,
) error {
	mgr.GetWebhookServer().Register(
		"/validate-rbac-authorization-k8s-io-v1-rolebinding",
		&admission.Webhook{
			// The check must not act on a stale view of which Projects exist, so
			// it reads without the manager's cache.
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
		return admission.Allowed("operation binds no subjects")
	}

	updated := &rbacv1.RoleBinding{}
	if err := json.Unmarshal(req.Object.Raw, updated); err != nil {
		return admission.Errored(
			http.StatusBadRequest,
			fmt.Errorf("error decoding RoleBinding: %w", err),
		)
	}
	if req.Operation == admissionv1.Update {
		existing := &rbacv1.RoleBinding{}
		if err := json.Unmarshal(req.OldObject.Raw, existing); err != nil {
			return admission.Errored(
				http.StatusBadRequest,
				fmt.Errorf("error decoding existing RoleBinding: %w", err),
			)
		}
		// A RoleBinding's roleRef cannot change, so an update that names no new
		// subject binds no one.
		if !subjectsAdded(existing.Subjects, updated.Subjects) {
			return admission.Allowed("no subjects are added")
		}
	}

	// The API server writes RoleBindings on behalf of users, and verifies what
	// each user may confer before it does. The management controller maintains
	// the RoleBindings of every Project's default roles.
	if w.isRequestFromKargoControlplaneFn(req) ||
		(w.cfg.ManagementControllerUsername != "" &&
			req.UserInfo.Username == w.cfg.ManagementControllerUsername) {
		return admission.Allowed("request from Kargo control plane")
	}

	err := rbac.VerifyDefaultRoleBindingNotEscalating(
		ctx,
		libWebhook.NewRequesterAuthorizer(
			w.createSubjectAccessReviewFn,
			req.UserInfo,
		),
		w.reader,
		req.Namespace,
		updated.RoleRef,
	)
	if err == nil {
		return admission.Allowed("requester holds everything the binding confers")
	}
	if apierrors.IsForbidden(err) {
		return admission.Denied(fmt.Sprintf(
			"binding subjects to Role %q in namespace %q would grant them "+
				"permissions the requester does not hold: %s",
			updated.RoleRef.Name, req.Namespace, err,
		))
	}
	logging.LoggerFromContext(ctx).Error(
		err, "error verifying RoleBinding; refusing write",
		"namespace", req.Namespace,
		"name", req.Name,
	)
	return admission.Denied(fmt.Sprintf(
		"could not verify that binding subjects to Role %q in namespace %q "+
			"grants them nothing the requester does not hold: %s",
		updated.RoleRef.Name, req.Namespace, err,
	))
}

// subjectsAdded returns true if updated names any subject that existing does
// not.
func subjectsAdded(existing, updated []rbacv1.Subject) bool {
	for _, subject := range updated {
		if !slices.Contains(existing, subject) {
			return true
		}
	}
	return false
}

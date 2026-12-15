package project

import (
	"context"
	"errors"
	"fmt"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/logging"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

var projectGroupResource = schema.GroupResource{
	Group:    kargoapi.GroupVersion.Group,
	Resource: "projects",
}

type webhook struct {
	cfg    libWebhook.Config
	client client.Client
	// apiReader reads directly from the API server, bypassing the cache.
	apiReader client.Reader
	decoder   admission.Decoder

	isRequestFromKargoControlplaneFn libWebhook.IsRequestFromKargoControlplaneFn
}

func SetupWebhookWithManager(mgr ctrl.Manager, cfg libWebhook.Config) error {
	w := &webhook{
		cfg:       cfg,
		client:    mgr.GetClient(),
		apiReader: mgr.GetAPIReader(),
		decoder:   admission.NewDecoder(mgr.GetScheme()),
		isRequestFromKargoControlplaneFn: libWebhook.IsRequestFromKargoControlplane(
			cfg.ControlplaneUserRegex,
		),
	}
	return ctrl.NewWebhookManagedBy(mgr).
		For(&kargoapi.Project{}).
		WithDefaulter(w).
		WithValidator(w).
		Complete()
}

// Default records, when a Project is created, whether its namespace has yet
// to be created and, for requests from outside the Kargo control plane, who
// requested the Project. When a Project is updated, it restores both
// annotations from the existing Project, so neither can be added, removed, or
// changed after creation.
func (w *webhook) Default(ctx context.Context, obj runtime.Object) error {
	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return apierrors.NewInternalError(
			fmt.Errorf("error getting admission request from context: %w", err),
		)
	}
	project := obj.(*kargoapi.Project) // nolint: forcetypeassert
	if project.Annotations == nil {
		project.Annotations = map[string]string{}
	}
	switch req.Operation {
	case admissionv1.Create:
		return w.defaultOnCreate(ctx, req, project)
	case admissionv1.Update:
		return w.defaultOnUpdate(req, project)
	}
	return nil
}

func (w *webhook) defaultOnCreate(
	ctx context.Context,
	req admission.Request,
	project *kargoapi.Project,
) error {
	// Whether the namespace was created for this Project is decided here and
	// nowhere else, so any value supplied by the client is discarded.
	delete(project.Annotations, kargoapi.AnnotationKeyNamespaceCreated)

	// A Project created with generateName has no name yet, so there is no
	// namespace to look up, and it is left unannotated.
	if project.Name != "" {
		// A cache that has not caught up could report an existing namespace as
		// absent, so this reads from the API server directly.
		err := w.apiReader.Get(
			ctx,
			types.NamespacedName{Name: project.Name},
			&corev1.Namespace{},
		)
		switch {
		case apierrors.IsNotFound(err):
			project.Annotations[kargoapi.AnnotationKeyNamespaceCreated] =
				kargoapi.AnnotationValueTrue
		case err != nil:
			return apierrors.NewInternalError(
				fmt.Errorf("error getting namespace %q: %w", project.Name, err),
			)
		}
	}

	// The Kargo API server creates Projects with its own identity, so it sets
	// this annotation to the user it acts for. For any other client, the
	// creator is the identity Kubernetes authenticated, whatever the client
	// supplied.
	if !w.isRequestFromKargoControlplaneFn(req) {
		project.Annotations[kargoapi.AnnotationKeyCreateActor] =
			api.FormatEventKubernetesUserActor(req.UserInfo)
	}

	return nil
}

func (w *webhook) defaultOnUpdate(
	req admission.Request,
	project *kargoapi.Project,
) error {
	// controller-runtime decodes only the new object.
	oldProject := &kargoapi.Project{}
	if err := w.decoder.DecodeRaw(req.OldObject, oldProject); err != nil {
		return apierrors.NewInternalError(
			fmt.Errorf("error decoding old object: %w", err),
		)
	}
	// These annotations describe the Project's creation. Restoring them, rather
	// than rejecting the update, keeps updates working for clients whose
	// manifests omit them.
	for _, key := range []string{
		kargoapi.AnnotationKeyNamespaceCreated,
		kargoapi.AnnotationKeyCreateActor,
	} {
		if oldValue, ok := oldProject.Annotations[key]; ok {
			project.Annotations[key] = oldValue
		} else {
			delete(project.Annotations, key)
		}
	}
	return nil
}

func (w *webhook) ValidateCreate(
	ctx context.Context,
	obj runtime.Object,
) (admission.Warnings, error) {
	project := obj.(*kargoapi.Project) // nolint: forcetypeassert

	req, err := admission.RequestFromContext(ctx)
	if err != nil {
		return nil, apierrors.NewInternalError(
			fmt.Errorf("error getting admission request from context: %w", err),
		)
	}

	if req.DryRun != nil && *req.DryRun {
		return nil, nil
	}

	// We synchronously ensure the existence of a namespace with the same name as
	// the Project because resources following the Project in a manifest are
	// likely to be scoped to that namespace.
	if err = w.ensureNamespace(ctx, project); err != nil {
		statusErr := &apierrors.StatusError{}
		if ok := errors.As(err, &statusErr); ok {
			return nil, statusErr
		}
		return nil, apierrors.NewInternalError(err)
	}

	// Ensure the Kargo API server and kargo-admin ServiceAccount receive
	// permissions to manage ServiceAccounts, Roles, RoleBindings, and Secrets in
	// the Project namespace just in time. This prevents us from having to give
	// the Kargo API server carte blanche access these resources throughout the
	// cluster. We do this synchronously because resources of these types are
	// likely to follow the Project in a manifest.
	if err = w.ensureProjectAdminPermissions(ctx, project); err != nil {
		return nil, apierrors.NewInternalError(err)
	}

	return nil, nil
}

func (w *webhook) ValidateUpdate(
	context.Context,
	runtime.Object,
	runtime.Object,
) (admission.Warnings, error) {
	return nil, nil
}

func (w *webhook) ValidateDelete(
	context.Context,
	runtime.Object,
) (admission.Warnings, error) {
	return nil, nil
}

// ensureNamespace is used to ensure the existence of a namespace with the same
// name as the Project. If the namespace does not exist, it is created. If the
// namespace exists, it is checked for any ownership conflicts with the Project
// and will return an error if any are found.
func (w *webhook) ensureNamespace(
	ctx context.Context,
	project *kargoapi.Project,
) error {
	logger := logging.LoggerFromContext(ctx).WithValues("project", project.Name)

	ns := &corev1.Namespace{}
	if err := w.client.Get(
		ctx,
		types.NamespacedName{Name: project.Name},
		ns,
	); err != nil && !apierrors.IsNotFound(err) {
		return apierrors.NewInternalError(
			fmt.Errorf("error getting namespace %q: %w", project.Name, err),
		)
	} else if err == nil {
		// We found an existing namespace with the same name as the Project. It's
		// only a problem if it is not labeled as a Project namespace.
		if ns.Labels[kargoapi.LabelKeyProject] != kargoapi.LabelValueTrue {
			return apierrors.NewConflict(
				projectGroupResource,
				project.Name,
				fmt.Errorf(
					"failed to initialize Project %q because namespace %q already "+
						"exists and is not labeled as a Project namespace",
					project.Name,
					project.Name,
				),
			)
		}
		// The namespace is a Project namespace but is still being terminated from
		// a previous deletion. Attempting to create resources in a terminating
		// namespace will fail with a confusing 500 error, so surface a clear 409
		// Conflict here instead and tell the user to retry.
		if ns.DeletionTimestamp != nil {
			return apierrors.NewConflict(
				projectGroupResource,
				project.Name,
				fmt.Errorf(
					"failed to initialize Project %q because namespace %q is still "+
						"being terminated; please try again after the namespace has "+
						"been fully deleted",
					project.Name,
					project.Name,
				),
			)
		}
		logger.Debug("namespace exists but no conflict was found")
		return nil
	}

	// If we get to here, we had a not found error, and we can proceed with
	// creating the namespace.

	logger.Debug("namespace does not exist; creating it")

	ns = &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: project.Name,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
			// Note: We no longer use an owner reference here. If we did, and too
			// much time were to pass between namespace creation and the completion of
			// this webhook, Kubernetes would notice the absence of the owner, mistake
			// the namespace for an orphan, and delete it. We do still want the
			// Project to own the namespace, but we rely on the Project reconciler in
			// the management controller to establish that relationship
			// asynchronously.
		},
	}
	// Project namespaces are owned by a Project. Deleting a Project
	// automatically deletes the namespace. But we also want this to work in the
	// other direction, where that behavior is not automatic. We add a finalizer
	// to the namespace and use our own namespace reconciler to clear it after
	// deleting the Project.
	controllerutil.AddFinalizer(ns, kargoapi.FinalizerName)
	if err := w.client.Create(ctx, ns); err != nil {
		return apierrors.NewInternalError(
			fmt.Errorf("error creating namespace %q: %w", project.Name, err),
		)
	}
	logger.Debug("created namespace")

	return nil
}

func (w *webhook) ensureProjectAdminPermissions(
	ctx context.Context,
	project *kargoapi.Project,
) error {
	const roleBindingName = "kargo-project-admin"

	logger := logging.LoggerFromContext(ctx).WithValues(
		"project", project.Name,
		"name", project.Name,
		"namespace", project.Name,
		"roleBinding", roleBindingName,
	)

	roleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      roleBindingName,
			Namespace: project.Name,
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     "kargo-project-admin",
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "kargo-api",
				Namespace: w.cfg.KargoNamespace,
			},
			{
				Kind:      "ServiceAccount",
				Name:      "kargo-admin",
				Namespace: w.cfg.KargoNamespace,
			},
		},
	}
	if err := w.client.Create(ctx, roleBinding); err != nil {
		if apierrors.IsAlreadyExists(err) {
			logger.Debug("role binding already exists in project namespace")
			return nil
		}
		return apierrors.NewInternalError(
			fmt.Errorf(
				"error creating role binding %q in project namespace %q: %w",
				roleBinding.Name,
				project.Name,
				err,
			),
		)
	}
	logger.Debug("granted API server and kargo-admin project admin permissions")

	return nil
}

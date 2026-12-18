package webhook

import (
	"context"
	"errors"
	"fmt"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/akuity/kargo/pkg/server/kubernetes"
)

// NewRequesterAuthorizer returns a kubernetes.Authorizer that answers for the
// user who made an admission request, userInfo, by submitting
// SubjectAccessReviews through createFn. Anything short of an allowed review is
// a Forbidden error; a review that could not be submitted is any other error.
//
// It remembers its answers, so it must not outlive the admission request it
// was created for.
func NewRequesterAuthorizer(
	createFn func(
		context.Context,
		client.Object,
		...client.CreateOption,
	) error,
	userInfo authnv1.UserInfo,
) kubernetes.Authorizer {
	return &requesterAuthorizer{
		createSubjectAccessReviewFn: createFn,
		userInfo:                    userInfo,
		decisions:                   map[authzv1.ResourceAttributes]error{},
	}
}

type requesterAuthorizer struct {
	createSubjectAccessReviewFn func(
		context.Context,
		client.Object,
		...client.CreateOption,
	) error
	userInfo authnv1.UserInfo
	// decisions holds the outcome of every review already decided. The rules
	// of two Roles commonly overlap, and each review is a round trip.
	decisions map[authzv1.ResourceAttributes]error
}

// Authorize implements kubernetes.Authorizer.
func (a *requesterAuthorizer) Authorize(
	ctx context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	subresource string,
	key client.ObjectKey,
) error {
	attrs := authzv1.ResourceAttributes{
		Namespace:   key.Namespace,
		Verb:        verb,
		Group:       gvr.Group,
		Version:     gvr.Version,
		Resource:    gvr.Resource,
		Subresource: subresource,
		Name:        key.Name,
	}
	if decision, ok := a.decisions[attrs]; ok {
		return decision
	}
	extra := make(map[string]authzv1.ExtraValue, len(a.userInfo.Extra))
	for k, v := range a.userInfo.Extra {
		extra[k] = authzv1.ExtraValue(v)
	}
	review := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:               a.userInfo.Username,
			UID:                a.userInfo.UID,
			Groups:             a.userInfo.Groups,
			Extra:              extra,
			ResourceAttributes: attrs.DeepCopy(),
		},
	}
	if err := a.createSubjectAccessReviewFn(ctx, review); err != nil {
		return fmt.Errorf("error submitting SubjectAccessReview: %w", err)
	}
	if review.Status.Allowed {
		a.decisions[attrs] = nil
		return nil
	}
	// Kubernetes reports an evaluation error alongside any decision it reached
	// despite one, and whenever one RoleBinding in the namespace references a
	// Role that does not exist. Either way, the user was not found to hold
	// this.
	reason := "not permitted"
	if review.Status.EvaluationError != "" {
		reason = fmt.Sprintf("%s: %s", reason, review.Status.EvaluationError)
	}
	err := apierrors.NewForbidden(
		gvr.GroupResource(),
		key.Name,
		errors.New(reason),
	)
	a.decisions[attrs] = err
	return err
}

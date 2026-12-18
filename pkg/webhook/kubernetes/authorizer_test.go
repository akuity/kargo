package webhook

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestRequesterAuthorizer(t *testing.T) {
	testGVR := schema.GroupVersionResource{
		Group:    "kargo.akuity.io",
		Version:  "v1alpha1",
		Resource: "stages",
	}
	testKey := client.ObjectKey{Namespace: "fake-project", Name: "fake-stage"}
	testUserInfo := authnv1.UserInfo{
		Username: "system:serviceaccount:fake-project:editor",
		UID:      "fake-uid",
		Groups:   []string{"fake-group"},
		Extra: map[string]authnv1.ExtraValue{
			"fake-key": {"fake-value"},
		},
	}
	testCases := []struct {
		name      string
		status    authzv1.SubjectAccessReviewStatus
		createErr error
		// reviews is how many reviews two identical calls should submit.
		reviews int
		assert  func(*testing.T, error)
	}{
		{
			name:      "error submitting review",
			createErr: errors.New("something went wrong"),
			reviews:   2,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "error submitting SubjectAccessReview")
				require.ErrorContains(t, err, "something went wrong")
				require.False(t, apierrors.IsForbidden(err))
			},
		},
		{
			name:    "allowed",
			status:  authzv1.SubjectAccessReviewStatus{Allowed: true},
			reviews: 1,
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "evaluation error without a decision",
			status: authzv1.SubjectAccessReviewStatus{
				EvaluationError: "authorizer unavailable",
			},
			reviews: 1,
			assert: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "authorizer unavailable")
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			name: "denied despite an evaluation error",
			status: authzv1.SubjectAccessReviewStatus{
				Denied:          true,
				EvaluationError: "authorizer unavailable",
			},
			reviews: 1,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			name:    "not allowed",
			reviews: 1,
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var reviews int
			a := NewRequesterAuthorizer(
				func(
					_ context.Context,
					obj client.Object,
					_ ...client.CreateOption,
				) error {
					reviews++
					review, ok := obj.(*authzv1.SubjectAccessReview)
					require.True(t, ok)
					require.Equal(
						t,
						authzv1.SubjectAccessReviewSpec{
							User:   testUserInfo.Username,
							UID:    testUserInfo.UID,
							Groups: testUserInfo.Groups,
							Extra: map[string]authzv1.ExtraValue{
								"fake-key": {"fake-value"},
							},
							ResourceAttributes: &authzv1.ResourceAttributes{
								Namespace:   testKey.Namespace,
								Verb:        "promote",
								Group:       testGVR.Group,
								Version:     testGVR.Version,
								Resource:    testGVR.Resource,
								Subresource: "fake-subresource",
								Name:        testKey.Name,
							},
						},
						review.Spec,
					)
					if testCase.createErr != nil {
						return testCase.createErr
					}
					review.Status = testCase.status
					return nil
				},
				testUserInfo,
			)
			authorize := func() error {
				return a.Authorize(
					t.Context(),
					"promote",
					testGVR,
					"fake-subresource",
					testKey,
				)
			}
			testCase.assert(t, authorize())
			// A decision is remembered; a failure to decide is not.
			testCase.assert(t, authorize())
			require.Equal(t, testCase.reviews, reviews)
		})
	}
}

package rolebinding

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

const (
	testProject                      = "fake-project"
	testManagementControllerUsername = "system:serviceaccount:kargo:kargo-management-controller"
	testAPIServerUsername            = "system:serviceaccount:kargo:kargo-api"
	testUsername                     = "system:serviceaccount:fake-project:editor"
)

func TestNewWebhook(t *testing.T) {
	cfg := libWebhook.Config{
		ManagementControllerUsername: testManagementControllerUsername,
	}
	kubeClient := fake.NewClientBuilder().Build()
	w := newWebhook(cfg, kubeClient, kubeClient)
	require.Equal(t, cfg, w.cfg)
	require.NotNil(t, w.reader)
	require.NotNil(t, w.createSubjectAccessReviewFn)
	require.NotNil(t, w.isRequestFromKargoControlplaneFn)
}

func TestHandle(t *testing.T) {
	editor := rbacv1.Subject{
		Kind:      rbacv1.ServiceAccountKind,
		Namespace: testProject,
		Name:      "editor",
	}
	other := rbacv1.Subject{
		Kind:      rbacv1.ServiceAccountKind,
		Namespace: testProject,
		Name:      "other",
	}
	adminRole := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     defaultroles.AdminRoleName,
	}
	customRole := rbacv1.RoleRef{
		APIGroup: rbacv1.GroupName,
		Kind:     "Role",
		Name:     "custom",
	}
	project := &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: testProject}}
	allowAll := func(authzv1.ResourceAttributes) (bool, string) {
		return true, ""
	}
	denyAll := func(authzv1.ResourceAttributes) (bool, string) {
		return false, ""
	}

	testCases := []struct {
		name string
		// op defaults to Create
		op       admissionv1.Operation
		username string
		roleRef  rbacv1.RoleRef
		// oldSubjects and newSubjects are the RoleBinding's subjects before
		// and after the write.
		oldSubjects []rbacv1.Subject
		newSubjects []rbacv1.Subject
		// rawNew, when set, replaces the encoded new object.
		rawNew  []byte
		objects []client.Object
		// decide answers each SubjectAccessReview. When nil, any
		// SubjectAccessReview fails the test.
		decide    func(authzv1.ResourceAttributes) (bool, string)
		reviewErr error
		assert    func(*testing.T, admission.Response)
	}{
		{
			name:     "delete is allowed",
			op:       admissionv1.Delete,
			username: testUsername,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "undecodable object is rejected",
			username: testUsername,
			rawNew:   []byte("not json"),
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.EqualValues(t, 400, resp.Result.Code)
			},
		},
		{
			name:        "update adding no subject is allowed",
			op:          admissionv1.Update,
			username:    testUsername,
			roleRef:     adminRole,
			oldSubjects: []rbacv1.Subject{editor, other},
			newSubjects: []rbacv1.Subject{other},
			objects:     []client.Object{project},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "API server binding to a default role's Role is allowed",
			username:    testAPIServerUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "management controller binding to a default role's Role is allowed",
			username:    testManagementControllerUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "binding to any other Role is left to Kubernetes",
			username:    testUsername,
			roleRef:     customRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "default role's name outside a Project is left to Kubernetes",
			username:    testUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "requester not holding what Kargo gives the role is denied",
			username:    testUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			decide:      denyAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(
					t,
					resp.Result.Message,
					"permissions the requester does not hold",
				)
			},
		},
		{
			name:        "update adding a subject is checked",
			op:          admissionv1.Update,
			username:    testUsername,
			roleRef:     adminRole,
			oldSubjects: []rbacv1.Subject{other},
			newSubjects: []rbacv1.Subject{other, editor},
			objects:     []client.Object{project},
			decide:      denyAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(
					t,
					resp.Result.Message,
					"permissions the requester does not hold",
				)
			},
		},
		{
			name:        "requester holding what Kargo gives the role may bind",
			username:    testUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			decide:      allowAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:        "failure to verify is a denial",
			username:    testUsername,
			roleRef:     adminRole,
			newSubjects: []rbacv1.Subject{editor},
			objects:     []client.Object{project},
			decide:      denyAll,
			reviewErr:   errors.New("something went wrong"),
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(t, resp.Result.Message, "could not verify")
				require.Contains(t, resp.Result.Message, "something went wrong")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, kargoapi.AddToScheme(scheme))
			// Cases share objects, and building a fake client sets their
			// ResourceVersion, so each parallel subtest needs its own copies.
			objects := make([]client.Object, len(testCase.objects))
			for i, obj := range testCase.objects {
				objCopy, ok := obj.DeepCopyObject().(client.Object)
				require.True(t, ok)
				objects[i] = objCopy
			}
			w := &webhook{
				cfg: libWebhook.Config{
					ManagementControllerUsername: testManagementControllerUsername,
				},
				reader: fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(objects...).
					Build(),
				createSubjectAccessReviewFn: func(
					_ context.Context,
					obj client.Object,
					_ ...client.CreateOption,
				) error {
					require.NotNil(
						t,
						testCase.decide,
						"unexpected SubjectAccessReview",
					)
					if testCase.reviewErr != nil {
						return testCase.reviewErr
					}
					review, ok := obj.(*authzv1.SubjectAccessReview)
					require.True(t, ok)
					require.Equal(t, testCase.username, review.Spec.User)
					require.Equal(
						t,
						testProject,
						review.Spec.ResourceAttributes.Namespace,
					)
					review.Status.Allowed, review.Status.EvaluationError =
						testCase.decide(*review.Spec.ResourceAttributes)
					return nil
				},
				isRequestFromKargoControlplaneFn: libWebhook.IsRequestFromKargoControlplane(
					regexp.MustCompile(
						`^system:serviceaccount:kargo:(kargo-api|kargo-controller)$`,
					),
				),
			}
			op := testCase.op
			if op == "" {
				op = admissionv1.Create
			}
			req := admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Operation: op,
					Namespace: testProject,
					Name:      "fake-binding",
					UserInfo:  authnv1.UserInfo{Username: testCase.username},
				},
			}
			if op != admissionv1.Delete {
				req.Object.Raw = testCase.rawNew
				if req.Object.Raw == nil {
					req.Object.Raw = rawRoleBinding(
						t,
						testCase.roleRef,
						testCase.newSubjects,
					)
				}
			}
			if op != admissionv1.Create {
				req.OldObject.Raw = rawRoleBinding(
					t,
					testCase.roleRef,
					testCase.oldSubjects,
				)
			}
			testCase.assert(t, w.Handle(t.Context(), req))
		})
	}
}

func TestSubjectsAdded(t *testing.T) {
	a := rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Namespace: "ns", Name: "a"}
	b := rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Namespace: "ns", Name: "b"}
	testCases := []struct {
		name     string
		existing []rbacv1.Subject
		updated  []rbacv1.Subject
		expected bool
	}{
		{name: "both empty"},
		{name: "unchanged", existing: []rbacv1.Subject{a}, updated: []rbacv1.Subject{a}},
		{name: "reordered", existing: []rbacv1.Subject{a, b}, updated: []rbacv1.Subject{b, a}},
		{name: "removed", existing: []rbacv1.Subject{a, b}, updated: []rbacv1.Subject{a}},
		{name: "added", existing: []rbacv1.Subject{a}, updated: []rbacv1.Subject{a, b}, expected: true},
		{name: "replaced", existing: []rbacv1.Subject{a}, updated: []rbacv1.Subject{b}, expected: true},
		{
			name:     "same name as a different kind",
			existing: []rbacv1.Subject{a},
			updated:  []rbacv1.Subject{{Kind: rbacv1.UserKind, Name: "a"}},
			expected: true,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(
				t,
				testCase.expected,
				subjectsAdded(testCase.existing, testCase.updated),
			)
		})
	}
}

func rawRoleBinding(
	t *testing.T,
	roleRef rbacv1.RoleRef,
	subjects []rbacv1.Subject,
) []byte {
	t.Helper()
	raw, err := json.Marshal(&rbacv1.RoleBinding{
		TypeMeta: metav1.TypeMeta{
			APIVersion: rbacv1.SchemeGroupVersion.String(),
			Kind:       "RoleBinding",
		},
		ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "fake-binding"},
		RoleRef:    roleRef,
		Subjects:   subjects,
	})
	require.NoError(t, err)
	return raw
}

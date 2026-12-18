package serviceaccount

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

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

const (
	testProject                      = "fake-project"
	testManagementControllerUsername = "system:serviceaccount:kargo:kargo-management-controller"
	testAPIServerUsername            = "system:serviceaccount:kargo:kargo-api"
	testUsername                     = "system:serviceaccount:fake-project:editor"
	testClaims                       = `{"email":["alice@example.com"]}`
	testMoreClaims                   = `{"email":["alice@example.com","bob@example.com"]}`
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
	secretsRule := rbacv1.PolicyRule{
		APIGroups: []string{""},
		Resources: []string{"secrets"},
		Verbs:     []string{"get"},
	}
	// A custom role holding one rule
	customRole := []client.Object{
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "custom"},
			Rules:      []rbacv1.PolicyRule{secretsRule},
		},
		&rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Namespace: testProject, Name: "custom"},
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     "custom",
			},
			Subjects: []rbacv1.Subject{{
				Kind:      rbacv1.ServiceAccountKind,
				Namespace: testProject,
				Name:      "custom",
			}},
		},
	}
	allowAll := func(authzv1.ResourceAttributes) (bool, string) {
		return true, ""
	}
	denyAll := func(authzv1.ResourceAttributes) (bool, string) {
		return false, ""
	}

	testCases := []struct {
		name string
		// op defaults to Update
		op       admissionv1.Operation
		username string
		saName   string
		// oldAnnotations and newAnnotations are the ServiceAccount's
		// annotations before and after the write.
		oldAnnotations map[string]string
		newAnnotations map[string]string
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
			saName:   "custom",
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "undecodable object is rejected",
			username: testUsername,
			saName:   "custom",
			rawNew:   []byte("not json"),
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.EqualValues(t, 400, resp.Result.Code)
			},
		},
		{
			name:           "update leaving claims alone is allowed",
			username:       testUsername,
			saName:         "custom",
			oldAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			newAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaims: testClaims,
				"unrelated":                     "value",
			},
			objects: customRole,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "update leaving unreadable claims alone is allowed",
			username: testUsername,
			saName:   "custom",
			oldAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaims: "not json",
			},
			newAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaims: "not json",
				"unrelated":                     "value",
			},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "create without claims is allowed",
			op:       admissionv1.Create,
			username: testUsername,
			saName:   "custom",
			objects:  customRole,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "unreadable new claims are denied",
			username: testUsername,
			saName:   "custom",
			newAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaims: "not json",
			},
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(
					t,
					resp.Result.Message,
					"error reading claim annotations",
				)
			},
		},
		{
			name:           "removing claims is allowed",
			username:       testUsername,
			saName:         "custom",
			oldAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testMoreClaims},
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:     "re-encoding claims without adding any is allowed",
			username: testUsername,
			saName:   "custom",
			oldAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaimNamePrefix + "email": "alice@example.com",
			},
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:           "API server adding claims is allowed",
			username:       testAPIServerUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:           "management controller adding claims is allowed",
			op:             admissionv1.Create,
			username:       testManagementControllerUsername,
			saName:         defaultroles.AdminRoleName,
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:           "requester holding what the role grants may add claims",
			username:       testUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			decide:         allowAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:           "requester not holding what the role grants is denied",
			username:       testUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			decide:         denyAll,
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
			name:     "adding a legacy claim annotation is checked",
			username: testUsername,
			saName:   "custom",
			newAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaimNamePrefix + "email": "alice@example.com",
			},
			objects: customRole,
			decide:  denyAll,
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
			name:     "unreadable existing claims count as none",
			username: testUsername,
			saName:   "custom",
			oldAnnotations: map[string]string{
				rbacapi.AnnotationKeyOIDCClaims: "not json",
			},
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			decide:         denyAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
			},
		},
		{
			name:           "create with claims is checked",
			op:             admissionv1.Create,
			username:       testUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			decide:         denyAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
			},
		},
		{
			// The default role's Role and RoleBinding are absent, as they are
			// between an attacker deleting them and the management controller
			// restoring them.
			name:           "default role is checked against what Kargo gives it",
			username:       testUsername,
			saName:         defaultroles.AdminRoleName,
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects: []client.Object{
				&kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: testProject}},
			},
			decide: denyAll,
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
			// A Project of the namespace's name would take the namespace over,
			// ServiceAccount and all.
			name:           "default role in a namespace awaiting a Project is checked",
			username:       testUsername,
			saName:         defaultroles.AdminRoleName,
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects: []client.Object{&corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProject,
					Labels: map[string]string{
						kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
					},
				},
			}},
			decide: denyAll,
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
			},
		},
		{
			name:           "default role name outside a Project confers nothing",
			username:       testUsername,
			saName:         defaultroles.AdminRoleName,
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			assert: func(t *testing.T, resp admission.Response) {
				require.True(t, resp.Allowed)
			},
		},
		{
			name:           "failure to verify is a denial",
			username:       testUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			reviewErr:      errors.New("something went wrong"),
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(t, resp.Result.Message, "could not verify")
				require.Contains(t, resp.Result.Message, "something went wrong")
			},
		},
		{
			name:           "evaluation error without an allowed review is a denial",
			username:       testUsername,
			saName:         "custom",
			newAnnotations: map[string]string{rbacapi.AnnotationKeyOIDCClaims: testClaims},
			objects:        customRole,
			decide: func(authzv1.ResourceAttributes) (bool, string) {
				return false, "authorizer unavailable"
			},
			assert: func(t *testing.T, resp admission.Response) {
				require.False(t, resp.Allowed)
				require.Contains(
					t,
					resp.Result.Message,
					"permissions the requester does not hold",
				)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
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
					WithScheme(testScheme(t)).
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
			if testCase.reviewErr != nil && testCase.decide == nil {
				testCase.decide = denyAll
			}
			op := testCase.op
			if op == "" {
				op = admissionv1.Update
			}
			req := admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					Operation: op,
					Namespace: testProject,
					Name:      testCase.saName,
					UserInfo:  authnv1.UserInfo{Username: testCase.username},
				},
			}
			if op != admissionv1.Delete {
				req.Object.Raw = testCase.rawNew
				if req.Object.Raw == nil {
					req.Object.Raw = rawServiceAccount(
						t,
						testCase.saName,
						testCase.newAnnotations,
					)
				}
			}
			if op != admissionv1.Create {
				req.OldObject.Raw = rawServiceAccount(
					t,
					testCase.saName,
					testCase.oldAnnotations,
				)
			}
			testCase.assert(t, w.Handle(t.Context(), req))
		})
	}
}

func TestClaimAnnotations(t *testing.T) {
	require.Equal(
		t,
		map[string]string{
			rbacapi.AnnotationKeyOIDCClaims:                    testClaims,
			rbacapi.AnnotationKeyOIDCClaimNamePrefix + "email": "a@example.com",
		},
		claimAnnotations(map[string]string{
			rbacapi.AnnotationKeyOIDCClaims:                    testClaims,
			rbacapi.AnnotationKeyOIDCClaimNamePrefix + "email": "a@example.com",
			rbacapi.AnnotationKeyManaged:                       "true",
			"unrelated":                                        "value",
		}),
	)
	require.Empty(t, claimAnnotations(nil))
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))
	return scheme
}

func rawServiceAccount(
	t *testing.T,
	name string,
	annotations map[string]string,
) []byte {
	t.Helper()
	raw, err := json.Marshal(&corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ServiceAccount"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   testProject,
			Name:        name,
			Annotations: annotations,
		},
	})
	require.NoError(t, err)
	return raw
}

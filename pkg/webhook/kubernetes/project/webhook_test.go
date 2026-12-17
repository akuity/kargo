package project

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

func Test_webhook_Default(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))

	const testProjectName = "test-project"
	const testUsername = "alice"
	testNs := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
		},
	}
	erroringReader := fake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(
				context.Context,
				client.WithWatch,
				client.ObjectKey,
				client.Object,
				...client.GetOption,
			) error {
				return errors.New("something went wrong")
			},
		}).
		Build()

	tests := []struct {
		name             string
		noRequest        bool
		operation        admissionv1.Operation
		oldObject        runtime.RawExtension
		objects          []client.Object
		apiReader        client.Reader
		fromControlplane bool
		project          *kargoapi.Project
		assertions       func(*testing.T, *kargoapi.Project, error)
	}{
		{
			name:      "no admission request in context",
			noRequest: true,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, _ *kargoapi.Project, err error) {
				require.True(t, apierrors.IsInternalError(err))
			},
		},
		{
			name:      "create when namespace does not exist",
			operation: admissionv1.Create,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					kargoapi.AnnotationValueTrue,
					project.Annotations[kargoapi.AnnotationKeyNamespaceCreated],
				)
			},
		},
		{
			name:      "create when namespace exists",
			operation: admissionv1.Create,
			objects:   []client.Object{testNs},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.NotContains(
					t,
					project.Annotations,
					kargoapi.AnnotationKeyNamespaceCreated,
				)
			},
		},
		{
			name:      "create when namespace exists and client supplied the annotation",
			operation: admissionv1.Create,
			objects:   []client.Object{testNs},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
					Annotations: map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.NotContains(
					t,
					project.Annotations,
					kargoapi.AnnotationKeyNamespaceCreated,
				)
			},
		},
		{
			name:      "create with generateName",
			operation: admissionv1.Create,
			// The namespace must not be looked up at all.
			apiReader: erroringReader,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					GenerateName: "test-",
					Annotations: map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.NotContains(
					t,
					project.Annotations,
					kargoapi.AnnotationKeyNamespaceCreated,
				)
			},
		},
		{
			name:      "create with error getting namespace",
			operation: admissionv1.Create,
			apiReader: erroringReader,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, _ *kargoapi.Project, err error) {
				require.True(t, apierrors.IsInternalError(err))
				require.ErrorContains(t, err, "something went wrong")
			},
		},
		{
			name:      "create from outside the control plane",
			operation: admissionv1.Create,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
					Annotations: map[string]string{
						kargoapi.AnnotationKeyCreateActor: "email:bob@example.com",
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					kargoapi.EventActorKubernetesUserPrefix+testUsername,
					project.Annotations[kargoapi.AnnotationKeyCreateActor],
				)
			},
		},
		{
			name:             "create from the control plane",
			operation:        admissionv1.Create,
			fromControlplane: true,
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
					Annotations: map[string]string{
						kargoapi.AnnotationKeyCreateActor: "email:bob@example.com",
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					"email:bob@example.com",
					project.Annotations[kargoapi.AnnotationKeyCreateActor],
				)
			},
		},
		{
			name:      "update with error decoding old object",
			operation: admissionv1.Update,
			oldObject: runtime.RawExtension{Raw: []byte("{")},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, _ *kargoapi.Project, err error) {
				require.True(t, apierrors.IsInternalError(err))
			},
		},
		{
			name:      "update that removes annotations",
			operation: admissionv1.Update,
			oldObject: runtime.RawExtension{
				Object: &kargoapi.Project{
					ObjectMeta: metav1.ObjectMeta{
						Name: testProjectName,
						Annotations: map[string]string{
							kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
							kargoapi.AnnotationKeyCreateActor:      "email:bob@example.com",
						},
					},
				},
			},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
						kargoapi.AnnotationKeyCreateActor:      "email:bob@example.com",
					},
					project.Annotations,
				)
			},
		},
		{
			name:      "update that adds annotations",
			operation: admissionv1.Update,
			oldObject: runtime.RawExtension{
				Object: &kargoapi.Project{
					ObjectMeta: metav1.ObjectMeta{Name: testProjectName},
				},
			},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
					Annotations: map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
						kargoapi.AnnotationKeyCreateActor:      "email:mallory@example.com",
						"example.com/unrelated":                "value",
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					map[string]string{"example.com/unrelated": "value"},
					project.Annotations,
				)
			},
		},
		{
			name:      "update that changes annotations",
			operation: admissionv1.Update,
			oldObject: runtime.RawExtension{
				Object: &kargoapi.Project{
					ObjectMeta: metav1.ObjectMeta{
						Name: testProjectName,
						Annotations: map[string]string{
							kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
							kargoapi.AnnotationKeyCreateActor:      "email:bob@example.com",
						},
					},
				},
			},
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
					Annotations: map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: "false",
						kargoapi.AnnotationKeyCreateActor:      "email:mallory@example.com",
					},
				},
			},
			assertions: func(t *testing.T, project *kargoapi.Project, err error) {
				require.NoError(t, err)
				require.Equal(
					t,
					map[string]string{
						kargoapi.AnnotationKeyNamespaceCreated: kargoapi.AnnotationValueTrue,
						kargoapi.AnnotationKeyCreateActor:      "email:bob@example.com",
					},
					project.Annotations,
				)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiReader := tt.apiReader
			if apiReader == nil {
				apiReader = fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(tt.objects...).
					Build()
			}
			w := &webhook{
				apiReader: apiReader,
				decoder:   admission.NewDecoder(scheme),
				isRequestFromKargoControlplaneFn: func(admission.Request) bool {
					return tt.fromControlplane
				},
			}

			// controller-runtime leaves the old object undecoded, so it reaches
			// the webhook as raw bytes.
			if tt.oldObject.Object != nil {
				data, err := json.Marshal(tt.oldObject.Object)
				require.NoError(t, err)
				tt.oldObject = runtime.RawExtension{Raw: data}
			}

			ctx := t.Context()
			if !tt.noRequest {
				ctx = admission.NewContextWithRequest(ctx, admission.Request{
					AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: tt.operation,
						UserInfo:  authnv1.UserInfo{Username: testUsername},
						OldObject: tt.oldObject,
					},
				})
			}

			err := w.Default(ctx, tt.project)
			tt.assertions(t, tt.project, err)
		})
	}
}

func Test_webhook_ValidateCreate(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))

	testProjectName := "test-project"
	deletionTimestamp := metav1.Now()
	testNs := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
		},
	}
	testNsNoLabel := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
		},
	}
	testNsTerminating := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
			DeletionTimestamp: &deletionTimestamp,
			Finalizers:        []string{"kubernetes"},
		},
	}

	tests := []struct {
		name       string
		project    *kargoapi.Project
		objects    []client.Object
		isDryRun   bool
		assertions func(*testing.T, admission.Warnings, error)
	}{
		{
			name: "valid project",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			assertions: func(t *testing.T, warnings admission.Warnings, err error) {
				assert.Empty(t, warnings)
				assert.NoError(t, err)
			},
		},
		{
			name: "namespace exists with project label",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNs},
			assertions: func(t *testing.T, warnings admission.Warnings, err error) {
				assert.Empty(t, warnings)
				assert.NoError(t, err)
			},
		},
		{
			name: "namespace exists but without project label",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNsNoLabel},
			assertions: func(t *testing.T, warnings admission.Warnings, err error) {
				assert.Empty(t, warnings)
				require.Error(t, err)

				var statusErr *apierrors.StatusError
				require.True(t, errors.As(err, &statusErr))

				assert.Equal(t, metav1.StatusReasonConflict, statusErr.ErrStatus.Reason)
				assert.Contains(t, statusErr.ErrStatus.Message, "not labeled as a Project namespace")
			},
		},
		{
			name: "namespace is terminating",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNsTerminating},
			assertions: func(t *testing.T, warnings admission.Warnings, err error) {
				assert.Empty(t, warnings)
				require.Error(t, err)

				var statusErr *apierrors.StatusError
				require.True(t, errors.As(err, &statusErr))

				assert.Equal(t, metav1.StatusReasonConflict, statusErr.ErrStatus.Reason)
				assert.Contains(t, statusErr.ErrStatus.Message, "being terminated")
			},
		},
		{
			name: "dry run request",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			isDryRun: true,
			assertions: func(t *testing.T, warnings admission.Warnings, err error) {
				assert.Empty(t, warnings)
				assert.NoError(t, err)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.objects...).
				Build()

			w := &webhook{
				client: c,
				cfg:    libWebhook.Config{KargoNamespace: "kargo-system"},
			}

			ctx := admission.NewContextWithRequest(t.Context(), admission.Request{
				AdmissionRequest: admissionv1.AdmissionRequest{
					DryRun: &tt.isDryRun,
				},
			})

			warnings, err := w.ValidateCreate(ctx, tt.project)
			tt.assertions(t, warnings, err)
		})
	}
}

func Test_webhook_ValidateUpdate(t *testing.T) {
	w := &webhook{}

	project := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-project",
		},
	}

	warnings, err := w.ValidateUpdate(t.Context(), project, project)
	assert.Empty(t, warnings)
	assert.NoError(t, err)
}

func Test_webhook_ValidateDelete(t *testing.T) {
	w := &webhook{}

	project := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-project",
		},
	}

	warnings, err := w.ValidateDelete(t.Context(), project)
	assert.Empty(t, warnings)
	assert.NoError(t, err)
}

func Test_webhook_ensureNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))

	testProjectName := "test-project"
	deletionTimestamp := metav1.Now()
	testNs := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
		},
	}
	testNsNoLabel := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
		},
	}
	testNsTerminating := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: testProjectName,
			Labels: map[string]string{
				kargoapi.LabelKeyProject: kargoapi.LabelValueTrue,
			},
			DeletionTimestamp: &deletionTimestamp,
			Finalizers:        []string{"kubernetes"},
		},
	}

	tests := []struct {
		name       string
		project    *kargoapi.Project
		objects    []client.Object
		assertions func(*testing.T, error)
	}{
		{
			name: "namespace does not exist, should create",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{}, // No namespace exists yet
			assertions: func(t *testing.T, err error) {
				assert.NoError(t, err)
			},
		},
		{
			name: "namespace exists with project label, no conflict",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNs},
			assertions: func(t *testing.T, err error) {
				assert.NoError(t, err)
			},
		},
		{
			name: "namespace exists without project label, conflict",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNsNoLabel},
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				var statusErr *apierrors.StatusError
				require.True(t, errors.As(err, &statusErr))
				assert.Equal(t, metav1.StatusReasonConflict, statusErr.ErrStatus.Reason)
				assert.Contains(t, statusErr.ErrStatus.Message, "not labeled as a Project namespace")
			},
		},
		{
			name: "namespace is terminating",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{testNsTerminating},
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				var statusErr *apierrors.StatusError
				require.True(t, errors.As(err, &statusErr))
				assert.Equal(t, metav1.StatusReasonConflict, statusErr.ErrStatus.Reason)
				assert.Contains(t, statusErr.ErrStatus.Message, "being terminated")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.objects...).
				Build()

			w := &webhook{
				client: c,
			}

			err := w.ensureNamespace(t.Context(), tt.project)
			tt.assertions(t, err)
		})
	}
}

func Test_webhook_ensureProjectAdminPermissions(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, kargoapi.AddToScheme(scheme))

	testProjectName := "test-project"
	kargoNamespace := "kargo-system"

	roleBindingName := "kargo-project-admin"
	existingRoleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      roleBindingName,
			Namespace: testProjectName,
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
				Namespace: kargoNamespace,
			},
			{
				Kind:      "ServiceAccount",
				Name:      "kargo-admin",
				Namespace: kargoNamespace,
			},
		},
	}

	tests := []struct {
		name       string
		project    *kargoapi.Project
		objects    []client.Object
		assertions func(*testing.T, error, client.Client)
	}{
		{
			name: "role binding does not exist, should create",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{},
			assertions: func(t *testing.T, err error, c client.Client) {
				assert.NoError(t, err)

				// Check role binding creation
				rb := &rbacv1.RoleBinding{}
				err = c.Get(t.Context(), client.ObjectKey{
					Name:      roleBindingName,
					Namespace: testProjectName,
				}, rb)
				assert.NoError(t, err)
				assert.Len(t, rb.Subjects, 2)
				assert.Equal(t, "kargo-api", rb.Subjects[0].Name)
				assert.Equal(t, "kargo-admin", rb.Subjects[1].Name)
				assert.Equal(t, kargoNamespace, rb.Subjects[0].Namespace)
			},
		},
		{
			name: "role binding already exists",
			project: &kargoapi.Project{
				ObjectMeta: metav1.ObjectMeta{
					Name: testProjectName,
				},
			},
			objects: []client.Object{existingRoleBinding},
			assertions: func(t *testing.T, err error, _ client.Client) {
				assert.NoError(t, err)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tt.objects...).
				Build()

			w := &webhook{
				client: c,
				cfg:    libWebhook.Config{KargoNamespace: kargoNamespace},
			}

			err := w.ensureProjectAdminPermissions(t.Context(), tt.project)
			tt.assertions(t, err, c)
		})
	}
}

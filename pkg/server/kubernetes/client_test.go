package kubernetes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authnv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	libClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/akuity/kargo/pkg/server/auth/authz"
	"github.com/akuity/kargo/pkg/server/user"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestSetOptionsDefaults(t *testing.T) {
	opts, err := setOptionsDefaults(ClientOptions{})
	require.NoError(t, err)
	// NewInternalClient is intentionally left nil; NewClient builds a real
	// cluster on the default path and only calls this hook when a test sets it.
	require.Nil(t, opts.NewInternalClient)
	require.NotNil(t, opts.Scheme)
}

func TestNewClient(t *testing.T) {
	testInternalClient := fake.NewClientBuilder().Build()
	c, err := NewClient(
		t.Context(),
		&rest.Config{},
		ClientOptions{
			// Override this because the default behavior will fail without real REST
			// config.
			NewInternalClient: func(
				context.Context,
				*rest.Config,
				*runtime.Scheme,
				string,
			) (libClient.WithWatch, error) {
				return testInternalClient, nil
			},
		},
	)
	require.NoError(t, err)
	require.NotNil(t, c)
	client, ok := c.(*client)
	require.True(t, ok)
	require.Equal(t, testInternalClient, client.internalClient)
	require.NotNil(t, client.getAuthorizedClientFn)
}

func TestAllClientOperations(t *testing.T) {
	getOp := func(client *client) error {
		return client.Get(
			t.Context(),
			types.NamespacedName{
				Namespace: "test-namespace",
				Name:      "test-name",
			},
			&corev1.Pod{},
		)
	}

	listOp := func(client *client) error {
		return client.List(
			t.Context(),
			&corev1.PodList{},
			libClient.InNamespace("test-namespace"),
		)
	}

	createOp := func(client *client) error {
		return client.Create(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
		)
	}

	deleteOp := func(client *client) error {
		return client.Delete(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
		)
	}

	updateOp := func(client *client) error {
		return client.Update(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
		)
	}

	patchOp := func(client *client) error {
		return client.Patch(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
			libClient.MergeFrom(&corev1.Pod{}),
		)
	}

	deleteAllOp := func(client *client) error {
		return client.DeleteAllOf(
			t.Context(),
			&corev1.Pod{},
			libClient.InNamespace("test-namespace"),
		)
	}

	updateStatusOp := func(client *client) error {
		return client.Status().Update(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
		)
	}

	patchStatusOp := func(client *client) error {
		return client.Status().Patch(
			t.Context(),
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "test-namespace",
					Name:      "test-name",
				},
			},
			libClient.MergeFrom(&corev1.Pod{}),
		)
	}

	watchOp := func(client *client) error {
		_, err := client.Watch(
			t.Context(),
			&corev1.PodList{},
			libClient.InNamespace("test-namespace"),
		)
		return err
	}

	testCases := []struct {
		name       string
		op         func(client *client) error
		allowed    bool
		assertions func(t *testing.T, err error)
	}{
		{
			name: "get unauthorized",
			op:   getOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "get authorized",
			op:      getOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "list unauthorized",
			op:   listOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "list authorized",
			op:      listOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},

		{
			name: "create unauthorized",
			op:   createOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "create authorized",
			op:      createOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},

		{
			name: "delete unauthorized",
			op:   deleteOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "delete authorized",
			op:      deleteOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "update unauthorized",
			op:   updateOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "update authorized",
			op:      updateOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "patch unauthorized",
			op:   patchOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "patch authorized",
			op:      patchOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "delete all of unauthorized",
			op:   deleteAllOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "delete all of authorized",
			op:      deleteAllOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},

		{
			name: "update status unauthorized",
			op:   updateStatusOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "update status authorized",
			op:      updateStatusOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "patch status unauthorized",
			op:   patchStatusOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "patch status authorized",
			op:      patchStatusOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.ErrorContains(t, err, "not found")
			},
		},

		{
			name: "watch unauthorized",
			op:   watchOp,
			assertions: func(t *testing.T, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},

		{
			name:    "watch authorized",
			op:      watchOp,
			allowed: true,
			assertions: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			c, err := NewClient(
				t.Context(),
				nil,
				ClientOptions{
					NewInternalClient: func(
						context.Context,
						*rest.Config,
						*runtime.Scheme,
						string,
					) (libClient.WithWatch, error) {
						return fake.NewClientBuilder().Build(), nil
					},
				},
			)
			require.NoError(t, err)
			client, ok := c.(*client)
			require.True(t, ok)
			if !testCase.allowed {
				client.getAuthorizedClientFn = func(
					context.Context,
					libClient.WithWatch,
					string,
					schema.GroupVersionResource,
					string,
					libClient.ObjectKey,
				) (libClient.WithWatch, error) {
					return nil, errors.New("not allowed")
				}
			} else {
				client.getAuthorizedClientFn = func(
					context.Context,
					libClient.WithWatch,
					string,
					schema.GroupVersionResource,
					string,
					libClient.ObjectKey,
				) (libClient.WithWatch, error) {
					return client.internalClient, nil
				}
			}
			testCase.assertions(t, testCase.op(client))
		})
	}
}

func TestGetAuthorizedClient(t *testing.T) {
	testInternalClient := fake.NewClientBuilder().Build()

	testKubernetesUser := authnv1.UserInfo{
		Username: "system:serviceaccount:kargo-demo:ci-bot",
		UID:      "abc-123",
		Groups:   []string{"system:serviceaccounts", "system:authenticated"},
		Extra:    map[string]authnv1.ExtraValue{"authentication.kubernetes.io/pod-name": {"fake-pod"}},
	}

	// reviewingClient returns a client that asserts the SubjectAccessReview it is
	// asked to create describes testKubernetesUser, and answers with allowed.
	reviewingClient := func(t *testing.T, allowed bool) libClient.WithWatch {
		scheme := runtime.NewScheme()
		require.NoError(t, authv1.AddToScheme(scheme))
		return fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(
			interceptor.Funcs{
				Create: func(
					_ context.Context,
					_ libClient.WithWatch,
					obj libClient.Object,
					_ ...libClient.CreateOption,
				) error {
					review, ok := obj.(*authv1.SubjectAccessReview)
					require.True(t, ok)
					require.Equal(t, testKubernetesUser.Username, review.Spec.User)
					require.Equal(t, testKubernetesUser.UID, review.Spec.UID)
					require.Equal(t, testKubernetesUser.Groups, review.Spec.Groups)
					require.Equal(
						t,
						authv1.ExtraValue{"fake-pod"},
						review.Spec.Extra["authentication.kubernetes.io/pod-name"],
					)
					review.Status.Allowed = allowed
					return nil
				},
			},
		).Build()
	}

	testCases := []struct {
		name string
		// internalClient, when nil, defaults to testInternalClient.
		internalClient libClient.WithWatch
		identity       user.Identity
		assert         func(*testing.T, libClient.Client, error)
	}{
		{
			name: "no context-bound identity",
			assert: func(t *testing.T, _ libClient.Client, err error) {
				require.Error(t, err)
				require.Equal(t, "not allowed", err.Error())
			},
		},
		{
			name:     "admin user",
			identity: user.Admin{},
			assert: func(t *testing.T, client libClient.Client, err error) {
				require.NoError(t, err)
				require.Same(t, testInternalClient, client)
			},
		},
		{
			// Mapped to no ServiceAccount: there is no subject to review.
			name:     "sso user without ServiceAccounts",
			identity: user.OIDCUser{Claims: map[string]any{"sub": "test-user"}},
			assert: func(t *testing.T, _ libClient.Client, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
		{
			// A token Kubernetes recognized, whose identity Kubernetes also
			// authorizes.
			name:           "Kubernetes-verified user, permitted",
			internalClient: reviewingClient(t, true),
			identity:       user.KubernetesUser{UserInfo: testKubernetesUser},
			assert: func(t *testing.T, client libClient.Client, err error) {
				require.NoError(t, err)
				require.NotNil(t, client)
			},
		},
		{
			name:           "Kubernetes-verified user, not permitted",
			internalClient: reviewingClient(t, false),
			identity:       user.KubernetesUser{UserInfo: testKubernetesUser},
			assert: func(t *testing.T, _ libClient.Client, err error) {
				require.True(t, apierrors.IsForbidden(err))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := t.Context()
			if testCase.identity != nil {
				ctx = user.ContextWithIdentity(ctx, testCase.identity)
			}
			internalClient := testCase.internalClient
			if internalClient == nil {
				internalClient = testInternalClient
			}
			client, err := getAuthorizedClient(authz.NewAuthorizer(internalClient))(
				ctx,
				internalClient,
				"", // Verb doesn't matter for these tests
				schema.GroupVersionResource{},
				"",                    // Subresource doesn't matter for these tests
				libClient.ObjectKey{}, // Object key doesn't matter for these tests
			)
			testCase.assert(t, client, err)
		})
	}
}

// twoSubjects stands in for an OIDC user mapped to two ServiceAccounts.
type twoSubjects struct{ user.KubernetesUser }

func (twoSubjects) Subjects(authv1.ResourceAttributes) []user.Subject {
	return []user.Subject{{Username: "refused"}, {Username: "allowed"}}
}

type authorizerFunc func(user.Subject) (bool, error)

func (f authorizerFunc) Authorize(
	_ context.Context,
	subject user.Subject,
	_ authv1.ResourceAttributes,
) (bool, error) {
	return f(subject)
}

func TestGetAuthorizedClient_refusedSubject(t *testing.T) {
	t.Parallel()
	internalClient := fake.NewClientBuilder().Build()
	// A subject refused without a decision does not stop the next one from
	// being tried.
	authorizer := authorizerFunc(func(s user.Subject) (bool, error) {
		if s.Username == "refused" {
			return false, apierrors.NewForbidden(
				schema.GroupResource{},
				"",
				errors.New("authorization evaluation error"),
			)
		}
		return true, nil
	})
	ctx := user.ContextWithIdentity(t.Context(), twoSubjects{})
	client, err := getAuthorizedClient(authorizer)(
		ctx,
		internalClient,
		"get",
		schema.GroupVersionResource{},
		"",
		libClient.ObjectKey{},
	)
	require.NoError(t, err)
	require.Same(t, internalClient, client)
}

func TestConfigureQPSBurst(t *testing.T) {

	const exemptUID = "exempt-uid"
	testCases := []struct {
		name          string
		pathPrefix    string // a server URL with a path, as behind a proxy
		matched       string // the matched priority level's UID; "" when APF is disabled
		status        int
		body          string
		hangs         bool
		down          bool
		expectedQPS   float32
		expectedBurst int
	}{
		{
			name:          "PriorityAndFairness limits the client",
			matched:       "workload-low-uid",
			status:        http.StatusOK,
			body:          `{"metadata":{"name":"exempt","uid":"exempt-uid"}}`,
			expectedQPS:   -1,
			expectedBurst: -1,
		},
		{
			name:          "PriorityAndFairness limits the client, server URL with a path",
			pathPrefix:    "/proxy",
			matched:       "workload-low-uid",
			status:        http.StatusOK,
			body:          `{"metadata":{"name":"exempt","uid":"exempt-uid"}}`,
			expectedQPS:   -1,
			expectedBurst: -1,
		},
		{
			name:          "client is exempt",
			matched:       exemptUID,
			status:        http.StatusOK,
			body:          `{"metadata":{"name":"exempt","uid":"exempt-uid"}}`,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "client may not read the exempt priority level",
			matched:       "workload-low-uid",
			status:        http.StatusForbidden,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "unexpected status",
			matched:       "workload-low-uid",
			status:        http.StatusInternalServerError,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "no UID in the response",
			matched:       "workload-low-uid",
			status:        http.StatusOK,
			body:          `{"metadata":{"name":"exempt"}}`,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "PriorityAndFairness disabled",
			status:        http.StatusOK,
			body:          `{"metadata":{"name":"exempt","uid":"exempt-uid"}}`,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "API server hangs",
			hangs:         true,
			expectedQPS:   50,
			expectedBurst: 300,
		},
		{
			name:          "API server unreachable",
			down:          true,
			expectedQPS:   50,
			expectedBurst: 300,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if testCase.hangs {
					<-release
					return
				}
				if r.Method != http.MethodGet || r.URL.Path != testCase.pathPrefix+exemptPriorityLevelPath {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if testCase.matched != "" {
					w.Header().Set(flowcontrolv1.ResponseHeaderMatchedPriorityLevelConfigurationUID, testCase.matched)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(testCase.status)
				_, _ = w.Write([]byte(testCase.body))
			}))
			defer srv.Close()
			defer close(release) // before Close, which waits for the hanging handler
			if testCase.down {
				srv.Close()
			}
			cfg := &rest.Config{Host: srv.URL + testCase.pathPrefix}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			ConfigureQPSBurst(ctx, cfg, 50, 300)
			require.Equal(t, testCase.expectedQPS, cfg.QPS)
			require.Equal(t, testCase.expectedBurst, cfg.Burst)
		})
	}
}

func TestGetRestConfig_tracing(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://kube.example.com
contexts:
- name: c
  context:
    cluster: c
current-context: c
`), 0o600))
	telemetrytest.RecordSpans(t)
	for _, testCase := range []struct {
		categories string
		wrapped    bool
	}{
		{categories: "default", wrapped: false},
		{categories: "k8s", wrapped: true},
	} {
		t.Run(testCase.categories, func(t *testing.T) {
			telemetrytest.SetCategories(t, testCase.categories)
			cfg, err := GetRestConfig(context.Background(), path)
			require.NoError(t, err)
			require.Equal(t, "https://kube.example.com", cfg.Host)
			require.Equal(t, testCase.wrapped, cfg.WrapTransport != nil)
		})
	}
}

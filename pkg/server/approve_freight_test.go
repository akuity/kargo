package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authnv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/user"
)

func Test_server_approveFreight(t *testing.T) {
	const testStageName = "fake-stage"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name: "fake-project",
		},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testProject.Name,
		},
		Alias: "fake-alias",
	}
	baseURL := "/v1beta1/projects/" + testProject.Name + "/freight/"
	allowAll := func(_ *testing.T, s *server) {
		s.authorizeFn = func(
			context.Context,
			string,
			schema.GroupVersionResource,
			string,
			client.ObjectKey,
		) error {
			return nil
		}
	}

	approveTime := time.Now().UTC()
	approveTimestamp := strconv.FormatInt(approveTime.UnixMicro(), 10)

	approves := func(context.Context, string, string, string, time.Time) error {
		return nil
	}
	notFoundStorage := &mockFreightStorage{
		ApproveFreightFun: func(context.Context, string, string, string, time.Time) error {
			return apierrors.NewNotFound(
				kargoapi.GroupVersion.WithResource("freights").GroupResource(),
				testFreight.Name,
			)
		},
	}
	forbiddenStorage := &mockFreightStorage{ApproveFreightFun: approves}
	byNameStorage := &mockFreightStorage{ApproveFreightFun: approves}
	byAliasStorage := &mockFreightStorage{ApproveFreightFun: approves}
	withTimeStorage := &mockFreightStorage{ApproveFreightFun: approves}
	badRequestStorage := &mockFreightStorage{
		ApproveFreightFun: func(context.Context, string, string, string, time.Time) error {
			return apierrors.NewBadRequest("does not request Freight from origin")
		},
	}
	stageNotFoundStorage := &mockFreightStorage{
		ApproveFreightFun: func(context.Context, string, string, string, time.Time) error {
			return apierrors.NewNotFound(
				kargoapi.GroupVersion.WithResource("stages").GroupResource(),
				testStageName,
			)
		},
	}
	failingStorage := &mockFreightStorage{
		ApproveFreightFun: func(context.Context, string, string, string, time.Time) error {
			return errors.New("something went wrong")
		},
	}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost, baseURL+testFreight.Name+"/approve?stage="+testStageName,
		[]restTestCase{
			{
				name:          "Project not found",
				clientBuilder: fake.NewClientBuilder(),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:          "stage query parameter missing",
				url:           baseURL + testFreight.Name + "/approve",
				clientBuilder: fake.NewClientBuilder().WithObjects(testProject),
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "stage query parameter is required")
				},
			},
			{
				name: "not authorized to approve (not authorized to promote)",
				clientBuilder: fake.NewClientBuilder().
					WithObjects(testProject),
				freightStorage: forbiddenStorage,
				serverSetup: func(_ *testing.T, s *server) {
					s.authorizeFn = func(
						context.Context,
						string,
						schema.GroupVersionResource,
						string,
						client.ObjectKey,
					) error {
						return apierrors.NewForbidden(
							kargoapi.GroupVersion.WithResource("stages").GroupResource(),
							testStageName,
							errors.New("not authorized"),
						)
					}
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Empty(t, forbiddenStorage.Calls())
				},
			},
			{
				name:           "Freight not found",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: notFoundStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
					require.Len(t, notFoundStorage.CallsTo("ApproveFreight"), 1)
				},
			},
			{
				name:           "Stage not found",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: stageNotFoundStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusNotFound, w.Code)
				},
			},
			{
				name:           "storage rejects the approval as a bad request",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: badRequestStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusBadRequest, w.Code)
					require.Contains(t, w.Body.String(), "does not request Freight from origin")
				},
			},
			{
				name:           "storage fails",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: failingStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusInternalServerError, w.Code)
				},
			},
			{
				name:           "approves Freight by name",
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byNameStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					args := byNameStorage.CallsTo("ApproveFreight")
					require.Len(t, args, 1)
					require.Len(t, args[0], 4)
					require.Equal(t, args[0][0], testProject.Name)
					require.Equal(t, args[0][1], testStageName)
					require.Equal(t, args[0][2], testFreight.Name)
				},
			},
			{
				name:           "approves Freight by alias",
				url:            baseURL + testFreight.Alias + "/approve?stage=" + testStageName,
				clientBuilder:  fake.NewClientBuilder().WithObjects(testProject),
				freightStorage: byAliasStorage,
				serverSetup:    allowAll,
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					args := byNameStorage.CallsTo("ApproveFreight")
					require.Len(t, args, 1)
					require.Len(t, args[0], 4)
					require.Equal(t, args[0][0], testProject.Name)
					require.Equal(t, args[0][1], testStageName)
					require.Equal(t, args[0][2], testFreight.Alias)
				},
			},
		},
	)
}

// newPromoterClient builds a kubernetes.Client that enforces real
// authorization, unlike the harness's SkipAuthorization: true default. It
// answers SubjectAccessReviews the way the chart's kargo-promoter Role would:
// promote on the named Stage, and nothing else -- notably not patch on
// freights/status, which is no longer granted to any built-in role.
func newPromoterClient(
	t *testing.T,
	store *fake.ClientBuilder,
	stageName string,
) kubernetes.Client {
	t.Helper()
	scheme := newTestScheme(t)
	require.NoError(t, authv1.AddToScheme(scheme))
	internalClient := store.
		WithScheme(scheme).
		WithRESTMapper(testRESTMapper(scheme)).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(
				ctx context.Context,
				c client.WithWatch,
				obj client.Object,
				opts ...client.CreateOption,
			) error {
				review, ok := obj.(*authv1.SubjectAccessReview)
				if !ok {
					return c.Create(ctx, obj, opts...)
				}
				ra := review.Spec.ResourceAttributes
				switch {
				case ra.Group == kargoapi.GroupVersion.Group &&
					ra.Resource == "stages" && ra.Verb == "promote" &&
					ra.Name == stageName:
					review.Status.Allowed = true
				case ra.Group == kargoapi.GroupVersion.Group &&
					(ra.Resource == "freights" || ra.Resource == "stages") &&
					(ra.Verb == "get" || ra.Verb == "list" || ra.Verb == "watch"):
					// Mirrors the kargo-promoter Role's read access to these
					// resource types.
					review.Status.Allowed = true
				}
				// Anything else -- notably patch on freights/status -- is
				// intentionally left denied.
				return nil
			},
		}).
		Build()
	c, err := kubernetes.NewClient(
		t.Context(),
		&rest.Config{},
		kubernetes.ClientOptions{
			NewInternalClient: func(
				context.Context,
				*rest.Config,
				*runtime.Scheme,
				string,
			) (client.WithWatch, error) {
				return internalClient, nil
			},
		},
	)
	require.NoError(t, err)
	return c
}

// Test_server_approveFreight_noFreightsStatusPatchRequired is a regression
// test for GHSA-rx5g-3338-f2mf. Before the fix, approving Freight required
// the caller to hold Kubernetes RBAC permission to patch freights/status,
// which -- since RBAC can't scope patch to a single status field -- also let
// a holder write status.verifiedIn directly, bypassing verification and soak
// requirements. The promote verb on the target Stage is now the only
// authorization decision for approval, so a caller who holds only that verb
// can approve Freight, and one who lacks it on the target Stage cannot.
func Test_server_approveFreight_noFreightsStatusPatchRequired(t *testing.T) {
	const testStageName = "fake-stage"
	testProject := &kargoapi.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-project"},
	}
	testFreight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "fake-freight",
			Namespace: testProject.Name,
		},
	}
	// promoterUser mirrors the identity a real bearer token resolves to via
	// TokenReview when it belongs to a ServiceAccount bound only to the
	// kargo-promoter Role.
	promoterUser := user.KubernetesUser{
		UserInfo: authnv1.UserInfo{
			Username: "system:serviceaccount:fake-project:promoter",
		},
	}
	url := "/v1beta1/projects/" + testProject.Name + "/freight/" + testFreight.Name + "/approve?stage="

	approves := func(context.Context, string, string, string, time.Time) error {
		return nil
	}
	allowedStorage := &mockFreightStorage{ApproveFreightFun: approves}
	deniedStorage := &mockFreightStorage{ApproveFreightFun: approves}

	testRESTEndpoint(
		t, &config.ServerConfig{},
		http.MethodPost,
		url+testStageName,
		[]restTestCase{
			{
				name:           "approves Freight without freights/status patch permission",
				freightStorage: allowedStorage,
				serverSetup: func(t *testing.T, s *server) {
					s.client = newPromoterClient(
						t,
						fake.NewClientBuilder().WithObjects(testProject),
						testStageName,
					)
					s.authorizeFn = s.client.Authorize
				},
				ctxSetup: func(ctx context.Context) context.Context {
					return user.ContextWithIdentity(ctx, promoterUser)
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusOK, w.Code)
					args := allowedStorage.CallsTo("ApproveFreight")
					require.Len(t, args, 1)
					require.Len(t, args[0], 4)
					require.Equal(t, args[0][0], testProject.Name)
					require.Equal(t, args[0][1], testStageName)
					require.Equal(t, args[0][2], testFreight.Name)
				},
			},
			{
				name:           "refuses approval for a Stage the caller cannot promote to",
				url:            url + "other-stage",
				freightStorage: deniedStorage,
				serverSetup: func(t *testing.T, s *server) {
					s.client = newPromoterClient(
						t,
						fake.NewClientBuilder().WithObjects(testProject),
						testStageName,
					)
					s.authorizeFn = s.client.Authorize
				},
				ctxSetup: func(ctx context.Context) context.Context {
					return user.ContextWithIdentity(ctx, promoterUser)
				},
				assertions: func(t *testing.T, w *httptest.ResponseRecorder, _ client.Client) {
					require.Equal(t, http.StatusForbidden, w.Code)
					require.Empty(t, deniedStorage.CallsTo("ApproveFreight"))
				},
			},
		},
	)
}

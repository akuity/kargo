package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"gomodules.xyz/jsonpatch/v2"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/telemetry"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

// newTestHandler returns admissionTracingHandler for path and hook, with a
// tracer from the provider installed now.
func newTestHandler(path string, hook http.Handler) http.Handler {
	return admissionTracingHandler(otel.GetTracerProvider().Tracer(tracerScope), path, hook)
}

func TestAdmissionTracingHandler(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)

	promo := &kargoapi.Promotion{
		ObjectMeta: metav1.ObjectMeta{Namespace: "smoke", Name: "qa.01"},
		Spec:       kargoapi.PromotionSpec{Stage: "qa", Freight: "abc"},
	}

	// A webhook that denies every request.
	var handlerCtx context.Context
	hook := &admission.Webhook{
		Handler: admission.HandlerFunc(func(ctx context.Context, _ admission.Request) admission.Response {
			handlerCtx = ctx
			return admission.Denied("Freight is not available to this Stage")
		}),
	}
	h := newTestHandler("/validate-kargo-akuity-io-v1alpha1-promotion", hook)

	raw, err := json.Marshal(promo)
	require.NoError(t, err)
	body, err := json.Marshal(admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Promotion"},
			Namespace: "smoke",
			Name:      "qa.01",
			Operation: admissionv1.Create,
			Object:    runtime.RawExtension{Raw: raw},
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// The webhook's own Kubernetes requests carry the object's attributes.
	require.Contains(t, telemetry.AttributesFromContext(handlerCtx), telemetry.FreightKey.String("abc"))

	spans := ended()
	require.Len(t, spans, 1)
	span := spans[0]
	require.Equal(t, "Validate Promotion", span.Name())
	// A denial is the webhook's verdict, not its error.
	require.Equal(t, codes.Unset, span.Status().Code)
	require.Subset(
		t,
		span.Attributes(),
		[]any{
			telemetry.AdmissionOperationKey.String("CREATE"),
			telemetry.AdmissionAllowedKey.Bool(false),
			telemetry.AdmissionMessageKey.String("Freight is not available to this Stage"),
			telemetry.AdmissionCodeKey.Int(http.StatusForbidden),
			telemetry.PromotionKey.String("qa.01"),
			telemetry.StageKey.String("qa"),
			telemetry.FreightKey.String("abc"),
		},
	)
}

func TestAdmissionTracingHandler_user(t *testing.T) {
	for _, username := range []string{"jane@example.com", `DOMAIN\jane`} {
		t.Run(username, func(t *testing.T) {
			// Not parallel: installs a global tracer provider.
			ended := telemetrytest.RecordSpans(t)
			// A webhook that denies every request, naming the user.
			hook := &admission.Webhook{
				Handler: admission.HandlerFunc(func(_ context.Context, req admission.Request) admission.Response {
					return admission.Denied(fmt.Sprintf(
						"subject %q is not permitted to update Stage %q",
						req.UserInfo.Username,
						req.Name,
					))
				}),
			}
			h := newTestHandler("/validate-kargo-akuity-io-v1alpha1-stage", hook)
			body, err := json.Marshal(admissionv1.AdmissionReview{
				TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
				Request: &admissionv1.AdmissionRequest{
					UID:       "1",
					Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
					Namespace: "smoke",
					Name:      "qa",
					Operation: admissionv1.Update,
					UserInfo:  authenticationv1.UserInfo{Username: username},
				},
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			// The webhook's own answer still names the user.
			require.Contains(t, w.Body.String(), "jane")
			spans := ended()
			require.NotEmpty(t, spans)
			span := spans[len(spans)-1]

			// The user is never recorded, including in a denial.
			for _, attr := range span.Attributes() {
				require.NotContains(t, attr.Value.String(), "jane")
			}
			require.NotContains(t, span.Status().Description, "jane")
			require.Contains(
				t,
				span.Attributes(),
				telemetry.AdmissionMessageKey.String(`subject "{user}" is not permitted to update Stage "qa"`),
			)
		})
	}
}

func TestAdmissionTracingHandler_userAtLengthLimit(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	// A denial whose user straddles the message length limit.
	prefix := strings.Repeat("x", 4090)
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		&admission.Webhook{
			Handler: admission.HandlerFunc(func(_ context.Context, req admission.Request) admission.Response {
				return admission.Denied(prefix + req.UserInfo.Username)
			}),
		},
	)
	serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
			Namespace: "smoke",
			Name:      "qa",
			Operation: admissionv1.Update,
			UserInfo:  authenticationv1.UserInfo{Username: "jane@example.com"},
		},
	})

	span := telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	require.Contains(t, span.Attributes(), telemetry.AdmissionMessageKey.String(prefix+redactedUser))
	for _, attr := range span.Attributes() {
		require.NotContains(t, attr.Value.String(), "jane")
	}
}

func TestAdmissionTracingHandler_oversized(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)

	// The webhook gets the whole body, to reject as it would untraced.
	var received int
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			received = len(b)
		}),
	)
	size := maxAdmissionReviewBytes + 10
	req := httptest.NewRequest(
		http.MethodPost,
		"/validate",
		bytes.NewReader(bytes.Repeat([]byte("x"), size)),
	)
	h.ServeHTTP(httptest.NewRecorder(), req)

	require.Equal(t, size, received)
	// Nothing past the limit is decoded, so no span is recorded.
	require.Empty(t, ended())
}

func TestAdmissionTracingHandler_undecodable(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	body := `{"request":{"kind":"Stage"}}`
	var received string
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			received = string(b)
		}),
	)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(body)))

	// The webhook gets the body; nothing is recorded.
	require.Equal(t, body, received)
	require.Empty(t, ended())
}

func TestAdmissionTracingHandler_truncated(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	body := `{"request":{"operation":"CREATE"}}`
	var received string
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			received = string(b)
		}),
	)
	req := httptest.NewRequest(http.MethodPost, "/validate", strings.NewReader(body))
	req.ContentLength++
	h.ServeHTTP(httptest.NewRecorder(), req)

	// The webhook gets what was sent and the read error; nothing is recorded.
	require.Equal(t, body, received)
	require.Empty(t, ended())
}

func TestAdmissionTracingHandler_namespace(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	for _, testCase := range []struct {
		name     string
		kind     metav1.GroupVersionKind
		expected attribute.KeyValue
		absent   attribute.Key
		ctxAttrs []attribute.KeyValue
	}{
		{
			name:     "Kargo kind",
			kind:     metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "ProjectConfig"},
			expected: telemetry.ProjectKey.String("smoke"),
			absent:   telemetry.NamespaceAttribute("").Key,
			ctxAttrs: []attribute.KeyValue{telemetry.ProjectKey.String("smoke")},
		},
		{
			name:     "other kind",
			kind:     metav1.GroupVersionKind{Version: "v1", Kind: "ConfigMap"},
			expected: telemetry.NamespaceAttribute("smoke"),
			absent:   telemetry.ProjectKey,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ended := telemetrytest.RecordSpans(t)
			var handlerCtx context.Context
			h := newTestHandler("/validate", &admission.Webhook{
				Handler: admission.HandlerFunc(func(ctx context.Context, _ admission.Request) admission.Response {
					handlerCtx = ctx
					return admission.Allowed("")
				}),
			})
			serveReview(t, h, admissionv1.AdmissionReview{
				TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
				Request: &admissionv1.AdmissionRequest{
					UID:       "1",
					Kind:      testCase.kind,
					Namespace: "smoke",
					Name:      "smoke",
					Operation: admissionv1.Update,
				},
			})
			spans := ended()
			require.Len(t, spans, 1)
			require.Contains(t, spans[0].Attributes(), testCase.expected)
			for _, attr := range spans[0].Attributes() {
				require.NotEqual(t, testCase.absent, attr.Key)
			}
			require.ElementsMatch(t, testCase.ctxAttrs, telemetry.AttributesFromContext(handlerCtx))
		})
	}
}

func TestAdmissionObject_kargoObject(t *testing.T) {
	t.Parallel()
	meta := metav1.ObjectMeta{Namespace: "smoke", Name: "x", Labels: map[string]string{"a": "b"}}
	testCases := []struct {
		kind string
		obj  metav1.Object
	}{
		{
			kind: "Freight",
			obj: &kargoapi.Freight{
				ObjectMeta: meta,
				Origin:     kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "wh"},
				Commits:    []kargoapi.GitCommit{{ID: "c1", Message: "m"}, {ID: "c2"}},
				Images:     []kargoapi.Image{{RepoURL: "ghcr.io/org/image", Tag: "v1"}},
			},
		},
		{
			kind: "Promotion",
			obj: &kargoapi.Promotion{
				ObjectMeta: meta,
				Spec:       kargoapi.PromotionSpec{Stage: "qa", Freight: "abc"},
			},
		},
		{
			kind: "PromotionRequest",
			obj: &kargoapi.PromotionRequest{
				ObjectMeta: meta,
				Spec:       kargoapi.PromotionRequestSpec{Stage: "qa", Freight: "abc"},
			},
		},
		{kind: "Stage", obj: &kargoapi.Stage{ObjectMeta: meta}},
		{kind: "Warehouse", obj: &kargoapi.Warehouse{ObjectMeta: meta}},
		{kind: "Project", obj: &kargoapi.Project{ObjectMeta: metav1.ObjectMeta{Name: "smoke"}}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.kind, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(testCase.obj)
			require.NoError(t, err)
			var o admissionObject
			require.NoError(t, json.Unmarshal(raw, &o))
			// The fields decoded give the attributes the whole object would.
			require.Equal(
				t,
				telemetry.KargoAttributes(testCase.obj),
				telemetry.KargoAttributes(o.kargoObject(testCase.kind)),
			)
		})
	}
	var o admissionObject
	require.Nil(t, o.kargoObject("Secret"))
}

func TestAdmissionTracingHandler_freightCreate(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	// A mutating webhook that names the Freight.
	hook := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Patched("", jsonpatch.NewOperation("add", "/metadata/name", "x"))
		}),
	}
	h := newTestHandler("/mutate-kargo-akuity-io-v1alpha1-freight", hook)
	// Unnamed, or named by its creator: the webhook names it either way.
	for _, given := range []string{"", "my-freight"} {
		t.Run("name "+given, func(t *testing.T) {
			freight := &kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "smoke", Name: given},
				Origin:     kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "wh"},
				Commits:    []kargoapi.GitCommit{{RepoURL: "https://github.com/org/repo", ID: "c1"}},
			}
			raw, err := json.Marshal(freight)
			require.NoError(t, err)
			body, err := json.Marshal(admissionv1.AdmissionReview{
				TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
				Request: &admissionv1.AdmissionRequest{
					UID:       "1",
					Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Freight"},
					Namespace: "smoke",
					Name:      given,
					Operation: admissionv1.Create,
					Object:    runtime.RawExtension{Raw: raw},
				},
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/mutate", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(httptest.NewRecorder(), req)

			span := telemetrytest.EndedSpan(t, ended(), "Mutate Freight")
			id := api.GenerateFreightID(freight)
			require.Subset(
				t,
				span.Attributes(),
				[]any{
					// The name the webhook will give it.
					telemetry.FreightKey.String(id),
					telemetry.NameKey.String(id),
					telemetry.VCSCommitKey.String("c1"),
					telemetry.AdmissionAllowedKey.Bool(true),
					telemetry.AdmissionPatchedKey.Bool(true),
				},
			)
			if given != "" {
				require.NotContains(t, span.Attributes(), telemetry.NameKey.String(given))
			}
		})
	}
}

func TestReadBody(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name          string
		body          string
		contentLength int64
		expected      string
		expectedErr   error
	}{
		{name: "declared length", body: "abc", contentLength: 3, expected: "abc"},
		{name: "no declared length", body: "abc", contentLength: -1, expected: "abc"},
		{
			name:          "shorter than declared",
			body:          "ab",
			contentLength: 3,
			expected:      "ab",
			expectedErr:   io.ErrUnexpectedEOF,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			b, err := readBody(strings.NewReader(testCase.body), testCase.contentLength)
			require.ErrorIs(t, err, testCase.expectedErr)
			require.Equal(t, testCase.expected, string(b))
		})
	}
}

func TestAdmissionTracingHandler_webhookFails(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	// A webhook that fails to decide, e.g. on a Kubernetes API error.
	hook := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Errored(
				http.StatusInternalServerError,
				errors.New(`Get "https://user:token@kube/api": EOF; secrets "repo-creds" not found; `+
					strings.Repeat("x", 5000)),
			)
		}),
	}
	h := newTestHandler("/validate-kargo-akuity-io-v1alpha1-stage", hook)
	body, err := json.Marshal(admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
			Namespace: "smoke",
			Name:      "dev",
			Operation: admissionv1.Update,
		},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), req)

	span := telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	require.Equal(t, codes.Error, span.Status().Code)
	const redacted = `Get "https://kube/{redacted}": EOF; secrets "{redacted}" not found; `
	require.True(t, strings.HasPrefix(span.Status().Description, redacted))
	require.Len(t, span.Status().Description, 4096)
	require.Contains(t, span.Attributes(), telemetry.AdmissionCodeKey.Int(http.StatusInternalServerError))
	require.Contains(t, span.Attributes(), telemetry.AdmissionMessageKey.String(span.Status().Description))
}

func TestAdmissionTracingHandler_traceparent(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	allow := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Allowed("")
		}),
	}
	h := newTestHandler("/validate-kargo-akuity-io-v1alpha1-stage", allow)
	body, err := json.Marshal(admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
			Namespace: "smoke",
			Name:      "dev",
			Operation: admissionv1.Update,
		},
	})
	require.NoError(t, err)
	serve := func(traceparent string) sdktrace.ReadOnlySpan {
		req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if traceparent != "" {
			req.Header.Set("traceparent", traceparent)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		return telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	}

	// The API server's span is linked to, not the parent; its unsampled flag
	// doesn't drop the span.
	span := serve("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00")
	require.False(t, span.Parent().IsValid())
	require.NotEqual(t, "0af7651916cd43dd8448eb211c80319c", span.SpanContext().TraceID().String())
	require.Len(t, span.Links(), 1)
	link := span.Links()[0].SpanContext
	require.Equal(t, "0af7651916cd43dd8448eb211c80319c", link.TraceID().String())
	require.Equal(t, "b7ad6b7169203331", link.SpanID().String())

	// None sent: no link.
	span = serve("")
	require.False(t, span.Parent().IsValid())
	require.Empty(t, span.Links())
}

func TestAdmissionTracingHandler_invalid(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	// A webhook that denies an update with the values it was given, as an
	// immutable Promotion spec or a Freight commit is denied.
	spec := kargoapi.PromotionSpec{
		Stage:   "qa",
		Freight: "abc",
		Vars:    []kargoapi.ExpressionVariable{{Name: "token", Value: "s3cr3t-var"}},
	}
	commit := kargoapi.GitCommit{RepoURL: "git@example.com:org/repo.git", Author: "Jane <jane@example.com>"}
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-promotion",
		&admission.Webhook{
			Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
				status := apierrors.NewInvalid(
					schema.GroupKind{Group: kargoapi.GroupVersion.Group, Kind: "Promotion"},
					"qa.01",
					field.ErrorList{
						field.Invalid(field.NewPath("spec"), spec, "spec is immutable"),
						field.Invalid(field.NewPath("commits"), commit, "no subscription found"),
					},
				).ErrStatus
				return admission.Response{AdmissionResponse: admissionv1.AdmissionResponse{Result: &status}}
			}),
		},
	)
	w := serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Promotion"},
			Namespace: "smoke",
			Name:      "qa.01",
			Operation: admissionv1.Update,
		},
	})
	// The webhook's own answer still quotes the values.
	require.Contains(t, w.Body.String(), "s3cr3t-var")

	span := telemetrytest.EndedSpan(t, ended(), "Validate Promotion")
	require.Subset(t, span.Attributes(), []any{
		telemetry.AdmissionReasonKey.String(string(metav1.StatusReasonInvalid)),
		telemetry.AdmissionCausesKey.StringSlice([]string{"spec: FieldValueInvalid", "commits: FieldValueInvalid"}),
	})
	for _, attr := range span.Attributes() {
		require.NotEqual(t, telemetry.AdmissionMessageKey, attr.Key)
		for _, leaked := range []string{"s3cr3t-var", "jane@example.com", "git@example.com"} {
			require.NotContains(t, attr.Value.String(), leaked)
		}
	}
}

func TestAdmissionTracingHandler_invalidNoCauses(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	status := apierrors.NewInvalid(
		schema.GroupKind{Group: kargoapi.GroupVersion.Group, Kind: "Stage"},
		"dev",
		nil,
	).ErrStatus
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		&admission.Webhook{
			Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
				return admission.Response{AdmissionResponse: admissionv1.AdmissionResponse{Result: &status}}
			}),
		},
	)
	serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
			Namespace: "smoke",
			Name:      "dev",
			Operation: admissionv1.Update,
		},
	})

	// No causes: the message is recorded.
	span := telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	require.Contains(t, span.Attributes(), telemetry.AdmissionMessageKey.String(status.Message))
	for _, attr := range span.Attributes() {
		require.NotEqual(t, telemetry.AdmissionCausesKey, attr.Key)
	}
}

func TestAdmissionTracingHandler_internalError(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		&admission.Webhook{
			Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
				status := apierrors.NewInternalError(errors.New("get freight: EOF")).ErrStatus
				return admission.Response{AdmissionResponse: admissionv1.AdmissionResponse{Result: &status}}
			}),
		},
	)
	serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
			Namespace: "smoke",
			Name:      "dev",
			Operation: admissionv1.Update,
		},
	})

	span := telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	const msg = "Internal error occurred: get freight: EOF"
	require.Equal(t, codes.Error, span.Status().Code)
	require.Equal(t, msg, span.Status().Description)
	require.Contains(t, span.Attributes(), telemetry.AdmissionMessageKey.String(msg))
	for _, attr := range span.Attributes() {
		require.NotEqual(t, telemetry.AdmissionCausesKey, attr.Key)
	}
}

func TestAdmissionTracingHandler_unknownKind(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	allow := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Allowed("")
		}),
	}
	testCases := []struct {
		name string
		gvk  metav1.GroupVersionKind
	}{
		{
			name: "oversized Kargo kind",
			gvk:  metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: strings.Repeat("A", 1<<20)},
		},
		{
			name: "foreign group",
			gvk:  metav1.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Stage"},
		},
		{
			name: "core kind not replicated",
			gvk:  metav1.GroupVersionKind{Version: "v1", Kind: "Pod"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			serveReview(t, newTestHandler("/validate-kargo-akuity-io-v1alpha1-stage", allow), admissionv1.AdmissionReview{
				Request: &admissionv1.AdmissionRequest{
					UID:       "1",
					Kind:      testCase.gvk,
					Namespace: "smoke",
					Name:      "secret-name",
					Operation: admissionv1.Create,
				},
			})
			span := telemetrytest.EndedSpan(t, ended(), "Validate")
			for _, attr := range span.Attributes() {
				require.NotEqual(t, telemetry.KindKey, attr.Key)
				require.NotEqual(t, telemetry.NameKey, attr.Key)
				require.NotEqual(t, telemetry.NamespaceAttribute("").Key, attr.Key)
			}
		})
	}
}

// serveReview serves review through h and returns the response.
func serveReview(t *testing.T, h http.Handler, review admissionv1.AdmissionReview) *httptest.ResponseRecorder {
	t.Helper()
	review.TypeMeta = metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"}
	body, err := json.Marshal(review)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestNewTracingServer(t *testing.T) {
	// Not parallel: reads and installs global state.
	const path = "/validate-kargo-akuity-io-v1alpha1-promotion"
	allow := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Allowed("")
		}),
	}
	t.Run("tracing off", func(t *testing.T) {
		s := webhook.NewServer(webhook.Options{})
		require.Equal(t, s, NewTracingServer(s))
	})
	t.Run("admission category not enabled", func(t *testing.T) {
		telemetrytest.RecordSpans(t)
		// admission is off by default.
		telemetrytest.SetCategories(t, "default")
		s := webhook.NewServer(webhook.Options{})
		require.Equal(t, s, NewTracingServer(s))
	})
	t.Run("tracing on", func(t *testing.T) {
		ended := telemetrytest.RecordSpans(t)
		s := NewTracingServer(webhook.NewServer(webhook.Options{}))
		s.Register(path, allow)
		// A delete carries only the old object.
		old, err := json.Marshal(&kargoapi.Promotion{
			ObjectMeta: metav1.ObjectMeta{Namespace: "smoke", Name: "qa.01"},
			Spec:       kargoapi.PromotionSpec{Stage: "qa", Freight: "abc"},
		})
		require.NoError(t, err)
		body, err := json.Marshal(admissionv1.AdmissionReview{
			TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
			Request: &admissionv1.AdmissionRequest{
				UID:         "1",
				Kind:        metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Promotion"},
				SubResource: "status",
				Namespace:   "smoke",
				Name:        "qa.01",
				Operation:   admissionv1.Delete,
				OldObject:   runtime.RawExtension{Raw: old},
			},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		s.WebhookMux().ServeHTTP(httptest.NewRecorder(), req)

		span := telemetrytest.EndedSpan(t, ended(), "Validate Promotion")
		require.Subset(
			t,
			span.Attributes(),
			[]any{
				telemetry.AdmissionOperationKey.String("DELETE"),
				telemetry.SubresourceKey.String("status"),
				telemetry.StageKey.String("qa"),
				telemetry.AdmissionAllowedKey.Bool(true),
			},
		)
	})
}

func TestAdmissionTracingHandler_notAReview(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	h := newTestHandler(
		"/validate-kargo-akuity-io-v1alpha1-stage",
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("not a review"))
		}),
	)
	w := serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:  "1",
			Kind: metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Stage"},
		},
	})
	require.Equal(t, "not a review", w.Body.String())

	// No verdict to record.
	span := telemetrytest.EndedSpan(t, ended(), "Validate Stage")
	for _, a := range span.Attributes() {
		require.NotEqual(t, telemetry.AdmissionAllowedKey, a.Key)
	}
}

func TestGeneratedFreightName_undecodable(t *testing.T) {
	t.Parallel()
	require.Empty(t, generatedFreightName([]byte(`{"request":{"object":{"commits":"x"}}}`)))
}

func TestAdmissionTracingHandler_generateName(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	allow := &admission.Webhook{
		Handler: admission.HandlerFunc(func(context.Context, admission.Request) admission.Response {
			return admission.Allowed("")
		}),
	}
	h := newTestHandler("/mutate-kargo-akuity-io-v1alpha1-promotion", allow)
	// A Promotion created with generateName has no name yet.
	raw, err := json.Marshal(&kargoapi.Promotion{
		ObjectMeta: metav1.ObjectMeta{Namespace: "smoke", GenerateName: "qa."},
		Spec:       kargoapi.PromotionSpec{Stage: "qa", Freight: "abc"},
	})
	require.NoError(t, err)
	serveReview(t, h, admissionv1.AdmissionReview{
		Request: &admissionv1.AdmissionRequest{
			UID:       "1",
			Kind:      metav1.GroupVersionKind{Group: "kargo.akuity.io", Version: "v1alpha1", Kind: "Promotion"},
			Namespace: "smoke",
			Operation: admissionv1.Create,
			Object:    runtime.RawExtension{Raw: raw},
		},
	})

	span := telemetrytest.EndedSpan(t, ended(), "Mutate Promotion")
	require.Contains(t, span.Attributes(), telemetry.StageKey.String("qa"))
	// Names not known yet are left out, not recorded as "".
	for _, a := range span.Attributes() {
		require.NotEqual(t, "", a.Value.String(), a.Key)
	}
}

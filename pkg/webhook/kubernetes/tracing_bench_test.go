package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

// BenchmarkAdmissionReview measures a Freight update's admission review,
// untraced and traced. Run it with:
//
//	go test -run '^$' -bench AdmissionReview -benchtime 20000x -count 5 ./pkg/webhook/kubernetes/

func BenchmarkAdmissionReview(b *testing.B) {
	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "smoke",
			Name:      "abc",
			Labels:    map[string]string{"a": "b"},
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "wh",
		},
	}
	for range 5 {
		freight.Commits = append(freight.Commits, kargoapi.GitCommit{
			RepoURL: "https://github.com/org/repo",
			ID:      "0123456789abcdef0123456789abcdef01234567",
			Message: "a commit message of moderate length",
		})
		freight.Images = append(freight.Images, kargoapi.Image{
			RepoURL: "ghcr.io/org/image",
			Tag:     "v1.2.3",
			Digest:  "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		})
	}
	raw, err := json.Marshal(freight)
	if err != nil {
		b.Fatal(err)
	}
	body, err := json.Marshal(admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "admission.k8s.io/v1",
			Kind:       "AdmissionReview",
		},
		Request: &admissionv1.AdmissionRequest{
			UID: "1",
			Kind: metav1.GroupVersionKind{
				Group:   "kargo.akuity.io",
				Version: "v1alpha1",
				Kind:    "Freight",
			},
			Namespace: "smoke",
			Name:      "abc",
			Operation: admissionv1.Update,
			Object:    runtime.RawExtension{Raw: raw},
			OldObject: runtime.RawExtension{Raw: raw},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	hook := &admission.Webhook{
		Handler: admission.HandlerFunc(
			func(context.Context, admission.Request) admission.Response {
				return admission.Allowed("")
			},
		),
	}
	run := func(b *testing.B, h http.Handler) {
		b.ReportAllocs()
		for b.Loop() {
			req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(httptest.NewRecorder(), req)
		}
	}
	b.Run("off", func(b *testing.B) { run(b, hook) })
	b.Run("on-sampled", func(b *testing.B) {
		tp := sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(tracetest.NewNoopExporter()),
		)
		b.Cleanup(func() {
			if err := tp.Shutdown(context.Background()); err != nil {
				b.Error(err)
			}
		})
		telemetrytest.UseTracerProvider(b, tp)
		run(b, admissionTracingHandler(
			tp.Tracer(tracerScope),
			"/validate-kargo-akuity-io-v1alpha1-freight",
			hook,
		))
	})
}

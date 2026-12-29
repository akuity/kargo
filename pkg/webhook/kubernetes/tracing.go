package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/telemetry"
)

// tracerScope is the instrumentation scope of admission spans.
const tracerScope = "github.com/akuity/kargo/pkg/webhook/kubernetes"

// maxAdmissionReviewBytes caps how much of a review admissionTracingHandler
// reads: controller-runtime's own limit.
const maxAdmissionReviewBytes = 7 * 1024 * 1024

// NewTracingServer wraps s so every admission request is a span when
// telemetry.CategoryAdmission is enabled.
func NewTracingServer(s webhook.Server) webhook.Server {
	if !telemetry.CategoryEnabled(telemetry.CategoryAdmission) {
		return s
	}
	return tracingServer{
		Server: s,
		tracer: otel.GetTracerProvider().Tracer(tracerScope),
	}
}

// tracingServer records a span per admission request, "<Validate|Mutate>
// [<Kind>]", linked to the API server's span when it sends one. A denial is not
// the span's error; a 5xx is. The user and object body are not recorded.
type tracingServer struct {
	webhook.Server
	tracer trace.Tracer
}

// Register registers hook at path, wrapped in a span per request.
func (s tracingServer) Register(path string, hook http.Handler) {
	s.Server.Register(path, admissionTracingHandler(s.tracer, path, hook))
}

// admissionRequest is the part of a review's request a span records; the
// webhook decodes the rest itself.
type admissionRequest struct {
	Request *struct {
		Kind        metav1.GroupVersionKind `json:"kind"`
		SubResource string                  `json:"subResource"`
		Name        string                  `json:"name"`
		Namespace   string                  `json:"namespace"`
		Operation   string                  `json:"operation"`
		Object      *admissionObject        `json:"object"`
		OldObject   *admissionObject        `json:"oldObject"`
		DryRun      *bool                   `json:"dryRun"`
		// UserInfo is read only to redact the user from a denial's message.
		UserInfo struct {
			Username string `json:"username"`
		} `json:"userInfo"`
	} `json:"request"`
}

// admissionObject is the part of a reviewed Kargo object a span records.
type admissionObject struct {
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	// Spec holds a Promotion's or PromotionRequest's Stage and Freight.
	Spec struct {
		Stage   string `json:"stage"`
		Freight string `json:"freight"`
	} `json:"spec"`
	// Origin and Commits are a Freight's.
	Origin  kargoapi.FreightOrigin `json:"origin"`
	Commits []struct {
		ID string `json:"id"`
	} `json:"commits"`
}

// kargoObject returns o as the Kargo kind named, with the fields
// KargoAttributes reads, or nil for other kinds.
func (o *admissionObject) kargoObject(kind string) metav1.Object {
	meta := metav1.ObjectMeta{Name: o.Metadata.Name, Namespace: o.Metadata.Namespace}
	switch kind {
	case "Freight":
		f := &kargoapi.Freight{ObjectMeta: meta, Origin: o.Origin}
		for _, c := range o.Commits {
			f.Commits = append(f.Commits, kargoapi.GitCommit{ID: c.ID})
		}
		return f
	case "Promotion":
		return &kargoapi.Promotion{
			ObjectMeta: meta,
			Spec:       kargoapi.PromotionSpec{Stage: o.Spec.Stage, Freight: o.Spec.Freight},
		}
	case "PromotionRequest":
		return &kargoapi.PromotionRequest{
			ObjectMeta: meta,
			Spec:       kargoapi.PromotionRequestSpec{Stage: o.Spec.Stage, Freight: o.Spec.Freight},
		}
	case "Stage":
		return &kargoapi.Stage{ObjectMeta: meta}
	case "Warehouse":
		return &kargoapi.Warehouse{ObjectMeta: meta}
	case "Project":
		return &kargoapi.Project{ObjectMeta: meta}
	default:
		return nil
	}
}

// admissionVerdict is the part of a review's response a span records.
type admissionVerdict struct {
	Response *struct {
		Allowed bool `json:"allowed"`
		// Patch is only checked for, not decoded.
		Patch  present `json:"patch"`
		Result *struct {
			Message string `json:"message"`
			Reason  string `json:"reason"`
			Code    int32  `json:"code"`
			Details *struct {
				Causes []struct {
					Type  string `json:"reason"`
					Field string `json:"field"`
				} `json:"causes"`
			} `json:"details"`
		} `json:"status"`
	} `json:"response"`
}

// present records whether a JSON value is there and not empty, without
// decoding it.
type present bool

// UnmarshalJSON implements json.Unmarshaler.
func (p *present) UnmarshalJSON(b []byte) error {
	s := string(b)
	*p = present(s != "null" && s != `""`)
	return nil
}

func admissionTracingHandler(
	tracer trace.Tracer,
	path string,
	next http.Handler,
) http.Handler {
	verb := "Validate"
	if strings.HasPrefix(path, "/mutate") {
		verb = "Mutate"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read at most what the webhook accepts, and pass it the whole body so
		// it rejects an oversized request as usual.
		body, err := readBody(r.Body, r.ContentLength)
		rest := io.Reader(r.Body)
		if err != nil {
			// r.Body may report a read error only once.
			rest = errReader{err}
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), rest), r.Body}
		if err != nil || len(body) > maxAdmissionReviewBytes {
			next.ServeHTTP(w, r)
			return
		}
		var review admissionRequest
		if json.Unmarshal(body, &review) != nil {
			next.ServeHTTP(w, r)
			return
		}

		name := verb
		opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindServer)}
		var kargoAttrs []attribute.KeyValue
		var username string
		if req := review.Request; req != nil {
			username = req.UserInfo.Username
			attrs := []attribute.KeyValue{
				telemetry.AdmissionOperationKey.String(req.Operation),
				telemetry.AdmissionDryRunKey.Bool(req.DryRun != nil && *req.DryRun),
			}
			// An unknown kind, its name and namespace are left out.
			kind := req.Kind.Kind
			if !knownKind(req.Kind) {
				kind = ""
			}
			if kind != "" {
				name += " " + kind
				attrs = append(attrs, telemetry.KindKey.String(kind))
			}
			objName := req.Name
			if req.SubResource != "" {
				attrs = append(attrs, telemetry.SubresourceKey.String(req.SubResource))
			}
			var obj metav1.Object
			if o := req.Object; o != nil {
				obj = o.kargoObject(kind)
			} else if o = req.OldObject; o != nil {
				obj = o.kargoObject(kind)
			}
			// On create, the mutating webhook names the Freight, replacing any
			// name it was given. Only this needs the whole Freight.
			if f, ok := obj.(*kargoapi.Freight); ok && req.Operation == string(admissionv1.Create) &&
				(f.Name == "" || verb == "Mutate") {
				f.Name = generatedFreightName(body)
				objName = f.Name
			}
			// A Secret's name can say whose credentials it holds. An object
			// created with generateName has no name yet.
			if kind != "" && kind != "Secret" && objName != "" {
				attrs = append(attrs, telemetry.NameKey.String(objName))
			}
			if obj != nil {
				kargoAttrs = telemetry.KargoAttributes(obj)
				attrs = append(attrs, kargoAttrs...)
			} else if kind != "" && req.Namespace != "" {
				if req.Kind.Group == kargoapi.GroupVersion.Group {
					kargoAttrs = []attribute.KeyValue{telemetry.ProjectKey.String(req.Namespace)}
					attrs = append(attrs, kargoAttrs...)
				} else {
					attrs = append(attrs, telemetry.NamespaceAttribute(req.Namespace))
				}
			}
			opts = append(opts, trace.WithAttributes(attrs...))
		}
		// The API server, when it traces, sends its span's context. The sender
		// isn't verified, so it is linked to, never the parent.
		if sc := trace.SpanContextFromContext(otel.GetTextMapPropagator().Extract(
			r.Context(),
			propagation.HeaderCarrier(r.Header),
		)); sc.IsValid() {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc}))
		}
		ctx, span := tracer.Start(r.Context(), name, opts...)
		defer span.End()
		// The webhook's Kubernetes requests carry the object; its log lines,
		// the span's IDs.
		ctx = telemetry.ContextWithLogValues(telemetry.ContextWithAttributes(ctx, kargoAttrs...))

		rec := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r.WithContext(ctx))

		var resp admissionVerdict
		if err = json.Unmarshal(rec.body.Bytes(), &resp); err != nil || resp.Response == nil {
			return
		}
		span.SetAttributes(
			telemetry.AdmissionAllowedKey.Bool(resp.Response.Allowed),
			telemetry.AdmissionPatchedKey.Bool(bool(resp.Response.Patch)),
		)
		if result := resp.Response.Result; result != nil && !resp.Response.Allowed {
			attrs := []attribute.KeyValue{
				telemetry.AdmissionReasonKey.String(result.Reason),
				telemetry.AdmissionCodeKey.Int(int(result.Code)),
			}
			msg := result.Reason
			if details := result.Details; metav1.StatusReason(result.Reason) == metav1.StatusReasonInvalid &&
				details != nil && len(details.Causes) > 0 {
				// Each cause's field and type; the message quotes the values.
				causes := make([]string, len(details.Causes))
				for i, c := range details.Causes {
					causes[i] = c.Field + ": " + c.Type
				}
				attrs = append(attrs, telemetry.AdmissionCausesKey.StringSlice(causes))
			} else {
				// A denial can name the user, which is personal data. Replaced
				// before RedactMessage truncates, so no part of it is kept.
				msg = result.Message
				if username != "" {
					// Quoted with %q, a name is escaped, as DOMAIN\\alice.
					quoted := strconv.Quote(username)
					msg = strings.ReplaceAll(msg, quoted[1:len(quoted)-1], redactedUser)
					msg = strings.ReplaceAll(msg, username, redactedUser)
				}
				msg = telemetry.RedactMessage(msg)
				attrs = append(attrs, telemetry.AdmissionMessageKey.String(msg))
			}
			span.SetAttributes(attrs...)
			// A denial (4xx) is the webhook's verdict; only a failure to reach
			// one (5xx) is the span's error.
			if result.Code >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, msg)
			}
		}
	})
}

// redactedUser replaces a user's name in a recorded admission message.
const redactedUser = "{user}"

// kargoKinds are the kinds of the Kargo API group.
var kargoKinds = func() map[string]bool {
	scheme := runtime.NewScheme()
	if err := kargoapi.AddToScheme(scheme); err != nil {
		panic(err)
	}
	kinds := map[string]bool{}
	for kind := range scheme.KnownTypes(kargoapi.GroupVersion) {
		kinds[kind] = true
	}
	return kinds
}()

// knownKind reports whether gvk is a kind Kargo's webhooks review: a Kargo
// kind, or a replicated Secret or ConfigMap.
func knownKind(gvk metav1.GroupVersionKind) bool {
	if gvk.Group == "" {
		return gvk.Kind == "Secret" || gvk.Kind == "ConfigMap"
	}
	return gvk.Group == kargoapi.GroupVersion.Group && kargoKinds[gvk.Kind]
}

// readBody reads up to maxAdmissionReviewBytes+1 bytes of body, into a
// buffer of the declared length when there is one. A body shorter than
// declared is an error.
func readBody(body io.Reader, contentLength int64) ([]byte, error) {
	if contentLength <= 0 || contentLength > maxAdmissionReviewBytes {
		return io.ReadAll(io.LimitReader(body, maxAdmissionReviewBytes+1))
	}
	buf := make([]byte, contentLength)
	n, err := io.ReadFull(body, buf)
	return buf[:n], err
}

// errReader fails every read with err.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// generatedFreightName returns the name the mutating webhook will give the
// Freight a review creates, or "" if the review can't be decoded.
func generatedFreightName(review []byte) string {
	var full struct {
		Request struct {
			Object kargoapi.Freight `json:"object"`
		} `json:"request"`
	}
	if json.Unmarshal(review, &full) != nil {
		return ""
	}
	return api.GenerateFreightID(&full.Request.Object)
}

// responseRecorder copies the response body, for the verdict.
type responseRecorder struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	_, _ = r.body.Write(b)
	return r.ResponseWriter.Write(b)
}

package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"

	"github.com/akuity/kargo/pkg/telemetry/telemetrytest"
)

func TestSanitizeURL(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://user:token@github.com/org/repo.git":            "https://github.com/org/repo.git",
		"https://s3.amazonaws.com/blob?X-Amz-Signature=abc#x":   "https://s3.amazonaws.com/blob",
		"oci://ghcr.io/org/chart":                               "oci://ghcr.io/org/chart",
		"git@github.com:org/repo.git":                           "github.com:org/repo.git",
		"ghcr.io/org/image":                                     "ghcr.io/org/image",
		"user:pass@registry.example.com/org/image?token=s3cr3t": "registry.example.com/org/image",
		// Malformed userinfo: unescaped '/', '?', '#', bad escapes, bad ports.
		"https://user:pa/ss@github.com/org/repo.git":        "https://github.com/org/repo.git",
		"https://user:p?ss@github.com/org/repo.git":         "https://github.com/org/repo.git",
		"https://user:p#ss@github.com/org/repo.git":         "https://github.com/org/repo.git",
		"https://user:12/ss@github.com/org/repo.git":        "https://github.com/org/repo.git",
		"https://user:1#ss@github.com/org/repo.git":         "https://github.com/org/repo.git",
		"https://user:pa%zz@github.com/org/repo.git":        "https://github.com/org/repo.git",
		"https://user:pass@github.com:badport/org/repo.git": "https://github.com:badport/org/repo.git",
		"user:pa/ss@registry.example.com/org/image":         "registry.example.com/org/image",
		// Malformed userinfo, with an '@' in the path that isn't userinfo.
		"https://user:pa%zz@host/@scope/pkg": "https://host/@scope/pkg",
		// An '@' that isn't userinfo is kept.
		"https://storage.googleapis.com/b/o?X-Goog-Credential=sa@p.iam": "https://storage.googleapis.com/b/o",
		"https://host/@scope/pkg":                   "https://host/@scope/pkg",
		"https://host:8080/@scope/pkg":              "https://host:8080/@scope/pkg",
		"https://localhost:5000/v2/repo@sha256:abc": "https://localhost:5000/v2/repo@sha256:abc",
		"ghcr.io/org/image@sha256:abc":              "ghcr.io/org/image@sha256:abc",
		// A Secret's name in a Kubernetes API path.
		"https://kube/api/v1/namespaces/p/secrets/creds?timeout=1s": "https://kube/api/v1/namespaces/p/secrets/{redacted}",
		"/api/v1/namespaces/p/secrets/repo-creds/status":            "/api/v1/namespaces/p/secrets/{redacted}/status",
		"https://kube/api/v1/namespaces/p/secrets?limit=500":        "https://kube/api/v1/namespaces/p/secrets",
		"/api/v1/namespaces/secrets/secrets/repo-creds":             "/api/v1/namespaces/secrets/secrets/{redacted}",
		// Ambiguous with a password like "12/x": dropped up to the '@'.
		"https://host:5000/x@y/pkg": "https://y/pkg",
		"":                          "",
	} {
		require.Equal(t, want, SanitizeURL(in), in)
	}
}

func TestSanitizeURL_secretLike(t *testing.T) {
	t.Parallel()
	testCases := []struct{ in, want string }{
		// Secret-like custom resources, in any namespace, and watched.
		{
			in:   "/apis/external-secrets.io/v1/namespaces/p/externalsecrets/repo-creds",
			want: "/apis/external-secrets.io/v1/namespaces/p/externalsecrets/{redacted}",
		},
		{
			in:   "/apis/external-secrets.io/v1/clustersecretstores/vault",
			want: "/apis/external-secrets.io/v1/clustersecretstores/{redacted}",
		},
		{
			in:   "/apis/bitnami.com/v1alpha1/namespaces/secrets/sealedsecrets/repo-creds/status",
			want: "/apis/bitnami.com/v1alpha1/namespaces/secrets/sealedsecrets/{redacted}/status",
		},
		{
			in:   "/api/v1/watch/namespaces/p/secrets/repo-creds",
			want: "/api/v1/watch/namespaces/p/secrets/{redacted}",
		},
		{
			in:   "https://kube/k8s/clusters/c1/api/v1/namespaces/p/secrets/repo-creds",
			want: "https://kube/k8s/clusters/c1/api/v1/namespaces/p/secrets/{redacted}",
		},
		// Names of other kinds are kept, in a namespace or group named for secrets.
		{
			in:   "/api/v1/namespaces/my-secrets/configmaps/cfg",
			want: "/api/v1/namespaces/my-secrets/configmaps/cfg",
		},
		{
			in:   "/apis/secrets.hashicorp.com/v1beta1/namespaces/p/vaultauths/a",
			want: "/apis/secrets.hashicorp.com/v1beta1/namespaces/p/vaultauths/a",
		},
		{
			in:   "https://github.com/secret-org/repo",
			want: "https://github.com/secret-org/repo",
		},
	}
	for _, testCase := range testCases {
		require.Equal(t, testCase.want, SanitizeURL(testCase.in), testCase.in)
	}
}

func TestRedactRequestPaths(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`error: Post "https://host/services/T0/B0/tok": EOF`: `error: Post "https://host/{redacted}": EOF`,
		// Without a scheme.
		`Post "host/tok": unsupported protocol scheme ""`: `Post "host/{redacted}": unsupported protocol scheme ""`,
		// An empty first segment, a port, and an escaped quote.
		`Get "https://host:8443//tok": EOF`:           `Get "https://host:8443/{redacted}": EOF`,
		`parse "https://host/a\"b/tok": invalid port`: `parse "https://host/{redacted}": invalid port`,
		// More than one.
		`Get "https://a/x": EOF; Put "https://b/y"`: `Get "https://a/{redacted}": EOF; Put "https://b/{redacted}"`,
		// No path.
		`Get "https://host": EOF`:  `Get "https://host": EOF`,
		`Get "https://host/": EOF`: `Get "https://host/": EOF`,
		// Not a failed request.
		`error cloning "https://github.com/org/repo.git": EOF`: `error cloning "https://github.com/org/repo.git": EOF`,
		`failed to parse "charts/app/values.yaml": EOF`:        `failed to parse "charts/app/values.yaml": EOF`,
	} {
		require.Equal(t, want, redactRequestPaths(in), in)
	}
}

func TestRedactBearerTokens(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`"Authorization: Bearer abc.DEF-123_~+/=="`: `"Authorization: Bearer {redacted}"`,
		"authorization: bearer abcdefgh rejected":   "authorization: bearer {redacted} rejected",
		"invalid bearer token":                      "invalid bearer token",
		`Bearer realm="https://ghcr.io/token"`:      `Bearer realm="https://ghcr.io/token"`,
	} {
		require.Equal(t, want, redactBearerTokens(in), in)
	}
}

func TestRedactURLs(t *testing.T) {
	t.Parallel()
	require.Equal(
		t,
		`error cloning "https://github.com/org/repo.git": auth failed; see https://example.com/doc`,
		RedactURLs(
			`error cloning "https://x-access-token:ghp_abc@github.com/org/repo.git": `+
				`auth failed; see https://example.com/doc?sig=1`,
		),
	)
	require.Equal(t, "no urls here", RedactURLs("no urls here"))
	// A backtick ends a URL, as quotes do.
	require.Equal(
		t,
		"Get `https://host/x`: EOF",
		RedactURLs("Get `https://user:tok@host/x`: EOF"),
	)
	// A password with an unescaped space.
	require.Equal(
		t,
		"error cloning https://github.com/org/repo: auth failed",
		RedactURLs("error cloning https://user:p ss@github.com/org/repo: auth failed"),
	)
	// A URL within another.
	require.Equal(
		t,
		"repos https://a/x,https://b/y failed",
		RedactURLs("repos https://a/x,https://user:tok@b/y failed"),
	)
	require.Equal(
		t,
		"Get http://proxy:3128/https://host/x: EOF",
		RedactURLs("Get http://proxy:3128/https://user:tok@host/x: EOF"),
	)
	require.Equal(
		t,
		`Get "https://kube/api/v1/namespaces/p/secrets/{redacted}": EOF`,
		RedactURLs(`Get "https://kube/api/v1/namespaces/p/secrets/repo-creds?timeout=10s": EOF`),
	)
	// Ambiguous with such a password: redacted up to the '@'.
	require.Equal(t, "dial https://b", RedactURLs("dial https://host:80 for a@b"))
}

func TestRedactLastPathSegment(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		path     string
		expected string
	}{
		{path: "/webhooks/github/0123abcd", expected: "/webhooks/github/{redacted}"},
		{path: "/webhooks/github/0123abcd/", expected: "/webhooks/github/{redacted}"},
		{path: "/", expected: "/"},
		{path: "no-slash", expected: "no-slash"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.path, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, testCase.expected, RedactLastPathSegment(testCase.path))
		})
	}
}

// secretLikeType is a Kubernetes type and whether it is namespaced.
type secretLikeType struct {
	gvr        schema.GroupVersionResource
	kind       string
	namespaced bool
}

// secretLikeTypes are Secret-like types, built in and from common operators,
// whose object names must never be recorded.
var secretLikeTypes = []secretLikeType{
	{
		gvr:  schema.GroupVersionResource{Version: "v1", Resource: "secrets"},
		kind: "Secret", namespaced: true,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "externalsecrets"},
		kind: "ExternalSecret", namespaced: true,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "clusterexternalsecrets"},
		kind: "ClusterExternalSecret", namespaced: false,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "secretstores"},
		kind: "SecretStore", namespaced: true,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "clustersecretstores"},
		kind: "ClusterSecretStore", namespaced: false,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1alpha1", Resource: "pushsecrets"},
		kind: "PushSecret", namespaced: true,
	},
	{
		gvr:  schema.GroupVersionResource{Group: "bitnami.com", Version: "v1alpha1", Resource: "sealedsecrets"},
		kind: "SealedSecret", namespaced: true,
	},
	{
		gvr: schema.GroupVersionResource{
			Group:    "secrets-store.csi.x-k8s.io",
			Version:  "v1",
			Resource: "secretproviderclasses",
		},
		kind:       "SecretProviderClass",
		namespaced: true,
	},
	{
		gvr: schema.GroupVersionResource{
			Group:    "secrets.hashicorp.com",
			Version:  "v1beta1",
			Resource: "vaultstaticsecrets",
		},
		kind:       "VaultStaticSecret",
		namespaced: true,
	},
}

// leakedName is a name that says whose credentials an object holds.
const leakedName = "acme-prod-deploy-key"

// spanText returns everything span records as text: its name, attributes,
// events' attributes and status description.
func spanText(span sdktrace.ReadOnlySpan) []string {
	text := []string{span.Name(), span.Status().Description}
	for _, a := range span.Attributes() {
		text = append(text, a.Value.String())
	}
	for _, e := range span.Events() {
		for _, a := range e.Attributes {
			text = append(text, a.Value.String())
		}
	}
	return text
}

func TestSecretLikeRedaction_kubernetesClient(t *testing.T) {
	// Not parallel: installs a global tracer provider.
	ended := telemetrytest.RecordSpans(t)
	configMaps := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	for _, typ := range append(slices.Clone(secretLikeTypes), secretLikeType{configMaps, "ConfigMap", true}) {
		t.Run(typ.gvr.Resource, func(t *testing.T) {
			// The API server names the object in its error.
			status := apierrors.NewNotFound(typ.gvr.GroupResource(), leakedName).ErrStatus
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(status)
			}))
			defer srv.Close()
			cfg := &rest.Config{Host: srv.URL}
			WrapRESTConfig(cfg)
			client, err := dynamic.NewForConfig(cfg)
			require.NoError(t, err)
			var resource dynamic.ResourceInterface = client.Resource(typ.gvr)
			obj := &unstructured.Unstructured{}
			obj.SetGroupVersionKind(typ.gvr.GroupVersion().WithKind(typ.kind))
			obj.SetName(leakedName)
			if typ.namespaced {
				// A namespace named "secrets" doesn't hide a Secret-like name.
				resource = client.Resource(typ.gvr).Namespace("secrets")
				obj.SetNamespace("secrets")
			}
			byName := metav1.ListOptions{FieldSelector: "metadata.name=" + leakedName}
			// The same object by raw path.
			objPath := "/apis/" + typ.gvr.Group + "/" + typ.gvr.Version
			if typ.gvr.Group == "" {
				objPath = "/api/" + typ.gvr.Version
			}
			if typ.namespaced {
				objPath += "/namespaces/secrets"
			}
			objPath += "/" + typ.gvr.Resource + "/" + leakedName
			restClient, err := rest.UnversionedRESTClientFor(&rest.Config{
				Host:          cfg.Host,
				WrapTransport: cfg.WrapTransport,
				ContentConfig: rest.ContentConfig{NegotiatedSerializer: scheme.Codecs.WithoutConversion()},
			})
			require.NoError(t, err)
			httpClient, err := rest.HTTPClientFor(cfg)
			require.NoError(t, err)

			before := len(ended())
			tracer := otel.Tracer("test")
			for _, call := range []func(context.Context) error{
				func(ctx context.Context) error {
					_, err := resource.Get(ctx, leakedName, metav1.GetOptions{})
					return err
				},
				func(ctx context.Context) error {
					_, err := resource.Get(ctx, leakedName, metav1.GetOptions{}, "status")
					return err
				},
				func(ctx context.Context) error {
					_, err := resource.Update(ctx, obj, metav1.UpdateOptions{})
					return err
				},
				func(ctx context.Context) error {
					_, err := resource.Patch(ctx, leakedName, types.MergePatchType, []byte("{}"), metav1.PatchOptions{})
					return err
				},
				func(ctx context.Context) error { return resource.Delete(ctx, leakedName, metav1.DeleteOptions{}) },
				func(ctx context.Context) error { _, err := resource.List(ctx, byName); return err },
				func(ctx context.Context) error { _, err := resource.Watch(ctx, byName); return err },
				func(ctx context.Context) error { _, err := restClient.Get().AbsPath(objPath).DoRaw(ctx); return err },
				func(ctx context.Context) error {
					return restClient.Delete().AbsPath(objPath + "/status").Do(ctx).Error()
				},
				func(ctx context.Context) error {
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+objPath+"?watch=1", nil)
					require.NoError(t, err)
					res, err := httpClient.Do(req)
					require.NoError(t, err)
					require.NoError(t, res.Body.Close())
					return errors.New(res.Status)
				},
			} {
				// The caller records the client's error, as controllers do.
				ctx, span := tracer.Start(t.Context(), "caller")
				err := call(ctx)
				require.Error(t, err)
				RecordError(span, err)
				span.SetAttributes(ObjectAttributes(obj)...)
				span.End()
			}

			spans := ended()[before:]
			// Nine client spans (a list watch isn't traced) and their callers.
			require.Len(t, spans, 19)
			var text []string
			for _, span := range spans {
				text = append(text, spanText(span)...)
			}
			joined := strings.Join(text, "\n")
			if typ.kind == "ConfigMap" {
				require.Contains(t, joined, leakedName)
				return
			}
			require.NotContains(t, joined, leakedName)
			require.Contains(t, joined, "{redacted}")
		})
	}
}

func TestSecretLikeRedaction_objects(t *testing.T) {
	t.Parallel()
	type SealedSecret struct {
		metav1.TypeMeta
		metav1.ObjectMeta
	}
	meta := metav1.ObjectMeta{Namespace: "smoke", Name: leakedName}
	objects := map[string]metav1.Object{
		"typed Secret":      &corev1.Secret{ObjectMeta: meta},
		"typed custom kind": &SealedSecret{ObjectMeta: meta},
		"kindless Unstructured": func() metav1.Object {
			u := &unstructured.Unstructured{}
			u.SetNamespace("smoke")
			u.SetName(leakedName)
			return u
		}(),
		"kindless PartialObjectMetadata": &metav1.PartialObjectMetadata{ObjectMeta: meta},
	}
	for _, typ := range secretLikeTypes {
		gvk := typ.gvr.GroupVersion().WithKind(typ.kind)
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace("smoke")
		u.SetName(leakedName)
		objects["Unstructured "+typ.kind] = u
		p := &metav1.PartialObjectMetadata{ObjectMeta: meta}
		p.SetGroupVersionKind(gvk)
		objects["PartialObjectMetadata "+typ.kind] = p
	}
	for name, obj := range objects {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			attrs := ObjectAttributes(obj)
			require.Contains(t, attrs, NamespaceAttribute("smoke"))
			for _, a := range attrs {
				require.NotContains(t, a.Value.String(), leakedName)
			}
		})
	}

	// A kind that isn't Secret-like keeps its name, typed or not.
	cm := &unstructured.Unstructured{}
	cm.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMap"))
	cm.SetName("cfg")
	require.Equal(
		t,
		[]attribute.KeyValue{KindKey.String("ConfigMap"), NameKey.String("cfg")},
		ObjectAttributes(cm),
	)
}

func TestSecretLikeRedaction_errors(t *testing.T) {
	t.Parallel()
	for _, typ := range secretLikeTypes {
		gr := typ.gvr.GroupResource()
		gk := schema.GroupKind{Group: typ.gvr.Group, Kind: typ.kind}
		for _, err := range []error{
			apierrors.NewNotFound(gr, leakedName),
			apierrors.NewAlreadyExists(gr, leakedName),
			apierrors.NewConflict(gr, leakedName, errors.New("the object has been modified")),
			apierrors.NewForbidden(gr, leakedName, errors.New(`cannot get resource "`+gr.Resource+`"`)),
			apierrors.NewInvalid(gk, leakedName, field.ErrorList{field.Required(field.NewPath("spec"), "")}),
		} {
			t.Run(err.Error(), func(t *testing.T) {
				t.Parallel()
				tracer, recorder := recordingTracer()
				_, span := tracer.Start(t.Context(), "test")
				RecordError(span, err)
				span.End()
				for _, text := range spanText(recorder.Ended()[0]) {
					require.NotContains(t, text, leakedName)
				}
			})
		}
	}
}

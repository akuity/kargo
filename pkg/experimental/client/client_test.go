package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	kargogen "github.com/akuity/kargo/pkg/x/client/generated"
)

func TestGetFreightRaw(t *testing.T) {
	t.Parallel()
	// The generated client could not decode this into a Freight: its alias
	// is not a string.
	const freightJSON = `{"alias":42,"unknown":true}`
	testCases := []struct {
		name    string
		ctx     func() context.Context
		opts    *GetFreightOptions
		handler http.HandlerFunc
		assert  func(*testing.T, []byte, error)
	}{
		{
			name: "error status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "freight not found", http.StatusNotFound)
			},
			assert: func(t *testing.T, body []byte, err error) {
				require.Nil(t, body)
				statusErr := &StatusError{}
				require.True(t, errors.As(err, &statusErr), err)
				require.Equal(t, http.StatusNotFound, statusErr.StatusCode)
				require.Equal(t, "freight not found\n", string(statusErr.Body))
				require.ErrorContains(t, err, "404 Not Found: freight not found")
			},
		},
		{
			name: "body returned as it is",
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "/v1beta1/projects/demo/freight/a%2Fb", r.URL.EscapedPath())
				require.Empty(t, r.URL.RawQuery)
				require.Equal(t, "application/json", r.Header.Get("Accept"))
				// No request body, so no content type.
				require.Empty(t, r.Header.Get("Content-Type"))
				require.Equal(t, "Bearer token", r.Header.Get("Authorization"))
				require.Equal(t, "test-agent", r.Header.Get("User-Agent"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(freightJSON))
			},
			assert: func(t *testing.T, body []byte, err error) {
				require.NoError(t, err)
				require.Equal(t, freightJSON, string(body))
			},
		},
		{
			name: "options with neither set",
			opts: &GetFreightOptions{},
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Empty(t, r.URL.RawQuery)
				_, _ = w.Write([]byte(freightJSON))
			},
			assert: func(t *testing.T, _ []byte, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "name only",
			opts: &GetFreightOptions{NameOnly: true},
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "nameOnly=true", r.URL.RawQuery)
				_, _ = w.Write([]byte(freightJSON))
			},
			assert: func(t *testing.T, _ []byte, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "alias only",
			opts: &GetFreightOptions{AliasOnly: true},
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "aliasOnly=true", r.URL.RawQuery)
				_, _ = w.Write([]byte(freightJSON))
			},
			assert: func(t *testing.T, _ []byte, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "both are sent, for the server to refuse",
			opts: &GetFreightOptions{NameOnly: true, AliasOnly: true},
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "aliasOnly=true&nameOnly=true", r.URL.RawQuery)
				http.Error(w, "nameOnly and aliasOnly cannot be set at the same time", http.StatusBadRequest)
			},
			assert: func(t *testing.T, _ []byte, err error) {
				statusErr := &StatusError{}
				require.True(t, errors.As(err, &statusErr), err)
				require.Equal(t, http.StatusBadRequest, statusErr.StatusCode)
			},
		},
		{
			name: "credential from the context",
			ctx: func() context.Context {
				return context.WithValue(
					context.Background(),
					kargogen.ContextAPIKeys,
					map[string]kargogen.APIKey{
						"BearerAuth": {Key: "other", Prefix: "Bearer"},
					},
				)
			},
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "Bearer other", r.Header.Get("Authorization"))
				_, _ = w.Write([]byte(freightJSON))
			},
			assert: func(t *testing.T, body []byte, err error) {
				require.NoError(t, err)
				require.Equal(t, freightJSON, string(body))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(testCase.handler)
			t.Cleanup(srv.Close)
			cfg := kargogen.NewConfiguration()
			cfg.Servers = kargogen.ServerConfigurations{{URL: srv.URL}}
			cfg.HTTPClient = srv.Client()
			cfg.UserAgent = "test-agent"
			cfg.AddDefaultHeader("Authorization", "Bearer token")
			ctx := context.Background()
			if testCase.ctx != nil {
				ctx = testCase.ctx()
			}
			body, err := New(kargogen.NewAPIClient(cfg)).GetFreightRaw(ctx, "demo", "a/b", testCase.opts)
			testCase.assert(t, body, err)
		})
	}
}

func TestGetFreight(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name    string
		handler http.HandlerFunc
		assert  func(*testing.T, *kargoapi.Freight, error)
	}{
		{
			name: "error status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "freight not found", http.StatusNotFound)
			},
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.Nil(t, freight)
				statusErr := &StatusError{}
				require.True(t, errors.As(err, &statusErr), err)
				require.Equal(t, http.StatusNotFound, statusErr.StatusCode)
			},
		},
		{
			name: "malformed body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"alias":42}`))
			},
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.Nil(t, freight)
				require.ErrorContains(t, err, "error decoding Freight")
			},
		},
		{
			name: "Freight decoded",
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "/v1beta1/projects/demo/freight/abc", r.URL.Path)
				require.Equal(t, "aliasOnly=true", r.URL.RawQuery)
				_, _ = w.Write([]byte(`{
					"metadata": {"namespace": "demo", "name": "abc"},
					"alias": "happy-cat",
					"origin": {"kind": "Warehouse", "name": "wh"},
					"images": [{"repoURL": "nginx", "tag": "1.0"}],
					"status": {"metadata": {"k": {"a": 1}}}
				}`))
			},
			assert: func(t *testing.T, freight *kargoapi.Freight, err error) {
				require.NoError(t, err)
				require.Equal(t, "demo", freight.Namespace)
				require.Equal(t, "abc", freight.Name)
				require.Equal(t, "happy-cat", freight.Alias)
				require.Equal(t, kargoapi.FreightOrigin{
					Kind: kargoapi.FreightOriginKindWarehouse,
					Name: "wh",
				}, freight.Origin)
				require.Equal(t, []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0"}}, freight.Images)
				require.JSONEq(t, `{"a":1}`, string(freight.Status.Metadata["k"].Raw))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(testCase.handler)
			t.Cleanup(srv.Close)
			cfg := kargogen.NewConfiguration()
			cfg.Servers = kargogen.ServerConfigurations{{URL: srv.URL}}
			cfg.HTTPClient = srv.Client()
			freight, err := New(kargogen.NewAPIClient(cfg)).GetFreight(
				context.Background(),
				"demo",
				"abc",
				&GetFreightOptions{AliasOnly: true},
			)
			testCase.assert(t, freight, err)
		})
	}
}

// newTestClient returns a client of a server handling requests with the
// handler.
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cfg := kargogen.NewConfiguration()
	cfg.Servers = kargogen.ServerConfigurations{{URL: srv.URL}}
	cfg.HTTPClient = srv.Client()
	return New(kargogen.NewAPIClient(cfg))
}

func TestCreateFreightRaw(t *testing.T) {
	t.Parallel()
	// Neither is a createFreightRequest, nor a Freight, the generated client
	// could encode or decode.
	const reqJSON = `{"freight":{"alias":42}}`
	const respJSON = `{"alias":42,"unknown":true}`
	testCases := []struct {
		name    string
		handler http.HandlerFunc
		assert  func(*testing.T, []byte, bool, error)
	}{
		{
			name: "error status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "freight name is required", http.StatusBadRequest)
			},
			assert: func(t *testing.T, body []byte, created bool, err error) {
				require.Nil(t, body)
				require.False(t, created)
				statusErr := &StatusError{}
				require.True(t, errors.As(err, &statusErr), err)
				require.Equal(t, http.StatusBadRequest, statusErr.StatusCode)
				require.Equal(t, "freight name is required\n", string(statusErr.Body))
			},
		},
		{
			name: "created",
			handler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/v1beta1/projects/demo/freight", r.URL.Path)
				require.Empty(t, r.URL.RawQuery)
				require.Equal(t, "application/json", r.Header.Get("Content-Type"))
				require.Equal(t, "application/json", r.Header.Get("Accept"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				// The request body is sent as it is.
				require.Equal(t, reqJSON, string(body))
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(respJSON))
			},
			assert: func(t *testing.T, body []byte, created bool, err error) {
				require.NoError(t, err)
				require.True(t, created)
				require.Equal(t, respJSON, string(body))
			},
		},
		{
			name: "already existing",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(respJSON))
			},
			assert: func(t *testing.T, body []byte, created bool, err error) {
				require.NoError(t, err)
				require.False(t, created)
				require.Equal(t, respJSON, string(body))
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t, testCase.handler)
			body, created, err := c.CreateFreightRaw(context.Background(), "demo", []byte(reqJSON))
			testCase.assert(t, body, created, err)
		})
	}
}

func TestCreateFreight(t *testing.T) {
	t.Parallel()
	freight := &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{Name: "abc"},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: "wh",
		},
		Images: []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0"}},
	}
	metadata := map[string]apiextensionsv1.JSON{"k": {Raw: []byte(`{"a":1}`)}}
	testCases := []struct {
		name     string
		metadata map[string]apiextensionsv1.JSON
		handler  http.HandlerFunc
		assert   func(*testing.T, *kargoapi.Freight, bool, error)
	}{
		{
			name: "error status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "forbidden", http.StatusForbidden)
			},
			assert: func(t *testing.T, stored *kargoapi.Freight, created bool, err error) {
				require.Nil(t, stored)
				require.False(t, created)
				statusErr := &StatusError{}
				require.True(t, errors.As(err, &statusErr), err)
				require.Equal(t, http.StatusForbidden, statusErr.StatusCode)
			},
		},
		{
			name: "malformed response body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"alias":42}`))
			},
			assert: func(t *testing.T, stored *kargoapi.Freight, created bool, err error) {
				require.Nil(t, stored)
				require.False(t, created)
				require.ErrorContains(t, err, "error decoding Freight")
			},
		},
		{
			name: "created without metadata",
			handler: func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				// Metadata is omitted when there is none.
				require.JSONEq(t, `{"freight":{
					"metadata":{"name":"abc"},
					"origin":{"kind":"Warehouse","name":"wh"},
					"images":[{"repoURL":"nginx","tag":"1.0"}],
					"status":{}
				}}`, string(body))
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{
					"metadata":{"namespace":"demo","name":"abc"},
					"alias":"happy-cat"
				}`))
			},
			assert: func(t *testing.T, stored *kargoapi.Freight, created bool, err error) {
				require.NoError(t, err)
				require.True(t, created)
				require.Equal(t, "demo", stored.Namespace)
				require.Equal(t, "abc", stored.Name)
				require.Equal(t, "happy-cat", stored.Alias)
			},
		},
		{
			name:     "already existing, with metadata",
			metadata: metadata,
			handler: func(w http.ResponseWriter, r *http.Request) {
				req := createFreightRequest{}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				require.Equal(t, "abc", req.Freight.Name)
				require.Equal(t, metadata, req.Metadata)
				_, _ = w.Write([]byte(`{"metadata":{"namespace":"demo","name":"abc"}}`))
			},
			assert: func(t *testing.T, stored *kargoapi.Freight, created bool, err error) {
				require.NoError(t, err)
				require.False(t, created)
				require.Equal(t, "abc", stored.Name)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t, testCase.handler)
			stored, created, err := c.CreateFreight(context.Background(), "demo", freight, testCase.metadata)
			testCase.assert(t, stored, created, err)
		})
	}
}

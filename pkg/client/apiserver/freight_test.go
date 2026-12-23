package apiserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/client/dataplane/freightclient"
)

func TestGetFreight(t *testing.T) {
	t.Parallel()

	var gotQuery url.Values
	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /v1beta1/projects/{project}/freight/{freightNameOrAlias}",
		func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			if gotQuery.Get("nameOnly") == "true" && gotQuery.Get("aliasOnly") == "true" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "nameOnly and aliasOnly cannot be set at the same time",
				})
				return
			}
			switch r.PathValue("freightNameOrAlias") {
			case "missing":
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "freight not found"})
				return
			case "broken":
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal error"})
				return
			}
			_ = json.NewEncoder(w).Encode(kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: r.PathValue("freightNameOrAlias")},
			})
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("matches by name only", func(t *testing.T) {
		f, err := c.GetFreight(t.Context(), "demo", "fr-1")
		require.NoError(t, err)
		require.NotNil(t, f)
		require.Equal(t, "fr-1", f.Name)
		// The client must never let the name match an alias.
		require.Equal(t, "true", gotQuery.Get("nameOnly"))
		require.Equal(t, "false", gotQuery.Get("aliasOnly"))
	})
	t.Run("returns nil when missing", func(t *testing.T) {
		f, err := c.GetFreight(t.Context(), "demo", "missing")
		require.NoError(t, err)
		require.Nil(t, f)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		f, err := c.GetFreight(t.Context(), "demo", "broken")
		require.Error(t, err)
		require.ErrorContains(t, err, "internal error")
		require.Nil(t, f)
	})
}

func TestGetFreightByAlias(t *testing.T) {
	t.Parallel()

	var gotQuery url.Values
	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /v1beta1/projects/{project}/freight/{freightNameOrAlias}",
		func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			if gotQuery.Get("nameOnly") == "true" && gotQuery.Get("aliasOnly") == "true" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "nameOnly and aliasOnly cannot be set at the same time",
				})
				return
			}
			switch r.PathValue("freightNameOrAlias") {
			case "missing":
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "freight not found"})
				return
			case "broken":
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal error"})
				return
			}
			_ = json.NewEncoder(w).Encode(kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "fr-1"},
				Alias:      r.PathValue("freightNameOrAlias"),
			})
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("matches by alias only", func(t *testing.T) {
		f, err := c.GetFreightByAlias(t.Context(), "demo", "my-alias")
		require.NoError(t, err)
		require.NotNil(t, f)
		require.Equal(t, "fr-1", f.Name)
		require.Equal(t, "my-alias", f.Alias)
		// The client must never let the alias match a name.
		require.Equal(t, "false", gotQuery.Get("nameOnly"))
		require.Equal(t, "true", gotQuery.Get("aliasOnly"))
	})
	t.Run("returns nil when missing", func(t *testing.T) {
		f, err := c.GetFreightByAlias(t.Context(), "demo", "missing")
		require.NoError(t, err)
		require.Nil(t, f)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		f, err := c.GetFreightByAlias(t.Context(), "demo", "broken")
		require.Error(t, err)
		require.ErrorContains(t, err, "internal error")
		require.Nil(t, f)
	})
}

func TestGetFreightByNameOrAlias(t *testing.T) {
	t.Parallel()

	var gotQuery url.Values
	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /v1beta1/projects/{project}/freight/{freightNameOrAlias}",
		func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			if gotQuery.Get("nameOnly") == "true" && gotQuery.Get("aliasOnly") == "true" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "nameOnly and aliasOnly cannot be set at the same time",
				})
				return
			}
			switch r.PathValue("freightNameOrAlias") {
			case "missing":
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "freight not found"})
				return
			case "broken":
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal error"})
				return
			}
			_ = json.NewEncoder(w).Encode(kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "fr-1"},
				Alias:      "my-alias",
			})
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("matches by name or alias", func(t *testing.T) {
		f, err := c.GetFreightByNameOrAlias(t.Context(), "demo", "my-alias")
		require.NoError(t, err)
		require.NotNil(t, f)
		require.Equal(t, "fr-1", f.Name)
		require.Equal(t, "my-alias", f.Alias)
		// Neither restriction is set, so the server may match either.
		require.Equal(t, "false", gotQuery.Get("nameOnly"))
		require.Equal(t, "false", gotQuery.Get("aliasOnly"))
	})
	t.Run("returns nil when missing", func(t *testing.T) {
		f, err := c.GetFreightByNameOrAlias(t.Context(), "demo", "missing")
		require.NoError(t, err)
		require.Nil(t, f)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		f, err := c.GetFreightByNameOrAlias(t.Context(), "demo", "broken")
		require.Error(t, err)
		require.ErrorContains(t, err, "internal error")
		require.Nil(t, f)
	})
}

func TestListFreightFromOrigin(t *testing.T) {
	t.Parallel()

	writeList := func(w http.ResponseWriter, names ...string) {
		items := make([]kargoapi.Freight, 0, len(names))
		for _, n := range names {
			items = append(items, kargoapi.Freight{
				ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: n},
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(kargoapi.FreightList{Items: items})
	}

	var gotOriginKind, gotOriginName string
	var gotQuery url.Values
	mux := http.NewServeMux()
	mux.HandleFunc(
		"GET /v1beta1/projects/{project}/internal/origin/{originKind}/{originName}/freight",
		func(w http.ResponseWriter, r *http.Request) {
			gotOriginKind = r.PathValue("originKind")
			gotOriginName = r.PathValue("originName")
			gotQuery = r.URL.Query()
			if gotOriginKind != string(kargoapi.FreightOriginKindWarehouse) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported origin kind"})
				return
			}
			switch kargoapi.FreightAvailabilityStrategy(gotQuery.Get("availabilityStrategy")) {
			case "", kargoapi.FreightAvailabilityStrategyAll, kargoapi.FreightAvailabilityStrategyOneOf:
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported AvailabilityStrategy"})
				return
			}
			writeList(w, "wh-1", "wh-2", "wh-3")
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	names := func(fs []kargoapi.Freight) []string {
		out := make([]string, len(fs))
		for i, f := range fs {
			out[i] = f.Name
		}
		return out
	}
	origin := kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "wh"}

	t.Run("without options", func(t *testing.T) {
		fs, err := c.ListFreightFromOrigin(t.Context(), "demo", origin, nil)
		require.NoError(t, err)
		require.Equal(t, []string{"wh-1", "wh-2", "wh-3"}, names(fs))
		require.Equal(t, "Warehouse", gotOriginKind)
		require.Equal(t, "wh", gotOriginName)
		require.Empty(t, gotQuery)
	})
	t.Run("with empty options", func(t *testing.T) {
		_, err := c.ListFreightFromOrigin(
			t.Context(),
			"demo",
			origin,
			&freightclient.ListFreightFromOriginOptions{},
		)
		require.NoError(t, err)
		require.Empty(t, gotQuery)
	})
	t.Run("sends options as query parameters", func(t *testing.T) {
		_, err := c.ListFreightFromOrigin(
			t.Context(),
			"demo",
			origin,
			&freightclient.ListFreightFromOriginOptions{
				ApprovedFor:          "downstream",
				VerifiedIn:           []string{"up-a", "up-b"},
				CurrentlyIn:          "up-a",
				AvailabilityStrategy: kargoapi.FreightAvailabilityStrategyAll,
				RequiredSoakTime:     &metav1.Duration{Duration: 90 * time.Minute},
			},
		)
		require.NoError(t, err)
		require.Equal(t, "downstream", gotQuery.Get("approvedFor"))
		require.Equal(t, []string{"up-a", "up-b"}, gotQuery["verifiedIn"])
		require.Equal(t, "up-a", gotQuery.Get("currentlyIn"))
		require.Equal(t, "All", gotQuery.Get("availabilityStrategy"))
		require.Equal(t, "1h30m0s", gotQuery.Get("requiredSoakTime"))
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		_, err := c.ListFreightFromOrigin(
			t.Context(),
			"demo",
			kargoapi.FreightOrigin{Kind: "Bogus", Name: "wh"},
			nil,
		)
		require.Error(t, err)
		require.ErrorContains(t, err, "unsupported origin kind")
	})
	t.Run("surfaces the server's rejection of options", func(t *testing.T) {
		fs, err := c.ListFreightFromOrigin(
			t.Context(),
			"demo",
			origin,
			&freightclient.ListFreightFromOriginOptions{AvailabilityStrategy: "Bogus"},
		)
		require.Error(t, err)
		require.ErrorContains(t, err, "unsupported AvailabilityStrategy")
		require.Nil(t, fs)
	})
}

func TestPatchFreightAlias(t *testing.T) {
	t.Parallel()

	var gotFreight, gotAlias string
	mux := http.NewServeMux()
	mux.HandleFunc(
		"PATCH /v1beta1/projects/{project}/freight/{freightNameOrAlias}/alias",
		func(w http.ResponseWriter, r *http.Request) {
			gotFreight = r.PathValue("freightNameOrAlias")
			gotAlias = r.URL.Query().Get("newAlias")
			switch gotAlias {
			case "":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error": "newAlias query parameter is required",
				})
				return
			case "taken":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "alias already used"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("sets the alias", func(t *testing.T) {
		err := c.PatchFreightAlias(t.Context(), "demo", "fr-1", "new-alias")
		require.NoError(t, err)
		require.Equal(t, "fr-1", gotFreight)
		require.Equal(t, "new-alias", gotAlias)
	})
	t.Run("surfaces the server's rejection of an empty alias", func(t *testing.T) {
		err := c.PatchFreightAlias(t.Context(), "demo", "fr-1", "")
		require.Error(t, err)
		require.ErrorContains(t, err, "newAlias query parameter is required")
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		err := c.PatchFreightAlias(t.Context(), "demo", "fr-1", "taken")
		require.Error(t, err)
		require.ErrorContains(t, err, "alias already used")
	})
}

func TestPatchFreightMetadata(t *testing.T) {
	t.Parallel()

	var gotFreight, gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc(
		"PATCH /v1beta1/projects/{project}/internal/freight/{freightName}/metadata",
		func(w http.ResponseWriter, r *http.Request) {
			gotFreight = r.PathValue("freightName")
			if gotFreight == "missing" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "freight not found"})
				return
			}
			raw, _ := io.ReadAll(r.Body)
			gotBody = string(raw)
			var body struct {
				Metadata map[string]any `json:"metadata"`
			}
			_ = json.Unmarshal(raw, &body)
			if len(body.Metadata) == 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "metadata is required"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("sends the metadata", func(t *testing.T) {
		err := c.PatchFreightMetadata(
			t.Context(),
			"demo",
			"fr-1",
			map[string]apiextensionsv1.JSON{"key": {Raw: []byte(`{"nested": [1, 2]}`)}},
		)
		require.NoError(t, err)
		require.Equal(t, "fr-1", gotFreight)
		require.JSONEq(t, `{"metadata":{"key":{"nested":[1,2]}}}`, gotBody)
	})
	t.Run("surfaces the server's rejection of empty metadata", func(t *testing.T) {
		err := c.PatchFreightMetadata(t.Context(), "demo", "fr-1", map[string]apiextensionsv1.JSON{})
		require.Error(t, err)
		require.ErrorContains(t, err, "metadata is required")
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		err := c.PatchFreightMetadata(
			t.Context(), "demo", "missing", map[string]apiextensionsv1.JSON{"key": {Raw: []byte(`"value"`)}})
		require.Error(t, err)
		require.ErrorContains(t, err, "freight not found")
	})
}

func TestMarkFreightsCurrentlyInStage(t *testing.T) {
	t.Parallel()

	var gotStage, gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc(
		"POST /v1beta1/projects/{project}/internal/stage-freight/{stage}/current",
		func(w http.ResponseWriter, r *http.Request) {
			gotStage = r.PathValue("stage")
			raw, _ := io.ReadAll(r.Body)
			gotBody = string(raw)
			if gotStage == "missing" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "project not found"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("sends the Freight names and sync time", func(t *testing.T) {
		syncTime := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
		err := c.MarkFreightsCurrentlyInStage(t.Context(), "demo", "test", []string{"fr-1", "fr-2"}, syncTime)
		require.NoError(t, err)
		require.Equal(t, "test", gotStage)
		require.JSONEq(t, `{"freightNames":["fr-1","fr-2"],"syncTime":"2026-11-20T10:00:00Z"}`, gotBody)
	})
	t.Run("sends the sync time in UTC", func(t *testing.T) {
		syncTime := time.Date(2026, 11, 20, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
		err := c.MarkFreightsCurrentlyInStage(t.Context(), "demo", "test", []string{"fr-1"}, syncTime)
		require.NoError(t, err)
		require.JSONEq(t, `{"freightNames":["fr-1"],"syncTime":"2026-11-20T10:00:00Z"}`, gotBody)
	})
	t.Run("sends an empty list for no Freight", func(t *testing.T) {
		// An empty list asks the API server to unmark all Freight currently in
		// the Stage.
		syncTime := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
		err := c.MarkFreightsCurrentlyInStage(t.Context(), "demo", "test", nil, syncTime)
		require.NoError(t, err)
		require.Equal(t, "test", gotStage)
		require.JSONEq(t, `{"syncTime":"2026-11-20T10:00:00Z"}`, gotBody)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		err := c.MarkFreightsCurrentlyInStage(t.Context(), "demo", "missing", []string{"fr-1"}, time.Now())
		require.Error(t, err)
		require.ErrorContains(t, err, "project not found")
	})
}

func TestClearStageFreights(t *testing.T) {
	t.Parallel()

	var gotProject, gotStage string
	mux := http.NewServeMux()
	mux.HandleFunc(
		"DELETE /v1beta1/projects/{project}/internal/stage-freight/{stage}",
		func(w http.ResponseWriter, r *http.Request) {
			gotProject = r.PathValue("project")
			gotStage = r.PathValue("stage")
			if gotStage == "missing" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "project not found"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("addresses the Stage by path", func(t *testing.T) {
		err := c.ClearStageFreights(t.Context(), "demo", "test")
		require.NoError(t, err)
		require.Equal(t, "demo", gotProject)
		require.Equal(t, "test", gotStage)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		err := c.ClearStageFreights(t.Context(), "demo", "missing")
		require.Error(t, err)
		require.ErrorContains(t, err, "project not found")
	})
}

func TestMarkFreightsVerifiedInStage(t *testing.T) {
	t.Parallel()

	var gotStage, gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc(
		"POST /v1beta1/projects/{project}/internal/stage-freight/{stage}/verified",
		func(w http.ResponseWriter, r *http.Request) {
			gotStage = r.PathValue("stage")
			raw, _ := io.ReadAll(r.Body)
			gotBody = string(raw)
			if gotStage == "missing" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "project not found"})
				return
			}
			w.WriteHeader(http.StatusOK)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	t.Run("sends the Freight names and verification time", func(t *testing.T) {
		verifiedAt := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
		err := c.MarkFreightsVerifiedInStage(
			t.Context(),
			"demo",
			"test",
			[]string{"fr-1", "fr-2"},
			verifiedAt,
		)
		require.NoError(t, err)
		require.Equal(t, "test", gotStage)
		require.JSONEq(
			t,
			`{"freightNames":["fr-1","fr-2"],"verifiedAt":"2026-11-20T10:00:00Z"}`,
			gotBody,
		)
	})
	t.Run("sends the verification time in UTC", func(t *testing.T) {
		verifiedAt := time.Date(2026, 11, 20, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
		err := c.MarkFreightsVerifiedInStage(t.Context(), "demo", "test", []string{"fr-1"}, verifiedAt)
		require.NoError(t, err)
		require.JSONEq(t, `{"freightNames":["fr-1"],"verifiedAt":"2026-11-20T10:00:00Z"}`, gotBody)
	})
	t.Run("sends a zero verification time", func(t *testing.T) {
		err := c.MarkFreightsVerifiedInStage(t.Context(), "demo", "test", []string{"fr-1"}, time.Time{})
		require.NoError(t, err)
		require.JSONEq(t, `{"freightNames":["fr-1"],"verifiedAt":"0001-01-01T00:00:00Z"}`, gotBody)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		err := c.MarkFreightsVerifiedInStage(t.Context(), "demo", "missing", []string{"fr-1"}, time.Time{})
		require.Error(t, err)
		require.ErrorContains(t, err, "project not found")
	})
}

func TestCreateFreight(t *testing.T) {
	t.Parallel()

	var gotFreight kargoapi.Freight
	mux := http.NewServeMux()
	mux.HandleFunc(
		"POST /v1beta1/projects/{project}/freight",
		func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Freight kargoapi.Freight `json:"freight"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotFreight = body.Freight
			w.Header().Set("Content-Type", "application/json")
			status := http.StatusCreated
			switch body.Freight.Name {
			case "broken":
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal error"})
				return
			case "existing":
				status = http.StatusOK
			}
			// Echo the submitted Freight back, as the API server returns the stored
			// resource.
			body.Freight.Namespace = r.PathValue("project")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(body.Freight)
		},
	)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	cp := newControlPlane(t, http.StatusOK)
	c, err := NewClient(t.Context(), validConfig(server.URL), cp.config())
	require.NoError(t, err)

	newFreight := func(name string) *kargoapi.Freight {
		return &kargoapi.Freight{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "demo"},
			Origin: kargoapi.FreightOrigin{
				Kind: kargoapi.FreightOriginKindWarehouse,
				Name: "test-warehouse",
			},
			Status: kargoapi.FreightStatus{
				Metadata: map[string]apiextensionsv1.JSON{
					"something": {Raw: []byte(`["a","b"]`)},
				},
			},
		}
	}

	t.Run("creates Freight with metadata", func(t *testing.T) {
		created, isNew, err := c.CreateFreight(t.Context(), newFreight("with-meta-1"))
		require.NoError(t, err)
		require.True(t, isNew)
		require.NotNil(t, created)
		require.Equal(t, "with-meta-1", created.Name)
		require.Equal(t, "demo", created.Namespace)
		// The request carried the metadata in the Freight's status.
		require.Equal(t, "with-meta-1", gotFreight.Name)
		require.Contains(t, gotFreight.Status.Metadata, "something")
		require.JSONEq(t, `["a","b"]`, string(gotFreight.Status.Metadata["something"].Raw))
	})
	t.Run("returns existing Freight as not new", func(t *testing.T) {
		existing, isNew, err := c.CreateFreight(t.Context(), newFreight("existing"))
		require.NoError(t, err)
		require.False(t, isNew)
		require.NotNil(t, existing)
		require.Equal(t, "existing", existing.Name)
		require.Equal(t, "demo", existing.Namespace)
	})
	t.Run("surfaces the server's error", func(t *testing.T) {
		created, isNew, err := c.CreateFreight(t.Context(), newFreight("broken"))
		require.Error(t, err)
		require.ErrorContains(t, err, "internal error")
		require.False(t, isNew)
		require.Nil(t, created)
	})
}

package server

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/gzhttp"
	"github.com/rs/cors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	rollouts "github.com/akuity/kargo/pkg/api/stubs/rollouts"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/promotionrolloutstore"
	"github.com/akuity/kargo/pkg/database/targetstatusstore"
	"github.com/akuity/kargo/pkg/database/targetstore"
	"github.com/akuity/kargo/pkg/database/verificationrolloutstore"
	"github.com/akuity/kargo/pkg/event"
	httputil "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/reconciler/nats"
	"github.com/akuity/kargo/pkg/server/config"
	"github.com/akuity/kargo/pkg/server/dex"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/promotionrollouts"
	"github.com/akuity/kargo/pkg/server/rbac"
	"github.com/akuity/kargo/pkg/server/targets"
)

//go:embed all:ui
var ui embed.FS

type server struct {
	cfg     config.ServerConfig
	client  kubernetes.Client
	rolesDB rbac.RolesDatabase
	sender  event.Sender
	// db reaches the database, which holds the resources that live there
	// rather than in Kubernetes, such as Targets. Each resource's store is
	// built from it. It is nil when the server runs without a database, in
	// which case the endpoints for those resources respond 501.
	db *database.Queries
	// events is where the stores built from db publish an event after each
	// write, for the controllers that drive the resources in the database.
	// It is nil when the server runs without NATS, such as in local mode,
	// in which case nothing is published.
	events *nats.Publisher

	// The following behaviors are overridable for testing purposes:

	// Common lookups:
	getStageFn func(
		context.Context,
		client.Client,
		types.NamespacedName,
	) (*kargoapi.Stage, error)
	getFreightByNameOrAliasFn func(
		ctx context.Context,
		c client.Client,
		project string,
		name string,
		alias string,
	) (*kargoapi.Freight, error)
	isFreightAvailableFn func(*kargoapi.Stage, *kargoapi.Freight) bool

	// Common Promotions:
	createPromotionFn func(
		context.Context,
		client.Object,
		...client.CreateOption,
	) error

	// Promote downstream:
	findDownstreamStagesFn func(
		context.Context,
		*kargoapi.Stage,
		kargoapi.FreightOrigin,
	) ([]kargoapi.Stage, error)

	// QueryFreight API:
	listFreightFn func(
		context.Context,
		client.ObjectList,
		...client.ListOption,
	) error
	getAvailableFreightForStageFn func(
		context.Context,
		*kargoapi.Stage,
	) ([]kargoapi.Freight, error)
	getFreightFromWarehousesFn func(
		ctx context.Context,
		project string,
		warehouses []string,
	) ([]kargoapi.Freight, error)
	getVerifiedFreightFn func(
		ctx context.Context,
		project string,
		upstreams []string,
	) ([]kargoapi.Freight, error)

	// Freight aliasing:
	patchFreightAliasFn func(
		ctx context.Context,
		freight *kargoapi.Freight,
		alias string,
	) error

	// Freight approval:
	patchFreightStatusFn func(
		ctx context.Context,
		cl client.Client,
		freight *kargoapi.Freight,
		newStatus kargoapi.FreightStatus,
	) error

	// Rollouts integration:
	getAnalysisTemplateFn func(
		context.Context,
		client.Client,
		types.NamespacedName,
	) (*rolloutsapi.AnalysisTemplate, error)

	getClusterAnalysisTemplateFn func(
		context.Context,
		client.Client,
		string,
	) (*rolloutsapi.ClusterAnalysisTemplate, error)

	getAnalysisRunFn func(
		context.Context,
		client.Client,
		types.NamespacedName,
	) (*rolloutsapi.AnalysisRun, error)

	// rolloutCreator creates the PromotionRollouts the promote endpoints
	// yield for a target-aware Stage. It is nil when the server runs without
	// a database. The PromotionRollout endpoints share it.
	rolloutCreator promotionrollouts.Creator

	// Special authorizations:
	authorizeFn func(
		ctx context.Context,
		verb string,
		gvr schema.GroupVersionResource,
		subresource string,
		key client.ObjectKey,
	) error
}

type Server interface {
	// Serve serves the API until ctx is canceled or either listener fails:
	// on public, which clients outside the cluster reach, and on internal,
	// which components inside the cluster reach.
	Serve(ctx context.Context, public, internal net.Listener) error
}

// NewServer returns a Server. The db may be nil, in which case the resources
// that live in the database are unavailable; see the server's db field. The
// events may be nil, in which case writes to those resources are not
// announced; see the server's events field.
func NewServer(
	cfg config.ServerConfig,
	kubeClient kubernetes.Client,
	rolesDB rbac.RolesDatabase,
	sender event.Sender,
	db *database.Queries,
	events *nats.Publisher,
) Server {
	s := &server{
		cfg:     cfg,
		client:  kubeClient,
		rolesDB: rolesDB,
		sender:  sender,
		db:      db,
		events:  events,
	}

	s.getStageFn = api.GetStage
	s.getFreightByNameOrAliasFn = api.GetFreightByNameOrAlias
	s.isFreightAvailableFn = s.isFreightAvailable
	s.createPromotionFn = kubeClient.Create
	s.findDownstreamStagesFn = s.findDownstreamStages
	s.listFreightFn = kubeClient.List
	s.getAvailableFreightForStageFn = s.getAvailableFreightForStage
	s.getFreightFromWarehousesFn = s.getFreightFromWarehouses
	s.getVerifiedFreightFn = s.getVerifiedFreight
	s.patchFreightAliasFn = s.patchFreightAlias
	s.patchFreightStatusFn = s.patchFreightStatus
	s.authorizeFn = kubeClient.Authorize
	if store := s.targetStore(); store != nil {
		s.rolloutCreator = promotionrollouts.NewCreator(
			s.rolloutStore(),
			store,
			cfg.PromotionRolloutCheck,
		)
	}
	s.getAnalysisTemplateFn = rollouts.GetAnalysisTemplate
	s.getClusterAnalysisTemplateFn = rollouts.GetClusterAnalysisTemplate
	s.getAnalysisRunFn = rollouts.GetAnalysisRun

	return s
}

// Serve implements Server.
func (s *server) Serve(ctx context.Context, public, internal net.Listener) error {
	mux := http.NewServeMux()

	mux.Handle("/healthz", newHealthHandler())

	for p, h := range s.cfg.AdditionalHandlers {
		mux.Handle(p, h)
	}

	// Add Gin REST router
	ginRouter, err := s.setupRESTRouter(ctx)
	if err != nil {
		return fmt.Errorf("error setting up REST router: %w", err)
	}
	mux.Handle("/v1beta1/", ginRouter)

	var dashboardFS fs.FS
	if s.cfg.DashboardFS != nil {
		dashboardFS = s.cfg.DashboardFS
	} else {
		var err error
		dashboardFS, err = fs.Sub(ui, "ui")
		if err != nil {
			return fmt.Errorf("error initializing UI file system: %w", err)
		}
	}
	mux.Handle("/", newDashboardRequestHandler(dashboardFS, s.cfg.BasePath))

	handler := wrapWithBasePath(mux, s.cfg.BasePath)

	// Dex's own configured issuer URL includes the API server's basePath, so
	// Dex routes its endpoints under that prefix on its own listener. Mount
	// the reverse proxy on an outer mux at the prefixed path so the basePath
	// is preserved end-to-end rather than getting stripped before forwarding.
	if s.cfg.DexProxyConfig != nil {
		dexProxy, err := dex.NewProxy(dex.ProxyConfigFromEnv())
		if err != nil {
			return fmt.Errorf("error initializing dex proxy: %w", err)
		}
		outer := http.NewServeMux()
		outer.Handle(s.cfg.BasePath+"/dex/", dexProxy)
		outer.Handle("/", handler)
		handler = outer
	}

	// Sometimes a permissive CORS policy is useful during local development.
	if s.cfg.PermissiveCORSPolicyEnabled {
		handler = cors.New(cors.Options{
			AllowCredentials: true,
			AllowedOrigins:   []string{"*"},
			AllowedMethods:   []string{"DELETE", "GET", "POST", "PUT"},
			AllowedHeaders:   []string{"Authorization", "Content-Type"},
		}).Handler(handler)
	}

	return s.serveHTTP(ctx, handler, public, internal)
}

// serveHTTP serves handler on both listeners until ctx is canceled or either
// listener fails, which stops the other.
func (s *server) serveHTTP(
	ctx context.Context,
	handler http.Handler,
	public net.Listener,
	internal net.Listener,
) error {
	logger := logging.LoggerFromContext(ctx)

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: time.Minute,
	}

	errCh := make(chan error, 2)
	go func() { errCh <- srv.Serve(public) }()
	go func() { errCh <- srv.Serve(internal) }()

	select {
	case <-ctx.Done():
		logger.Info("Gracefully stopping server...")
		time.Sleep(s.cfg.GracefulShutdownTimeout)
		return srv.Shutdown(context.Background())
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		closeErr := srv.Close()
		// Closing srv stops the other listener; wait for it. It may have
		// failed on its own, too.
		if otherErr := <-errCh; !errors.Is(otherErr, http.ErrServerClosed) {
			err = errors.Join(err, otherErr)
		}
		return errors.Join(err, closeErr)
	}
}

// wrapWithBasePath returns inner if basePath is empty, or otherwise an
// http.Handler that mounts inner under basePath via http.StripPrefix —
// inner's handlers continue to register at root-relative paths and the
// StripPrefix layer removes the basePath from each incoming URL before
// dispatching.
//
// The health check endpoint stays addressable at the root in parallel with
// the basePath-wrapped routes, so liveness / readiness probes that hit the
// Pod directly (never traversing the ingress that would otherwise prepend
// the basePath) keep working without basePath awareness.
func wrapWithBasePath(inner http.Handler, basePath string) http.Handler {
	if basePath == "" {
		return inner
	}
	stripped := http.StripPrefix(basePath, inner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			inner.ServeHTTP(w, r)
			return
		}
		// Bare basePath (e.g. "/my-kargo") with no trailing slash: redirect
		// to "/my-kargo/" ourselves. Otherwise StripPrefix would leave the
		// inner mux with an empty path, and its canonical-path redirect
		// would point at "/" (which has no basePath context).
		if r.URL.Path == basePath {
			u := *r.URL
			u.Path = basePath + "/"
			// u.RequestURI() renders only path and query, never scheme or
			// host, so this redirect always stays same-origin no matter what
			// a user's request contained. Path is hardcoded to basePath+"/"
			// above; the query string is carried through only so params
			// (e.g. "?tab=x") survive the redirect.
			// #nosec G710
			http.Redirect(w, r, u.RequestURI(), http.StatusMovedPermanently)
			return
		}
		stripped.ServeHTTP(w, r)
	})
}

// indexHTMLBasePlaceholder is the literal string the bundled UI's index.html
// is expected to contain in the `<base href>` slot. The dashboard handler
// substitutes the runtime basePath into this placeholder on each serve,
// allowing a single bundled artifact to serve correctly under any prefix.
// When the placeholder is absent (e.g. an older UI build), the HTML is
// served unchanged.
const indexHTMLBasePlaceholder = "__BASE_HREF__"

// indexHTMLBasePathPlaceholder is the literal string in the bundled UI's
// index.html that the dashboard handler replaces with the runtime basePath,
// surfaced to the UI as `window.__KARGO_BASE_PATH__` so the React app can
// configure routing and absolute-URL construction against the deployed
// prefix.
const indexHTMLBasePathPlaceholder = "__BASE_PATH__"

func newDashboardRequestHandler(uiFS fs.FS, basePath string) http.HandlerFunc {
	const indexHTML = "index.html"

	// Pre-render the index.html body once, substituting the basePath
	// placeholders. The render result is small and held in memory for the
	// life of the process so we don't pay the read+replace cost on every
	// request that falls through to index.html.
	renderedIndex, indexLastModified := renderIndexHTML(uiFS, indexHTML, basePath)
	serveIndex := func(w http.ResponseWriter, req *http.Request) {
		httputil.SetNoCacheHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, req, indexHTML, indexLastModified, bytes.NewReader(renderedIndex))
	}

	handler := http.FileServer(http.FS(uiFS))
	withoutGzip := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		path := filepath.Clean(req.URL.Path)
		if path == "/" {
			serveIndex(w, req)
			return
		}

		f, err := uiFS.Open(strings.TrimPrefix(path, "/"))
		if f != nil {
			defer f.Close()
		}
		if os.IsNotExist(err) {
			// When the path doesn't match an embedded file, serve index.html
			serveIndex(w, req)
			return
		}
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		// If we get to here, the path exists in the embedded file system

		info, err := f.Stat()
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		if info.IsDir() {
			// Serve index.html to prevent enumerating files in the directory
			serveIndex(w, req)
			return
		}

		// Path is a file
		httputil.SetCacheHeaders(w, 30*24*time.Hour, 7*24*time.Hour)
		handler.ServeHTTP(w, req)
	})

	withGz := gzhttp.GzipHandler(withoutGzip)
	return http.HandlerFunc(withGz.ServeHTTP)
}

// renderIndexHTML reads the dashboard's index.html out of uiFS, substitutes
// the basePath placeholders, and returns the rendered bytes plus a
// last-modified timestamp suitable for http.ServeContent. Returns an
// empty-bodied result and a zero timestamp if the file can't be read; the
// dashboard handler degrades to serving an empty document rather than
// returning errors at request time.
func renderIndexHTML(uiFS fs.FS, name, basePath string) ([]byte, time.Time) {
	raw, err := fs.ReadFile(uiFS, name)
	if err != nil {
		return nil, time.Time{}
	}
	baseHref := "/"
	basePathValue := ""
	if basePath != "" {
		baseHref = basePath + "/"
		basePathValue = basePath
	}
	rendered := bytes.ReplaceAll(raw, []byte(indexHTMLBasePlaceholder), []byte(baseHref))
	rendered = bytes.ReplaceAll(rendered, []byte(indexHTMLBasePathPlaceholder), []byte(basePathValue))
	// The embedded FS doesn't carry meaningful mtimes; pretend the file was
	// stamped at process start so ServeContent's If-Modified-Since logic is
	// well-defined.
	return rendered, time.Now()
}

// targetStore returns the store for Targets, or nil when the server runs
// without a database.
func (s *server) targetStore() targetstore.Store {
	if s.db == nil {
		return nil
	}
	return targetstore.New(s.db)
}

// rolloutStore returns the store for PromotionRollouts, or nil when the
// server runs without a database.
func (s *server) rolloutStore() promotionrolloutstore.Store {
	if s.db == nil {
		return nil
	}
	return promotionrolloutstore.New(s.db, s.events)
}

// verificationRolloutStore returns the store for VerificationRollouts, or nil
// when the server runs without a database.
func (s *server) verificationRolloutStore() verificationrolloutstore.Store {
	if s.db == nil {
		return nil
	}
	return verificationrolloutstore.New(s.db, s.events)
}

// verificationRolloutTargets returns where the Targets a VerificationRollout
// verifies are read from when one is created, or nil when the server does not
// create them: it runs without a database, or has not been told that anything
// carries VerificationRollouts out; see the VerificationRolloutsEnabled
// option.
func (s *server) verificationRolloutTargets() targets.Lister {
	store := s.targetStore()
	if store == nil || !s.cfg.VerificationRolloutsEnabled {
		return nil
	}
	return store
}

// targetStatusStore returns the store that reads what is on record about
// promotion to Targets, or nil when the server runs without a database.
func (s *server) targetStatusStore() targetstatusstore.Store {
	if s.db == nil {
		return nil
	}
	return targetstatusstore.New(s.db)
}

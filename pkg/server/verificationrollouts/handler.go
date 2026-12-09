// Package verificationrollouts serves VerificationRollouts, which live in
// the database rather than in Kubernetes, over the REST API.
package verificationrollouts

import (
	"context"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rolloutsapi "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	"github.com/akuity/kargo/pkg/database/verificationrolloutstore"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/middleware"
	"github.com/akuity/kargo/pkg/server/targets"
)

// Handler serves the VerificationRollout endpoints of one API server.
type Handler struct {
	// store holds the VerificationRollouts. It is nil when the server runs
	// without a database, in which case every endpoint responds 501.
	store verificationrolloutstore.Store
	// targets is where the Targets a VerificationRollout verifies are read
	// from when one is created. It is nil when the server does not create
	// them, in which case the create endpoint responds 501.
	targets targets.Lister
	// authorize checks that the caller may perform an operation. Access to
	// the database carries no authorization of its own, unlike access
	// through the Kubernetes client, so every route runs it before its
	// handler reaches the store.
	authorize func(context.Context, can.Access) error
	// kube reads the Stage a VerificationRollout is created for, with the
	// caller's authorization.
	kube client.Client
}

// New returns a Handler. The store may be nil; see the store field. The
// targetLister may be nil too: a VerificationRollout is only worth creating
// where something goes on to create its AnalysisRuns, so a server that runs
// nothing of the kind passes none and refuses to create them.
func New(
	store verificationrolloutstore.Store,
	targetLister targets.Lister,
	authorize func(context.Context, can.Access) error,
	kube client.Client,
) *Handler {
	return &Handler{
		store:     store,
		targets:   targetLister,
		authorize: authorize,
		kube:      kube,
	}
}

// paramProject and paramName are the route parameters the handlers read.
const (
	paramProject = "project"
	paramName    = "verification-rollout"
)

// Register adds the VerificationRollout routes to a project's route group.
// Every route first confirms that a database is configured, and then that
// the caller holds the verb on the Project's VerificationRollouts; see
// require.
//
// A VerificationRollout is created by the controller of the Stage it
// verifies, not by a person, and addressed by name: the Stage refers to it
// the way it refers to an AnalysisRun, by namespace and name.
func (h *Handler) Register(project *gin.RouterGroup) {
	group := project.Group(
		"/verification-rollouts",
		middleware.RequireFeature(h.store != nil, errDatabaseNotConfigured),
	)
	group.POST(
		"",
		middleware.RequireFeature(h.targets != nil, errCreateDisabled),
		h.require(can.Create()),
		h.create,
	)
	group.GET("", h.require(can.List(), listAnalysisRuns), h.list)
	group.GET("/:"+paramName, h.require(can.Get(), listAnalysisRuns), h.get)
	group.GET("/:"+paramName+"/targets", h.require(can.Get(), listAnalysisRuns), h.listTargets)
	// Aborting one changes it, so it takes update. Whoever may stop a
	// Stage's verification does so through the Stage; this is what the
	// Stage's controller then calls.
	group.POST("/:"+paramName+"/abort", h.require(can.Update()), h.abort)
}

// listAnalysisRuns is the access to list the AnalysisRuns of the Project. A
// VerificationRollout is served with what its AnalysisRuns found, which
// reading them from Kubernetes would take list on them for, and the database
// carries no authorization of its own; so a caller who may read
// VerificationRollouts but not AnalysisRuns is refused.
func listAnalysisRuns(project string) can.Access {
	return can.List().Resource(
		rolloutsapi.GroupVersion.WithResource("analysisruns"),
		types.NamespacedName{Namespace: project},
	)
}

// require returns middleware that checks the caller holds the verb on the
// VerificationRollout the route names, or on the Project's when it names
// none, and every further access given, and refuses the request if not, so
// that no handler reaches the store for a caller who may not.
func (h *Handler) require(verb can.Verb, further ...func(project string) can.Access) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		project := c.Param(paramProject)
		accesses := []can.Access{verb.VerificationRollout(project, c.Param(paramName))}
		for _, access := range further {
			accesses = append(accesses, access(project))
		}
		for _, access := range accesses {
			if err := h.authorize(ctx, access); err != nil {
				_ = c.Error(err)
				c.Abort()
				return
			}
		}
	}
}

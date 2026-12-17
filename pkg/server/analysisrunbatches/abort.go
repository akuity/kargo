package analysisrunbatches

import (
	"net/http"

	"github.com/gin-gonic/gin"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/user"
)

// @id AbortAnalysisRunBatch
// @Summary Abort an AnalysisRunBatch
// @Description Abort an AnalysisRunBatch by name. A Pending one has created
// @Description no AnalysisRuns, so it ends at once, as Aborted. A Running one
// @Description is asked to stop: it creates no more AnalysisRuns, those still
// @Description running are terminated, and it ends as Aborted once they have
// @Description stopped. Until then the request is served as its
// @Description abortRequestedAt and abortRequestedBy. Asking again changes
// @Description nothing. One that has already finished cannot be aborted,
// @Description and the response is a 409. The response is the
// @Description AnalysisRunBatch as it now stands.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Produce json
// @Param project path string true "Project name"
// @Param analysis-run-batch path string true "AnalysisRunBatch name"
// @Success 200 {object} database.AnalysisRunBatchRow "The AnalysisRunBatch as stored"
// @Router /v1beta1/projects/{project}/analysis-run-batches/{analysis-run-batch}/abort [post]
func (h *Handler) abort(c *gin.Context) {
	ctx := c.Request.Context()
	project, name := c.Param(paramProject), c.Param(paramName)

	var actor string
	if u, ok := user.IdentityFromContext(ctx); ok {
		actor = u.Actor()
	}
	var row database.AnalysisRunBatchRow
	var err error
	if row, err = h.store.Abort(ctx, project, name, actor); err != nil {
		_ = c.Error(storeError(err, name))
		return
	}
	// AnalysisRunBatches are not Kubernetes resources, so the Kubernetes
	// audit log never sees this.
	logging.LoggerFromContext(ctx).Info(
		"AnalysisRunBatch abort requested",
		"project", project,
		"analysisRunBatch", row.Name,
		"actor", actor,
		// One that had not started ends at once; one that had is left for
		// whatever carries it out to stop.
		"ended", row.StatusPhase == string(kargoapi.VerificationPhaseAborted),
	)
	c.JSON(http.StatusOK, row)
}

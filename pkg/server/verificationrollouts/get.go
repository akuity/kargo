package verificationrollouts

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/akuity/kargo/pkg/database"
)

// @id GetVerificationRollout
// @Summary Retrieve a VerificationRollout
// @Description Retrieve a VerificationRollout by name: the verification of
// @Description the Freight a Stage holds, rolled out across the Stage's
// @Description Targets as one AnalysisRun for each. It is served as it is
// @Description stored. Its status summarizes those AnalysisRuns; where each
// @Description Target stands is listed separately.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param verification-rollout path string true "VerificationRollout name"
// @Produce json
// @Success 200 {object} database.VerificationRolloutRow "VerificationRollout"
// @Router /v1beta1/projects/{project}/verification-rollouts/{verification-rollout} [get]
func (h *Handler) get(c *gin.Context) {
	name := c.Param(paramName)
	row, err := h.store.Get(c.Request.Context(), c.Param(paramProject), name)
	if err != nil {
		_ = c.Error(storeError(err, name))
		return
	}
	c.JSON(http.StatusOK, row)
}

// @id ListVerificationRolloutTargets
// @Summary List a VerificationRollout's Targets
// @Description List the Targets a VerificationRollout verifies, by name:
// @Description each with the AnalysisRun verifying it, if one has been
// @Description created, and that run's phase. The Targets are the ones the
// @Description Stage governed when the VerificationRollout was created, and
// @Description one that has since been deleted is still listed.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param verification-rollout path string true "VerificationRollout name"
// @Produce json
// @Success 200 {array} database.VerificationRolloutTargetRow "The VerificationRollout's Targets"
// @Router /v1beta1/projects/{project}/verification-rollouts/{verification-rollout}/targets [get]
func (h *Handler) listTargets(c *gin.Context) {
	ctx := c.Request.Context()
	project, name := c.Param(paramProject), c.Param(paramName)
	// One that does not exist has no Targets either, so it is looked for
	// first, to tell the two apart.
	if _, err := h.store.Get(ctx, project, name); err != nil {
		_ = c.Error(storeError(err, name))
		return
	}
	rows, err := h.store.ListTargets(ctx, project, name)
	if err != nil {
		_ = c.Error(storeError(err, name))
		return
	}
	if rows == nil {
		// Served as [], not null.
		rows = []database.VerificationRolloutTargetRow{}
	}
	c.JSON(http.StatusOK, rows)
}

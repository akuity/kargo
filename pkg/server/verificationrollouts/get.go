package verificationrollouts

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/verificationrolloutstore"
	libhttp "github.com/akuity/kargo/pkg/http"
)

// queryTargets is the query parameter that asks for a VerificationRollout's
// Targets to be served with it.
const queryTargets = "targets"

// @id GetVerificationRollout
// @Summary Retrieve a VerificationRollout
// @Description Retrieve a VerificationRollout by name: the verification of
// @Description the Freight a Stage holds, rolled out across the Stage's
// @Description Targets as one AnalysisRun for each. Its status summarizes
// @Description those AnalysisRuns. With targets, status.targets also lists
// @Description every Target it verifies with the AnalysisRun verifying it
// @Description and that run's phase; there may be a great many, so they are
// @Description left out otherwise.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param verification-rollout path string true "VerificationRollout name"
// @Param targets query boolean false "Include status.targets"
// @Produce json
// @Success 200 {object} kargoapi.VerificationRollout "VerificationRollout resource"
// @Router /v1beta1/projects/{project}/verification-rollouts/{verification-rollout} [get]
func (h *Handler) get(c *gin.Context) {
	ctx := c.Request.Context()
	project, name := c.Param(paramProject), c.Param(paramName)
	var withTargets bool
	if raw := c.Query(queryTargets); raw != "" {
		var err error
		if withTargets, err = strconv.ParseBool(raw); err != nil {
			_ = c.Error(libhttp.ErrorStr(
				fmt.Sprintf("invalid targets %q", raw), http.StatusBadRequest,
			))
			return
		}
	}
	row, err := h.store.Get(ctx, project, name)
	if err != nil {
		_ = c.Error(storeError(err, name))
		return
	}
	// status.targets is served only on request: it has a row per Target.
	var rollout *kargoapi.VerificationRollout
	if withTargets {
		var targets []database.VerificationRolloutTargetRow
		if targets, err = h.store.ListTargets(ctx, project, name); err != nil {
			_ = c.Error(storeError(err, name))
			return
		}
		rollout = verificationrolloutstore.ToAPI(row, targets)
	} else {
		rollout = verificationrolloutstore.ToAPI(row, nil)
	}
	c.JSON(http.StatusOK, rollout)
}

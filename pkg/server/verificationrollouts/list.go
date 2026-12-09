package verificationrollouts

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/verificationrolloutstore"
	libhttp "github.com/akuity/kargo/pkg/http"
)

// maxPageSize is the most VerificationRollouts one list returns, whatever
// limit is asked for.
const maxPageSize = 500

// The query parameters of the list endpoint.
const (
	queryStage             = "stage"
	queryFreightCollection = "freightCollection"
	queryContinue          = "continue"
	queryLimit             = "limit"
)

// @id ListVerificationRollouts
// @Summary List VerificationRollouts
// @Description List a project's VerificationRollouts, one page at a time,
// @Description each as it is stored. A Project or a Stage may have had any
// @Description number of them, so a list is never more than one page, newest
// @Description first: the Project's, or a Stage's, or a Stage's
// @Description verifications of one FreightCollection, the first of which
// @Description is the latest. A page as long as the limit may have another
// @Description after it; pass the name of its last VerificationRollout as
// @Description continue to read on.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param stage query string false "Only VerificationRollouts of this Stage"
// @Param freightCollection query string false "Only those of the FreightCollection with this ID; requires stage"
// @Param continue query string false "Name of the last VerificationRollout of the previous page"
// @Param limit query int false "The page size, at most 500; 50 if omitted"
// @Produce json
// @Success 200 {array} database.VerificationRolloutRow "A page of VerificationRollouts"
// @Router /v1beta1/projects/{project}/verification-rollouts [get]
func (h *Handler) list(c *gin.Context) {
	ctx := c.Request.Context()
	project := c.Param(paramProject)
	opts, err := h.listOptions(c)
	if err != nil {
		_ = c.Error(err)
		return
	}
	rows, err := h.store.List(ctx, project, opts)
	if err != nil {
		_ = c.Error(err)
		return
	}
	if rows == nil {
		// Served as [], not null.
		rows = []database.VerificationRolloutRow{}
	}
	c.JSON(http.StatusOK, rows)
}

// listOptions reads a page's options from the request: which
// VerificationRollouts, and from where. A continue token is the name of the
// one the previous page ended at, which is read back to find where this one
// starts;
// the parameters are checked first, so that a request that is refused never
// reads it.
func (h *Handler) listOptions(c *gin.Context) (verificationrolloutstore.ListOptions, error) {
	opts := verificationrolloutstore.ListOptions{
		Stage:             c.Query(queryStage),
		FreightCollection: c.Query(queryFreightCollection),
		Limit:             verificationrolloutstore.DefaultPageSize,
	}
	if opts.FreightCollection != "" && opts.Stage == "" {
		return opts, libhttp.ErrorStr("freightCollection requires stage", http.StatusBadRequest)
	}
	if raw := c.Query(queryLimit); raw != "" {
		limit, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || limit <= 0 {
			return opts, libhttp.ErrorStr(
				fmt.Sprintf("invalid limit %q", raw), http.StatusBadRequest,
			)
		}
		opts.Limit = int32(min(limit, maxPageSize))
	}
	if token := c.Query(queryContinue); token != "" {
		row, err := h.store.Get(c.Request.Context(), c.Param(paramProject), token)
		if errors.Is(err, database.ErrNotFound) {
			return opts, libhttp.ErrorStr(
				fmt.Sprintf("unknown continue token %q", token), http.StatusBadRequest,
			)
		}
		if err != nil {
			return opts, err
		}
		at := verificationrolloutstore.CursorOf(row)
		opts.Before = &at
	}
	return opts, nil
}

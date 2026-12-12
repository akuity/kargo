package analysisrunbatches

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/analysisrunbatchstore"
	libhttp "github.com/akuity/kargo/pkg/http"
)

// maxPageSize is the most AnalysisRunBatches one list returns, whatever
// limit is asked for.
const maxPageSize = 500

// The query parameters of the list endpoint.
const (
	queryStage             = "stage"
	queryFreightCollection = "freightCollection"
	queryContinue          = "continue"
	queryLimit             = "limit"
)

// @id ListAnalysisRunBatches
// @Summary List AnalysisRunBatches
// @Description List a Stage's AnalysisRunBatches, newest first, one page
// @Description at a time. A page as long as the limit may have another
// @Description after it; pass the name of its last AnalysisRunBatch as
// @Description continue to read on.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param stage query string true "The Stage whose AnalysisRunBatches to list"
// @Param freightCollection query string false "Only those of the FreightCollection with this ID"
// @Param continue query string false "Name of the last AnalysisRunBatch of the previous page"
// @Param limit query int false "The page size, at most 500; 50 if omitted"
// @Produce json
// @Success 200 {array} database.AnalysisRunBatchRow "A page of AnalysisRunBatches"
// @Router /v1beta1/projects/{project}/analysis-run-batches [get]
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
		rows = []database.AnalysisRunBatchRow{}
	}
	c.JSON(http.StatusOK, rows)
}

// listOptions reads a page's options from the request. A continue token is
// the name of the AnalysisRunBatch the previous page ended at. It is read
// from the store last, so a request refused for another reason never reads
// it.
func (h *Handler) listOptions(c *gin.Context) (analysisrunbatchstore.ListOptions, error) {
	opts := analysisrunbatchstore.ListOptions{
		Stage:             c.Query(queryStage),
		FreightCollection: c.Query(queryFreightCollection),
		Limit:             analysisrunbatchstore.DefaultPageSize,
	}
	if opts.Stage == "" {
		return opts, libhttp.ErrorStr("stage is required", http.StatusBadRequest)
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
		at := analysisrunbatchstore.CursorOf(row)
		opts.Before = &at
	}
	return opts, nil
}

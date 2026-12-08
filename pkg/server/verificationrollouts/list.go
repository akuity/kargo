package verificationrollouts

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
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
// @Description as a VerificationRolloutList resource. A Project or a Stage
// @Description may have had any number of them, so a list is never more
// @Description than one page, newest first: the Project's, or a Stage's, or
// @Description a Stage's verifications of one FreightCollection, the first
// @Description of which is the latest. When a page is full, the list's
// @Description metadata.continue names where the next page starts; pass it
// @Description as continue to read on. None is served with its
// @Description status.targets; retrieve one by name for those.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param stage query string false "Only VerificationRollouts of this Stage"
// @Param freightCollection query string false "Only those of the FreightCollection with this ID; requires stage"
// @Param continue query string false "Previous page's metadata.continue"
// @Param limit query int false "The page size, at most 500; 50 if omitted"
// @Produce json
// @Success 200 {object} kargoapi.VerificationRolloutList "VerificationRolloutList resource"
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
	list := &kargoapi.VerificationRolloutList{
		Items: make([]kargoapi.VerificationRollout, len(rows)),
	}
	for i, row := range rows {
		list.Items[i] = *verificationrolloutstore.ToAPI(row, nil)
	}
	// A full page may have more after it. The page is continued from its
	// last VerificationRollout, which the token names; a short page is the
	// last.
	if len(rows) > 0 && len(rows) == int(opts.Limit) {
		list.ListMeta = metav1.ListMeta{Continue: rows[len(rows)-1].Name}
	}
	c.JSON(http.StatusOK, list)
}

// listOptions reads a page's options from the request: which
// VerificationRollouts, and from where. A continue token names the one the
// previous page ended at, which is read back to find where this one starts;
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

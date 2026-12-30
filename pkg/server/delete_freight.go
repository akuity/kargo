package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/auth/can"
)

// @id DeleteFreight
// @Summary Delete a Freight resource
// @Description Delete a Freight resource from a project's namespace by name or
// @Description alias.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Param project path string true "Project name"
// @Param freight-name-or-alias path string true "Freight name or alias"
// @Success 204 "Deleted successfully"
// @Router /v1beta1/projects/{project}/freight/{freight-name-or-alias} [delete]
func (s *server) deleteFreight(c *gin.Context) {
	project := c.Param("project")
	nameOrAlias := c.Param("freight-name-or-alias")

	ctx := c.Request.Context()

	if err := s.authorize(ctx, can.Get().Freight(project, nameOrAlias)); err != nil {
		_ = c.Error(err)
		return
	}

	fr, err := s.storageClient.GetFreightByNameOrAlias(ctx, project, nameOrAlias)
	if err != nil {
		_ = c.Error(err)
		return
	}
	if fr == nil {
		_ = c.Error(libhttp.Error(
			errors.New("Freight not found"), // nolint: staticcheck
			http.StatusNotFound,
		))
		return
	}

	if err = s.authorize(ctx, can.Delete().Freight(project, fr.Name)); err != nil {
		_ = c.Error(err)
		return
	}

	err = s.storageClient.DeleteFreight(c.Request.Context(), project, fr.Name)
	if err != nil {
		_ = c.Error(err)
		return
	}

	c.Status(http.StatusNoContent)
}

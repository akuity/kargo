package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/server/auth/can"
	"github.com/akuity/kargo/pkg/server/request"
	"github.com/akuity/kargo/pkg/telemetry"
)

// findDownstreamStages returns a list of Stages that are immediately downstream
// from the given Stage and request Freight from the given origin.
// TODO: this could be powered by an index.
func (s *server) findDownstreamStages(
	ctx context.Context,
	stage *kargoapi.Stage,
	origin kargoapi.FreightOrigin,
) ([]kargoapi.Stage, error) {
	var allStages kargoapi.StageList
	if err := s.client.List(ctx, &allStages, client.InNamespace(stage.Namespace)); err != nil {
		return nil, fmt.Errorf("error listing Stages: %w", err)
	}
	var downstreams []kargoapi.Stage
	for _, s := range allStages.Items {
		for _, req := range s.Spec.RequestedFreight {
			if !req.Origin.Equals(&origin) {
				continue
			}
			for _, upstream := range req.Sources.Stages {
				if upstream == stage.Name {
					downstreams = append(downstreams, s)
				}
			}
		}
	}
	return downstreams, nil
}

// promoteDownstreamRequest represents the request body for the PromoteDownstream REST endpoint.
type promoteDownstreamRequest struct {
	Freight      string `json:"freight,omitempty"`
	FreightAlias string `json:"freightAlias,omitempty"`
} // @name PromoteDownstreamRequest

// @id PromoteDownstream
// @Summary Promote downstream
// @Description Creates a Promotion resource for each of a Stage's immediately
// @Description downstream Stages, returned under "promotions". Downstream
// @Description Stages that select Targets each yield, in place of a
// @Description Promotion, a PromotionRollout on a server that creates
// @Description PromotionRollouts, returned under "promotionRollouts", or a
// @Description PromotionRequest otherwise, returned under
// @Description "promotionRequests"; each key is present only when it has
// @Description entries. Each promotes to every Target its Stage governs, at
// @Description the Stage's pace. A Stage that could not be promoted to is
// @Description reported under "errors", with a 207 status, and the rest
// @Description are still promoted to. On a server that creates
// @Description PromotionRollouts, that includes a Stage that governs no
// @Description Targets.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param project path string true "Project name"
// @Param stage path string true "Stage name"
// @Param body body promoteDownstreamRequest true "Promote request"
// @Success 201 {object} object "Promotions created"
// @Router /v1beta1/projects/{project}/stages/{stage}/promotions/downstream [post]
func (s *server) promoteDownstream(c *gin.Context) {
	ctx := c.Request.Context()
	project := c.Param("project")
	stageName := c.Param("stage")

	var req promoteDownstreamRequest
	if !request.BindJSON(c, &req) {
		return
	}

	// Validate that exactly one of freight or freightAlias is provided
	if (req.Freight == "" && req.FreightAlias == "") || (req.Freight != "" && req.FreightAlias != "") {
		_ = c.Error(libhttp.ErrorStr(
			"exactly one of freight or freightAlias must be provided",
			http.StatusBadRequest,
		))
		return
	}

	// Get the Stage
	stage := &kargoapi.Stage{}
	if err := s.client.Get(ctx, client.ObjectKey{Namespace: project, Name: stageName}, stage); err != nil {
		if apierrors.IsNotFound(err) {
			_ = c.Error(libhttp.ErrorStr(
				fmt.Sprintf("Stage %q not found in project %q", stageName, project),
				http.StatusNotFound,
			))
			return
		}
		_ = c.Error(err)
		return
	}

	// Get the Freight by name or alias
	var freight *kargoapi.Freight
	if req.Freight != "" {
		freight = &kargoapi.Freight{}
		if err := s.client.Get(ctx, client.ObjectKey{Namespace: project, Name: req.Freight}, freight); err != nil {
			if apierrors.IsNotFound(err) {
				_ = c.Error(libhttp.ErrorStr(
					fmt.Sprintf("Freight %q not found in project %q", req.Freight, project),
					http.StatusNotFound,
				))
				return
			}
			_ = c.Error(err)
			return
		}
	} else {
		var err error
		if freight, err = s.getFreightByAlias(ctx, project, req.FreightAlias); err != nil {
			_ = c.Error(err)
			return
		}
	}

	// Find downstream stages
	downstreams, err := s.findDownstreamStages(ctx, stage, freight.Origin)
	if err != nil {
		_ = c.Error(fmt.Errorf("find downstream stages: %w", err))
		return
	}

	if len(downstreams) == 0 {
		_ = c.Error(libhttp.ErrorStr(
			fmt.Sprintf("Stage %q has no downstream stages", stageName),
			http.StatusNotFound,
		))
		return
	}

	for _, downstream := range downstreams {
		if err := s.authorize(
			ctx,
			can.Promote().Stage(downstream.Namespace, downstream.Name),
		); err != nil {
			_ = c.Error(err)
			return
		}
	}

	// Validate that freight is available to all downstream stages
	for _, downstream := range downstreams {
		if !downstream.IsFreightAvailable(freight) {
			_ = c.Error(libhttp.ErrorStr(
				fmt.Sprintf("Freight %q is not available to downstream Stage %q", freight.Name, downstream.Name),
				http.StatusBadRequest,
			))
			return
		}
	}

	telemetry.LinkCreation(ctx, freight, telemetry.LinkFreightCreated)

	promoteErrs := make([]error, 0, len(downstreams))
	createdPromos := make([]*kargoapi.Promotion, 0, len(downstreams))
	createdPromoReqs := make([]*kargoapi.PromotionRequest, 0, len(downstreams))
	createdRollouts := make([]*kargoapi.PromotionRollout, 0, len(downstreams))

	for _, downstream := range downstreams {
		// Skip "control flow" stages with no promotion steps
		if downstream.Spec.PromotionTemplate != nil &&
			len(downstream.Spec.PromotionTemplate.Spec.Steps) == 0 {
			continue
		}

		// A downstream Stage that selects Targets fans Freight out to them via
		// a PromotionRollout, or a PromotionRequest on a server that does not
		// create rollouts, rather than promoting to itself with a Promotion.
		// Promote downstream never names Targets or an update strategy: it
		// promotes to every Target the Stage governs, at the Stage's pace.
		if downstream.IsTargetAware() {
			// TODO(promotion-requests): a server that does not create
			// rollouts falls back to a PromotionRequest. Remove this check,
			// and the fallback below it, along with PromotionRequests.
			if s.cfg.PromotionRolloutsEnabled {
				rollout, err := s.createPromotionRollout(ctx, &downstream, freight, nil, nil)
				if err != nil {
					promoteErrs = append(promoteErrs, err)
					continue
				}
				createdRollouts = append(createdRollouts, rollout)
				continue
			}
			newPromoReq, err := s.createPromotionRequest(ctx, &downstream, freight, true, nil, nil)
			if err != nil {
				promoteErrs = append(promoteErrs, err)
				continue
			}

			createdPromoReqs = append(createdPromoReqs, newPromoReq)
			continue
		}

		newPromo, err := s.createPromotion(ctx, &downstream, freight)
		if err != nil {
			promoteErrs = append(promoteErrs, err)
			continue
		}
		createdPromos = append(createdPromos, newPromo)
	}

	response := gin.H{"promotions": createdPromos}
	if len(createdPromoReqs) > 0 {
		response["promotionRequests"] = createdPromoReqs
	}
	if len(createdRollouts) > 0 {
		response["promotionRollouts"] = createdRollouts
	}
	if len(promoteErrs) > 0 {
		response["errors"] = errors.Join(promoteErrs...).Error()
		c.JSON(http.StatusMultiStatus, response)
		return
	}

	c.JSON(http.StatusCreated, response)
}

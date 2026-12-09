package verificationrollouts

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/database"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/request"
	"github.com/akuity/kargo/pkg/server/targets"
	"github.com/akuity/kargo/pkg/server/user"
)

// createVerificationRolloutRequest is the body of a request to create a
// VerificationRollout. Which Targets it verifies and how fast are decided by
// the server, from the Stage.
type createVerificationRolloutRequest struct {
	// Stage is the name of the Stage whose Freight is to be verified.
	Stage string `json:"stage"`
	// FreightCollection is the ID of the FreightCollection to verify. It
	// must be the one the Stage holds.
	FreightCollection string `json:"freightCollection"`
	// Promotion optionally names the Promotion or PromotionRollout that last
	// put the Freight in the Stage. It is recorded as a note.
	Promotion string `json:"promotion,omitempty"`
	// RolloutsControllerInstanceID is the instance ID of the Argo Rollouts
	// controller that is to execute the AnalysisRuns, if it has one.
	RolloutsControllerInstanceID string `json:"rolloutsControllerInstanceID,omitempty"`
} // @name CreateVerificationRolloutRequest

// @id CreateVerificationRollout
// @Summary Create a VerificationRollout
// @Description Create a VerificationRollout, which verifies the Freight a
// @Description Stage holds on each of the Targets the Stage governs, with
// @Description one AnalysisRun for each. VerificationRollouts are managed
// @Description through this API rather than as Kubernetes resources, and
// @Description are created by the controller of the Stage they verify.
// @Description The Stage must select Targets, define a verification, and
// @Description verify per Target; the FreightCollection must be the one the
// @Description Stage holds. The Stage's selectors are resolved against the
// @Description project's Targets as the VerificationRollout is created, and
// @Description its update strategy against how many that is; both are
// @Description recorded for good. While the Stage governs no Targets the
// @Description response is a 409. Creating one asks the Stage's older
// @Description VerificationRollouts that have not finished to abort. A
// @Description server that runs nothing to carry VerificationRollouts out
// @Description responds 501.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param project path string true "Project name"
// @Param body body createVerificationRolloutRequest true "Create request"
// @Success 201 {object} database.VerificationRolloutRow "The VerificationRollout as stored"
// @Router /v1beta1/projects/{project}/verification-rollouts [post]
func (h *Handler) create(c *gin.Context) {
	req, ok := bindCreateRequest(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	project := c.Param(paramProject)

	stage, err := api.GetStage(
		ctx,
		h.kube,
		types.NamespacedName{Namespace: project, Name: req.Stage},
	)
	if err != nil {
		_ = c.Error(err)
		return
	}
	if stage == nil {
		_ = c.Error(libhttp.ErrorStr(
			fmt.Sprintf("Stage %q not found in project %q", req.Stage, project),
			http.StatusNotFound,
		))
		return
	}
	if err = checkStage(stage, req.FreightCollection); err != nil {
		_ = c.Error(err)
		return
	}

	// The Project's Targets are read without the caller's authorization.
	// Which Targets the Stage governs is a detail of carrying out the
	// verification the caller is allowed to ask for; checking it as the
	// caller would make that depend on also being allowed to list Targets.
	all, err := targets.ListFromStore(ctx, h.targets, project)
	if err != nil {
		_ = c.Error(fmt.Errorf("error listing Targets in Project %q: %w", project, err))
		return
	}
	governed, err := api.FilterTargetsForStage(stage, all)
	if err != nil {
		_ = c.Error(libhttp.Error(err, http.StatusBadRequest))
		return
	}
	// A verification of no Targets would otherwise succeed at once, having
	// verified nothing. Nothing is wrong with the request, which succeeds
	// once the Stage's selectors match a Target, so this is a 409.
	if len(governed) == 0 {
		_ = c.Error(libhttp.ErrorStr(
			fmt.Sprintf(
				"Stage %q governs no Targets right now, so there is nothing to verify its Freight on",
				stage.Name,
			),
			http.StatusConflict,
		))
		return
	}
	// The limits are the Stage's own, resolved against the Targets found
	// just now and recorded with them.
	maxConcurrent, maxFailures, err := api.VerificationRolloutLimits(stage, len(governed))
	if err != nil {
		_ = c.Error(libhttp.Error(err, http.StatusBadRequest))
		return
	}
	targetIDs := make([]uuid.UUID, len(governed))
	for i, target := range governed {
		if targetIDs[i], err = uuid.Parse(string(target.UID)); err != nil {
			_ = c.Error(fmt.Errorf("error reading the id of Target %q: %w", target.Name, err))
			return
		}
	}

	row := database.VerificationRolloutRow{
		Name: api.GenerateVerificationRolloutName(stage.Name, req.FreightCollection),
		// The Stage read above, by its UID: the store refuses a mirrored
		// row that is still an earlier Stage of the same name.
		StageID:                      string(stage.UID),
		StageName:                    stage.Name,
		FreightCollectionID:          req.FreightCollection,
		PromotionName:                req.Promotion,
		RolloutsControllerInstanceID: req.RolloutsControllerInstanceID,
		MaxConcurrent:                maxConcurrent,
		MaxFailures:                  maxFailures,
	}
	actor := "unknown"
	if u, hasIdentity := user.IdentityFromContext(ctx); hasIdentity {
		row.CreatedBy = u.Actor()
		actor = row.CreatedBy
	}
	stored, err := h.store.Create(ctx, project, row, targetIDs)
	if err != nil {
		_ = c.Error(storeError(err, row.Name))
		return
	}
	// VerificationRollouts are not Kubernetes resources, so the Kubernetes
	// audit log never sees this.
	logging.LoggerFromContext(ctx).Info(
		"VerificationRollout created",
		"project", project,
		"verificationRollout", stored.Name,
		"stage", stage.Name,
		"targets", len(targetIDs),
		"actor", actor,
	)
	c.JSON(http.StatusCreated, stored)
}

// bindCreateRequest reads a request to create a VerificationRollout from the
// request body and checks it. It reports false after recording the error,
// in which case the handler must return.
func bindCreateRequest(c *gin.Context) (createVerificationRolloutRequest, bool) {
	var req createVerificationRolloutRequest
	if !request.BindJSON(c, &req) {
		return req, false
	}
	if errs := validateCreateRequest(req); len(errs) > 0 {
		_ = c.Error(apierrors.NewInvalid(
			schema.GroupKind{Group: kargoapi.GroupVersion.Group, Kind: "VerificationRollout"},
			"",
			errs,
		))
		return req, false
	}
	return req, true
}

// validateCreateRequest checks that the request names a Stage and a
// FreightCollection. The rest is optional and recorded as given.
func validateCreateRequest(req createVerificationRolloutRequest) field.ErrorList {
	var errs field.ErrorList
	path := field.NewPath("stage")
	if req.Stage == "" {
		errs = append(errs, field.Required(path, "a name is required"))
	} else {
		for _, msg := range validation.IsDNS1123Subdomain(req.Stage) {
			errs = append(errs, field.Invalid(path, req.Stage, msg))
		}
	}
	if req.FreightCollection == "" {
		errs = append(errs, field.Required(field.NewPath("freightCollection"), "an ID is required"))
	}
	return errs
}

// checkStage confirms that the Stage is one a VerificationRollout can verify
// the FreightCollection with the given ID for. The error carries the status
// the API answers with: a 400 for a Stage that never verifies this way, and
// a 409 for one that does but does not hold that collection, which is at
// odds with the state of the Stage rather than wrong in itself.
func checkStage(stage *kargoapi.Stage, freightCollectionID string) error {
	switch {
	case !stage.IsTargetAware():
		return libhttp.ErrorStr(
			fmt.Sprintf("Stage %q does not select Targets", stage.Name),
			http.StatusBadRequest,
		)
	case stage.Spec.Verification == nil:
		return libhttp.ErrorStr(
			fmt.Sprintf("Stage %q defines no verification", stage.Name),
			http.StatusBadRequest,
		)
	case stage.Spec.Targets.Verification == nil ||
		stage.Spec.Targets.Verification.VerificationRunMode != kargoapi.VerificationRunModePerTarget:
		return libhttp.ErrorStr(
			fmt.Sprintf(
				"Stage %q does not verify its Freight per Target; "+
					"its spec.targets.verification.runMode is not %s",
				stage.Name, kargoapi.VerificationRunModePerTarget,
			),
			http.StatusBadRequest,
		)
	}
	current := stage.Status.FreightHistory.Current()
	if current == nil || current.ID != freightCollectionID {
		return libhttp.ErrorStr(
			fmt.Sprintf(
				"FreightCollection %q is not the one Stage %q holds",
				freightCollectionID, stage.Name,
			),
			http.StatusConflict,
		)
	}
	return nil
}

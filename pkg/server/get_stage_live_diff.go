package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	libargocd "github.com/akuity/kargo/pkg/argocd"
	libhttp "github.com/akuity/kargo/pkg/http"
	"github.com/akuity/kargo/pkg/livediff"
)

// argocdUpdateHealthCheck is the name of the health check the argocd-update
// step registers. Its config names the Argo CD Applications a Promotion
// updated and the revisions it updated them to.
const argocdUpdateHealthCheck = "argocd-update"

// liveDiffTimeout bounds how long a comparison may take. Comparing clones
// repositories, which must not hold a request (and the clones) open without
// bound. Applications not compared in time are reported as such.
const liveDiffTimeout = 2 * time.Minute

type getStageLiveDiffResponse struct {
	// Reason, if not empty, explains why no comparison was made, e.g. because
	// the last Promotion did not succeed.
	Reason string `json:"reason,omitempty"`
	// Freight is the name of the Freight whose desired state was compared. It
	// is empty if the Stage has not been promoted to.
	Freight string `json:"freight,omitempty"`
	// Promotion is the name of the Promotion that promoted the Freight.
	Promotion string `json:"promotion,omitempty"`
	// Summary counts the compared resources by status.
	Summary liveDiffSummary `json:"summary"`
	// Applications holds one comparison per Argo CD Application the last
	// Promotion updated.
	Applications []livediff.ApplicationDiff `json:"applications"`
} // @name GetStageLiveDiffResponse

type liveDiffSummary struct {
	Total   int `json:"total"`
	Synced  int `json:"synced"`
	Drifted int `json:"drifted"`
	Missing int `json:"missing"`
	// Errors counts Applications that could not be (fully) compared.
	Errors int `json:"errors"`
} // @name LiveDiffSummary

// argocdUpdateHealthCheckConfig is the part of the argocd-update health
// check's config that identifies Applications.
type argocdUpdateHealthCheckConfig struct {
	Apps []struct {
		Name             string   `json:"name"`
		Namespace        string   `json:"namespace,omitempty"`
		DesiredRevisions []string `json:"desiredRevisions,omitempty"`
	} `json:"apps"`
}

// @id GetStageLiveDiff
// @Summary Compare a Stage's promoted state with the live cluster state
// @Description Compare the desired state of the resources managed by the
// @Description Argo CD Applications that the Stage's last Promotion updated,
// @Description as found in Git at the promoted revision, with the live state
// @Description of those resources, to reveal drift such as manual edits.
// @Tags Core, Project-Level
// @Security BearerAuth
// @Produce json
// @Param project path string true "Project name"
// @Param stage path string true "Stage name"
// @Success 200 {object} getStageLiveDiffResponse
// @Router /v1beta1/projects/{project}/stages/{stage}/live-diff [get]
func (s *server) getStageLiveDiff(c *gin.Context) {
	ctx := c.Request.Context()
	project := c.Param("project")
	stageName := c.Param("stage")

	// The authorizing client confirms the user may read the Stage. Everything
	// after this reads on the API server's own authority, limited to the
	// Applications that authorize this Stage (see livediff.Differ).
	stage := &kargoapi.Stage{}
	if err := s.client.Get(
		ctx, client.ObjectKey{Name: stageName, Namespace: project}, stage,
	); err != nil {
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

	res := getStageLiveDiffResponse{Applications: []livediff.ApplicationDiff{}}
	if stage.IsTargetAware() {
		// A target-aware Stage promotes through PromotionRollouts and does not
		// record a last Promotion.
		res.Reason = "Live diff does not support Stages with targets."
		c.JSON(http.StatusOK, res)
		return
	}
	lastPromo := stage.Status.LastPromotion
	if lastPromo == nil {
		c.JSON(http.StatusOK, res)
		return
	}
	res.Promotion = lastPromo.Name
	if lastPromo.Freight != nil {
		res.Freight = lastPromo.Freight.Name
	}
	// LastPromotion is the last Promotion to finish, whether or not it
	// succeeded. One that failed or was aborted may not have updated every
	// Application, or any, so what it recorded is not a desired state to
	// compare with.
	if phase := promotionPhase(lastPromo); phase != kargoapi.PromotionPhaseSucceeded {
		res.Reason = fmt.Sprintf(
			"The last Promotion, %s, did not succeed (%s), so there is no promoted "+
				"state to compare with. Promote again to compare.",
			lastPromo.Name, cmp.Or(string(phase), "unknown phase"),
		)
		c.JSON(http.StatusOK, res)
		return
	}

	ctx, cancel := context.WithTimeout(ctx, liveDiffTimeout)
	defer cancel()
	stageKey := types.NamespacedName{Namespace: project, Name: stageName}
	for _, req := range liveDiffRequests(stageKey, lastPromo.GetHealthChecks()) {
		appDiff, err := s.liveDiffer.Diff(ctx, req)
		if err != nil {
			// Report the error for this Application only, and keep what was
			// compared for the others.
			appDiff = livediff.ApplicationDiff{
				Name:      req.Application.Name,
				Namespace: req.Application.Namespace,
				Error:     err.Error(),
				Resources: []livediff.ResourceDiff{},
			}
		}
		res.Applications = append(res.Applications, appDiff)
	}
	res.Summary = summarizeLiveDiff(res.Applications)
	c.JSON(http.StatusOK, res)
}

// liveDiffRequests returns a request for each Argo CD Application named by an
// argocd-update health check.
func liveDiffRequests(
	stage types.NamespacedName,
	healthChecks []kargoapi.HealthCheckStep,
) []livediff.Request {
	var reqs []livediff.Request
	for _, hc := range healthChecks {
		if hc.Uses != argocdUpdateHealthCheck || hc.Config == nil {
			continue
		}
		var cfg argocdUpdateHealthCheckConfig
		if err := json.Unmarshal(hc.Config.Raw, &cfg); err != nil {
			continue
		}
		for _, app := range cfg.Apps {
			ns := app.Namespace
			if ns == "" {
				ns = libargocd.Namespace()
			}
			reqs = append(reqs, livediff.Request{
				Stage:            stage,
				Application:      types.NamespacedName{Namespace: ns, Name: app.Name},
				DesiredRevisions: app.DesiredRevisions,
			})
		}
	}
	return reqs
}

func promotionPhase(ref *kargoapi.PromotionReference) kargoapi.PromotionPhase {
	if ref.Status == nil {
		return ""
	}
	return ref.Status.Phase
}

func summarizeLiveDiff(apps []livediff.ApplicationDiff) liveDiffSummary {
	var sum liveDiffSummary
	for _, app := range apps {
		if app.Error != "" {
			sum.Errors++
		}
		for _, r := range app.Resources {
			sum.Total++
			switch r.Status {
			case livediff.ResourceStatusSynced:
				sum.Synced++
			case livediff.ResourceStatusDrifted:
				sum.Drifted++
			case livediff.ResourceStatusMissing:
				sum.Missing++
			}
		}
	}
	return sum
}

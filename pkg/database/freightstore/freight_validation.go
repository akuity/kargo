package freightstore

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/urls"
)

type artifactType string

func (a artifactType) FreightPath() string {
	switch a {
	case artifactTypeGit:
		return "commits"
	case artifactTypeImage:
		return "images"
	case artifactTypeChart:
		return "charts"
	default:
		return ""
	}
}

const (
	artifactTypeGit   artifactType = "git"
	artifactTypeImage artifactType = "image"
	artifactTypeChart artifactType = "chart"
)

type artifactSubscription struct {
	URL  string
	Type artifactType
}

func (storage *store) validateCreate(ctx context.Context, freight *kargoapi.Freight) error {
	if _, err := storage.db.GetProject(ctx, freight.Namespace); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return projectNotFound(freight.Namespace)
		}
		return fmt.Errorf("get project: %w", err)
	}

	var errs field.ErrorList
	if len(freight.Commits) == 0 &&
		len(freight.Images) == 0 &&
		len(freight.Charts) == 0 &&
		len(freight.Artifacts) == 0 {
		errs = append(
			errs,
			field.Invalid(
				field.NewPath(""),
				freight,
				"freight must contain at least one commit, image, or chart",
			),
		)
	}
	switch freight.Origin.Kind {
	case kargoapi.FreightOriginKindWarehouse:
		warehouse, err := api.GetWarehouse(ctx, storage.k8sClient, types.NamespacedName{
			Namespace: freight.Namespace,
			Name:      freight.Origin.Name,
		})
		if err != nil {
			return apierrors.NewInternalError(err)
		}
		if warehouse == nil {
			errs = append(
				errs,
				field.Invalid(
					field.NewPath("origin").Child("name"),
					freight.Origin.Name,
					"warehouse does not exist",
				),
			)
		} else {
			errs = append(errs, validateFreightArtifacts(freight, warehouse)...)
		}
	default:
		errs = append(errs,
			field.Invalid(field.NewPath("origin").Child("kind"), freight.Origin.Kind, "unsupported origin kind"))
	}

	if len(errs) > 0 {
		return apierrors.NewInvalid(freightGK, freight.Name, errs)
	}
	return nil
}

// projectNotFound is the error the Freight admission webhook returns for
// Freight in a Project that does not exist.
func projectNotFound(project string) error {
	return apierrors.NewNotFound(
		schema.GroupResource{Group: corev1.SchemeGroupVersion.Group, Resource: "Namespace"},
		project,
	)
}

// validateFreightArtifacts checks that the artifacts in the Freight are all
// subscribed to by the Warehouse. It returns an error if:
//
//   - An artifact in the Freight is not subscribed to by the Warehouse.
//   - An artifact for a subscription of the Warehouse is not found in the Freight.
//   - Multiple artifacts in the Freight correspond to the same subscription.
//
// TODO(krancour): A subscription is identified here by repository URL and type.
// Subscription name will need to be part of that key when Warehouses are
// permitted multiple subscriptions to the same repository.
//
// See https://github.com/akuity/kargo/issues/6724.
func validateFreightArtifacts(
	freight *kargoapi.Freight,
	warehouse *kargoapi.Warehouse,
) field.ErrorList {
	subscriptions := make(map[artifactSubscription]bool, len(warehouse.Spec.InternalSubscriptions))
	counts := make(map[artifactSubscription]int)

	// Collect all the subscriptions from the Warehouse.
	for _, repo := range warehouse.Spec.InternalSubscriptions {
		if repo.Git != nil {
			subscriptions[artifactSubscription{
				URL:  urls.NormalizeGit(repo.Git.RepoURL),
				Type: artifactTypeGit,
			}] = false
		}
		if repo.Image != nil {
			subscriptions[artifactSubscription{
				URL:  repo.Image.RepoURL,
				Type: artifactTypeImage,
			}] = false
		}
		if repo.Chart != nil {
			subscriptions[artifactSubscription{
				URL:  path.Join(urls.NormalizeChart(repo.Chart.RepoURL), repo.Chart.Name),
				Type: artifactTypeChart,
			}] = false
		}
	}

	var errs field.ErrorList

	// Mark the subscription as found for each artifact in the Freight, and count
	// the number of times each subscription is found.
	for _, commit := range freight.Commits {
		sub := artifactSubscription{
			URL:  urls.NormalizeGit(commit.RepoURL),
			Type: artifactTypeGit,
		}
		if _, ok := subscriptions[sub]; ok {
			subscriptions[sub] = true
			counts[sub]++
			continue
		}
		errs = append(
			errs,
			field.Invalid(
				field.NewPath("commits"),
				commit,
				fmt.Sprintf("no subscription found for Git repository in Warehouse %q", warehouse.Name),
			),
		)
	}

	for _, image := range freight.Images {
		sub := artifactSubscription{
			URL:  image.RepoURL,
			Type: artifactTypeImage,
		}
		if _, ok := subscriptions[sub]; ok {
			subscriptions[sub] = true
			counts[sub]++
			continue
		}
		errs = append(
			errs,
			field.Invalid(
				field.NewPath("images"),
				image,
				fmt.Sprintf("no subscription found for image repository in Warehouse %q", warehouse.Name),
			),
		)
	}

	for _, chart := range freight.Charts {
		sub := artifactSubscription{
			URL:  path.Join(urls.NormalizeChart(chart.RepoURL), chart.Name),
			Type: artifactTypeChart,
		}
		if _, ok := subscriptions[sub]; ok {
			subscriptions[sub] = true
			counts[sub]++
			continue
		}
		errs = append(
			errs,
			field.Invalid(
				field.NewPath("charts"),
				chart,
				fmt.Sprintf("no subscription found for Helm chart in Warehouse %q", warehouse.Name),
			),
		)
	}

	// Check that each subscription is found exactly once.
	for sub, found := range subscriptions {
		if !found {
			errs = append(
				errs,
				field.Invalid(
					field.NewPath(sub.Type.FreightPath()),
					nil,
					fmt.Sprintf(
						"no artifact found for subscription %q of Warehouse %q",
						sub.URL, warehouse.Name,
					),
				),
			)
			continue
		}
		if counts[sub] > 1 {
			errs = append(
				errs,
				field.Invalid(
					field.NewPath(sub.Type.FreightPath()),
					nil,
					fmt.Sprintf(
						"multiple artifacts found for subscription %q of Warehouse %q",
						sub.URL, warehouse.Name,
					),
				),
			)
		}
	}

	return errs
}

func (storage *store) validateDelete(ctx context.Context, freight database.FreightRow) error {
	var list kargoapi.StageList
	if err := storage.k8sClient.List(
		ctx,
		&list,
		client.InNamespace(freight.ProjectName),
		client.MatchingFields{
			indexer.StagesByFreightField: freight.Name,
		},
	); err != nil {
		return fmt.Errorf("list stages: %w", err)
	}
	if len(list.Items) > 0 {
		stages := make([]string, len(list.Items))
		for i, stage := range list.Items {
			stages[i] = fmt.Sprintf("%q", stage.Name)
		}
		err := fmt.Errorf(
			"freight is in-use by stages (%s)",
			strings.Join(stages, ", "),
		)
		return apierrors.NewForbidden(freightGR, freight.Name, err)
	}
	return nil
}

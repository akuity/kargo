package freight

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/indexer"
	libWebhook "github.com/akuity/kargo/pkg/webhook/kubernetes"
)

var (
	freightGroupResource = schema.GroupResource{
		Group:    kargoapi.GroupVersion.Group,
		Resource: "freights",
	}
)

type webhook struct {
	client               client.Client
	freightExistsInDBFun freightExistsInDBFun

	listStagesFn func(
		context.Context,
		client.ObjectList,
		...client.ListOption,
	) error
}

type freightExistsInDBFun func(context.Context, string, string) (bool, error)

func SetupWebhookWithManager(
	mgr ctrl.Manager,
	freightExistsInDBFun freightExistsInDBFun,
) error {
	w := newWebhook(mgr.GetClient(), freightExistsInDBFun)
	return libWebhook.SetupValidatingAndDefaultingWebhook(mgr, &kargoapi.Freight{}, w)
}

func newWebhook(
	kubeClient client.Client,
	freightExistsInDBFun freightExistsInDBFun,
) *webhook {
	w := &webhook{
		client:               kubeClient,
		freightExistsInDBFun: freightExistsInDBFun,
	}
	w.listStagesFn = kubeClient.List
	return w
}

func (w *webhook) Default(_ context.Context, _ *kargoapi.Freight) error {
	return nil
}

func (w *webhook) ValidateCreate(
	_ context.Context,
	freight *kargoapi.Freight,
) (admission.Warnings, error) {
	return nil, apierrors.NewForbidden(
		freightGroupResource,
		freight.Name,
		fmt.Errorf("freight creation via k8s api is disabled, use the API server instead"))
}

func (w *webhook) ValidateUpdate(
	_ context.Context,
	oldFreight *kargoapi.Freight,
	_ *kargoapi.Freight,
) (admission.Warnings, error) {
	return nil, apierrors.NewForbidden(
		freightGroupResource,
		oldFreight.Name,
		fmt.Errorf("freight update via k8s api is disabled, use the API server instead"))
}

func (w *webhook) ValidateDelete(
	ctx context.Context,
	freight *kargoapi.Freight,
) (admission.Warnings, error) {
	// Check if the given freight is used by any stages.
	var list kargoapi.StageList
	if err := w.listStagesFn(
		ctx,
		&list,
		client.InNamespace(freight.GetNamespace()),
		client.MatchingFields{
			indexer.StagesByFreightField: freight.Name,
		},
	); err != nil {
		return nil, fmt.Errorf("list stages: %w", err)
	}
	if len(list.Items) > 0 {
		stages := make([]string, len(list.Items))
		for i, stage := range list.Items {
			stages[i] = fmt.Sprintf("%q", stage.Name)
		}
		// Check that we already migrated to the DB.
		dbFreightExists, err := w.freightExistsInDBFun(ctx, freight.Namespace, freight.Name)
		if err != nil {
			return nil, fmt.Errorf("get DB freight: %w", err)
		}
		// If dbFreight does not exist, but the freight is still in use by stage - error.
		if !dbFreightExists {
			err := fmt.Errorf(
				"freight is in-use by stages (%s)",
				strings.Join(stages, ", "),
			)
			return nil, apierrors.NewForbidden(freightGroupResource, freight.Name, err)
		}
	}
	return nil, nil
}

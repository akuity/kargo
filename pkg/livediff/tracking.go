package livediff

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// argocdConfigMapName is the name of Argo CD's main ConfigMap.
	argocdConfigMapName = "argocd-cm"
	// instanceLabelKeyConfigKey is the key, in Argo CD's main ConfigMap, that
	// overrides the label Argo CD tracks resources with.
	instanceLabelKeyConfigKey = "application.instanceLabelKey"
	// defaultInstanceLabelKey is the label Argo CD tracks resources with,
	// unless configured otherwise.
	defaultInstanceLabelKey = "app.kubernetes.io/instance"
	// trackingIDAnnotation is the annotation Argo CD tracks resources with
	// when it uses annotation-based tracking (the default since Argo CD 3.0).
	// Its value starts with the Application's name, followed by a colon.
	trackingIDAnnotation = "argocd.argoproj.io/tracking-id"
)

// tracker tells whether an Argo CD Application tracks (i.e. manages) a live
// resource. Argo CD records this on the resource itself, with a label or an
// annotation, depending on how it is configured.
type tracker struct {
	instanceLabelKey string
	// appNames are the names the Application may be known by: its name and,
	// for an Application outside Argo CD's own namespace, its namespace and
	// name.
	appNames []string
}

func (d *differ) newTracker(ctx context.Context, app *unstructured.Unstructured) (*tracker, error) {
	labelKey := defaultInstanceLabelKey
	cm := &corev1.ConfigMap{}
	err := d.argocdClient.Get(
		ctx,
		client.ObjectKey{Namespace: d.argocdNamespace, Name: argocdConfigMapName},
		cm,
	)
	switch {
	case err == nil:
		if key := cm.Data[instanceLabelKeyConfigKey]; key != "" {
			labelKey = key
		}
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("error getting Argo CD configuration: %w", err)
	}
	return &tracker{
		instanceLabelKey: labelKey,
		appNames: []string{
			app.GetName(),
			app.GetNamespace() + "_" + app.GetName(),
		},
	}, nil
}

// tracks returns true if the Application tracks obj.
func (t *tracker) tracks(obj *unstructured.Unstructured) bool {
	id := obj.GetAnnotations()[trackingIDAnnotation]
	label := obj.GetLabels()[t.instanceLabelKey]
	for _, name := range t.appNames {
		if strings.HasPrefix(id, name+":") || label == name {
			return true
		}
	}
	return false
}

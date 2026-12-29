package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	kubescheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	libClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	libCluster "sigs.k8s.io/controller-runtime/pkg/cluster"

	rollouts "github.com/akuity/kargo/api/stubs/rollouts/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/indexer"
	"github.com/akuity/kargo/pkg/logging"
	"github.com/akuity/kargo/pkg/server/user"
	"github.com/akuity/kargo/pkg/telemetry"
)

// ClientOptions specifies options for customizing the client returned by the
// NewClient function.
type ClientOptions struct {
	// SkipAuthorization, if true, will cause the implementation of the Client
	// interface to bypass efforts to authorize the Kargo API user's authority to
	// perform any desired operation, in which case, such operations are
	// unconditionally executed using the implementation's own internal client.
	// This does NOT bypass authorization entirely. The Kargo API server will
	// still be constrained by the permissions of the Kubernetes user from whose
	// configuration the internal client was constructed. This option is useful
	// for scenarios where the Kargo API server is executed locally on a user's
	// system and the user wished to provide the API server with their own
	// Kubernetes client configuration. This is used, for instance, by the
	// `kargo server` command.
	SkipAuthorization bool
	// GlobalServiceAccountNamespaces is a list of namespaces in which we should
	// always look for ServiceAccounts when attempting to authorize a user.
	GlobalServiceAccountNamespaces []string
	// KargoNamespace is the namespace where Kargo itself is installed. Defaults
	// to "kargo" when unspecified.
	KargoNamespace string
	// NewInternalClient may be used to take control of how the client's own
	// internal/underlying controller-runtime client is created. This is mainly
	// useful for tests wherein one may, for instance, wish to inject a custom
	// implementation of that interface created using fake.NewClientBuilder().
	// Ordinarily, the value of this field should be left as nil/unspecified, in
	// which case, the NewClient function to which this struct is passed will
	// supply its own default implementation.
	NewInternalClient func(
		ctx context.Context,
		restCfg *rest.Config,
		scheme *runtime.Scheme,
		kargoNamespace string,
	) (libClient.WithWatch, error)
	// Scheme may be used to take control of the scheme used by the client's own
	// internal/underlying controller-runtime client. Ordinarily, the value of
	// this field should be left as nil/unspecified, in which case, the NewClient
	// function to which this struct is passed will supply a default scheme that
	// includes all Kubernetes APIs used by the Kargo API server.
	Scheme *runtime.Scheme
}

// setOptionsDefaults sets default values for any unspecified fields in the
// provided ClientOptions struct.
func setOptionsDefaults(opts ClientOptions) (ClientOptions, error) {
	if opts.Scheme == nil {
		opts.Scheme = runtime.NewScheme()
		if err := kubescheme.AddToScheme(opts.Scheme); err != nil {
			return opts, fmt.Errorf("error adding Kubernetes core API to scheme: %w", err)
		}
		if err := rbacv1.AddToScheme(opts.Scheme); err != nil {
			return opts, fmt.Errorf("error adding Kubernetes RBAC API to scheme: %w", err)
		}
		if err := rollouts.AddToScheme(opts.Scheme); err != nil {
			return opts, fmt.Errorf("error adding Argo Rollouts API to Kargo API manager scheme: %w", err)
		}
		if err := kargoapi.AddToScheme(opts.Scheme); err != nil {
			return opts, fmt.Errorf("error adding Kargo API to scheme: %w", err)
		}
	}
	if opts.KargoNamespace == "" {
		opts.KargoNamespace = "kargo"
	}
	return opts, nil
}

type AuthorizingClient struct{}

// Authorizer authorizes a single (verb, resource) operation for the user bound
// to the context. The API server's authorizing Kubernetes client satisfies this
// interface; it returns a forbidden error when the user is not permitted.
//
// This mirrors the subset of kubernetes.Client used to prevent privilege
// escalation when editing Kargo Roles: because the API server performs Role
// writes with its own (broadly privileged) ServiceAccount, Kubernetes' own
// escalation check runs against the server, not the user. We therefore verify --
// as the user -- that the caller already holds every permission they are trying
// to grant.
type Authorizer interface {
	// Authorize attempts to authorize the user to perform the desired operation
	// on the specified resource. If the user is not authorized, an error is
	// returned.
	Authorize(
		ctx context.Context,
		verb string,
		gvr schema.GroupVersionResource,
		subresource string,
		key libClient.ObjectKey,
	) error
}

// The Client interface combines the familiar controller-runtime WithWatch
// interface with a helpful Authorized() method.
type Client interface {
	libClient.WithWatch

	Authorizer

	// InternalClient returns the internal controller-runtime client used by this
	// client. This is useful for cases where the API server needs to bypass
	// the extra authorization checks performed by this client.
	InternalClient() libClient.WithWatch

	// APIReader returns an uncached reader that reads straight from the
	// Kubernetes API server, bypassing the internal client's cache. It is the
	// same reader the cache delegates to (the cluster's GetAPIReader), and is
	// useful where a cache-served list ResourceVersion would be too old to seed
	// a follow-up watch. Like InternalClient, it does NOT enforce Kargo's RBAC,
	// so callers must authorize the user before using it.
	APIReader() libClient.Reader
}

// client implements Client.
type client struct {
	internalClient libClient.WithWatch
	apiReader      libClient.Reader
	opts           ClientOptions

	getAuthorizedClientFn func(
		ctx context.Context,
		internalClient libClient.WithWatch,
		verb string,
		gvr schema.GroupVersionResource,
		subresource string,
		key libClient.ObjectKey,
	) (libClient.WithWatch, error)
}

// NewClient returns an implementation of the Client interface. The interface
// and implementation offer two key advantages:
//  1. The Client interface combines the familiar controller-runtime Client
//     interface with a helpful Watch function that is absent from that
//     interface.
//  2. The implementation enforces RBAC by retrieving context-bound user.Info
//     and using it to conduct a SubjectAccessReview or SelfSubjectAccessReview
//     before (if successful) performing the desired operation. This permits
//     this client to retain the benefits of using a single underlying client
//     (typically with a built-in cache), while still enforcing RBAC as if the
//     operation had been performed with a user-specific client constructed
//     ad-hoc using the user's own credentials.
func NewClient(
	ctx context.Context,
	restCfg *rest.Config,
	opts ClientOptions,
) (Client, error) {
	var err error
	if opts, err = setOptionsDefaults(opts); err != nil {
		return nil, fmt.Errorf("error setting client options defaults: %w", err)
	}
	var (
		internalClient libClient.WithWatch
		apiReader      libClient.Reader
	)
	if opts.NewInternalClient != nil {
		// A custom internal client (typically a fake in tests) has no separate
		// cache to bypass, so it doubles as the uncached API reader.
		if internalClient, err = opts.NewInternalClient(
			ctx,
			restCfg,
			opts.Scheme,
			opts.KargoNamespace,
		); err != nil {
			return nil, fmt.Errorf("error building internal client: %w", err)
		}
		apiReader = internalClient
	} else {
		// The cluster provides both the cache-backed client and the uncached
		// reader the cache delegates to (GetAPIReader) -- the same direct-read
		// pattern the controllers and external webhooks server use.
		var cluster libCluster.Cluster
		if cluster, err = newDefaultCluster(
			ctx,
			restCfg,
			opts.Scheme,
			opts.KargoNamespace,
		); err != nil {
			return nil, fmt.Errorf("error building internal cluster: %w", err)
		}
		var ok bool
		if internalClient, ok = cluster.GetClient().(libClient.WithWatch); !ok {
			return nil, errors.New("internal client does not implement WithWatch")
		}
		apiReader = cluster.GetAPIReader()
	}
	c := &client{
		internalClient: internalClient,
		apiReader:      apiReader,
		opts:           opts,
	}
	if opts.SkipAuthorization {
		c.getAuthorizedClientFn = func(
			context.Context,
			libClient.WithWatch,
			string,
			schema.GroupVersionResource,
			string,
			libClient.ObjectKey,
		) (libClient.WithWatch, error) {
			return internalClient, nil // Unconditionally return the internal client
		}
	} else {
		// Examine the context-bound user.Info to determine what ServiceAccounts
		// they are associated with and whether any of those have sufficient
		// permissions to perform the desired operation.
		c.getAuthorizedClientFn = getAuthorizedClient(opts.GlobalServiceAccountNamespaces)
	}
	return c, nil
}

func newDefaultCluster(
	ctx context.Context,
	restCfg *rest.Config,
	scheme *runtime.Scheme,
	kargoNamespace string,
) (libCluster.Cluster, error) {
	cluster, err := libCluster.New(
		restCfg,
		func(clusterOptions *libCluster.Options) {
			clusterOptions.Scheme = scheme
			clusterOptions.Client = libClient.Options{
				Cache: &libClient.CacheOptions{
					DisableFor: []libClient.Object{
						&corev1.Secret{},
						// ClusterRoleBindings are read only by the escalation check
						// on claim-annotated ServiceAccount writes, which is too rare
						// to justify caching every binding in the cluster. Reading
						// them uncached also means a missing list permission
						// surfaces as an immediate Forbidden error; a cached read
						// would instead block the request on an informer that can
						// never sync.
						&rbacv1.ClusterRoleBinding{},
					},
				},
			}
			// The API server has only namespaced (Role-based) RBAC for
			// Leases, so the default cluster-wide watch the cache would
			// otherwise set up fails to start. Scope the lease informer to
			// the Kargo namespace, where the API server's RBAC actually
			// permits list/watch.
			clusterOptions.Cache = cache.Options{
				ByObject: map[libClient.Object]cache.ByObject{
					&coordinationv1.Lease{}: {
						Namespaces: map[string]cache.Config{
							kargoNamespace: {},
						},
					},
				},
			}
			clusterOptions.NewClient = func(
				cfg *rest.Config,
				opts libClient.Options,
			) (libClient.Client, error) {
				return libClient.NewWithWatch(cfg, opts)
			}
		},
	)
	if err != nil {
		return nil, fmt.Errorf("error creating controller-runtime cluster: %w", err)
	}

	// Add all indices required by the API server
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Promotion{},
		indexer.PromotionsByStageField,
		indexer.PromotionsByStage,
	); err != nil {
		return nil, fmt.Errorf("error indexing Promotions by Stage: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByWarehouseField,
		indexer.FreightByWarehouse,
	); err != nil {
		return nil, fmt.Errorf("error indexing Freight by Warehouse: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByCurrentStagesField,
		indexer.FreightByCurrentStages,
	); err != nil {
		return nil, fmt.Errorf("error indexing Freight by Stages in which it is currently in use: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightByVerifiedStagesField,
		indexer.FreightByVerifiedStages,
	); err != nil {
		return nil, fmt.Errorf("error indexing Freight by Stages in which it has been verified: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&kargoapi.Freight{},
		indexer.FreightApprovedForStagesField,
		indexer.FreightApprovedForStages,
	); err != nil {
		return nil, fmt.Errorf("error indexing Freight by Stages for which it has been approved: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&corev1.ServiceAccount{},
		indexer.ServiceAccountsByOIDCClaimsField,
		indexer.ServiceAccountsByOIDCClaims,
	); err != nil {
		return nil, fmt.Errorf("index ServiceAccounts by OIDC claims: %w", err)
	}
	if err = cluster.GetFieldIndexer().IndexField(
		ctx,
		&corev1.Event{},
		indexer.EventsByInvolvedObjectAPIGroupField,
		indexer.EventsByInvolvedObjectAPIGroup,
	); err != nil {
		return nil, fmt.Errorf("error indexing Events by InvolvedObject's API group: %w", err)
	}

	go func() {
		err = cluster.Start(ctx)
	}()
	if !cluster.GetCache().WaitForCacheSync(ctx) {
		return nil, errors.New("error waiting for cache sync")
	}
	if err != nil {
		return nil, fmt.Errorf("error starting cluster: %w", err)
	}

	return cluster, nil
}

func (c *client) Get(
	ctx context.Context,
	key libClient.ObjectKey,
	obj libClient.Object,
	opts ...libClient.GetOption,
) error {
	// We don't want to use the key that is returned by this call. We want to use
	// the key that was passed to us.
	gvr, _, err := gvrAndKeyFromObj(obj, nil, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"get",
		gvr,
		"", // No subresource
		key,
	)
	if err != nil {
		return err
	}
	return client.Get(ctx, key, obj, opts...)
}

func (c *client) List(
	ctx context.Context,
	list libClient.ObjectList,
	opts ...libClient.ListOption,
) error {
	// We don't want to use the key that is returned by this call. We want to
	// build one ourselves since, in the case of a list operation, namespace, if
	// specified, is provided in the form of an option.
	gvr, _, err := gvrAndKeyFromObj(list, nil, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	var key libClient.ObjectKey
	for _, opt := range opts { // Need to find namespace, if any, from opts
		if n, ok := opt.(libClient.InNamespace); ok {
			key.Namespace = string(n)
			break
		}
		if clOpt, ok := opt.(*libClient.ListOptions); ok {
			key.Namespace = clOpt.Namespace
			break
		}
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"list",
		gvr,
		"",  // No subresource
		key, // Has empty Name field; Name makes no sense for List
	)
	if err != nil {
		return err
	}
	return client.List(ctx, list, opts...)
}

func (c *client) Create(
	ctx context.Context,
	obj libClient.Object,
	opts ...libClient.CreateOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"create",
		gvr,
		"", // No subresource
		*key,
	)
	if err != nil {
		return err
	}
	return client.Create(ctx, obj, opts...)
}

func (c *client) Delete(
	ctx context.Context,
	obj libClient.Object,
	opts ...libClient.DeleteOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"delete",
		gvr,
		"", // No subresource
		*key,
	)
	if err != nil {
		return err
	}
	return client.Delete(ctx, obj, opts...)
}

func (c *client) Update(
	ctx context.Context,
	obj libClient.Object,
	opts ...libClient.UpdateOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"update",
		gvr,
		"", // No subresource
		*key,
	)
	if err != nil {
		return err
	}
	return client.Update(ctx, obj, opts...)
}

func (c *client) Patch(
	ctx context.Context,
	obj libClient.Object,
	patch libClient.Patch,
	opts ...libClient.PatchOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"patch",
		gvr,
		"", // No subresource
		*key,
	)
	if err != nil {
		return err
	}
	return client.Patch(ctx, obj, patch, opts...)
}

func (c *client) DeleteAllOf(
	ctx context.Context,
	obj libClient.Object,
	opts ...libClient.DeleteAllOfOption,
) error {
	// We don't want to use the key that is returned by this call. We want to
	// build one ourselves since, in the case of a delete all operation,
	// namespace, if specified, is provided in the form of an option.
	gvr, _, err := gvrAndKeyFromObj(obj, nil, c.internalClient.Scheme())
	if err != nil {
		return err
	}
	var key libClient.ObjectKey
	for _, opt := range opts { // Need to find namespace, if any, from opts
		if n, ok := opt.(libClient.InNamespace); ok {
			key.Namespace = string(n)
			break
		}
		if clOpt, ok := opt.(*libClient.DeleteAllOfOptions); ok {
			key.Namespace = clOpt.Namespace
			break
		}
	}
	client, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"deletecollection",
		gvr,
		"",  // No subresource
		key, // Has empty Name field; Name makes no sense for DeleteAllOf
	)
	if err != nil {
		return err
	}
	return client.DeleteAllOf(ctx, obj, opts...)
}

func (c *client) Apply(_ context.Context, _ runtime.ApplyConfiguration, _ ...libClient.ApplyOption) error {
	return errors.New("apply is not supported by the authorizing client")
}

func (c *client) Status() libClient.StatusWriter {
	return c.SubResource("status")
}

func (c *client) SubResource(subResource string) libClient.SubResourceClient {
	return &authorizingSubResourceClient{
		subResourceType:       subResource,
		internalClient:        c.internalClient,
		getAuthorizedClientFn: c.getAuthorizedClientFn,
	}
}

func (c *client) GroupVersionKindFor(
	obj runtime.Object,
) (schema.GroupVersionKind, error) {
	return c.internalClient.GroupVersionKindFor(obj)
}

func (c *client) IsObjectNamespaced(obj runtime.Object) (bool, error) {
	return c.internalClient.IsObjectNamespaced(obj)
}

func (c *client) Scheme() *runtime.Scheme {
	return c.internalClient.Scheme()
}

func (c *client) RESTMapper() meta.RESTMapper {
	return c.internalClient.RESTMapper()
}

// authorizingSubResourceClient implements libClient.SubResourceClient.
type authorizingSubResourceClient struct {
	subResourceType string

	internalClient libClient.WithWatch

	getAuthorizedClientFn func(
		ctx context.Context,
		internalClient libClient.WithWatch,
		verb string,
		gvr schema.GroupVersionResource,
		subresource string,
		key libClient.ObjectKey,
	) (libClient.WithWatch, error)
}

func (a *authorizingSubResourceClient) Get(
	ctx context.Context,
	obj libClient.Object,
	subResource libClient.Object,
	opts ...libClient.SubResourceGetOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, a.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := a.getAuthorizedClientFn(
		ctx,
		a.internalClient,
		"get",
		gvr,
		a.subResourceType,
		*key,
	)
	if err != nil {
		return err
	}
	return client.SubResource(a.subResourceType).
		Get(ctx, obj, subResource, opts...)
}

func (a *authorizingSubResourceClient) Create(
	ctx context.Context,
	obj libClient.Object,
	subResource libClient.Object,
	opts ...libClient.SubResourceCreateOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, a.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := a.getAuthorizedClientFn(
		ctx,
		a.internalClient,
		"create",
		gvr,
		a.subResourceType,
		*key,
	)
	if err != nil {
		return err
	}
	return client.SubResource(a.subResourceType).
		Create(ctx, obj, subResource, opts...)
}

func (a *authorizingSubResourceClient) Update(
	ctx context.Context,
	obj libClient.Object,
	opts ...libClient.SubResourceUpdateOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, a.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := a.getAuthorizedClientFn(
		ctx,
		a.internalClient,
		"update",
		gvr,
		a.subResourceType,
		*key,
	)
	if err != nil {
		return err
	}
	return client.SubResource(a.subResourceType).Update(ctx, obj, opts...)
}

func (a *authorizingSubResourceClient) Patch(
	ctx context.Context,
	obj libClient.Object,
	patch libClient.Patch,
	opts ...libClient.SubResourcePatchOption,
) error {
	gvr, key, err := gvrAndKeyFromObj(obj, obj, a.internalClient.Scheme())
	if err != nil {
		return err
	}
	client, err := a.getAuthorizedClientFn(
		ctx,
		a.internalClient,
		"patch",
		gvr,
		a.subResourceType,
		*key,
	)
	if err != nil {
		return err
	}
	return client.SubResource(a.subResourceType).Patch(ctx, obj, patch, opts...)
}

func (a *authorizingSubResourceClient) Apply(
	_ context.Context,
	_ runtime.ApplyConfiguration,
	_ ...libClient.SubResourceApplyOption,
) error {
	return errors.New("apply is not supported by the authorizing client")
}

func (c *client) Authorize(
	ctx context.Context,
	verb string,
	gvr schema.GroupVersionResource,
	subresource string,
	key libClient.ObjectKey,
) error {
	if _, err := c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		verb,
		gvr,
		subresource,
		key,
	); err != nil {
		return err
	}
	return nil
}

func (c *client) InternalClient() libClient.WithWatch {
	return c.internalClient
}

func (c *client) APIReader() libClient.Reader {
	return c.apiReader
}

func (c *client) Watch(
	ctx context.Context,
	list libClient.ObjectList,
	opts ...libClient.ListOption,
) (watch.Interface, error) {
	gvr, _, err := gvrAndKeyFromObj(list, nil, c.internalClient.Scheme())
	if err != nil {
		return nil, err
	}
	// Extract namespace from ListOptions if provided
	listOpts := libClient.ListOptions{}
	listOpts.ApplyOptions(opts)
	var client libClient.WithWatch
	if client, err = c.getAuthorizedClientFn(
		ctx,
		c.internalClient,
		"watch",
		gvr,
		"", // No subresource
		libClient.ObjectKey{
			Namespace: listOpts.Namespace,
		},
	); err != nil {
		return nil, err
	}
	return client.Watch(ctx, list, opts...)
}

// GetRestConfig loads the REST config at path, or the in-cluster one when path
// is empty. With the k8s tracing category enabled, every request made through
// it is a span.
func GetRestConfig(ctx context.Context, path string) (*rest.Config, error) {
	logger := logging.LoggerFromContext(ctx)

	// clientcmd.BuildConfigFromFlags will fall back on in-cluster config if path
	// is empty, but will issue a warning that we can suppress by checking for
	// that condition ourselves and calling rest.InClusterConfig() directly.
	if path == "" {
		logger.Debug("loading in-cluster REST config")
		cfg, err := rest.InClusterConfig()
		if err != nil {
			return cfg, fmt.Errorf("error loading in-cluster REST config: %w", err)
		}
		telemetry.WrapRESTConfig(cfg)
		return cfg, nil
	}

	logger.Debug(
		"loading REST config from path",
		"path", path,
	)
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		return cfg, fmt.Errorf("error loading REST config from %q: %w", path, err)
	}
	telemetry.WrapRESTConfig(cfg)
	return cfg, nil
}

// ConfigureQPSBurst configures the provided REST config to use the specified
// QPS and burst values, unless PriorityAndFairness flow control limits the
// config's requests, in which case, it disables QPS and burst.
//
// PriorityAndFairness limits a request unless it is disabled or the request is
// classified into the exempt priority level (the system:masters group, or any
// FlowSchema an admin points at it). QPS and burst stay configured in both
// cases, and when the check fails or takes longer than flowControlCheckTimeout.
//
// For more information on PriorityAndFairness flow control, see:
// https://kubernetes.io/docs/concepts/cluster-administration/flow-control/
func ConfigureQPSBurst(ctx context.Context, cfg *rest.Config, qps float32, burst int) {
	logger := logging.LoggerFromContext(ctx)

	checkCtx, cancel := context.WithTimeout(ctx, flowControlCheckTimeout)
	defer cancel()

	limited, err := flowControlLimits(checkCtx, cfg)
	switch {
	case errors.Is(err, errExemptPriorityLevelForbidden):
		logger.Info(
			"cannot read the exempt PriorityAndFairness priority level; configuring QPS and burst",
			"error", err.Error(),
		)
	case err != nil:
		logger.Error(err, "error checking for PriorityAndFairness flow control; configuring QPS and burst")
	case limited:
		logger.Debug("PriorityAndFairness flow control limits this client; disabling QPS and burst")
		cfg.QPS = -1
		cfg.Burst = -1
		return
	}

	logger.Debug("configuring QPS and burst for REST config", "qps", qps, "burst", burst)
	cfg.QPS = qps
	cfg.Burst = burst
}

// flowControlCheckTimeout bounds the PriorityAndFairness check in
// ConfigureQPSBurst, so an unresponsive API server can't block startup.
const flowControlCheckTimeout = 10 * time.Second

// errExemptPriorityLevelForbidden is returned by flowControlLimits when the
// config's identity may not read the exempt priority level.
var errExemptPriorityLevelForbidden = errors.New("forbidden to get the exempt PriorityLevelConfiguration")

// exemptPriorityLevelPath is the API path of the mandatory exempt priority
// level, the only one of type Exempt.
const exemptPriorityLevelPath = "/apis/flowcontrol.apiserver.k8s.io/v1/prioritylevelconfigurations/" +
	flowcontrolv1.PriorityLevelConfigurationNameExempt

// flowControlLimits reports whether PriorityAndFairness limits requests made
// with the provided REST config. It gets the exempt priority level: the API
// server names the priority level it matched that request to in a response
// header, and the response body carries the exempt priority level's UID.
// FlowSchemas usually match on the identity, so that request lands where the
// identity's other requests do; one that exempts only some verbs or resources
// isn't detected. Health checks such as /livez can't be used: a suggested
// FlowSchema exempts them for everyone.
//
// No header means PriorityAndFairness is disabled. A matched priority level
// other than the exempt one means it limits the identity. The header is set
// before authorization, so a 403 shows PriorityAndFairness is enabled but
// can't tell whether the identity is exempt.
func flowControlLimits(ctx context.Context, cfg *rest.Config) (bool, error) {
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return false, fmt.Errorf("error building HTTP client: %w", err)
	}
	u, _, err := rest.DefaultServerUrlFor(cfg)
	if err != nil {
		return false, fmt.Errorf("error building server URL: %w", err)
	}
	u = u.JoinPath(exemptPriorityLevelPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false, fmt.Errorf("error building request: %w", err)
	}
	req.Header.Set("Accept", runtime.ContentTypeJSON)
	if cfg.UserAgent != "" {
		req.Header.Set("User-Agent", cfg.UserAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("error getting the exempt PriorityLevelConfiguration: %w", err)
	}
	defer resp.Body.Close()

	matched := resp.Header.Get(flowcontrolv1.ResponseHeaderMatchedPriorityLevelConfigurationUID)
	if matched == "" {
		return false, nil
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return false, errExemptPriorityLevelForbidden
	default:
		return false, fmt.Errorf(
			"unexpected status getting the exempt PriorityLevelConfiguration: %s",
			resp.Status,
		)
	}
	var exempt metav1.PartialObjectMetadata
	if err = json.NewDecoder(resp.Body).Decode(&exempt); err != nil {
		return false, fmt.Errorf("error decoding the exempt PriorityLevelConfiguration: %w", err)
	}
	if exempt.UID == "" {
		return false, errors.New("the exempt PriorityLevelConfiguration has no UID")
	}
	return matched != string(exempt.UID), nil
}

// gvrAndKeyFromObj extracts the group, version, and plural resource type
// information from the provided object.
func gvrAndKeyFromObj(
	runtimeObj runtime.Object, // Could be a list
	clientObj libClient.Object, // Can not be a list
	scheme *runtime.Scheme,
) (schema.GroupVersionResource, *libClient.ObjectKey, error) {
	gvk, err := apiutil.GVKForObject(runtimeObj, scheme)
	if err != nil {
		return schema.GroupVersionResource{}, nil, fmt.Errorf("error extracting GVK from object: %w", err)
	}
	// In case this was a list, we trim the "List" suffix to get the kind that's
	// IN the list.
	gvk.Kind = strings.TrimSuffix(gvk.Kind, "List")
	// The first return value is pluralized and that's the one we want...
	pluralizedGVR, _ := meta.UnsafeGuessKindToResource(gvk)
	var key *libClient.ObjectKey
	if clientObj != nil {
		key = &libClient.ObjectKey{
			Namespace: clientObj.GetNamespace(),
			Name:      clientObj.GetName(),
		}
	}
	return pluralizedGVR, key, nil
}

// getAuthorizedClient examines context-bound user.Info and uses information
// found therein to attempt to identify or build an appropriate client for
// performing the desired operation. If it is unable to do so, it amounts to the
// operation being unauthorized and an error is returned.
func getAuthorizedClient(globalServiceAccountNamespaces []string) func(
	context.Context,
	libClient.WithWatch,
	string,
	schema.GroupVersionResource,
	string,
	libClient.ObjectKey,
) (libClient.WithWatch, error) {
	return func(
		ctx context.Context,
		internalClient libClient.WithWatch,
		verb string,
		gvr schema.GroupVersionResource,
		subresource string,
		key libClient.ObjectKey,
	) (libClient.WithWatch, error) {
		userInfo, ok := user.InfoFromContext(ctx)
		if !ok {
			return nil, errors.New("not allowed")
		}

		// Admins get to use the Kargo API server's own Kubernetes client. i.e. They
		// can do everything the server can do.
		if userInfo.IsAdmin {
			return internalClient, nil
		}

		ra := authv1.ResourceAttributes{
			Verb:        verb,
			Group:       gvr.Group,
			Version:     gvr.Version,
			Resource:    gvr.Resource,
			Subresource: subresource,
			Namespace:   key.Namespace,
			Name:        key.Name,
		}

		// sub is a standard claim. If the user has this claim, we can infer that
		// they authenticated using OIDC.
		if _, ok := userInfo.Claims["sub"]; ok {
			namespacesToCheck := make(
				[]string,
				0,
				// Look in the global ServiceAccount namespaces + at most one more
				len(globalServiceAccountNamespaces)+1,
			)
			if key.Namespace != "" {
				// This is written the way it is to keep key.Namespace as the first
				// element in the slice, because it is where there is the highest
				// likelihood of finding a ServiceAccount with the required permissions.
				namespacesToCheck = append(namespacesToCheck, key.Namespace)
				namespacesToCheck = append(namespacesToCheck, globalServiceAccountNamespaces...)
			} else {
				// For cluster-scoped resources, the set of namespaces to check is only
				// the global ServiceAccount namespaces except in the special case of a
				// Project. For a Project, we also need to look in the Project's
				// underlying namespace.
				//
				// This is written the way it is so that in the case of a Project
				// resource, key.Name is the first element in the slice, because this is
				// where there is the highest likelihood of finding a ServiceAccount
				// with the required permissions.
				if ra.Group == kargoapi.GroupVersion.Group &&
					ra.Version == kargoapi.GroupVersion.Version &&
					ra.Resource == "projects" {
					namespacesToCheck = append(namespacesToCheck, key.Name)
				}
				namespacesToCheck = append(namespacesToCheck, globalServiceAccountNamespaces...)
			}
			for _, namespaceToCheck := range namespacesToCheck {
				serviceAccountsToCheck := userInfo.ServiceAccountsByNamespace[namespaceToCheck]
				for serviceAccountToCheck := range serviceAccountsToCheck {
					err := reviewSubjectAccess(
						ctx,
						internalClient,
						ra,
						serviceAccountSubject(serviceAccountToCheck),
					)
					if err == nil {
						return internalClient, nil
					}
					if !apierrors.IsForbidden(err) {
						return nil, fmt.Errorf("review subject access: %w", err)
					}
				}
			}
			return nil, newForbiddenError(ra)
		}

		if userInfo.KubernetesUserInfo == nil {
			return nil, errors.New("not allowed")
		}

		// If we get to here, we're dealing with a user whose token was recognized
		// by the Kubernetes API server, which told us who they are.
		if err := reviewSubjectAccess(
			ctx,
			internalClient,
			ra,
			kubernetesUserSubject(*userInfo.KubernetesUserInfo),
		); err != nil {
			return nil, fmt.Errorf("review subject access: %w", err)
		}
		return internalClient, nil
	}
}

// reviewSubject is the identity whose access is reviewed by
// reviewSubjectAccess.
type reviewSubject struct {
	username string
	uid      string
	groups   []string
	extra    map[string]authv1.ExtraValue
}

// kubernetesUserSubject is the user the Kubernetes API server resolved a bearer
// token to. Groups, UID and extras are all carried across, because omitting them
// would ask a different question: whether the user is permitted on the strength
// of their username alone.
func kubernetesUserSubject(u authnv1.UserInfo) reviewSubject {
	subject := reviewSubject{
		username: u.Username,
		uid:      u.UID,
		groups:   u.Groups,
	}
	if len(u.Extra) > 0 {
		subject.extra = make(map[string]authv1.ExtraValue, len(u.Extra))
		for k, v := range u.Extra {
			subject.extra[k] = authv1.ExtraValue(v)
		}
	}
	return subject
}

func serviceAccountSubject(name types.NamespacedName) reviewSubject {
	return reviewSubject{
		username: fmt.Sprintf("system:serviceaccount:%s:%s", name.Namespace, name.Name),
	}
}

// reviewSubjectAccess submits a SubjectAccessReview to determine whether the
// provided subject is allowed to do the desired operation.
func reviewSubjectAccess(
	ctx context.Context,
	cl libClient.Client,
	ra authv1.ResourceAttributes,
	subject reviewSubject,
) error {
	review := &authv1.SubjectAccessReview{
		Spec: authv1.SubjectAccessReviewSpec{
			ResourceAttributes: &ra,
			User:               subject.username,
			UID:                subject.uid,
			Groups:             subject.groups,
			Extra:              subject.extra,
		},
	}
	if err := cl.Create(ctx, review); err != nil {
		return fmt.Errorf("submit SubjectAccessReview: %w", err)
	}
	if review.Status.Allowed {
		return nil
	}
	return newForbiddenError(ra)
}

func newForbiddenError(ra authv1.ResourceAttributes) error {
	return apierrors.NewForbidden(
		schema.GroupResource{
			Group:    ra.Group,
			Resource: ra.Resource,
		},
		ra.Name,
		fmt.Errorf("%s is not permitted", ra.Verb),
	)
}

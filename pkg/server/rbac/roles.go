package rbac

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/kelseyhightower/envconfig"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/api"
	"github.com/akuity/kargo/pkg/server/kubernetes"
	"github.com/akuity/kargo/pkg/server/user"
)

type RolesDatabaseConfig struct {
	KargoNamespace string `envconfig:"KARGO_NAMESPACE" default:"kargo"`
	// GlobalServiceAccountNamespaces are the namespaces whose ServiceAccounts
	// the API server consults in every namespace when it authorizes a user.
	GlobalServiceAccountNamespaces []string `envconfig:"GLOBAL_SERVICE_ACCOUNT_NAMESPACES"`
}

func RolesDatabaseConfigFromEnv() RolesDatabaseConfig {
	cfg := RolesDatabaseConfig{}
	envconfig.MustProcess("", &cfg)
	return cfg
}

// RolesDatabase is an interface for the Kargo Roles store.
type RolesDatabase interface {
	// Create creates the ServiceAccount, Role, and RoleBinding underlying a new
	// Kargo Role. It will return an error if any of those resources already
	// exist.
	Create(context.Context, *rbacapi.Role) (*rbacapi.Role, error)
	// Delete deletes a Kargo Role's underlying ServiceAccount, Role, and
	// RoleBinding. It will return an error if no underlying resources exist or if
	// any underlying resources are not Kargo-manageable.
	Delete(ctx context.Context, project, name string) error
	// Get returns a Kargo Role representation of an underlying ServiceAccount
	// and any Roles it is associated with. It will return an error if no
	// underlying ServiceAccount exists.
	Get(
		ctx context.Context,
		systemLevel bool,
		project string,
		name string,
	) (*rbacapi.Role, error)
	// GetAsResources returns the ServiceAccount and any Roles and RoleBindings
	// underlying a Kargo Role. It will return an error if no underlying
	// ServiceAccount exists. It is valid for the Roles and/or RoleBindings to be
	// missing, in which case they will be returned as nil.
	GetAsResources(
		ctx context.Context,
		systemLevel bool,
		project string,
		name string,
	) (Resources, error)
	// GrantPermissionsToRole amends the Role underlying a Kargo Role with new
	// rules. It will return an error if no underlying ServiceAccount exists or
	// any underlying resources are not Kargo-manageable. It will create
	// underlying Role and RoleBinding resources if they do not exist.
	GrantPermissionsToRole(
		ctx context.Context,
		project string,
		name string,
		resourceDetails *rbacapi.ResourceDetails,
	) (*rbacapi.Role, error)
	// GrantRoleToUsers amends claim annotations of the ServiceAccount underlying
	// a Kargo Role. It will return an error if no underlying ServiceAccount
	// exists or any underlying resources are not Kargo-manageable.
	GrantRoleToUsers(
		ctx context.Context,
		project string,
		name string,
		claims []rbacapi.Claim,
	) (*rbacapi.Role, error)
	// List returns Kargo Role representations of underlying ServiceAccounts and
	// andy Roles and RoleBindings associated with them.
	List(
		ctx context.Context,
		systemLevel bool,
		project string,
	) ([]*rbacapi.Role, error)
	// ListNames returns names of Kargo Roles..
	ListNames(
		ctx context.Context,
		systemLevel bool,
		project string,
	) ([]string, error)
	// RevokePermissionFromRole removes select rules from the Role underlying a
	// Kargo Role. It will return an error if no underlying ServiceAccount exists
	// or any underlying resources are not Kargo-manageable.
	RevokePermissionsFromRole(
		ctx context.Context,
		project string,
		name string,
		resourceDetails *rbacapi.ResourceDetails,
	) (*rbacapi.Role, error)
	// RevokeRoleFromUsers removes select claims from claim annotations of the
	// ServiceAccount underlying a Kargo Role. It will return an error if no
	// underlying ServiceAccount exists or any underlying resources are not
	// Kargo-manageable.
	RevokeRoleFromUsers(
		ctx context.Context,
		project string,
		name string,
		claims []rbacapi.Claim,
	) (*rbacapi.Role, error)
	// Update updates the underlying ServiceAccount and Role resources underlying
	// a Kargo Role. It will return an error if no underlying ServiceAccount
	// exists or any underlying resources are not Kargo-manageable. It will create
	// underlying Role and RoleBinding resources if they do not exist.
	Update(context.Context, *rbacapi.Role) (*rbacapi.Role, error)
	// CreateAPIToken generates and returns a new bearer token associated with a
	// Kargo Role in the form of a Kubernetes Secret.
	CreateAPIToken(
		ctx context.Context,
		systemLevel bool,
		project string,
		roleName string,
		tokenName string,
	) (*corev1.Secret, error)
	// DeleteAPIToken deletes a bearer token associated with a Kargo Role and
	// returns the Secret as it was before deletion.
	DeleteAPIToken(
		ctx context.Context,
		systemLevel bool,
		project string,
		name string,
	) (*corev1.Secret, error)
	// GetAPIToken returns a bearer token associated with a Kargo Role.
	GetAPIToken(
		ctx context.Context,
		systemLevel bool,
		project string,
		name string,
	) (*corev1.Secret, error)
	// ListAPITokens lists all bearer tokens associated with a specified Kargo
	// Role.
	ListAPITokens(
		ctx context.Context,
		systemLevel bool,
		project string,
		roleName string,
	) ([]corev1.Secret, error)
}

// Resources is a struct that encapsulates the Kubernetes resources underlying a
// Kargo Role.
type Resources struct {
	ServiceAccount *corev1.ServiceAccount
	Roles          []rbacv1.Role
	ClusterRoles   []rbacv1.ClusterRole
	RoleBindings   []rbacv1.RoleBinding
}

// rolesDatabase is an implementation of the RolesDatabase interface
// that utilizes a Kubernetes controller runtime client to store and retrieve
// Kargo Roles stored Kubernetes in the form of ServiceAccount/Role/RoleBinding
// trios.
type rolesDatabase struct {
	client         client.Client
	internalClient client.Client
	// NOTE(thomastaylor312): this just ends up being the same client as `client`, but we have it as
	// a separate field so testing is easier because we can nil this out or mock what we need
	authorizer kubernetes.Authorizer
	// resolveGroup resolves the API group for a (plural) resource type when a
	// request does not specify one (the Grant/Revoke ResourceDetails flow). It is
	// derived from the client's discovery-backed RESTMapper in the constructor;
	// tests may override it.
	resolveGroup groupResolver
	cfg          RolesDatabaseConfig
}

// NewKubernetesRolesDatabase returns an implementation of the RolesDatabase
// interface that utilizes a Kubernetes controller runtime client to store and
// retrieve Kargo Roles stored Kubernetes in the form of
// ServiceAccount/Role/RoleBinding trios.
func NewKubernetesRolesDatabase(
	c client.Client,
	internalClient client.Client,
	cfg RolesDatabaseConfig,
) RolesDatabase {
	db := &rolesDatabase{
		client:         c,
		internalClient: internalClient,
		cfg:            cfg,
	}
	// The API server passes its authorizing client here. We use it to verify --
	// as the requesting user -- that a Role edit does not grant permissions the
	// user does not already hold. This is necessary because Role writes are
	// performed with the API server's own broadly-privileged ServiceAccount, so
	// Kubernetes' built-in escalation prevention runs against the server rather
	// than the user. Clients that do not implement Authorizer (test fakes, or the
	// non-authorizing local-mode client whose writes are already constrained by
	// the user's own credentials) leave this nil, disabling the check.
	if authz, ok := c.(kubernetes.Authorizer); ok {
		db.authorizer = authz
	}
	// Resolve API groups for group-less requests via the client's discovery-backed
	// RESTMapper, so any served resource type (core, CRDs, enterprise APIs) is
	// covered without a hardcoded table.
	db.resolveGroup = newRESTMapperGroupResolver(c.RESTMapper())
	return db
}

// CreateRole implements the RolesDatabase interface.
func (c *rolesDatabase) Create(
	ctx context.Context,
	kargoRole *rbacapi.Role,
) (*rbacapi.Role, error) {
	objKey := client.ObjectKey{
		Namespace: kargoRole.Namespace,
		Name:      kargoRole.Name,
	}

	// Check if the ServiceAccount we would create already exists
	sa := &corev1.ServiceAccount{}
	if err := c.client.Get(ctx, objKey, sa); client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf(
			"error getting ServiceAccount %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	} else if err == nil {
		return nil, apierrors.NewAlreadyExists(
			schema.GroupResource{
				Group:    sa.GetObjectKind().GroupVersionKind().Group,
				Resource: strings.ToLower(sa.GetObjectKind().GroupVersionKind().Kind),
			},
			sa.Name,
		)
	}

	// Check if the Role we would create already exists
	role := &rbacv1.Role{}
	if err := c.client.Get(ctx, objKey, role); client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf(
			"error getting Role %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	} else if err == nil {
		return nil, apierrors.NewAlreadyExists(
			schema.GroupResource{
				Group:    role.GetObjectKind().GroupVersionKind().Group,
				Resource: strings.ToLower(role.GetObjectKind().GroupVersionKind().Kind),
			},
			role.Name,
		)
	}

	// Check if the RoleBinding we would create already exists
	rb := &rbacv1.RoleBinding{}
	if err := c.client.Get(ctx, objKey, rb); client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf(
			"error getting RoleBinding %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	} else if err == nil {
		return nil, apierrors.NewAlreadyExists(
			schema.GroupResource{
				Group:    rb.GetObjectKind().GroupVersionKind().Group,
				Resource: strings.ToLower(rb.GetObjectKind().GroupVersionKind().Kind),
			},
			rb.Name,
		)
	}

	// If we get to here, we may proceed with creating the
	// ServiceAccount/Role/RoleBinding trio

	// Fill in the API group of any rule that omits it (the UI sends group-less
	// rules and relies on the server to resolve them from the resource type).
	resolvedRules, err := resolveRuleGroups(kargoRole.Rules, c.resolveGroup)
	if err != nil {
		return nil, err
	}
	kargoRole.Rules = resolvedRules

	// NOTE(thomastaylor312): This normalizes the rules and then the verify step does it again. This
	// is probably fine for now, but calling it out here in case there is a problem in the future
	sa, role, rb, err = RoleToResources(kargoRole)
	if err != nil {
		return nil, fmt.Errorf("error converting Kargo Role to resources: %w", err)
	}

	// Reject the create unless the requester already holds every permission in
	// the new Role's rule set (prevents privilege escalation via Role creation).
	if _, err = verifyRulesNotEscalating(
		ctx, c.authorizer, kargoRole.Namespace, role.Rules,
	); err != nil {
		return nil, err
	}

	// A new Role that maps users confers more than its own rules if anything
	// else is bound to a ServiceAccount of its name, or if it takes the name of
	// a default role, which the management controller will then fill in.
	if len(kargoRole.Claims) > 0 {
		if err = c.verifyClaimMappingNotEscalating(
			ctx,
			kargoRole.Namespace,
			kargoRole.Name,
		); err != nil {
			return nil, err
		}
	}

	// Append the description annotation to the Role if it exists
	if description, ok := kargoRole.Annotations[kargoapi.AnnotationKeyDescription]; ok {
		if sa.Annotations == nil {
			sa.Annotations = map[string]string{}
		}
		sa.Annotations[kargoapi.AnnotationKeyDescription] = description
	}

	if err = c.client.Create(ctx, sa); err != nil {
		return nil, fmt.Errorf(
			"error creating ServiceAccount %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	}

	if err := c.client.Create(ctx, rb); err != nil {
		return nil, fmt.Errorf(
			"error creating RoleBinding %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	}

	// Note: The Role's rules are already normalized
	if err := c.client.Create(ctx, role); err != nil {
		return nil, fmt.Errorf(
			"error creating Role %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
		)
	}

	return kargoRole, nil
}

// DeleteRole implements the RolesDatabase interface.
func (c *rolesDatabase) Delete(
	ctx context.Context,
	project string,
	name string,
) error {
	resources, err := c.GetAsResources(ctx, false, project, name)
	if err != nil {
		return err
	}
	// Narrow down to manageable resources. This will return an error if these
	// resources are not manageable for any reason.
	role, rb, err := manageableResources(resources)
	if err != nil {
		return err
	}

	// Proceed with deletion

	if role != nil {
		if err := c.client.Delete(ctx, role); err != nil {
			return fmt.Errorf(
				"error deleting Role %q in namespace %q: %w", role.Name, role.Namespace, err,
			)
		}
	}

	if rb != nil {
		if err := c.client.Delete(ctx, rb); err != nil {
			return fmt.Errorf(
				"error deleting RoleBinding %q in namespace %q: %w", rb.Name, rb.Namespace, err,
			)
		}
	}

	// If we got to here, sa cannot have been nil
	if err := c.client.Delete(ctx, resources.ServiceAccount); err != nil {
		return fmt.Errorf(
			"error deleting ServiceAccount %q in namespace %q: %w",
			resources.ServiceAccount.Name, resources.ServiceAccount.Namespace, err,
		)
	}

	return nil
}

// Get implements the RolesDatabase interface.
func (c *rolesDatabase) Get(
	ctx context.Context,
	systemLevel bool,
	project string,
	name string,
) (*rbacapi.Role, error) {
	resources, err := c.GetAsResources(ctx, systemLevel, project, name)
	if err != nil {
		return nil, err
	}

	// Note: The underlying resources we found may not be manageable, but we
	// can still return a Kargo Role that summarizes them.

	// Note: The Kargo Role will come back with normalized rules
	return ResourcesToRole(resources)
}

// GetAsResources implements the RolesDatabase interface.
func (c *rolesDatabase) GetAsResources(
	ctx context.Context,
	systemLevel bool,
	project string,
	name string,
) (Resources, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	objKey := client.ObjectKey{Namespace: namespace, Name: name}

	sa := &corev1.ServiceAccount{}
	if err := c.client.Get(ctx, objKey, sa); err != nil {
		return Resources{}, fmt.Errorf(
			"error getting ServiceAccount %q in namespace %q: %w", name, namespace, err,
		)
	}
	// System level roles must be labeled as such
	if systemLevel {
		if sa.Labels[rbacapi.LabelKeySystemRole] != rbacapi.LabelValueTrue {
			return Resources{}, apierrors.NewNotFound(
				rbacapi.GroupVersion.WithResource("Role").GroupResource(), name,
			)
		}
	}

	// Find all RoleBindings in the namespace
	rbList := &rbacv1.RoleBindingList{}
	if err := c.client.List(ctx, rbList, client.InNamespace(namespace)); err != nil {
		return Resources{}, fmt.Errorf(
			"error listing RoleBindings in namespace %q: %w", namespace, err,
		)
	}
	// Narrow the list to just the RoleBindings that reference the ServiceAccount
	rbs := make([]rbacv1.RoleBinding, 0, len(rbList.Items))
	for i := range rbList.Items {
		rb := &rbList.Items[i]
		for _, subject := range rb.Subjects {
			if subject.Kind == rbacv1.ServiceAccountKind &&
				subject.Namespace == namespace &&
				subject.Name == name {
				rbs = append(rbs, *rb)
				break
			}
		}
	}

	if len(rbs) == 0 {
		return Resources{ServiceAccount: sa}, nil
	}

	// Find all Roles and ClusterRoles that are referenced by the RoleBindings
	roles := make([]rbacv1.Role, 0, len(rbs))
	clusterRoles := make([]rbacv1.ClusterRole, 0, len(rbs))
	for _, rb := range rbs {
		if rb.RoleRef.Kind == "Role" {
			role := &rbacv1.Role{}
			if err := c.client.Get(
				ctx, client.ObjectKey{Namespace: namespace, Name: rb.RoleRef.Name},
				role,
			); err != nil {
				return Resources{}, fmt.Errorf(
					"error getting Role %q in namespace %q: %w",
					rb.RoleRef.Name, namespace, err,
				)
			}
			roles = append(roles, *role)
		} else {
			clusterRole := &rbacv1.ClusterRole{}
			// Note: c.client is typically an authorizing wrapper around another
			// client. If we used it here, this request would fail for most users --
			// even project admins. Project-level roles don't include any access to
			// cluster-scoped resources, such as ClusterRoles. We do, however, want
			// the view of a Project's "Kargo Roles" to include any permissions that
			// were contributed by a binding to a ClusterRole. To work around
			// this, we use a secondary client to make the request using the API
			// server's own permissions. This is safe to do, because to reach this
			// point in the code, the user had to have had actual permissions to
			// retrieve both ServiceAccounts and RolesBindings, which is sufficient
			// for us to have determined they can see related ClusterRoles also.
			if err := c.internalClient.Get(
				ctx, client.ObjectKey{Name: rb.RoleRef.Name},
				clusterRole,
			); err != nil {
				return Resources{}, fmt.Errorf(
					"error getting ClusterRole %q: %w",
					rb.RoleRef.Name, err,
				)
			}
			clusterRoles = append(clusterRoles, *clusterRole)
		}
	}

	return Resources{
		ServiceAccount: sa,
		Roles:          roles,
		ClusterRoles:   clusterRoles,
		RoleBindings:   rbs,
	}, nil
}

// GrantPermissionsToRole implements the RolesDatabase interface.
func (c *rolesDatabase) GrantPermissionsToRole(
	ctx context.Context,
	project string,
	name string,
	resourceDetails *rbacapi.ResourceDetails,
) (*rbacapi.Role, error) {
	resources, err := c.GetAsResources(ctx, false, project, name)
	if err != nil {
		return nil, err
	}
	// Narrow down to manageable resources. This will return an error if these
	// resources are not manageable for any reason.
	role, rb, err := manageableResources(resources)
	if err != nil {
		return nil, err
	}

	if err = validateResourceTypeName(resourceDetails.ResourceType); err != nil {
		return nil, err
	}

	group, err := c.resolveGroup(resourceDetails.ResourceType)
	if err != nil {
		return nil, err
	}

	newRole := role
	if newRole == nil {
		newRole = buildNewRole(project, name)
	}
	newRule := rbacv1.PolicyRule{
		APIGroups: []string{group},
		Resources: []string{resourceDetails.ResourceType},
		Verbs:     resourceDetails.Verbs,
	}
	if resourceDetails.ResourceName != "" {
		newRule.ResourceNames = []string{resourceDetails.ResourceName}
	}

	// Reject the grant unless the requester already holds every permission they
	// are attempting to confer (prevents privilege escalation via Role editing).
	// Only the new rule is checked; pre-existing rules were vetted when added.
	// The normalized form is discarded here because storage needs the new rule
	// merged with the role's existing rules, not the delta on its own.
	if _, err = verifyRulesNotEscalating(
		ctx, c.authorizer, project, []rbacv1.PolicyRule{newRule},
	); err != nil {
		return nil, err
	}

	if newRole.Rules, err = NormalizePolicyRules(
		append(newRole.Rules, newRule),
		&PolicyRuleNormalizationOptions{IncludeCustomVerbsInExpansion: true},
	); err != nil {
		return nil, fmt.Errorf("error normalizing RBAC policy rules: %w", err)
	}

	if role == nil {
		if err = c.client.Create(ctx, newRole); err != nil {
			return nil, fmt.Errorf("error creating Role %q in namespace %q: %w", name, project, err)
		}
		resources.Roles = []rbacv1.Role{*newRole}
	} else if err = c.client.Update(ctx, newRole); err != nil {
		return nil, fmt.Errorf("error updating Role %q in namespace %q: %w", name, project, err)
	}

	if rb == nil {
		rb = buildNewRoleBinding(project, name)
		if err = c.client.Create(ctx, rb); err != nil {
			return nil, fmt.Errorf("error creating RoleBinding %q in namespace %q: %w", name, project, err)
		}
		resources.RoleBindings = []rbacv1.RoleBinding{*rb}
	}

	return ResourcesToRole(resources)
}

// GrantRoleToUsers implements the RolesDatabase interface.
func (c *rolesDatabase) GrantRoleToUsers(
	ctx context.Context,
	project string,
	name string,
	claims []rbacapi.Claim,
) (*rbacapi.Role, error) {
	resources, err := c.GetAsResources(ctx, false, project, name)
	if err != nil {
		return nil, err
	}
	// This will return an error if these resources are not manageable for any
	// reason.
	if _, _, err = manageableResources(resources); err != nil {
		return nil, err
	}
	// Binding a user to a Kargo Role maps their identity onto its ServiceAccount,
	// conferring the Role's permissions. Reject unless the requester already holds
	// those permissions (prevents privilege escalation by binding a user --
	// possibly the requester themselves -- to a more powerful Role).
	if err = c.verifyClaimMappingNotEscalating(ctx, project, name); err != nil {
		return nil, err
	}
	if err = amendClaimAnnotations(
		resources.ServiceAccount,
		claimListToMap(claims),
	); err != nil {
		return nil, fmt.Errorf("error amending claim annotations: %w", err)
	}
	if err = c.client.Update(ctx, resources.ServiceAccount); err != nil {
		return nil, fmt.Errorf(
			"error updating ServiceAccount %q in namespace %q: %w",
			name, project, err,
		)
	}
	return ResourcesToRole(resources)
}

// List implements the RolesDatabase interface.
func (c *rolesDatabase) List(
	ctx context.Context,
	systemLevel bool,
	project string,
) ([]*rbacapi.Role, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	listOpts := []client.ListOption{client.InNamespace(namespace)}
	if systemLevel {
		listOpts = append(
			listOpts,
			client.MatchingLabels{rbacapi.LabelKeySystemRole: rbacapi.LabelValueTrue},
		)
	}

	saList := &corev1.ServiceAccountList{}
	if err := c.client.List(ctx, saList, listOpts...); err != nil {
		return nil, fmt.Errorf(
			"error listing ServiceAccounts in namespace %q: %w", namespace, err,
		)
	}

	kargoRoles := make([]*rbacapi.Role, 0, len(saList.Items))
	for i := range saList.Items {
		resources, err := c.GetAsResources(
			ctx,
			systemLevel,
			namespace,
			saList.Items[i].Name,
		)
		if err != nil {
			return nil, fmt.Errorf(
				"error getting underlying resources for Kargo Role %q from namespace %q: %w",
				saList.Items[i].Name, namespace, err,
			)
		}
		// Note: The underlying resources we found may not be manageable, but we
		// can still return a Kargo Role that summarizes them.
		kargoRole, err := ResourcesToRole(resources)
		if err != nil {
			return nil, fmt.Errorf(
				"error converting underlying resources to Kargo Role %q: %w",
				saList.Items[i].Name, err,
			)
		}
		kargoRoles = append(kargoRoles, kargoRole)
	}

	// Sort ascending by name
	slices.SortFunc(kargoRoles, func(lhs, rhs *rbacapi.Role) int {
		return strings.Compare(lhs.Name, rhs.Name)
	})

	return kargoRoles, nil
}

func (c *rolesDatabase) ListNames(
	ctx context.Context,
	systemLevel bool,
	project string,
) ([]string, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	listOpts := []client.ListOption{client.InNamespace(namespace)}
	if systemLevel {
		listOpts = append(
			listOpts,
			client.MatchingLabels{rbacapi.LabelKeySystemRole: rbacapi.LabelValueTrue},
		)
	}

	saList := &corev1.ServiceAccountList{}
	if err := c.client.List(ctx, saList, listOpts...); err != nil {
		return nil, fmt.Errorf(
			"error listing ServiceAccounts in namespace %q: %w", namespace, err,
		)
	}
	names := make([]string, 0, len(saList.Items))
	for _, sa := range saList.Items {
		names = append(names, sa.Name)
	}
	slices.Sort(names)
	return names, nil
}

// RevokePermissionFromRole implements the RolesDatabase interface.
func (c *rolesDatabase) RevokePermissionsFromRole(
	ctx context.Context,
	project string,
	name string,
	resourceDetails *rbacapi.ResourceDetails,
) (*rbacapi.Role, error) {
	resources, err := c.GetAsResources(ctx, false, project, name)
	if err != nil {
		return nil, err
	}
	// Narrow down to manageable resources. This will return an error if these
	// resources are not manageable for any reason.
	role, _, err := manageableResources(resources)
	if err != nil {
		return nil, err
	}
	if role == nil { // Nothing to do
		return ResourcesToRole(resources)
	}

	// Normalize the rules before attempting to modify them
	if role.Rules, err = NormalizePolicyRules(role.Rules, nil); err != nil {
		return nil, fmt.Errorf("error normalizing RBAC policy rules: %w", err)
	}

	// Deal with wildcard verb
	for _, verb := range resourceDetails.Verbs {
		if strings.TrimSpace(verb) == "*" {
			resourceDetails.Verbs = append(
				resourceDetails.Verbs,
				allVerbsFor(resourceDetails.ResourceType, true)...,
			)
			break
		}
	}
	// Compact the list of verbs we want to remove
	slices.Sort(resourceDetails.Verbs)
	resourceDetails.Verbs = slices.Compact(resourceDetails.Verbs)

	if err = validateResourceTypeName(resourceDetails.ResourceType); err != nil {
		return nil, err
	}

	group, err := c.resolveGroup(resourceDetails.ResourceType)
	if err != nil {
		return nil, err
	}

	filteredRules := make([]rbacv1.PolicyRule, 0, len(role.Rules))
	for _, rule := range role.Rules {
		ruleResourceName := ""
		if len(rule.ResourceNames) > 0 {
			ruleResourceName = rule.ResourceNames[0]
		}
		if rule.APIGroups[0] != group || rule.Resources[0] != resourceDetails.ResourceType ||
			(resourceDetails.ResourceName != "" && ruleResourceName != resourceDetails.ResourceName) {
			filteredRules = append(filteredRules, rule)
			continue
		}
		rule.Verbs = slices.DeleteFunc(rule.Verbs, func(s string) bool {
			return slices.Contains(resourceDetails.Verbs, s)
		})
		if len(rule.Verbs) > 0 {
			filteredRules = append(filteredRules, rule)
		}
	}
	role.Rules = filteredRules

	if err = c.client.Update(ctx, role); err != nil {
		return nil, fmt.Errorf("error updating Role %q in namespace %q: %w", name, project, err)
	}

	return ResourcesToRole(resources)
}

// RevokeRoleFromUsers implements the RolesDatabase interface.
func (c *rolesDatabase) RevokeRoleFromUsers(
	ctx context.Context,
	project string,
	name string,
	claims []rbacapi.Claim,
) (*rbacapi.Role, error) {
	// Make sure at least part of the ServiceAccount/Role/RoleBinding trio exists
	resources, err := c.GetAsResources(ctx, false, project, name)
	if err != nil {
		return nil, err
	}
	// This will return an error if these resources are not manageable for any
	// reason.
	if _, _, err = manageableResources(resources); err != nil {
		return nil, err
	}

	if err = dropFromClaimAnnotations(
		resources.ServiceAccount,
		claimListToMap(claims),
	); err != nil {
		return nil, fmt.Errorf("error dropping from claim annotations: %w", err)
	}

	if err = c.client.Update(ctx, resources.ServiceAccount); err != nil {
		return nil, fmt.Errorf(
			"error updating ServiceAccount %q in namespace %q: %w",
			name, project, err,
		)
	}

	return ResourcesToRole(resources)
}

// Update implements the RolesDatabase interface.
func (c *rolesDatabase) Update(
	ctx context.Context,
	kargoRole *rbacapi.Role,
) (*rbacapi.Role, error) {
	resources, err := c.GetAsResources(
		ctx,
		false,
		kargoRole.Namespace,
		kargoRole.Name,
	)
	if err != nil {
		return nil, err
	}
	// Narrow down to manageable resources. This will return an error if these
	// resources are not manageable for any reason.
	role, rb, err := manageableResources(resources)
	if err != nil {
		return nil, err
	}

	// Mapping a user onto the Role's ServiceAccount confers everything bound to
	// it. Reject an update that maps anyone new unless the requester already
	// holds all of that. This looks at what the ServiceAccount holds before the
	// update, and nothing has been written yet, so it holds however the writes
	// below turn out. The rules the update itself sets are verified further
	// down.
	//
	// Annotations that cannot be read map no one, so if the existing ones
	// cannot be read, every claim in the update is treated as added.
	existingClaims, err := rbacapi.OIDCClaimsFromAnnotationValues(
		resources.ServiceAccount.Annotations,
	)
	if err != nil {
		existingClaims = nil
	}
	updatedClaims := claimListToMap(kargoRole.Claims)
	if ClaimsAdded(existingClaims, updatedClaims) {
		if err = c.verifyClaimMappingNotEscalating(
			ctx,
			kargoRole.Namespace,
			kargoRole.Name,
		); err != nil {
			return nil, err
		}
	}

	if err = rbacapi.SetOIDCClaimsAnnotation(
		resources.ServiceAccount,
		updatedClaims,
	); err != nil {
		return nil, fmt.Errorf("error replacing claim annotations: %w", err)
	}

	if description, ok := kargoRole.Annotations[kargoapi.AnnotationKeyDescription]; ok {
		if resources.ServiceAccount.Annotations == nil {
			resources.ServiceAccount.Annotations = map[string]string{}
		}
		resources.ServiceAccount.Annotations[kargoapi.AnnotationKeyDescription] = description
	} else {
		delete(
			resources.ServiceAccount.Annotations,
			kargoapi.AnnotationKeyDescription,
		)
	}

	newRole := role
	if newRole == nil {
		newRole = buildNewRole(kargoRole.Namespace, kargoRole.Name)
	}
	// Fill in the API group of any rule that omits it (the UI sends group-less
	// rules and relies on the server to resolve them from the resource type).
	resolvedRules, err := resolveRuleGroups(kargoRole.Rules, c.resolveGroup)
	if err != nil {
		return nil, err
	}
	// Reject the update unless the requester already holds every permission in
	// the resulting rule set (prevents privilege escalation via Role editing).
	// The check runs before anything is persisted, so a denied update has no
	// side effects.
	normalized, err := verifyRulesNotEscalating(
		ctx, c.authorizer, kargoRole.Namespace, resolvedRules,
	)
	if err != nil {
		return nil, err
	}
	newRole.Rules = normalized

	if err = c.client.Update(ctx, resources.ServiceAccount); err != nil {
		return nil, fmt.Errorf(
			"error updating ServiceAccount %q in namespace %q: %w",
			kargoRole.Name, kargoRole.Namespace, err,
		)
	}
	if role == nil {
		if err := c.client.Create(ctx, newRole); err != nil {
			return nil, fmt.Errorf("error creating Role %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err)
		}
		resources.Roles = []rbacv1.Role{*newRole}
	} else if err := c.client.Update(ctx, newRole); err != nil {
		return nil, fmt.Errorf("error updating Role %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err)
	}

	if rb == nil {
		rb = buildNewRoleBinding(kargoRole.Namespace, kargoRole.Name)
		if err := c.client.Create(ctx, rb); err != nil {
			return nil, fmt.Errorf(
				"error creating RoleBinding %q in namespace %q: %w", kargoRole.Name, kargoRole.Namespace, err,
			)
		}
		resources.RoleBindings = []rbacv1.RoleBinding{*rb}
	}

	return ResourcesToRole(resources)
}

// verifyClaimMappingNotEscalating requires the requester to already hold every
// permission that mapping a user onto the named project-level Kargo Role's
// ServiceAccount confers. See VerifyClaimMappingNotEscalating.
func (c *rolesDatabase) verifyClaimMappingNotEscalating(
	ctx context.Context,
	project string,
	name string,
) error {
	return VerifyClaimMappingNotEscalating(
		ctx,
		c.authorizer,
		c.internalClient,
		c.cfg.GlobalServiceAccountNamespaces,
		project,
		name,
	)
}

// ResourcesToRole converts the provided ServiceAccount, Role, and RoleBinding
// into a Kargo Role with normalized policy rules. If the ServiceAccount is nil,
// the Kargo Role will be nil.
func ResourcesToRole(resources Resources) (*rbacapi.Role, error) {
	if resources.ServiceAccount == nil {
		return nil, nil
	}

	kargoRole := &rbacapi.Role{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         resources.ServiceAccount.Namespace,
			Name:              resources.ServiceAccount.Name,
			CreationTimestamp: resources.ServiceAccount.CreationTimestamp,
		},
	}

	if description, ok := resources.ServiceAccount.Annotations[kargoapi.AnnotationKeyDescription]; ok {
		kargoRole.Annotations = map[string]string{kargoapi.AnnotationKeyDescription: description}
	}

	if isKargoManaged(resources.ServiceAccount) &&
		(len(resources.Roles) == 0 || (len(resources.Roles) == 1 && isKargoManaged(&resources.Roles[0]))) &&
		(len(resources.RoleBindings) == 0 || (len(resources.RoleBindings) == 1 && isKargoManaged(&resources.RoleBindings[0]))) { // nolint: lll
		kargoRole.KargoManaged = true
	}

	claims, err := rbacapi.OIDCClaimsFromAnnotationValues(
		resources.ServiceAccount.Annotations,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to parse OIDC claims from annotation values: %w", err)
	}

	for name, values := range claims {
		kargoRole.Claims = append(
			kargoRole.Claims,
			rbacapi.Claim{
				Name:   name,
				Values: values,
			},
		)
	}
	slices.SortFunc(kargoRole.Claims, func(lhs, rhs rbacapi.Claim) int {
		return strings.Compare(lhs.Name, rhs.Name)
	})

	kargoRole.Rules = []rbacv1.PolicyRule{}
	for _, role := range resources.Roles {
		kargoRole.Rules = append(kargoRole.Rules, role.Rules...)
	}
	for _, crole := range resources.ClusterRoles {
		kargoRole.Rules = append(kargoRole.Rules, crole.Rules...)
	}

	// Since we cannot make any assumptions that they only contain resource types
	// we recognize, or that they don't do something really unusual like using a
	// wildcard resource type, never attempt to normalize rules if any of the
	// underlying resources are not Kargo-managed.
	if kargoRole.KargoManaged {
		var err error
		if kargoRole.Rules, err = NormalizePolicyRules(kargoRole.Rules, nil); err != nil {
			return nil, fmt.Errorf("error normalizing RBAC policy rules: %w", err)
		}
	}

	return kargoRole, nil
}

// RoleToResources converts the provided Kargo Role into a
// ServiceAccount/Role/RoleBinding trio.
func RoleToResources(
	kargoRole *rbacapi.Role,
) (*corev1.ServiceAccount, *rbacv1.Role, *rbacv1.RoleBinding, error) {
	sa := buildNewServiceAccount(kargoRole.Namespace, kargoRole.Name)
	if err := amendClaimAnnotations(sa, claimListToMap(kargoRole.Claims)); err != nil {
		return nil, nil, nil, fmt.Errorf("error amending claim annotations: %w", err)
	}

	role := buildNewRole(kargoRole.Namespace, kargoRole.Name)
	var err error
	if role.Rules, err = NormalizePolicyRules(
		kargoRole.Rules,
		&PolicyRuleNormalizationOptions{IncludeCustomVerbsInExpansion: true},
	); err != nil {
		return nil, nil, nil, fmt.Errorf("error normalizing RBAC policy rules: %w", err)
	}

	rb := buildNewRoleBinding(kargoRole.Namespace, kargoRole.Name)

	return sa, role, rb, nil
}

func claimListToMap(claims []rbacapi.Claim) map[string][]string {
	claimMap := map[string][]string{}
	for _, claim := range claims {
		if _, ok := claimMap[claim.Name]; !ok {
			claimMap[claim.Name] = claim.Values
		} else {
			claimMap[claim.Name] = append(claimMap[claim.Name], claim.Values...)
		}
		slices.Sort(claimMap[claim.Name])
		claimMap[claim.Name] = slices.Compact(claimMap[claim.Name])
	}
	return claimMap
}

func amendClaimAnnotations(sa *corev1.ServiceAccount, claims map[string][]string) error {
	existingClaims, err := rbacapi.OIDCClaimsFromAnnotationValues(sa.Annotations)
	if err != nil {
		return fmt.Errorf("failed to parse OIDC claims from annotation values: %w", err)
	}
	for name, values := range claims {
		existingClaims[name] = append(existingClaims[name], values...)
		slices.Sort(existingClaims[name])
		existingClaims[name] = slices.Compact(existingClaims[name])
	}
	return rbacapi.SetOIDCClaimsAnnotation(sa, existingClaims)
}

func dropFromClaimAnnotations(sa *corev1.ServiceAccount, claims map[string][]string) error {
	existingClaims, err := rbacapi.OIDCClaimsFromAnnotationValues(sa.Annotations)
	if err != nil {
		return fmt.Errorf("failed to parse OIDC claims from annotation values: %w", err)
	}
	for name := range claims {
		if existingValues, ok := existingClaims[name]; ok {
			values := slices.DeleteFunc(existingValues, func(s string) bool {
				return slices.Contains(claims[name], s)
			})
			if len(values) == 0 {
				delete(existingClaims, name)
				continue
			}
			slices.Sort(values)
			existingClaims[name] = slices.Compact(values)
		}
	}
	return rbacapi.SetOIDCClaimsAnnotation(sa, existingClaims)
}

func buildNewServiceAccount(namespace, name string) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
			Annotations: map[string]string{
				rbacapi.AnnotationKeyManaged: rbacapi.AnnotationValueTrue,
			},
		},
	}
}

func buildNewRole(namespace, name string) *rbacv1.Role {
	return &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
			Annotations: map[string]string{
				rbacapi.AnnotationKeyManaged: rbacapi.AnnotationValueTrue,
			},
		},
	}
}

func buildNewRoleBinding(namespace string, roleName string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      roleName,
			Annotations: map[string]string{
				rbacapi.AnnotationKeyManaged: rbacapi.AnnotationValueTrue,
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     roleName,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Namespace: namespace,
			Name:      roleName,
		}},
	}
}

func isKargoManaged(obj metav1.Object) bool {
	return obj.GetAnnotations()[rbacapi.AnnotationKeyManaged] == rbacapi.AnnotationValueTrue
}

func manageableResources(
	resources Resources,
) (*rbacv1.Role, *rbacv1.RoleBinding, error) {
	if len(resources.ClusterRoles) > 0 {
		return nil, nil, apierrors.NewBadRequest(
			fmt.Sprintf(
				"ServiceAccount %q in namespace %q is bound to one or more ClusterRoles",
				resources.ServiceAccount.Name, resources.ServiceAccount.Namespace,
			),
		)
	}
	if !isKargoManaged(resources.ServiceAccount) {
		return nil, nil, apierrors.NewBadRequest(
			fmt.Sprintf(
				"ServiceAccount %q in namespace %q is not annotated as Kargo-managed",
				resources.ServiceAccount.Name, resources.ServiceAccount.Namespace,
			),
		)
	}
	if len(resources.Roles) > 1 {
		return nil, nil, apierrors.NewBadRequest(
			fmt.Sprintf(
				"multiple Roles associated with ServiceAccount %q in namespace %q",
				resources.ServiceAccount.Name, resources.ServiceAccount.Namespace,
			),
		)
	}
	var role *rbacv1.Role
	if len(resources.Roles) == 1 {
		role = &resources.Roles[0]
		if !isKargoManaged(role) {
			return nil, nil, apierrors.NewBadRequest(
				fmt.Sprintf(
					"Role %q in namespace %q is not annotated as Kargo-managed",
					role.Name, role.Namespace,
				),
			)
		}
	}
	if len(resources.RoleBindings) > 1 {
		return nil, nil, apierrors.NewBadRequest(
			fmt.Sprintf(
				"multiple RoleBindings associated with ServiceAccount %q in namespace %q",
				resources.ServiceAccount.Name, resources.ServiceAccount.Namespace,
			),
		)
	}
	var rb *rbacv1.RoleBinding
	if len(resources.RoleBindings) == 1 {
		rb = &resources.RoleBindings[0]
		if !isKargoManaged(rb) {
			return nil, nil, apierrors.NewBadRequest(
				fmt.Sprintf(
					"RoleBinding %q in namespace %q is not annotated as Kargo-managed",
					rb.Name, rb.Namespace,
				),
			)
		}
	}
	return role, rb, nil
}

// apiTokensGVR is how API tokens are named when asking whether a user may
// manage them. Kubernetes serves no such resource: the name exists only in
// RBAC rules and in the question asked here.
var apiTokensGVR = kargoapi.GroupVersion.WithResource(rbacapi.ResourceAPITokens)

// apiTokenClient decides whether the requester (bound to ctx) may perform verb
// on the named API token in the namespace and, if so, returns the client with
// which to handle the Secret that holds the token. An empty name addresses the
// namespace's collection of tokens.
//
// The requester needs the verb on API tokens, not on Secrets. An API token is
// a Kubernetes ServiceAccount token, which Kubernetes keeps in a Secret, but
// permission to manage Secrets must not be permission to manage tokens: anyone
// who could create and read a Secret could otherwise issue themselves a token
// for any role in the Project.
//
// SECURITY: the client returned on success is the API server's own. It does
// NOT ask whether the requester may touch the Secret, because the question
// asked here stands in for that one. Callers must therefore use it for nothing
// but the Secret of an API token: a Secret they are creating as one, or an
// existing Secret that isKargoAPIToken has confirmed to be one. No other
// Secret may be created, changed, or deleted with it, and nothing about any
// other Secret may be revealed with it. The one exception cannot be avoided:
// creating a token under a name that another Secret has reveals that the name
// is taken.
//
// When c.client is not the authorizing client there is no requester to ask
// about and nothing to bypass, so c.client itself is returned.
func (c *rolesDatabase) apiTokenClient(
	ctx context.Context,
	verb string,
	namespace string,
	name string,
) (client.Client, error) {
	if c.authorizer == nil {
		return c.client, nil
	}
	if err := c.authorizer.Authorize(
		ctx,
		verb,
		apiTokensGVR,
		"", // No subresource
		client.ObjectKey{Namespace: namespace, Name: name},
	); err != nil {
		return nil, err
	}
	return c.internalClient, nil
}

// errAPITokenNotFound returns the error for a named API token that does not
// exist. A Secret of that name that is not an API token gets the same error,
// so that these endpoints reveal nothing about other Secrets.
func errAPITokenNotFound(name string) error {
	return apierrors.NewNotFound(
		apiTokensGVR.GroupResource(),
		name,
	)
}

// CreateAPIToken implements RolesDatabase.
func (c *rolesDatabase) CreateAPIToken(
	ctx context.Context,
	systemLevel bool,
	project string,
	roleName string,
	tokenName string,
) (*corev1.Secret, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	tokenClient, err := c.apiTokenClient(ctx, "create", namespace, tokenName)
	if err != nil {
		return nil, err
	}
	resources, err := c.GetAsResources(ctx, systemLevel, project, roleName)
	if err != nil {
		return nil, err
	}
	if systemLevel && resources.ServiceAccount.Labels[rbacapi.LabelKeySystemRole] != rbacapi.LabelValueTrue {
		return nil, apierrors.NewBadRequest(
			fmt.Sprintf(
				"ServiceAccount %q in namespace %q is not labeled as a system-level Kargo role",
				roleName, namespace,
			),
		)
	}
	// Whoever holds the token is the role's ServiceAccount, so issuing one must
	// not hand the requester permissions they do not already hold.
	if err = VerifyAPITokenNotEscalating(
		ctx,
		c.authorizer,
		c.internalClient,
		namespace,
		roleName,
	); err != nil {
		return nil, err
	}
	tokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      tokenName,
			Labels: map[string]string{
				rbacapi.LabelKeyAPIToken: rbacapi.LabelValueTrue,
			},
			Annotations: map[string]string{
				"kubernetes.io/service-account.name": roleName,
				rbacapi.AnnotationKeyManaged:         rbacapi.AnnotationValueTrue,
			},
			// Make sure deleting the ServiceAccount cascades to associated tokens.
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1",
				Kind:       "ServiceAccount",
				Name:       roleName,
				UID:        resources.ServiceAccount.UID,
			}},
		},
		Type: corev1.SecretTypeServiceAccountToken,
	}
	// Record who minted the token. Requests made with it are attributed to the
	// role's ServiceAccount, so this is the only link from the credential back
	// to a person.
	if u, ok := user.InfoFromContext(ctx); ok {
		tokenSecret.Annotations[kargoapi.AnnotationKeyCreateActor] = api.FormatEventUserActor(u)
	}
	if err = tokenClient.Create(ctx, tokenSecret); err != nil {
		return nil, fmt.Errorf(
			"error creating token Secret %q for ServiceAccount %q in namespace %q: %w",
			tokenName, roleName, namespace, err,
		)
	}

	// Retrieve Secret -- this is necessary to actually get the token. We wrap
	// this in a retry because token data is created asynchronously and we don't
	// want to prematurely return the Secret without its data.
	tokenSecret, err = c.waitForTokenData(
		ctx,
		tokenClient,
		tokenSecret,
		5, // Up to five attempts
	)
	if err != nil {
		return nil, err
	}

	return tokenSecret, nil
}

// waitForTokenData retrieves a token Secret with retry logic. It retries when:
//
//  1. The Secret exists but token data hasn't been populated yet
//  2. Transient errors occur (timeouts, rate limits, server errors, conflicts)
//
// It does NOT retry on permanent errors like NotFound, BadRequest, Forbidden,
// etc.
//
// created is the token Secret as Kubernetes returned it when it was created.
// Only that Secret is read: should a different Secret have taken its name in
// the meantime, an error is returned and nothing about the other Secret is.
func (c *rolesDatabase) waitForTokenData(
	ctx context.Context,
	tokenClient client.Client,
	created *corev1.Secret,
	maxAttempts int,
) (*corev1.Secret, error) {
	namespace, tokenName := created.Namespace, created.Name
	var tokenSecret *corev1.Secret
	backoff := retry.DefaultBackoff
	backoff.Steps = maxAttempts

	if err := retry.OnError(
		backoff,
		func(innerErr error) bool {
			if innerErr == nil {
				return false // Stop retrying if no error
			}
			// Retry on transient errors
			_, isTokenNotPopulatedErr := innerErr.(*errTokenNotPopulated)
			return isTokenNotPopulatedErr ||
				apierrors.IsServerTimeout(innerErr) ||
				apierrors.IsTimeout(innerErr) ||
				apierrors.IsTooManyRequests(innerErr) ||
				apierrors.IsServiceUnavailable(innerErr) ||
				apierrors.IsInternalError(innerErr) ||
				apierrors.IsConflict(innerErr)
		},
		func() error {
			tokenSecret = &corev1.Secret{}
			if innerErr := tokenClient.Get(
				ctx,
				client.ObjectKey{
					Namespace: namespace,
					Name:      tokenName,
				},
				tokenSecret,
			); innerErr != nil {
				return innerErr
			}
			if tokenSecret.UID != created.UID {
				tokenSecret = nil
				return errAPITokenNotFound(tokenName)
			}
			if _, gotToken := tokenSecret.Data["token"]; !gotToken {
				return &errTokenNotPopulated{}
			}
			return nil
		},
	); err != nil {
		return nil, fmt.Errorf(
			"error while waiting for token Secret %q in namespace %q to be "+
				"populated: %w",
			tokenName, namespace, err,
		)
	}

	return tokenSecret, nil
}

// DeleteAPIToken implements RolesDatabase.
func (c *rolesDatabase) DeleteAPIToken(
	ctx context.Context,
	systemLevel bool,
	project string,
	name string,
) (*corev1.Secret, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	tokenClient, err := c.apiTokenClient(ctx, "delete", namespace, name)
	if err != nil {
		return nil, err
	}
	tokenSecret := &corev1.Secret{}
	if err = tokenClient.Get(
		ctx,
		client.ObjectKey{
			Namespace: namespace,
			Name:      name,
		},
		tokenSecret,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errAPITokenNotFound(name)
		}
		return nil, fmt.Errorf(
			"error getting token Secret %q in namespace %q: %w", name, namespace, err,
		)
	}
	// Any other Secret is none of the requester's business here.
	if !isKargoAPIToken(tokenSecret) {
		return nil, errAPITokenNotFound(name)
	}
	if _, ok := tokenSecret.Annotations["kubernetes.io/service-account.name"]; !ok {
		return nil, apierrors.NewConflict(
			corev1.SchemeGroupVersion.WithResource("secrets").GroupResource(),
			name,
			fmt.Errorf( // nolint: staticcheck
				"Kubernetes Secret %q in namespace %q is missing the service account "+
					"annotation",
				tokenSecret.Name, tokenSecret.Namespace,
			),
		)
	}
	if !isKargoManaged(tokenSecret) {
		return nil, apierrors.NewConflict(
			corev1.SchemeGroupVersion.WithResource("secrets").GroupResource(),
			name,
			fmt.Errorf( // nolint: staticcheck
				"Kubernetes Secret %q in namespace %q is not annotated as Kargo-managed",
				tokenSecret.Name, tokenSecret.Namespace,
			),
		)
	}
	// Delete only the Secret that was just confirmed to be an API token, and
	// not whatever else may have taken its name since.
	if err = tokenClient.Delete(
		ctx,
		tokenSecret,
		client.Preconditions{UID: &tokenSecret.UID},
	); err != nil {
		return nil, fmt.Errorf(
			"error deleting token Secret %q in namespace %q: %w",
			tokenSecret.Name, tokenSecret.Namespace, err,
		)
	}
	return tokenSecret, nil
}

// GetAPIToken implements RolesDatabase.
func (c *rolesDatabase) GetAPIToken(
	ctx context.Context,
	systemLevel bool,
	project string,
	name string,
) (*corev1.Secret, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	tokenClient, err := c.apiTokenClient(ctx, "get", namespace, name)
	if err != nil {
		return nil, err
	}
	tokenSecret := &corev1.Secret{}
	if err = tokenClient.Get(
		ctx,
		client.ObjectKey{
			Namespace: namespace,
			Name:      name,
		},
		tokenSecret,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, errAPITokenNotFound(name)
		}
		return nil, fmt.Errorf(
			"error getting token Secret %q in namespace %q: %w", name, namespace, err,
		)
	}
	// Any other Secret is none of the requester's business here.
	if !isKargoAPIToken(tokenSecret) {
		return nil, errAPITokenNotFound(name)
	}
	redactTokenData(tokenSecret)
	return tokenSecret, nil
}

// ListAPITokens implements RolesDatabase.
func (c *rolesDatabase) ListAPITokens(
	ctx context.Context,
	systemLevel bool,
	project string,
	roleName string,
) ([]corev1.Secret, error) {
	namespace := project
	if systemLevel {
		namespace = c.cfg.KargoNamespace
	}
	tokenClient, err := c.apiTokenClient(
		ctx,
		"list",
		namespace,
		"", // The namespace's collection of tokens
	)
	if err != nil {
		return nil, err
	}
	if roleName != "" {
		if _, err = c.Get(ctx, systemLevel, project, roleName); err != nil {
			return nil, err
		}
	}
	tokenSecretList := &corev1.SecretList{}
	if err = tokenClient.List(
		ctx,
		tokenSecretList,
		client.InNamespace(namespace),
		client.MatchingLabels{rbacapi.LabelKeyAPIToken: rbacapi.LabelValueTrue},
	); err != nil {
		return nil, fmt.Errorf(
			"error listing token Secrets for ServiceAccount %q in namespace %q: %w",
			roleName, namespace, err,
		)
	}
	var tokenSecrets []corev1.Secret
	for _, tokenSecret := range tokenSecretList.Items {
		if isKargoAPIToken(&tokenSecret) &&
			(roleName == "" || tokenSecret.Annotations["kubernetes.io/service-account.name"] == roleName) {
			redactTokenData(&tokenSecret)
			tokenSecrets = append(tokenSecrets, tokenSecret)
		}
	}
	return tokenSecrets, nil
}

func isKargoAPIToken(secret *corev1.Secret) bool {
	return secret.Type == corev1.SecretTypeServiceAccountToken &&
		secret.Labels[rbacapi.LabelKeyAPIToken] == rbacapi.LabelValueTrue
}

func redactTokenData(tokenSecret *corev1.Secret) {
	if _, ok := tokenSecret.Data["token"]; ok {
		tokenSecret.Data["token"] = []byte("*** REDACTED ***")
	}
}

type errTokenNotPopulated struct{}

func (e *errTokenNotPopulated) Error() string {
	return "did not find token data"
}

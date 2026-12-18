package rbac

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rbacapi "github.com/akuity/kargo/api/rbac/v1alpha1"
	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/rbac/defaultroles"
	"github.com/akuity/kargo/pkg/server/kubernetes"
)

var (
	roleGVK               = rbacv1.SchemeGroupVersion.WithKind("Role")
	roleBindingGVK        = rbacv1.SchemeGroupVersion.WithKind("RoleBinding")
	clusterRoleGVK        = rbacv1.SchemeGroupVersion.WithKind("ClusterRole")
	clusterRoleBindingGVK = rbacv1.SchemeGroupVersion.WithKind("ClusterRoleBinding")
	serviceAccountGVK     = corev1.SchemeGroupVersion.WithKind("ServiceAccount")
)

// VerifyResourceNotEscalating guards the generic resource endpoints against
// RBAC privilege escalation. The authorizing client checks only that the
// requester may perform the verb -- e.g. create Roles in the namespace -- not
// that they already hold the permissions the resource would grant; a
// SubjectAccessReview answers the former, never the latter. Kubernetes itself
// enforces the latter at admission, but against the identity performing the
// write -- and these endpoints write with the API server's own privileged
// credentials, so that check passes vacuously. This supplies what neither does:
// it requires the requester (bound to ctx) to already hold every permission the
// created or updated obj would confer.
//
// Only these kinds confer permissions; any other returns nil:
//
//   - Role, ClusterRole: the rules they declare.
//   - RoleBinding, ClusterRoleBinding: the rules of the Role or ClusterRole
//     they reference. For a RoleBinding that references the Role of one of a
//     Project's default roles, also see VerifyDefaultRoleBindingNotEscalating.
//   - ServiceAccount annotated for OIDC claim mapping: the rules of every Role
//     and ClusterRole bound to it, because mapping a claim onto it hands those
//     permissions to every user bearing that claim. See
//     VerifyClaimMappingNotEscalating.
//
// Each permission is verified at the scope where it applies: namespaced kinds
// in obj's namespace, cluster-scoped kinds cluster-wide. (A RoleBinding is
// namespaced even when it references a ClusterRole.)
//
// authz runs the "does the requester already hold this?" checks; a nil authz
// disables verification (tests, non-authorizing local mode). resolver reads the
// Roles and bindings needed to decide and must always be able to read them,
// e.g. the server's internal client rather than one scoped to the requester.
// globalNamespaces matters only for the ServiceAccount case; see
// VerifyClaimMappingNotEscalating.
func VerifyResourceNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	globalNamespaces []string,
	obj *unstructured.Unstructured,
) error {
	if obj == nil || authz == nil {
		return nil
	}
	switch obj.GroupVersionKind() {
	case roleGVK:
		role := &rbacv1.Role{}
		if err := fromUnstructured(obj, role); err != nil {
			return err
		}
		return verifyRulesAsWrittenNotEscalating(ctx, authz, obj.GetNamespace(), role.Rules)
	case clusterRoleGVK:
		clusterRole := &rbacv1.ClusterRole{}
		if err := fromUnstructured(obj, clusterRole); err != nil {
			return err
		}
		return verifyRulesAsWrittenNotEscalating(
			ctx,
			authz,
			"", // Cluster-scoped; no namespace
			clusterRole.Rules,
		)
	case roleBindingGVK:
		rb := &rbacv1.RoleBinding{}
		if err := fromUnstructured(obj, rb); err != nil {
			return err
		}
		// A namespaced RoleBinding confers within its own namespace, even when it
		// references a ClusterRole.
		rules, err := resolveRoleRefRules(ctx, resolver, obj.GetNamespace(), rb.RoleRef)
		if err != nil {
			return err
		}
		if err = verifyRulesAsWrittenNotEscalating(
			ctx,
			authz,
			obj.GetNamespace(),
			rules,
		); err != nil {
			return err
		}
		return VerifyDefaultRoleBindingNotEscalating(
			ctx,
			authz,
			resolver,
			obj.GetNamespace(),
			rb.RoleRef,
		)
	case clusterRoleBindingGVK:
		crb := &rbacv1.ClusterRoleBinding{}
		if err := fromUnstructured(obj, crb); err != nil {
			return err
		}
		// A ClusterRoleBinding may only reference a ClusterRole, and confers it
		// cluster-wide.
		rules, err := resolveRoleRefRules(
			ctx,
			resolver,
			"", // Cluster-scoped; no namespace
			crb.RoleRef,
		)
		if err != nil {
			return err
		}
		return verifyRulesAsWrittenNotEscalating(
			ctx,
			authz,
			"", // Cluster-scoped; no namespace
			rules,
		)
	case serviceAccountGVK:
		// Only ServiceAccounts that map identities via OIDC claim annotations
		// can confer anything; without claims, no identity gains the SA's Roles.
		claims, err := rbacapi.OIDCClaimsFromAnnotationValues(obj.GetAnnotations())
		if err != nil {
			// Malformed claim annotations: fail closed rather than skip the check.
			return fmt.Errorf("error reading ServiceAccount claim annotations: %w", err)
		}
		if len(claims) == 0 {
			return nil
		}
		return VerifyClaimMappingNotEscalating(
			ctx,
			authz,
			resolver,
			globalNamespaces,
			obj.GetNamespace(),
			obj.GetName(),
		)
	default:
		return nil
	}
}

// fromUnstructured decodes the raw obj into a typed target (Role, RoleBinding,
// etc.) so the escalation check can inspect it.
func fromUnstructured(obj *unstructured.Unstructured, target any) error {
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(
		obj.Object, target,
	); err != nil {
		return fmt.Errorf(
			"error decoding %s for escalation check: %w", obj.GetKind(), err,
		)
	}
	return nil
}

// VerifyClaimMappingNotEscalating requires the requester to already hold every
// permission that mapping a user onto the named ServiceAccount, through its OIDC
// claim annotations, confers on that user. It is the check for anything that
// adds a claim to a ServiceAccount, by whatever path.
//
// Two things are verified:
//
//   - What the ServiceAccount holds now: the rules of every Role and
//     ClusterRole bound to it. See verifyServiceAccountBindingsNotEscalating.
//   - If the ServiceAccount belongs to one of a Project's default roles, what
//     the management controller grants that role. The controller restores a
//     default role's Role and RoleBinding whenever they are missing or differ,
//     so what such a ServiceAccount holds now says nothing about what it will
//     hold shortly: a requester could otherwise empty the Role or remove the
//     RoleBinding, map a user onto the ServiceAccount, and wait.
//
// authz runs the "does the requester already hold this?" checks; a nil authz
// disables verification. resolver reads the bindings, Roles, Project and
// namespace needed to decide and must always be able to read them. globalNamespaces are the
// namespaces whose ServiceAccounts are consulted in every namespace.
func VerifyClaimMappingNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	globalNamespaces []string,
	namespace string,
	saName string,
) error {
	return verifyServiceAccountNotEscalating(
		ctx,
		authz,
		resolver,
		// A mapped user acts as the ServiceAccount in its own namespace only,
		// unless that namespace is a global one.
		slices.Contains(globalNamespaces, namespace),
		namespace,
		saName,
	)
}

// VerifyAPITokenNotEscalating requires the requester to already hold every
// permission that a token for the named ServiceAccount confers on whoever
// holds it. It is the check for anything that issues such a token.
//
// It verifies what VerifyClaimMappingNotEscalating does, with one difference.
// A user mapped onto a ServiceAccount acts as it only where Kargo consults
// that ServiceAccount. The holder of a token IS the ServiceAccount, to Kargo
// and to Kubernetes alike, so a RoleBinding that names the ServiceAccount
// counts in whatever namespace it is found.
//
// Permissions bound to the groups Kubernetes puts a ServiceAccount in are NOT
// considered: system:authenticated, system:serviceaccounts, and
// system:serviceaccounts:<namespace>. Those are not the role's permissions.
// Every ServiceAccount in the namespace has them, so a token for any role at
// all carries them. Counting them would also refuse nearly everyone, since a
// user mapped onto a ServiceAccount is asked about without those groups. The
// consequence is accepted: whoever may issue a token for some role in a
// namespace obtains what the cluster's operator has bound to those groups.
//
// authz runs the "does the requester already hold this?" checks; a nil authz
// disables verification. resolver reads the bindings, Roles, Project and
// namespace needed to decide and must always be able to read them.
func VerifyAPITokenNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	namespace string,
	saName string,
) error {
	return verifyServiceAccountNotEscalating(
		ctx,
		authz,
		resolver,
		true, // A token is good in every namespace
		namespace,
		saName,
	)
}

// verifyServiceAccountNotEscalating requires the requester to already hold
// every permission of the named ServiceAccount: what it holds now, and what
// the management controller grants it if it belongs to one of a Project's
// default roles. everyNamespace states whether RoleBindings naming the
// ServiceAccount count in every namespace or only in its own. See
// VerifyClaimMappingNotEscalating and VerifyAPITokenNotEscalating, which
// differ only in that.
func verifyServiceAccountNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	everyNamespace bool,
	namespace string,
	saName string,
) error {
	if authz == nil {
		return nil
	}
	if err := verifyServiceAccountBindingsNotEscalating(
		ctx,
		authz,
		resolver,
		everyNamespace,
		namespace,
		saName,
	); err != nil {
		return err
	}
	// The ServiceAccount of a default role has the role's name.
	isDefault, err := verifyDefaultRoleRulesNotEscalating(
		ctx,
		authz,
		resolver,
		namespace,
		saName,
	)
	if err != nil || !isDefault || saName != defaultroles.AdminRoleName {
		return err
	}
	// The controller also binds a ClusterRole to the admin role's
	// ServiceAccount. Its rules name the Project.
	_, err = verifyRulesNotEscalating(
		ctx,
		authz,
		"", // Cluster-scoped
		defaultroles.ProjectAdminClusterRules(namespace),
	)
	return err
}

// VerifyDefaultRoleBindingNotEscalating requires the requester (bound to ctx)
// to already hold every permission the management controller grants one of a
// Project's default roles, if roleRef, in a RoleBinding in namespace,
// references that role's Role. For any other roleRef it returns nil.
//
// The controller restores a default role's Role whenever it is missing or
// differs, so the rules such a Role holds now say nothing about what its
// subjects will hold shortly: a requester could otherwise empty the Role, bind
// a subject to it, and wait. It is the check for anything that binds a subject
// to a Role, by whatever path, and it verifies only this: the rules the Role
// holds now are for the caller, or Kubernetes, to verify.
//
// authz runs the "does the requester already hold this?" checks; a nil authz
// disables verification. resolver reads the Project and namespace needed to
// decide and must always be able to read them.
func VerifyDefaultRoleBindingNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	namespace string,
	roleRef rbacv1.RoleRef,
) error {
	// The Role of a default role has the role's name. A ClusterRole of the same
	// name is something else.
	if authz == nil || roleRef.Kind != roleGVK.Kind {
		return nil
	}
	_, err := verifyDefaultRoleRulesNotEscalating(
		ctx,
		authz,
		resolver,
		namespace,
		roleRef.Name,
	)
	return err
}

// verifyDefaultRoleRulesNotEscalating requires the requester to already hold
// every permission the management controller writes into the Role of the
// named role, if that is one of a Project's default roles. It returns whether
// it is. For any other role it verifies nothing. Fails closed on any read
// error.
func verifyDefaultRoleRulesNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	namespace string,
	roleName string,
) (bool, error) {
	if !defaultroles.IsDefault(roleName) {
		return false, nil
	}
	if resolver == nil {
		return false, fmt.Errorf(
			"no client available to resolve the Project of role %q",
			roleName,
		)
	}
	// Elsewhere, a role that shares a default role's name is like any other.
	maintained, err := maintainsDefaultRoles(ctx, resolver, namespace)
	if err != nil || !maintained {
		return false, err
	}
	rules, err := defaultroles.Rules(ctx, roleName)
	if err != nil {
		return true, err
	}
	// The controller writes these rules into the Role as they are.
	return true, verifyRulesAsWrittenNotEscalating(ctx, authz, namespace, rules)
}

// maintainsDefaultRoles returns whether the management controller maintains
// default roles in the named namespace, or could come to without anyone
// changing the namespace: it does so in the namespace of every Project, which
// has the Project's name, and a namespace labeled as a Project's is one a new
// Project of its name would take over as it is, with whatever it already
// holds. Fails closed on any read error.
func maintainsDefaultRoles(
	ctx context.Context,
	resolver client.Reader,
	namespace string,
) (bool, error) {
	err := resolver.Get(
		ctx,
		client.ObjectKey{Name: namespace},
		&kargoapi.Project{},
	)
	if err == nil {
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf(
			"error getting Project %q for escalation check: %w",
			namespace, err,
		)
	}
	ns := &corev1.Namespace{}
	if err = resolver.Get(
		ctx,
		client.ObjectKey{Name: namespace},
		ns,
	); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf(
			"error getting namespace %q for escalation check: %w",
			namespace, err,
		)
	}
	return ns.Labels[kargoapi.LabelKeyProject] == kargoapi.LabelValueTrue, nil
}

// ClaimsAdded returns true if updated maps any claim value that existing does
// not. Both map claim names to values. Values are compared without surrounding
// whitespace, which is how they are matched against a user's claims.
func ClaimsAdded(existing, updated map[string][]string) bool {
	for name, values := range updated {
		for _, value := range values {
			if value = strings.TrimSpace(value); value == "" {
				continue
			}
			if !slices.ContainsFunc(existing[name], func(v string) bool {
				return strings.TrimSpace(v) == value
			}) {
				return true
			}
		}
	}
	return false
}

// verifyServiceAccountBindingsNotEscalating requires the requester to already
// hold every permission conferred on whoever acts as this ServiceAccount: the
// identities that claim mapping binds to it, or the holder of a token for it.
//
// Those permissions come from the RoleBindings and ClusterRoleBindings naming
// the ServiceAccount as a subject, found by listing (a binding may have any
// name). Only bindings that grant usable authority matter, which turns on
// where the ServiceAccount is consulted, and the caller states that with
// everyNamespace. So:
//
//   - RoleBindings: listed in the ServiceAccount's own namespace (a binding
//     elsewhere confers nothing that could be used), or in every namespace
//     when everyNamespace is true. Each is verified where it confers -- its
//     own namespace.
//   - ClusterRoleBindings: always listed; verified cluster-wide.
//
// Fails closed on any read error.
func verifyServiceAccountBindingsNotEscalating(
	ctx context.Context,
	authz kubernetes.Authorizer,
	resolver client.Reader,
	everyNamespace bool,
	namespace string,
	saName string,
) error {
	if resolver == nil {
		return fmt.Errorf(
			"no client available to resolve bindings of ServiceAccount %q", saName,
		)
	}

	// Own namespace only, unless told otherwise.
	roleBindings := &rbacv1.RoleBindingList{}
	var listOpts []client.ListOption
	if !everyNamespace {
		listOpts = append(listOpts, client.InNamespace(namespace))
	}
	if err := resolver.List(ctx, roleBindings, listOpts...); err != nil {
		return fmt.Errorf(
			"error listing RoleBindings for escalation check: %w", err,
		)
	}
	for _, rb := range roleBindings.Items {
		if !subjectsReferenceServiceAccount(rb.Subjects, rb.Namespace, namespace, saName) {
			continue
		}
		rules, err := resolveRoleRefRules(ctx, resolver, rb.Namespace, rb.RoleRef)
		if err != nil {
			return err
		}
		if hasWildcardResources(rules) {
			return errBoundToWildcardResources(namespace, saName, rb.RoleRef)
		}
		if err := verifyRulesAsWrittenNotEscalating(ctx, authz, rb.Namespace, rules); err != nil {
			return err
		}
	}

	// ClusterRoleBindings -- conferred cluster-wide.
	clusterRoleBindings := &rbacv1.ClusterRoleBindingList{}
	if err := resolver.List(ctx, clusterRoleBindings); err != nil {
		return fmt.Errorf(
			"error listing ClusterRoleBindings for escalation check: %w", err,
		)
	}
	for _, crb := range clusterRoleBindings.Items {
		// ClusterRoleBinding subjects have no default namespace, so pass "".
		if !subjectsReferenceServiceAccount(crb.Subjects, "", namespace, saName) {
			continue
		}
		rules, err := resolveRoleRefRules(ctx, resolver, "", crb.RoleRef)
		if err != nil {
			return err
		}
		if hasWildcardResources(rules) {
			return errBoundToWildcardResources(namespace, saName, crb.RoleRef)
		}
		if err := verifyRulesAsWrittenNotEscalating(ctx, authz, "", rules); err != nil {
			return err
		}
	}
	return nil
}

// errBoundToWildcardResources returns the error for a ServiceAccount bound to
// a Role or ClusterRole that has a rule for every resource type. It refuses
// what verifyRulesAsWrittenNotEscalating would refuse anyway, and says where
// the rule is: the requester did not write it and has to be able to find it.
func errBoundToWildcardResources(
	namespace string,
	saName string,
	roleRef rbacv1.RoleRef,
) error {
	return apierrors.NewBadRequest(fmt.Sprintf(
		"ServiceAccount %q in namespace %q is bound to %s %q, which has a "+
			"rule for %s; such a rule cannot be compared with the requester's "+
			"own permissions and must name the resource types it applies to "+
			"instead",
		saName, namespace, roleRef.Kind, roleRef.Name, wildcardResourcesDesc,
	))
}

// subjectsReferenceServiceAccount reports whether any subject names the
// ServiceAccount identified by saNamespace and saName, either as a
// ServiceAccount or as a User bearing the ServiceAccount's username. A
// ServiceAccount subject that omits its namespace defaults to
// bindingNamespace: the binding's own namespace for a RoleBinding, or "" for a
// ClusterRoleBinding, whose ServiceAccount subjects must state a namespace
// explicitly.
func subjectsReferenceServiceAccount(
	subjects []rbacv1.Subject,
	bindingNamespace string,
	saNamespace string,
	saName string,
) bool {
	// The username Kubernetes knows the ServiceAccount by
	username := fmt.Sprintf("system:serviceaccount:%s:%s", saNamespace, saName)
	for _, s := range subjects {
		if s.Kind == rbacv1.UserKind && s.Name == username {
			return true
		}
		if s.Kind != rbacv1.ServiceAccountKind || s.Name != saName {
			continue
		}
		ns := s.Namespace
		if ns == "" {
			ns = bindingNamespace
		}
		if ns == saNamespace {
			return true
		}
	}
	return false
}

// resolveRoleRefRules returns the rules of the Role or ClusterRole named by
// roleRef; namespace locates a Role (ClusterRoles are cluster-scoped). It fails
// closed: any read error, including a missing Role, is returned so the check
// cannot be bypassed by pointing at a Role it cannot resolve.
func resolveRoleRefRules(
	ctx context.Context,
	resolver client.Reader,
	namespace string,
	roleRef rbacv1.RoleRef,
) ([]rbacv1.PolicyRule, error) {
	if resolver == nil {
		return nil, fmt.Errorf("no client available to resolve roleRef %q", roleRef.Name)
	}
	switch roleRef.Kind {
	case "Role":
		role := &rbacv1.Role{}
		if err := resolver.Get(
			ctx,
			client.ObjectKey{Namespace: namespace, Name: roleRef.Name},
			role,
		); err != nil {
			return nil, fmt.Errorf(
				"error resolving referenced Role %q in namespace %q for escalation check: %w",
				roleRef.Name, namespace, err,
			)
		}
		return role.Rules, nil
	case "ClusterRole":
		clusterRole := &rbacv1.ClusterRole{}
		if err := resolver.Get(
			ctx,
			client.ObjectKey{Name: roleRef.Name},
			clusterRole,
		); err != nil {
			return nil, fmt.Errorf(
				"error resolving referenced ClusterRole %q for escalation check: %w",
				roleRef.Name, err,
			)
		}
		return clusterRole.Rules, nil
	default:
		return nil, fmt.Errorf(
			"unsupported roleRef kind %q", roleRef.Kind,
		)
	}
}

package acr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"

	"github.com/akuity/kargo/pkg/logging"
)

const (
	// projectResourcePrefix precedes a Kargo Project's name in the name of the
	// Azure managed identity Kargo acts as on that Project's behalf.
	projectResourcePrefix = "kargo-project-"

	// absentIdentityTTL is how long the absence of a Project-specific identity
	// is remembered. Within that time, a Project known to have no identity is
	// not looked up again, so a Project that will never have one costs Azure
	// Resource Manager one request per interval rather than one per token
	// request. It is short so that an identity created for a Project is used
	// soon after, without a restart.
	absentIdentityTTL = 5 * time.Minute
)

// errNoProjectIdentity indicates that no usable Azure identity exists for a
// Project. It signals that the caller should fall back to the controller's own
// identity rather than treat the condition as a failure.
var errNoProjectIdentity = errors.New("no Project-specific Azure identity")

// projectIdentityName returns the name of the Azure managed identity Kargo
// acts as on behalf of the given Project.
func projectIdentityName(project string) string {
	return projectResourcePrefix + project
}

// userAssignedIdentityGetter is the subset of the Azure Resource Manager
// managed identity API that this package uses.
type userAssignedIdentityGetter interface {
	Get(
		ctx context.Context,
		resourceGroupName string,
		resourceName string,
		options *armmsi.UserAssignedIdentitiesClientGetOptions,
	) (armmsi.UserAssignedIdentitiesClientGetResponse, error)
}

// absentIdentities remembers, for a limited time, which Projects were found to
// have no Azure identity of their own. Its zero value is ready to use.
type absentIdentities struct {
	mu        sync.Mutex
	checkedAt map[string]time.Time
	// ttl overrides absentIdentityTTL when set. It exists for tests.
	ttl time.Duration
	// now overrides time.Now when set. It exists for tests.
	now func() time.Time
}

// isAbsent reports whether the given Project was found to have no identity
// within the last TTL.
func (a *absentIdentities) isAbsent(project string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	checkedAt, ok := a.checkedAt[project]
	if !ok {
		return false
	}
	if a.clock().Sub(checkedAt) < a.timeToLive() {
		return true
	}
	delete(a.checkedAt, project)
	return false
}

// markAbsent records that the given Project was found to have no identity.
func (a *absentIdentities) markAbsent(project string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.checkedAt == nil {
		a.checkedAt = map[string]time.Time{}
	}
	a.checkedAt[project] = a.clock()
}

// forget removes any record of the given Project's identity being absent.
func (a *absentIdentities) forget(project string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.checkedAt, project)
}

func (a *absentIdentities) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *absentIdentities) timeToLive() time.Duration {
	if a.ttl > 0 {
		return a.ttl
	}
	return absentIdentityTTL
}

// resolveClientID resolves a Kargo Project to the client ID of the Azure
// managed identity Kargo acts as on that Project's behalf. Azure addresses
// identities by GUID, and a GUID cannot be derived from a Project's name the
// way an AWS role ARN or a GCP service account email can, so a lookup stands in
// for the naming convention those providers rely on.
//
// Resolved client IDs are not retained. A retained one would be correct until
// the identity behind it is deleted and recreated, after which every later
// exchange for that Project would go to an identity that no longer exists,
// silently falling back to the controller's own identity until the process
// restarts. Resolving each time costs one request on a path that already makes
// several and runs only when a token is actually needed.
//
// The absence of an identity, by contrast, is retained for absentIdentityTTL.
// Token failures are not cached, so a Project without an identity of its own
// would otherwise be looked up as often as its callers retry. Retaining
// absence briefly bounds that load while still noticing a newly created
// identity without a restart. Other errors are not retained, as they may be
// transient.
func (p *WorkloadIdentityProvider) resolveClientID(
	ctx context.Context,
	project string,
) (string, error) {
	if p.absent.isAbsent(project) {
		return "", errNoProjectIdentity
	}
	logging.LoggerFromContext(ctx).Debug(
		"looking up Project-specific identity",
		"identity", projectIdentityName(project),
		"resourceGroup", p.resourceGroup,
	)
	res, err := p.identities.Get(
		ctx,
		p.resourceGroup,
		projectIdentityName(project),
		nil,
	)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) &&
			respErr.StatusCode == http.StatusNotFound {
			p.absent.markAbsent(project)
			return "", errNoProjectIdentity
		}
		return "", fmt.Errorf(
			"error getting managed identity %q in resource group %q: %w",
			projectIdentityName(project), p.resourceGroup, err,
		)
	}
	if res.Properties == nil || res.Properties.ClientID == nil {
		p.absent.markAbsent(project)
		return "", errNoProjectIdentity
	}
	p.absent.forget(project)
	return *res.Properties.ClientID, nil
}

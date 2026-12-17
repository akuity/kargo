package utils

// Helpers for tests inspecting Freight through the Kargo API, e.g. across a
// migration of Freight from Kubernetes resources to the database.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/e2e-framework/pkg/envconf"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/hack/test/e2e/framework/envfuncs"
	"github.com/akuity/kargo/pkg/x/client/generated"
)

// FreightSnapshot holds Freight indexed by project and Freight name.
type FreightSnapshot map[string]map[string]kargoapi.Freight

// QueryFreight lists all Freight in the project, indexed by name, failing the
// test on error.
func QueryFreight(ctx context.Context, t *testing.T, project string) map[string]kargoapi.Freight {
	freight, err := TryQueryFreight(ctx, project)
	require.NoError(t, err)
	return freight
}

// TryQueryFreight lists all Freight in the project, indexed by name.
func TryQueryFreight(ctx context.Context, project string) (map[string]kargoapi.Freight, error) {
	kargoClient, ok := ctx.Value(KargoCLIKey).(generated.APIClient)
	if !ok {
		return nil, errors.New("no Kargo API client")
	}
	res, httpRes, err := kargoClient.CoreAPI.QueryFreightsRest(ctx, project).Execute()
	if httpRes != nil {
		_ = httpRes.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	freight := map[string]kargoapi.Freight{}
	if res.Groups == nil {
		return freight, nil
	}
	for _, group := range *res.Groups {
		for _, item := range group.Items {
			f, err := FromModel[kargoapi.Freight](item)
			if err != nil {
				return nil, err
			}
			freight[f.Name] = *f
		}
	}
	return freight, nil
}

// GetFreightObject gets Freight by name or alias as the Kargo API type.
func GetFreightObject(ctx context.Context, project, freight string) (*kargoapi.Freight, error) {
	res, err := GetFreight(ctx, project, freight)
	if err != nil {
		return nil, err
	}
	return FromModel[kargoapi.Freight](res)
}

// ApproveFreight approves Freight for the Stage, failing the test on error.
func ApproveFreight(ctx context.Context, t *testing.T, project, freight, stage string) {
	require.NoError(t, TryApproveFreight(ctx, project, freight, stage))
}

// TryApproveFreight approves Freight for the Stage.
func TryApproveFreight(ctx context.Context, project, freight, stage string) error {
	kargoClient, ok := ctx.Value(KargoCLIKey).(generated.APIClient)
	if !ok {
		return errors.New("no Kargo API client")
	}
	httpRes, err := kargoClient.CoreAPI.ApproveFreight(ctx, project, freight).Stage(stage).Execute()
	if httpRes != nil {
		_ = httpRes.Body.Close()
	}
	return err
}

// CreateGitFreight creates Freight of the Warehouse for a random commit of
// the branch of repoURL through the Kargo API (resources API), as the
// Warehouse would on discovering a commit. Promotions of it work as long as
// they don't use the commit in Git.
func CreateGitFreight(
	ctx context.Context,
	apiClient generated.APIClient,
	project, warehouse, repoURL, branch string,
) (*kargoapi.Freight, error) {
	commitID, err := randomCommitID()
	if err != nil {
		return nil, err
	}
	freight := &kargoapi.Freight{
		TypeMeta: metav1.TypeMeta{
			APIVersion: kargoapi.GroupVersion.String(),
			Kind:       "Freight",
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: project,
			// The webhook sets the name from the contents
			Name: commitID,
		},
		Origin: kargoapi.FreightOrigin{
			Kind: kargoapi.FreightOriginKindWarehouse,
			Name: warehouse,
		},
		Commits: []kargoapi.GitCommit{{
			RepoURL: repoURL,
			ID:      commitID,
			Branch:  branch,
		}},
	}
	manifest, err := json.Marshal(freight)
	if err != nil {
		return nil, fmt.Errorf("error marshaling Freight: %w", err)
	}
	res, httpRes, err := apiClient.ResourcesAPI.CreateResource(ctx).Manifest(string(manifest)).Execute()
	if httpRes != nil {
		_ = httpRes.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if len(res.Results) != 1 {
		return nil, fmt.Errorf("expected one result creating Freight, got %d", len(res.Results))
	}
	if res.Results[0].Error != nil {
		return nil, errors.New(*res.Results[0].Error)
	}
	return FromModel[kargoapi.Freight](res.Results[0].CreatedResourceManifest)
}

func randomCommitID() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("error generating commit ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// WaitForStageFreight polls the Stage until its current Freight matches
// expected (Warehouse name -> Freight name).
func WaitForStageFreight(
	ctx context.Context,
	t *testing.T,
	project, stage string,
	expected map[string]string,
	timeout time.Duration,
) {
	kargoClient, ok := ctx.Value(KargoCLIKey).(generated.APIClient)
	require.True(t, ok, "no Kargo API client")
	require.Eventually(t, func() bool {
		res, httpRes, err := kargoClient.CoreAPI.GetStage(ctx, project, stage).Execute()
		if httpRes != nil {
			_ = httpRes.Body.Close()
		}
		if err != nil {
			t.Logf("error getting stage %q: %v", stage, err)
			return false
		}
		stageObj, err := FromModel[kargoapi.Stage](res)
		require.NoError(t, err)
		current := stageObj.Status.FreightHistory.Current()
		if current == nil {
			return false
		}
		for origin, freight := range expected {
			// FreightCollection is keyed by FreightOrigin.String(): Kind/Name
			key := (&kargoapi.FreightOrigin{
				Kind: kargoapi.FreightOriginKindWarehouse,
				Name: origin,
			}).String()
			if current.Freight[key].Name != freight {
				t.Logf("stage %q current freight: %v", stage, current.Freight)
				return false
			}
		}
		return true
	}, timeout, 5*time.Second, "stage %q did not get freight %v", stage, expected)
}

// NewKargoK8sClient returns a client for Kargo resources stored in
// Kubernetes. It uses its own scheme: adding Kargo types to the global scheme
// makes the fixture decoder return typed objects, breaking the unstructured
// fixture mutators.
func NewKargoK8sClient(cfg *envconf.Config) (client.Client, error) {
	scheme := runtime.NewScheme()
	if err := kargoapi.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("error adding Kargo types to scheme: %w", err)
	}
	c, err := client.New(cfg.Client().RESTConfig(), client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("error creating Kargo client: %w", err)
	}
	return c, nil
}

// ListK8sFreight lists Freight stored as Kubernetes resources in all
// namespaces.
func ListK8sFreight(ctx context.Context, t *testing.T, cfg *envconf.Config) []kargoapi.Freight {
	c, err := NewKargoK8sClient(cfg)
	require.NoError(t, err)
	list := &kargoapi.FreightList{}
	require.NoError(t, c.List(ctx, list))
	return list.Items
}

// NormalizeMigratedFreight drops fields which are expected to change when
// Freight is migrated from Kubernetes to the database, which keeps no labels,
// annotations or Kubernetes bookkeeping and assigns its own UID:
//   - metadata.uid
//   - metadata.labels and metadata.annotations
//   - metadata.resourceVersion, generation, managedFields, finalizers and
//     ownerReferences
//   - metadata.deletionTimestamp: Freight being deleted is not migrated
//
// It also truncates the longest completed soak times to microseconds, the
// precision of the database, and sets a missing discoveredAt to
// metadata.creationTimestamp, as the migration does for Freight created before
// v1.11. It doesn't modify freight.
func NormalizeMigratedFreight(freight kargoapi.Freight) kargoapi.Freight {
	discoveredAt := freight.DiscoveredAt
	if discoveredAt == nil {
		discoveredAt = freight.CreationTimestamp.DeepCopy()
	}
	return kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         freight.Namespace,
			Name:              freight.Name,
			CreationTimestamp: freight.CreationTimestamp,
		},
		Alias:        freight.Alias,
		Origin:       freight.Origin,
		Commits:      freight.Commits,
		Images:       freight.Images,
		Charts:       freight.Charts,
		Artifacts:    freight.Artifacts,
		DiscoveredAt: discoveredAt,
		Status: kargoapi.FreightStatus{
			CurrentlyIn: freight.Status.CurrentlyIn,
			VerifiedIn:  truncateSoak(freight.Status.VerifiedIn),
			ApprovedFor: freight.Status.ApprovedFor,
			Metadata:    freight.Status.Metadata,
		},
	}
}

// truncateSoak returns a copy of verifiedIn with the longest completed soak
// times truncated to microseconds.
func truncateSoak(
	verifiedIn map[string]kargoapi.VerifiedStage,
) map[string]kargoapi.VerifiedStage {
	if verifiedIn == nil {
		return nil
	}
	truncated := make(map[string]kargoapi.VerifiedStage, len(verifiedIn))
	for stage, verified := range verifiedIn {
		if soak := verified.LongestCompletedSoak; soak != nil {
			verified.LongestCompletedSoak = &metav1.Duration{
				Duration: soak.Truncate(time.Microsecond),
			}
		}
		truncated[stage] = verified
	}
	return truncated
}

// DumpFreight returns a DumpFunc writing the Freight of the projects, as
// returned by the Kargo API, into dir/<project>/Freight.api.json. Once
// migrated, Freight is not stored as Kubernetes resources, so it is not part
// of the Kargo dump.
func DumpFreight(projects ...string) DumpFunc {
	return func(ctx context.Context, _ *envconf.Config, dir string) error {
		var errs []error
		for _, project := range projects {
			freight, err := TryQueryFreight(ctx, project)
			if err != nil {
				errs = append(errs, fmt.Errorf("error querying Freight in project %q: %w", project, err))
				continue
			}
			errs = append(errs, writeJSON(filepath.Join(dir, project, "Freight.api.json"), freight))
		}
		return errors.Join(errs...)
	}
}

// DumpJSON writes v as JSON into fileName in the test temp dir, if any, for
// debugging, e.g. a FreightSnapshot.
func DumpJSON(ctx context.Context, t *testing.T, fileName string, v any) {
	tempDir, ok := ctx.Value(envfuncs.TmpDirKey).(string)
	if !ok {
		return
	}
	path := filepath.Join(tempDir, fileName)
	require.NoError(t, writeJSON(path, v))
	t.Logf("%s written to %s", fileName, path)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("error marshaling %s: %w", path, err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("error creating dir of %s: %w", path, err)
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("error writing %s: %w", path, err)
	}
	return nil
}

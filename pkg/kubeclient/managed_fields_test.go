package kubeclient

import (
	"context"
	"encoding/json"
	"fmt"
	goruntime "runtime"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
)

// Every Kargo informer cache strips metadata.managedFields from the objects it
// holds (cache.TransformStripManagedFields). The tests and benchmarks in this
// file cover the two things that rely on: writes made from stripped objects
// leave the API server's managedFields intact, and stripping shrinks what each
// cached object costs.

const (
	testFieldManagerKargo   = "kargo"
	testFieldManagerKubectl = "kubectl-client-side-apply"

	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
)

// testStepsJSON is a typical Git + Argo CD promotion process, shared by the
// Stage's promotion template and the Promotion built from it. JSON is valid
// YAML, so it embeds in the manifests below at any indentation.
const testStepsJSON = `[
  {"uses": "git-clone", "config": {"repoURL": "${{ vars.gitRepo }}", "checkout": [
    {"branch": "main", "path": "./src"},
    {"branch": "stage/test", "create": true, "path": "./out"}
  ]}},
  {"uses": "git-clear", "config": {"path": "./out"}},
  {"uses": "kustomize-set-image", "as": "update-image", "config": {
    "path": "./src/base", "images": [{"image": "public.ecr.aws/nginx/nginx"}]
  }},
  {"uses": "kustomize-build", "config": {"path": "./src/stages/test", "outPath": "./out"}},
  {"uses": "git-commit", "as": "commit", "config": {
    "path": "./out", "message": "${{ outputs['update-image'].commitMessage }}"
  }},
  {"uses": "git-push", "config": {"path": "./out"}},
  {"uses": "argocd-update", "config": {"apps": [{"name": "test", "sources": [
    {"repoURL": "${{ vars.gitRepo }}", "desiredRevision": "${{ outputs.commit.commit }}"}
  ]}]}}
]`

// testFreightReferenceYAML is indented to nest under any of the keys below.
const testFreightReferenceYAML = `
        name: 2f4e8a6c1d3b5f7e9a0c2e4f6a8b0d2f4e6a8c0e
        origin:
          kind: Warehouse
          name: test
        images:
        - repoURL: public.ecr.aws/nginx/nginx
          tag: 1.27.0
          digest: sha256:4f1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f9`

var testStageYAML = `
apiVersion: kargo.akuity.io/v1alpha1
kind: Stage
metadata:
  namespace: test
  name: test
spec:
  requestedFreight:
  - origin:
      kind: Warehouse
      name: test
    sources:
      direct: true
  promotionTemplate:
    spec:
      vars:
      - name: gitRepo
        value: https://github.com/example/repo.git
      steps: ` + testStepsJSON + `
status:
  observedGeneration: 1
  conditions:
  - type: Ready
    status: "True"
    reason: Ready
    message: Stage is ready
    observedGeneration: 1
    lastTransitionTime: "2026-01-01T00:00:00Z"
  - type: Healthy
    status: "True"
    reason: Healthy
    message: Stage is healthy
    observedGeneration: 1
    lastTransitionTime: "2026-01-01T00:00:00Z"
  - type: Verified
    status: "True"
    reason: Verified
    message: Stage is verified
    observedGeneration: 1
    lastTransitionTime: "2026-01-01T00:00:00Z"
  freightSummary: 1/1 Fulfilled
  freightHistory:
  - id: 9c1e3a5b7d9f1a3c5e7a9b1d3f5a7c9e
    items:
      Warehouse/test:` + testFreightReferenceYAML + `
  lastPromotion:
    name: test.01jab2c3d4e5f6g7h8j9k0m1n2.2f4e8a6
    finishedAt: "2026-01-01T00:05:00Z"
    freight:` + testFreightReferenceYAML + `
    status:
      phase: Succeeded
      finishedAt: "2026-01-01T00:05:00Z"
  health:
    status: Healthy
`

var testPromotionYAML = `
apiVersion: kargo.akuity.io/v1alpha1
kind: Promotion
metadata:
  namespace: test
  name: test.01jab2c3d4e5f6g7h8j9k0m1n2.2f4e8a6
spec:
  stage: test
  freight: 2f4e8a6c1d3b5f7e9a0c2e4f6a8b0d2f4e6a8c0e
  vars:
  - name: gitRepo
    value: https://github.com/example/repo.git
  steps: ` + testStepsJSON + `
status:
  phase: Succeeded
  message: All steps completed
  startedAt: "2026-01-01T00:00:00Z"
  finishedAt: "2026-01-01T00:05:00Z"
  currentStep: 7
  freight:` + testFreightReferenceYAML + `
  stepExecutionMetadata:
  - {alias: step-1, status: Succeeded, startedAt: "2026-01-01T00:00:00Z", finishedAt: "2026-01-01T00:01:00Z"}
  - {alias: step-2, status: Succeeded, startedAt: "2026-01-01T00:01:00Z", finishedAt: "2026-01-01T00:01:10Z"}
  - {alias: update-image, status: Succeeded, startedAt: "2026-01-01T00:01:10Z", finishedAt: "2026-01-01T00:01:20Z"}
  - {alias: step-4, status: Succeeded, startedAt: "2026-01-01T00:01:20Z", finishedAt: "2026-01-01T00:02:00Z"}
  - {alias: commit, status: Succeeded, startedAt: "2026-01-01T00:02:00Z", finishedAt: "2026-01-01T00:02:10Z"}
  - {alias: step-6, status: Succeeded, startedAt: "2026-01-01T00:02:10Z", finishedAt: "2026-01-01T00:03:00Z"}
  - {alias: step-7, status: Succeeded, startedAt: "2026-01-01T00:03:00Z", finishedAt: "2026-01-01T00:05:00Z"}
  state:
    update-image:
      commitMessage: "Updated public.ecr.aws/nginx/nginx to 1.27.0"
    commit:
      commit: 0a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d
`

var testFreightYAML = `
apiVersion: kargo.akuity.io/v1alpha1
kind: Freight
metadata:
  namespace: test
  name: 2f4e8a6c1d3b5f7e9a0c2e4f6a8b0d2f4e6a8c0e
alias: wonky-wombat
discoveredAt: "2026-01-01T00:00:00Z"
origin:
  kind: Warehouse
  name: test
images:
- repoURL: public.ecr.aws/nginx/nginx
  tag: 1.27.0
  digest: sha256:4f1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f9
status:
  currentlyIn:
    test:
      since: "2026-01-01T00:05:00Z"
  verifiedIn:
    test:
      verifiedAt: "2026-01-01T00:10:00Z"
`

// managedObjectFixture describes a Kargo object as the API server would hold
// it: created by one field manager, then given a finalizer and a status by
// Kargo.
type managedObjectFixture struct {
	name     string
	creator  string
	manifest string
	newObj   func() client.Object
}

var managedObjectFixtures = []managedObjectFixture{
	{
		// Stages are typically applied by kubectl or Argo CD.
		name:     "Stage",
		creator:  testFieldManagerKubectl,
		manifest: testStageYAML,
		newObj:   func() client.Object { return &kargoapi.Stage{} },
	},
	{
		name:     "Promotion",
		creator:  testFieldManagerKargo,
		manifest: testPromotionYAML,
		newObj:   func() client.Object { return &kargoapi.Promotion{} },
	},
	{
		name:     "Freight",
		creator:  testFieldManagerKargo,
		manifest: testFreightYAML,
		newObj:   func() client.Object { return &kargoapi.Freight{} },
	},
}

// seedManagedObject writes the fixture's object to a fake client that tracks
// managedFields the way the API server does, and returns the client and the
// object as read back, managedFields included. The fake client deduces each
// type's schema, treating every list as atomic, so it records somewhat less
// than a cluster would (e.g. none per Condition).
func seedManagedObject(
	tb testing.TB,
	scheme *runtime.Scheme,
	fixture managedObjectFixture,
) (client.Client, client.Object) {
	tb.Helper()
	ctx := context.Background()
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(fixture.newObj()).
		WithReturnManagedFields().
		Build()

	var manifest map[string]any
	require.NoError(tb, yaml.Unmarshal([]byte(fixture.manifest), &manifest))
	status := manifest["status"]
	delete(manifest, "status")

	obj := fixture.newObj()
	setFromMap(tb, manifest, obj)
	if fixture.creator == testFieldManagerKubectl {
		applied, err := json.Marshal(manifest)
		require.NoError(tb, err)
		obj.SetAnnotations(map[string]string{lastAppliedAnnotation: string(applied)})
	}
	require.NoError(tb, c.Create(ctx, obj, client.FieldOwner(fixture.creator)))

	controllerutil.AddFinalizer(obj, kargoapi.FinalizerName)
	require.NoError(tb, c.Update(ctx, obj, client.FieldOwner(testFieldManagerKargo)))

	withStatus, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	require.NoError(tb, err)
	withStatus["status"] = status
	setFromMap(tb, withStatus, obj)
	require.NoError(
		tb,
		c.Status().Update(ctx, obj, client.FieldOwner(testFieldManagerKargo)),
	)

	live := fixture.newObj()
	require.NoError(tb, c.Get(ctx, client.ObjectKeyFromObject(obj), live))
	return c, live
}

// setFromMap decodes m into obj through JSON, as the API server's codec would.
func setFromMap(tb testing.TB, m map[string]any, obj client.Object) {
	tb.Helper()
	data, err := json.Marshal(m)
	require.NoError(tb, err)
	require.NoError(tb, json.Unmarshal(data, obj))
}

func stripManagedFields(tb testing.TB, obj runtime.Object) {
	tb.Helper()
	_, err := cache.TransformStripManagedFields()(obj)
	require.NoError(tb, err)
}

func managedFieldsByKey(
	entries []metav1.ManagedFieldsEntry,
) map[string]metav1.ManagedFieldsEntry {
	byKey := make(map[string]metav1.ManagedFieldsEntry, len(entries))
	for _, entry := range entries {
		key := fmt.Sprintf("%s/%s/%s", entry.Manager, entry.Operation, entry.Subresource)
		byKey[key] = entry
	}
	return byKey
}

func TestWritesFromStrippedObjectsKeepManagedFields(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))

	const testLabel = "kargo.akuity.io/test"

	requireManagedFieldsKept := func(
		t *testing.T,
		before []metav1.ManagedFieldsEntry,
		after []metav1.ManagedFieldsEntry,
	) {
		afterByKey := managedFieldsByKey(after)
		for key, entry := range managedFieldsByKey(before) {
			require.Contains(t, afterByKey, key)
			if entry.Manager == testFieldManagerKubectl {
				// Kargo's writes touch nothing kubectl owns.
				require.Equal(t, entry.FieldsV1, afterByKey[key].FieldsV1)
			}
		}
	}

	testCases := []struct {
		name   string
		write  func(context.Context, client.Client, *kargoapi.Stage) error
		assert func(t *testing.T, before, after []metav1.ManagedFieldsEntry)
	}{
		{
			// Control: proves the fake client applies the API server's
			// managedFields semantics, so the cases below can detect a loss.
			name: "reset sentinel clears managedFields",
			write: func(ctx context.Context, c client.Client, stage *kargoapi.Stage) error {
				stage.SetManagedFields([]metav1.ManagedFieldsEntry{{}})
				return c.Update(ctx, stage, client.FieldOwner(testFieldManagerKargo))
			},
			assert: func(t *testing.T, _, after []metav1.ManagedFieldsEntry) {
				for _, entry := range after {
					require.NotEqual(t, testFieldManagerKubectl, entry.Manager)
				}
			},
		},
		{
			name: "update",
			write: func(ctx context.Context, c client.Client, stage *kargoapi.Stage) error {
				stage.Labels = map[string]string{testLabel: "update"}
				return c.Update(ctx, stage, client.FieldOwner(testFieldManagerKargo))
			},
			assert: requireManagedFieldsKept,
		},
		{
			name: "merge patch",
			write: func(ctx context.Context, c client.Client, stage *kargoapi.Stage) error {
				base := stage.DeepCopy()
				stage.Labels = map[string]string{testLabel: "patch"}
				return c.Patch(
					ctx,
					stage,
					client.MergeFrom(base),
					client.FieldOwner(testFieldManagerKargo),
				)
			},
			assert: requireManagedFieldsKept,
		},
		{
			name: "status patch",
			write: func(ctx context.Context, c client.Client, stage *kargoapi.Stage) error {
				return PatchStatus(ctx, c, stage, func(status *kargoapi.StageStatus) {
					status.FreightSummary = "0/1 Fulfilled"
				})
			},
			assert: requireManagedFieldsKept,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c, obj := seedManagedObject(t, scheme, managedObjectFixtures[0])
			stage := obj.(*kargoapi.Stage) // nolint: forcetypeassert
			before := stage.GetManagedFields()
			// The fake client folds status writes into the main resource's entry,
			// so this has kubectl's and Kargo's entries rather than three.
			require.Len(t, before, 2)

			stripManagedFields(t, stage)
			require.Nil(t, stage.GetManagedFields())
			require.NoError(t, testCase.write(ctx, c, stage))

			live := &kargoapi.Stage{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(stage), live))
			testCase.assert(t, before, live.GetManagedFields())
		})
	}
}

// BenchmarkCachedObject compares a cached Kargo object with and without
// managedFields. ns/op and B/op cover decoding the object off the wire, as an
// informer does, plus the transform. retained-B/obj is the heap the object
// holds once the transform has run, i.e. what the cache keeps per object.
func BenchmarkCachedObject(b *testing.B) {
	scheme := runtime.NewScheme()
	require.NoError(b, kargoapi.AddToScheme(scheme))
	decoder := serializer.NewCodecFactory(scheme).UniversalDeserializer()

	for _, fixture := range managedObjectFixtures {
		_, obj := seedManagedObject(b, scheme, fixture)
		gvk, err := apiutil.GVKForObject(obj, scheme)
		require.NoError(b, err)
		obj.GetObjectKind().SetGroupVersionKind(gvk)
		raw, err := json.Marshal(obj)
		require.NoError(b, err)

		for _, strip := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/strip=%t", fixture.name, strip), func(b *testing.B) {
				decode := func() runtime.Object {
					decoded, _, err := decoder.Decode(raw, nil, nil)
					require.NoError(b, err)
					if strip {
						stripManagedFields(b, decoded)
					}
					return decoded
				}
				b.ReportAllocs()
				for b.Loop() {
					decode()
				}
				b.ReportMetric(retainedBytesPerObject(decode), "retained-B/obj")
			})
		}
	}
}

// retainedBytesPerObject decodes a batch of objects, keeps them alive as a
// cache would, and returns the average live heap each one holds.
func retainedBytesPerObject(decode func() runtime.Object) float64 {
	const n = 1000
	objs := make([]runtime.Object, n)
	var before, after goruntime.MemStats
	goruntime.GC()
	goruntime.ReadMemStats(&before)
	for i := range objs {
		objs[i] = decode()
	}
	goruntime.GC()
	goruntime.ReadMemStats(&after)
	goruntime.KeepAlive(objs)
	return float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / n
}

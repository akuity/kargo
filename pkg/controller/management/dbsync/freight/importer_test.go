package freight

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kargoapi "github.com/akuity/kargo/api/v1alpha1"
	"github.com/akuity/kargo/pkg/database"
)

const testUID = "6f1c1e1a-9b1f-4f3e-8a43-2b6c3f0e7d11"

var freightGR = kargoapi.GroupVersion.WithResource("freights").GroupResource()

var testCreated = time.Date(2025, 6, 1, 12, 0, 0, 123456789, time.UTC)

func TestSync(t *testing.T) {
	t.Parallel()
	created := testCreated.Truncate(time.Microsecond)
	since := testCreated.Add(time.Hour)
	aliasTaken := &pgconn.PgError{Code: "23505", ConstraintName: aliasConstraint}
	testCases := []struct {
		name    string
		freight func() *kargoapi.Freight
		// errs are returned by successive imports; once they run out,
		// imports succeed.
		errs   []error
		assert func(*testing.T, error, []database.ImportFreightParams, bool)
	}{
		{
			name: "being deleted",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.DeletionTimestamp = &metav1.Time{Time: since}
				f.Finalizers = []string{"example.com/hold"}
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.Empty(t, imports)
				require.True(t, exists)
			},
		},
		{
			name: "incomplete identity",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.UID = ""
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.ErrorContains(t, err, "incomplete identity metadata")
				require.Empty(t, imports)
				require.True(t, exists)
			},
		},
		{
			name: "UID not a UUID",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.UID = "not-a-uuid"
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.ErrorContains(t, err, "error parsing UID")
				require.Empty(t, imports)
				require.True(t, exists)
			},
		},
		{
			name: "imported and deleted",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.Status = kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{
						"dev": {Since: &metav1.Time{Time: since}},
					},
					VerifiedIn: map[string]kargoapi.VerifiedStage{
						"dev": {
							VerifiedAt:           &metav1.Time{Time: since},
							LongestCompletedSoak: &metav1.Duration{Duration: 90 * time.Minute},
						},
						"test": {VerifiedAt: &metav1.Time{Time: since}},
					},
					ApprovedFor: map[string]kargoapi.ApprovedStage{
						"prod": {ApprovedAt: &metav1.Time{Time: since}},
					},
					Metadata: map[string]apiextensionsv1.JSON{"k": {Raw: []byte(`"v"`)}},
				}
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.False(t, exists)
				require.Len(t, imports, 1)
				params := imports[0]
				require.Equal(t, uuid.MustParse(testUID), params.ID)
				require.Equal(t, "demo", params.ProjectName)
				require.Equal(t, "abc123", params.Name)
				require.Equal(t, "happy-cat", *params.Alias)
				require.Equal(t, "Warehouse", params.OriginKind)
				require.Equal(t, "wh", params.OriginName)
				require.JSONEq(t, `{"images":[{"repoURL":"nginx","tag":"1.0"}]}`, params.ArtifactsData)
				require.Equal(t, created, params.CreatedAt)
				require.JSONEq(t, `{"k":"v"}`, string(params.Metadata))
				requireStages(t, params, `[{"stage_name":"dev","since":"2025-06-01T13:00:00.123456789Z"}]`, `[
					{"stage_name":"dev","verified_at":"2025-06-01T13:00:00.123456789Z","longest_soak":"5400000000 microseconds"},
					{"stage_name":"test","verified_at":"2025-06-01T13:00:00.123456789Z","longest_soak":null}
				]`, `[{"stage_name":"prod","approved_at":"2025-06-01T13:00:00.123456789Z"}]`)
			},
		},
		{
			name: "Stage records without times",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.Status = kargoapi.FreightStatus{
					CurrentlyIn: map[string]kargoapi.CurrentStage{"dev": {}},
					VerifiedIn:  map[string]kargoapi.VerifiedStage{"dev": {}},
					ApprovedFor: map[string]kargoapi.ApprovedStage{"prod": {}},
				}
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.False(t, exists)
				require.Len(t, imports, 1)
				requireStages(t, imports[0],
					`[{"stage_name":"dev","since":"2025-06-01T12:00:00.123456Z"}]`,
					`[{"stage_name":"dev","verified_at":"2025-06-01T12:00:00.123456Z","longest_soak":null}]`,
					`[{"stage_name":"prod","approved_at":"2025-06-01T12:00:00.123456Z"}]`,
				)
			},
		},
		{
			name: "alias in the label alone",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.Alias = ""
				f.Labels = map[string]string{kargoapi.LabelKeyAlias: "sad-dog"}
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.False(t, exists)
				require.Equal(t, "sad-dog", *imports[0].Alias)
			},
		},
		{
			name: "no alias",
			freight: func() *kargoapi.Freight {
				f := testFreight()
				f.Alias = ""
				return f
			},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.False(t, exists)
				require.Nil(t, imports[0].Alias)
			},
		},
		{
			name:    "imported before and deleted from the database since",
			freight: testFreight,
			errs:    []error{&pgconn.PgError{Code: "23505", ConstraintName: idConstraint}},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.Len(t, imports, 1)
				require.False(t, exists)
			},
		},
		{
			name:    "alias taken",
			freight: testFreight,
			errs:    []error{aliasTaken},
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.NoError(t, err)
				require.Len(t, imports, 2)
				require.Equal(t, "happy-cat", *imports[0].Alias)
				require.Equal(t, "generated", *imports[1].Alias)
				require.False(t, exists)
			},
		},
		{
			name:    "every alias taken",
			freight: testFreight,
			errs: func() []error {
				errs := make([]error, maxAliasAttempts)
				for i := range errs {
					errs[i] = aliasTaken
				}
				return errs
			}(),
			assert: func(t *testing.T, err error, imports []database.ImportFreightParams, exists bool) {
				require.ErrorAs(t, err, new(*pgconn.PgError))
				require.Len(t, imports, maxAliasAttempts)
				require.True(t, exists)
			},
		},
		{
			name:    "Project not mirrored",
			freight: testFreight,
			errs:    []error{&pgconn.PgError{Code: "23503", ConstraintName: projectConstraint}},
			assert: func(t *testing.T, err error, _ []database.ImportFreightParams, exists bool) {
				require.ErrorIs(t, err, database.ErrNotMirrored)
				require.ErrorContains(t, err, `Project "demo"`)
				require.True(t, exists)
			},
		},
		{
			name:    "database error",
			freight: testFreight,
			errs:    []error{errors.New("boom")},
			assert: func(t *testing.T, err error, _ []database.ImportFreightParams, exists bool) {
				require.ErrorContains(t, err, "boom")
				require.True(t, exists)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			freight := testCase.freight()
			c := newClient(t, freight.DeepCopy())
			store := &fakeStore{errs: testCase.errs}
			err := NewImporter(c, store, fakeNamer{}).Sync(t.Context(), freight)
			testCase.assert(t, err, store.imports, exists(t, c, freight))
		})
	}
}

func TestSyncDeletes(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		// deleteErr is what Kubernetes answers the deletion with.
		deleteErr error
		assert    func(*testing.T, error)
	}{
		{
			name:      "already gone",
			deleteErr: apierrors.NewNotFound(freightGR, "abc123"),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			// The UID precondition fails: the replacement is left for its
			// own import.
			name: "replaced by another of the same name",
			deleteErr: apierrors.NewConflict(
				freightGR,
				"abc123",
				errors.New("precondition failed: UID mismatch"),
			),
			assert: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name:      "refused",
			deleteErr: apierrors.NewForbidden(freightGR, "abc123", errors.New("no")),
			assert: func(t *testing.T, err error) {
				require.True(t, apierrors.IsForbidden(err), err)
				require.ErrorContains(t, err, "error deleting imported Freight resource")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			scheme := runtime.NewScheme()
			require.NoError(t, kargoapi.AddToScheme(scheme))
			c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(
					_ context.Context,
					_ client.WithWatch,
					obj client.Object,
					opts ...client.DeleteOption,
				) error {
					deleteOpts := &client.DeleteOptions{}
					deleteOpts.ApplyOptions(opts)
					require.NotNil(t, deleteOpts.Preconditions)
					require.Equal(t, types.UID(testUID), *deleteOpts.Preconditions.UID)
					require.Equal(t, "abc123", obj.GetName())
					return testCase.deleteErr
				},
			}).Build()
			err := NewImporter(c, &fakeStore{}, fakeNamer{}).Sync(t.Context(), testFreight())
			testCase.assert(t, err)
		})
	}
}

func TestSyncRejectsOtherKinds(t *testing.T) {
	t.Parallel()
	err := NewImporter(newClient(t), &fakeStore{}, fakeNamer{}).Sync(t.Context(), &kargoapi.Stage{})
	require.ErrorContains(t, err, "expected a Freight")
}

func TestDiff(t *testing.T) {
	t.Parallel()
	other := testFreight()
	other.Namespace = "other"
	c := newClient(t, testFreight(), other)
	reqs, err := NewImporter(c, &fakeStore{}, fakeNamer{}).Diff(t.Context())
	require.NoError(t, err)
	require.ElementsMatch(t, []reconcile.Request{
		{NamespacedName: client.ObjectKey{Namespace: "demo", Name: "abc123"}},
		{NamespacedName: client.ObjectKey{Namespace: "other", Name: "abc123"}},
	}, reqs)
}

func TestDelete(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	err := NewImporter(newClient(t), store, fakeNamer{}).Delete(
		t.Context(),
		client.ObjectKey{Namespace: "demo", Name: "abc123"},
	)
	require.NoError(t, err)
	require.Empty(t, store.imports)
}

func testFreight() *kargoapi.Freight {
	return &kargoapi.Freight{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         "demo",
			Name:              "abc123",
			UID:               testUID,
			CreationTimestamp: metav1.Time{Time: testCreated},
		},
		Alias:  "happy-cat",
		Origin: kargoapi.FreightOrigin{Kind: kargoapi.FreightOriginKindWarehouse, Name: "wh"},
		Images: []kargoapi.Image{{RepoURL: "nginx", Tag: "1.0"}},
	}
}

func newClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, kargoapi.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func exists(t *testing.T, c client.Client, freight *kargoapi.Freight) bool {
	t.Helper()
	err := c.Get(t.Context(), client.ObjectKeyFromObject(freight), &kargoapi.Freight{})
	if apierrors.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

func requireStages(t *testing.T, params database.ImportFreightParams, current, verified, approved string) {
	t.Helper()
	require.JSONEq(t, current, string(params.CurrentStages))
	require.JSONEq(t, verified, string(params.VerifiedStages))
	require.JSONEq(t, approved, string(params.ApprovedStages))
}

type fakeStore struct {
	errs    []error
	imports []database.ImportFreightParams
}

func (s *fakeStore) ImportFreight(
	_ context.Context,
	params database.ImportFreightParams,
) (uuid.UUID, error) {
	s.imports = append(s.imports, params)
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		return uuid.Nil, err
	}
	return params.ID, nil
}

type fakeNamer struct{}

func (fakeNamer) Name() string { return "generated" }

//go:build integration && db

package database

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database/databasetest"
)

func TestImportFreightIntegration(t *testing.T) {
	t.Parallel()
	discovered := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	newFreight := func(project, name string) CreateFreightParams {
		return CreateFreightParams{
			ProjectName:   project,
			Name:          name,
			OriginKind:    "Warehouse",
			OriginName:    "wh",
			ArtifactsData: `{"images":[{"repoURL":"nginx","tag":"1.0"}]}`,
			DiscoveredAt:  discovered,
			Metadata:      []byte(`{}`),
		}
	}
	alias := func(a string) *string { return &a }
	testCases := []struct {
		name string
		run  func(*testing.T, *Queries)
	}{
		{
			name: "an imported piece of Freight keeps its id, creation time, alias and Stage records",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				params := importParams("demo", "abc")
				id, err := queries.ImportFreight(ctx, params)
				require.NoError(t, err)
				require.Equal(t, params.ID, id)
				got, err := queries.GetFreight(ctx, GetFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				require.Equal(t, params.ID, got.ID)
				require.Equal(t, "happy-cat", *got.Alias)
				require.True(t, got.CreatedAt.Equal(params.CreatedAt))
				require.True(t, got.DiscoveredAt.Equal(params.DiscoveredAt))
				require.JSONEq(t, `{"k":"cr"}`, string(got.Metadata))
				current, err := queries.ListFreightCurrentStages(ctx, []uuid.UUID{id})
				require.NoError(t, err)
				require.Len(t, current, 1)
				require.Equal(t, "dev", current[0].StageName)
				require.True(t, current[0].Since.Equal(importedAt))
				verified, err := queries.ListFreightVerifiedStages(ctx, []uuid.UUID{id})
				require.NoError(t, err)
				require.Len(t, verified, 2)
				require.Equal(t, "dev", verified[0].StageName)
				require.Equal(t, 90*time.Minute, *verified[0].LongestSoak)
				require.Equal(t, "test", verified[1].StageName)
				require.Nil(t, verified[1].LongestSoak)
				approved, err := queries.ListFreightApprovedStages(ctx, []uuid.UUID{id})
				require.NoError(t, err)
				require.Len(t, approved, 1)
				require.Equal(t, "prod", approved[0].StageName)
				require.True(t, approved[0].ApprovedAt.Equal(importedAt))
			},
		},
		{
			name: "importing over a live row of the same name merges into it",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				existing := newFreight("demo", "abc")
				existing.Alias = alias("sad-dog")
				existing.Metadata = []byte(`{"k":"db"}`)
				created, err := queries.CreateFreight(ctx, existing)
				require.NoError(t, err)
				entered := discovered.Add(time.Hour)
				_, err = queries.AddFreightCurrentStage(ctx, AddFreightCurrentStageParams{
					ProjectName: "demo", Name: "abc", StageName: "dev", Since: entered,
				})
				require.NoError(t, err)
				params := importParams("demo", "abc")
				params.DiscoveredAt = discovered.Add(-time.Hour)
				params.Metadata = []byte(`{"k":"cr","other":"cr"}`)
				id, err := queries.ImportFreight(ctx, params)
				require.NoError(t, err)
				require.Equal(t, created.ID, id)
				got, err := queries.GetFreight(ctx, GetFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				require.Equal(t, "sad-dog", *got.Alias)
				require.True(t, got.DiscoveredAt.Equal(params.DiscoveredAt))
				require.JSONEq(t, `{"k":"db","other":"cr"}`, string(got.Metadata))
				require.True(t, got.UpdatedAt.After(created.UpdatedAt))
				current, err := queries.ListFreightCurrentStages(ctx, []uuid.UUID{id})
				require.NoError(t, err)
				require.Len(t, current, 1)
				require.True(t, current[0].Since.Equal(entered))
				verified, err := queries.ListFreightVerifiedStages(ctx, []uuid.UUID{id})
				require.NoError(t, err)
				require.Len(t, verified, 2)
			},
		},
		{
			name: "re-importing a piece of Freight deleted since violates the primary key",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				params := importParams("demo", "abc")
				_, err := queries.ImportFreight(ctx, params)
				require.NoError(t, err)
				_, err = queries.DeleteFreight(ctx, DeleteFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				_, err = queries.ImportFreight(ctx, params)
				requireConstraint(t, err, "23505", "freight_pkey")
			},
		},
		{
			name: "an imported alias taken in the Project is refused",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				existing := newFreight("demo", "def")
				existing.Alias = alias("happy-cat")
				_, err := queries.CreateFreight(ctx, existing)
				require.NoError(t, err)
				_, err = queries.ImportFreight(ctx, importParams("demo", "abc"))
				requireConstraint(t, err, "23505", "freight_alias_idx")
				// Nothing of it was written.
				_, err = queries.GetFreight(ctx, GetFreightParams{ProjectName: "demo", Name: "abc"})
				require.ErrorIs(t, err, pgx.ErrNoRows)
				_, err = queries.ImportFreight(ctx, importParams("other", "abc"))
				require.NoError(t, err)
			},
		},
		{
			name: "importing into a Project with no row is refused",
			run: func(t *testing.T, queries *Queries) {
				_, err := queries.ImportFreight(context.Background(), importParams("missing", "abc"))
				requireConstraint(t, err, "23503", "freight_project_name_fkey")
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			pool, _ := databasetest.IsolatedDatabase(t)
			queries := New(pool)
			for _, project := range []string{"demo", "other"} {
				require.NoError(t, queries.UpsertProject(context.Background(), UpsertProjectParams{
					ID:        project,
					Name:      project,
					CreatedAt: discovered,
				}))
			}
			testCase.run(t, queries)
		})
	}
}

// importedAt is when the Stage records of importParams's Freight were made.
var importedAt = time.Date(2021, 1, 2, 3, 4, 5, 0, time.UTC)

// importParams returns the import of a piece of Freight with the alias
// happy-cat that is in dev, verified in dev and test, and approved for prod.
func importParams(project, name string) ImportFreightParams {
	return ImportFreightParams{
		ID:            uuid.New(),
		ProjectName:   project,
		Name:          name,
		Alias:         new("happy-cat"),
		OriginKind:    "Warehouse",
		OriginName:    "wh",
		ArtifactsData: `{"images":[{"repoURL":"nginx","tag":"1.0"}]}`,
		DiscoveredAt:  importedAt.Add(-time.Hour),
		CreatedAt:     importedAt.Add(-time.Hour),
		Metadata:      []byte(`{"k":"cr"}`),
		CurrentStages: []byte(`[{"stage_name":"dev","since":"2021-01-02T03:04:05Z"}]`),
		VerifiedStages: []byte(`[
			{"stage_name":"dev","verified_at":"2021-01-02T03:04:05Z","longest_soak":"5400000000 microseconds"},
			{"stage_name":"test","verified_at":"2021-01-02T03:04:05Z","longest_soak":null}
		]`),
		ApprovedStages: []byte(`[{"stage_name":"prod","approved_at":"2021-01-02T03:04:05Z"}]`),
	}
}

func requireConstraint(t *testing.T, err error, code, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, code, pgErr.Code)
	require.Equal(t, constraint, pgErr.ConstraintName)
}

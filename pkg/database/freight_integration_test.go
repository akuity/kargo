//go:build integration && db

package database

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database/databasetest"
)

func TestFreightIntegration(t *testing.T) {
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
			name: "a created piece of Freight is read back by name and alias",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				params := newFreight("demo", "abc")
				params.Alias = alias("happy-cat")
				params.Metadata = []byte(`{"k":"v"}`)
				created, err := queries.CreateFreight(ctx, params)
				require.NoError(t, err)
				require.NotEqual(t, uuid.Nil, created.ID)
				require.Equal(t, "happy-cat", *created.Alias)
				// The rendering is kept exactly as written.
				require.Equal(t, params.ArtifactsData, created.ArtifactsData)
				require.JSONEq(t, `{"k":"v"}`, string(created.Metadata))
				require.True(t, created.DiscoveredAt.Equal(discovered))
				got, err := queries.GetFreight(ctx, GetFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				require.Equal(t, created.ID, got.ID)
				got, err = queries.GetFreightByAlias(ctx, GetFreightByAliasParams{
					ProjectName: "demo",
					Alias:       alias("happy-cat"),
				})
				require.NoError(t, err)
				require.Equal(t, created.ID, got.ID)
				_, err = queries.GetFreight(ctx, GetFreightParams{ProjectName: "other", Name: "abc"})
				require.ErrorIs(t, err, pgx.ErrNoRows)
			},
		},
		{
			name: "names are unique within a Project, aliases across all Projects",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				first := newFreight("demo", "abc")
				first.Alias = alias("happy-cat")
				_, err := queries.CreateFreight(ctx, first)
				require.NoError(t, err)
				_, err = queries.CreateFreight(ctx, newFreight("demo", "abc"))
				databasetest.RequirePGError(t, err, "23505")
				sameAlias := newFreight("demo", "def")
				sameAlias.Alias = alias("happy-cat")
				_, err = queries.CreateFreight(ctx, sameAlias)
				databasetest.RequirePGError(t, err, "23505")
				other := newFreight("other", "abc")
				other.Alias = alias("happy-cat")
				_, err = queries.CreateFreight(ctx, other)
				databasetest.RequirePGError(t, err, "23505")
				other.Alias = alias("sad-dog")
				_, err = queries.CreateFreight(ctx, other)
				require.NoError(t, err)
				// Any number of pieces of Freight may have no alias.
				_, err = queries.CreateFreight(ctx, newFreight("demo", "ghi"))
				require.NoError(t, err)
				_, err = queries.CreateFreight(ctx, newFreight("demo", "jkl"))
				require.NoError(t, err)
			},
		},
		{
			name: "a clash on both name and alias is reported as a clash on the name",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				params := newFreight("demo", "abc")
				params.Alias = alias("happy-cat")
				_, err := queries.CreateFreight(ctx, params)
				require.NoError(t, err)
				_, err = queries.CreateFreight(ctx, params)
				var pgErr *pgconn.PgError
				require.True(t, errors.As(err, &pgErr), err)
				require.Equal(t, "freight_project_name_name_key", pgErr.ConstraintName)
			},
		},
		{
			name: "a piece of Freight belongs to a Project that exists",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				_, err := queries.CreateFreight(ctx, newFreight("missing", "abc"))
				databasetest.RequirePGError(t, err, "23503")
				_, err = queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				project, err := queries.GetProject(ctx, "demo")
				require.NoError(t, err)
				require.Equal(t, "demo", project.Name)
				_, err = queries.GetProject(ctx, "missing")
				require.ErrorIs(t, err, pgx.ErrNoRows)
				// Deleting the Project deletes its Freight.
				require.NoError(t, queries.DeleteProjectByName(ctx, "demo"))
				_, err = queries.GetFreight(ctx, GetFreightParams{ProjectName: "demo", Name: "abc"})
				require.ErrorIs(t, err, pgx.ErrNoRows)
			},
		},
		{
			name: "malformed values are refused",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				for _, mutate := range []func(*CreateFreightParams){
					func(p *CreateFreightParams) { p.Alias = alias("") },
					func(p *CreateFreightParams) { p.OriginKind = "" },
					func(p *CreateFreightParams) { p.OriginName = "" },
				} {
					params := newFreight("demo", "abc")
					mutate(&params)
					_, err := queries.CreateFreight(ctx, params)
					databasetest.RequirePGError(t, err, "23514")
				}
			},
		},
		{
			name: "lists are scoped to the Project and the origin",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				older := newFreight("demo", "b")
				newer := newFreight("demo", "a")
				newer.DiscoveredAt = discovered.Add(time.Hour)
				otherOrigin := newFreight("demo", "c")
				otherOrigin.OriginName = "other-wh"
				for _, params := range []CreateFreightParams{
					older,
					newer,
					otherOrigin,
					newFreight("other", "a"),
				} {
					_, err := queries.CreateFreight(ctx, params)
					require.NoError(t, err)
				}
				project, err := queries.ListProjectFreight(ctx, "demo")
				require.NoError(t, err)
				require.Equal(t, []string{"a", "b", "c"}, freightNames(project))
				origin, err := queries.ListOriginFreight(ctx, ListOriginFreightParams{
					ProjectName: "demo",
					OriginKind:  "Warehouse",
					OriginName:  "wh",
				})
				require.NoError(t, err)
				require.Equal(t, []string{"a", "b"}, freightNames(origin))
				named, err := queries.ListFreightByName(ctx, ListFreightByNameParams{
					ProjectName: "demo",
					Names:       []string{"c", "a", "missing"},
				})
				require.NoError(t, err)
				require.Equal(t, []string{"a", "c"}, freightNames(named))
			},
		},
		{
			name: "updates advance the version and honor preconditions",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				created, err := queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				updated, err := queries.UpdateFreightAlias(ctx, UpdateFreightAliasParams{
					ProjectName: "demo",
					Name:        "abc",
					Alias:       alias("happy-cat"),
					UpdatedAt:   &created.UpdatedAt,
				})
				require.NoError(t, err)
				require.Equal(t, "happy-cat", *updated.Alias)
				require.True(t, updated.UpdatedAt.After(created.UpdatedAt))
				// A stale version or another row's id leaves the row alone.
				_, err = queries.UpdateFreightAlias(ctx, UpdateFreightAliasParams{
					ProjectName: "demo",
					Name:        "abc",
					UpdatedAt:   &created.UpdatedAt,
				})
				require.ErrorIs(t, err, pgx.ErrNoRows)
				otherID := uuid.New()
				_, err = queries.UpdateFreightAlias(ctx, UpdateFreightAliasParams{
					ProjectName: "demo",
					Name:        "abc",
					ID:          &otherID,
				})
				require.ErrorIs(t, err, pgx.ErrNoRows)
				// A NULL alias removes it.
				cleared, err := queries.UpdateFreightAlias(ctx, UpdateFreightAliasParams{
					ProjectName: "demo",
					Name:        "abc",
					ID:          &created.ID,
					UpdatedAt:   &updated.UpdatedAt,
				})
				require.NoError(t, err)
				require.Nil(t, cleared.Alias)
				require.True(t, cleared.UpdatedAt.After(updated.UpdatedAt))
			},
		},
		{
			name: "status metadata is merged by key",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				_, err := queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				_, err = queries.MergeFreightMetadata(ctx, MergeFreightMetadataParams{
					ProjectName: "demo",
					Name:        "abc",
					Metadata:    []byte(`{"a":1,"b":{"x":true}}`),
				})
				require.NoError(t, err)
				merged, err := queries.MergeFreightMetadata(ctx, MergeFreightMetadataParams{
					ProjectName: "demo",
					Name:        "abc",
					Metadata:    []byte(`{"b":"y","c":null}`),
				})
				require.NoError(t, err)
				require.JSONEq(t, `{"a":1,"b":"y","c":null}`, string(merged.Metadata))
				_, err = queries.MergeFreightMetadata(ctx, MergeFreightMetadataParams{
					ProjectName: "demo",
					Name:        "abc",
					Metadata:    []byte(`[]`),
				})
				databasetest.RequirePGError(t, err, "23514")
			},
		},
		{
			name: "Stage records are kept per Stage and found by Stage",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				abc, err := queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				def, err := queries.CreateFreight(ctx, newFreight("demo", "def"))
				require.NoError(t, err)
				// The same Stage name in another Project is another Stage.
				_, err = queries.CreateFreight(ctx, newFreight("other", "abc"))
				require.NoError(t, err)
				since := discovered.Add(time.Minute)
				for _, project := range []string{"demo", "other"} {
					n, addErr := queries.AddFreightCurrentStage(ctx, AddFreightCurrentStageParams{
						ProjectName: project,
						Name:        "abc",
						StageName:   "dev",
						Since:       since,
					})
					require.NoError(t, addErr)
					require.EqualValues(t, 1, n)
				}
				// A second record of the same Stage keeps the first.
				n, err := queries.AddFreightCurrentStage(ctx, AddFreightCurrentStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "dev",
					Since:       since.Add(time.Hour),
				})
				require.NoError(t, err)
				require.Zero(t, n)
				// Freight that does not exist is not written to.
				n, err = queries.AddFreightApprovedStage(ctx, AddFreightApprovedStageParams{
					ProjectName: "demo",
					Name:        "missing",
					StageName:   "dev",
					ApprovedAt:  since,
				})
				require.NoError(t, err)
				require.Zero(t, n)
				n, err = queries.AddFreightVerifiedStage(ctx, AddFreightVerifiedStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "dev",
					VerifiedAt:  since,
				})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				n, err = queries.AddFreightApprovedStage(ctx, AddFreightApprovedStageParams{
					ProjectName: "demo",
					Name:        "def",
					StageName:   "prod",
					ApprovedAt:  since,
				})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)

				current, err := queries.ListFreightCurrentlyInStage(ctx, ListFreightCurrentlyInStageParams{
					ProjectName: "demo",
					StageName:   "dev",
				})
				require.NoError(t, err)
				require.Equal(t, []string{"abc"}, freightNames(current))
				verified, err := queries.ListFreightVerifiedInStage(ctx, ListFreightVerifiedInStageParams{
					ProjectName: "demo",
					StageName:   "dev",
				})
				require.NoError(t, err)
				require.Equal(t, []string{"abc"}, freightNames(verified))
				approved, err := queries.ListFreightApprovedForStage(ctx, ListFreightApprovedForStageParams{
					ProjectName: "demo",
					StageName:   "prod",
				})
				require.NoError(t, err)
				require.Equal(t, []string{"def"}, freightNames(approved))

				ids := []uuid.UUID{abc.ID, def.ID}
				currentRows, err := queries.ListFreightCurrentStages(ctx, ids)
				require.NoError(t, err)
				require.Len(t, currentRows, 1)
				require.Equal(t, abc.ID, currentRows[0].FreightID)
				require.True(t, currentRows[0].Since.Equal(since))
				approvedRows, err := queries.ListFreightApprovedStages(ctx, ids)
				require.NoError(t, err)
				require.Len(t, approvedRows, 1)
				require.Equal(t, def.ID, approvedRows[0].FreightID)

				// The longest soak only ever grows.
				for _, soak := range []time.Duration{time.Hour, time.Minute} {
					n, err = queries.UpdateFreightVerifiedStageLongestSoak(
						ctx,
						UpdateFreightVerifiedStageLongestSoakParams{
							ProjectName: "demo",
							Name:        "abc",
							StageName:   "dev",
							LongestSoak: soak,
						},
					)
					require.NoError(t, err)
					require.EqualValues(t, 1, n)
				}
				verifiedRows, err := queries.ListFreightVerifiedStages(ctx, ids)
				require.NoError(t, err)
				require.Len(t, verifiedRows, 1)
				require.NotNil(t, verifiedRows[0].LongestSoak)
				require.Equal(t, time.Hour, *verifiedRows[0].LongestSoak)

				n, err = queries.RemoveFreightCurrentStage(ctx, RemoveFreightCurrentStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "dev",
				})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				current, err = queries.ListFreightCurrentlyInStage(ctx, ListFreightCurrentlyInStageParams{
					ProjectName: "demo",
					StageName:   "dev",
				})
				require.NoError(t, err)
				require.Empty(t, current)
				// The other Project's record is untouched.
				current, err = queries.ListFreightCurrentlyInStage(ctx, ListFreightCurrentlyInStageParams{
					ProjectName: "other",
					StageName:   "dev",
				})
				require.NoError(t, err)
				require.Equal(t, []string{"abc"}, freightNames(current))
			},
		},
		{
			name: "deleting a piece of Freight removes its Stage records",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				created, err := queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				_, err = queries.AddFreightCurrentStage(ctx, AddFreightCurrentStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "dev",
					Since:       discovered,
				})
				require.NoError(t, err)
				_, err = queries.AddFreightVerifiedStage(ctx, AddFreightVerifiedStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "dev",
					VerifiedAt:  discovered,
				})
				require.NoError(t, err)
				_, err = queries.AddFreightApprovedStage(ctx, AddFreightApprovedStageParams{
					ProjectName: "demo",
					Name:        "abc",
					StageName:   "prod",
					ApprovedAt:  discovered,
				})
				require.NoError(t, err)
				n, err := queries.DeleteFreight(ctx, DeleteFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				ids := []uuid.UUID{created.ID}
				currentRows, err := queries.ListFreightCurrentStages(ctx, ids)
				require.NoError(t, err)
				require.Empty(t, currentRows)
				verifiedRows, err := queries.ListFreightVerifiedStages(ctx, ids)
				require.NoError(t, err)
				require.Empty(t, verifiedRows)
				approvedRows, err := queries.ListFreightApprovedStages(ctx, ids)
				require.NoError(t, err)
				require.Empty(t, approvedRows)
				n, err = queries.DeleteFreight(ctx, DeleteFreightParams{ProjectName: "demo", Name: "abc"})
				require.NoError(t, err)
				require.Zero(t, n)
			},
		},
		{
			name: "a Stage record must name its Freight's Project",
			run: func(t *testing.T, queries *Queries) {
				ctx := context.Background()
				created, err := queries.CreateFreight(ctx, newFreight("demo", "abc"))
				require.NoError(t, err)
				_, err = queries.db.Exec(
					ctx,
					`INSERT INTO freight_current_stages (freight_id, project_name, stage_name, since)
					VALUES ($1, 'other', 'dev', now())`,
					created.ID,
				)
				databasetest.RequirePGError(t, err, "23503")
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

func freightNames(rows []FreightRow) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names
}

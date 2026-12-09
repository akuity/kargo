//go:build integration && db

package verificationrolloutstore

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database"
	"github.com/akuity/kargo/pkg/database/databasetest"
	"github.com/akuity/kargo/pkg/database/targetstore"
	"github.com/akuity/kargo/pkg/event/fake"
	"github.com/akuity/kargo/pkg/reconciler/nats"
)

// forProject returns the events published about the Project's
// VerificationRollouts, in the order they were published.
func forProject(t *testing.T, sender *fake.Sender, project string) []published {
	t.Helper()
	var events []published
	for _, e := range decodePublished(t, sender) {
		if e.event.Key.Project == project {
			events = append(events, e)
		}
	}
	return events
}

// inUTC returns the row with its times in UTC. A row read from Postgres has
// its times in time.Local, but one decoded from an event's JSON has them in
// UTC, so rows are compared in UTC to compare their instants, not their
// locations.
func inUTC(row database.VerificationRolloutRow) database.VerificationRolloutRow {
	row.CreatedAt = row.CreatedAt.UTC()
	row.UpdatedAt = row.UpdatedAt.UTC()
	for _, at := range []**time.Time{
		&row.StatusStartedAt, &row.StatusFinishedAt, &row.AbortRequestedAt,
	} {
		if *at != nil {
			utc := (*at).UTC()
			*at = &utc
		}
	}
	return row
}

func rolloutNames(rows []database.VerificationRolloutRow) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names
}

func targetNames(rows []database.VerificationRolloutTargetRow) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.TargetName
	}
	return names
}

func TestStoreIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	queries := database.New(pool)
	events := newRecordingSender()
	store := New(queries, nats.NewPublisherWithSender(events))
	targets := targetstore.New(queries)
	ctx := context.Background()

	// seedTargets creates Targets in the Project and returns their ids by
	// name.
	seedTargets := func(t *testing.T, project string, names ...string) map[string]uuid.UUID {
		t.Helper()
		ids := map[string]uuid.UUID{}
		for _, name := range names {
			target, err := targets.Create(ctx, project, database.TargetRow{
				Name:          name,
				TargetSetName: "fleet",
			})
			require.NoError(t, err)
			ids[name] = target.ID
		}
		return ids
	}
	// seedStage records a Stage as the mirror would, under the given UID. A
	// VerificationRollout references its Stage's mirrored row, so one must
	// exist before a VerificationRollout for the Stage can be created.
	seedStage := func(t *testing.T, project, name, uid string) {
		t.Helper()
		require.NoError(t, queries.DeleteReplacedStage(ctx, database.DeleteReplacedStageParams{
			ProjectName: project,
			Name:        name,
			ID:          uid,
		}))
		require.NoError(t, queries.UpsertStage(ctx, database.UpsertStageParams{
			ID:          uid,
			ProjectName: project,
			Name:        name,
			CreatedAt:   time.Now(),
		}))
	}
	// Every case below but those about the mirror itself creates
	// VerificationRollouts for these Stages in a Project of its own.
	for _, project := range []string{
		"create", "empty", "unique-a", "unique-b", "vanished", "superseded",
		"outlives", "list", "open", "update", "targets", "bad", "abort",
	} {
		for _, stage := range []string{"prod", "staging"} {
			seedStage(t, project, stage, project+"/"+stage)
		}
	}
	newRollout := func(stage, name string) database.VerificationRolloutRow {
		return database.VerificationRolloutRow{
			Name:                         name,
			StageName:                    stage,
			FreightCollectionID:          "collection-1",
			PromotionName:                "prod.01A.def",
			RolloutsControllerInstanceID: "shard-a",
			MaxConcurrent:                2,
			MaxFailures:                  1,
			CreatedBy:                    "tester",
		}
	}
	// setPhase writes the phase to the named VerificationRollout,
	// unconditionally.
	setPhase := func(t *testing.T, project, name, phase string) database.VerificationRolloutRow {
		t.Helper()
		row, err := store.UpdateStatus(
			ctx,
			project,
			database.VerificationRolloutRow{Name: name, StatusPhase: phase},
			nil,
		)
		require.NoError(t, err)
		return row
	}

	testCases := []struct {
		name string
		run  func(*testing.T)
	}{
		{
			name: "create returns the stored row and records its Targets by name",
			run: func(t *testing.T) {
				ids := seedTargets(t, "create", "us-west", "us-east")
				rollout, err := store.Create(
					ctx,
					"create",
					newRollout("prod", "prod.01A.abc"),
					[]uuid.UUID{ids["us-west"], ids["us-east"], ids["us-west"]},
				)
				require.NoError(t, err)
				require.NotEqual(t, uuid.Nil, rollout.ID)
				require.Equal(t, "create", rollout.ProjectName)
				require.Equal(t, "prod.01A.abc", rollout.Name)
				require.Equal(t, "create/prod", rollout.StageID)
				require.Equal(t, "prod", rollout.StageName)
				require.Equal(t, "collection-1", rollout.FreightCollectionID)
				require.Equal(t, "prod.01A.def", rollout.PromotionName)
				require.Equal(t, "shard-a", rollout.RolloutsControllerInstanceID)
				require.EqualValues(t, 2, rollout.MaxConcurrent)
				require.EqualValues(t, 1, rollout.MaxFailures)
				require.Equal(t, "tester", rollout.CreatedBy)
				require.False(t, rollout.CreatedAt.IsZero())
				require.True(t, rollout.CreatedAt.Equal(rollout.UpdatedAt))
				require.Equal(t, "Pending", rollout.StatusPhase)
				require.Empty(t, rollout.StatusMessage)
				require.Nil(t, rollout.StatusStartedAt)
				require.Nil(t, rollout.StatusFinishedAt)
				require.Nil(t, rollout.AbortRequestedAt)
				require.Empty(t, rollout.AbortRequestedBy)

				// The creation is announced with the row as stored.
				published := forProject(t, events, "create")
				require.Len(t, published, 1)
				require.Equal(
					t,
					"akuity.kargo.internal.verification.rollout.created",
					published[0].subject,
				)
				require.Equal(t, nats.Created, published[0].event.Kind)
				require.Equal(t, Key{Project: "create", Name: "prod.01A.abc"}, published[0].event.Key)
				require.Equal(t, inUTC(rollout), inUTC(*published[0].event.New))

				fetched, err := store.Get(ctx, "create", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, rollout, fetched)

				// One row per Target, however often its id was given, in
				// name order, with nothing yet to say about any of them.
				recorded, err := store.ListTargets(ctx, "create", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(
					t,
					[]database.VerificationRolloutTargetRow{
						{
							VerificationRolloutID: rollout.ID,
							TargetName:            "us-east",
							TargetID:              new(ids["us-east"]),
						},
						{
							VerificationRolloutID: rollout.ID,
							TargetName:            "us-west",
							TargetID:              new(ids["us-west"]),
						},
					},
					recorded,
				)
			},
		},
		{
			name: "a Stage the mirror has not recorded yet is refused and nothing is written",
			run: func(t *testing.T) {
				_, err := store.Create(ctx, "unmirrored", newRollout("prod", "prod.01A.abc"), nil)
				require.ErrorIs(t, err, database.ErrNotMirrored)
				require.ErrorContains(t, err, `Stage "prod"`)
				_, err = store.Get(ctx, "unmirrored", "prod.01A.abc")
				require.ErrorIs(t, err, database.ErrNotFound)
				require.Empty(t, forProject(t, events, "unmirrored"))
			},
		},
		{
			name: "a mirrored row that is another Stage's is refused and nothing is written",
			run: func(t *testing.T) {
				ids := seedTargets(t, "stale", "us-east")
				seedStage(t, "stale", "prod", "stale-old-uid")
				_, err := store.Create(
					ctx, "stale", newRollout("prod", "prod.01A.abc"), []uuid.UUID{ids["us-east"]},
				)
				require.NoError(t, err)
				// The Stage was deleted and created again, and the mirror
				// still holds the old Stage's row. A verification of the new
				// Stage attached to it would be deleted with it.
				recreated := newRollout("prod", "prod.01B.abc")
				recreated.StageID = "stale-new-uid"
				_, err = store.Create(ctx, "stale", recreated, []uuid.UUID{ids["us-east"]})
				require.ErrorIs(t, err, database.ErrNotMirrored)
				require.ErrorContains(t, err, `Stage "prod"`)
				_, err = store.Get(ctx, "stale", "prod.01B.abc")
				require.ErrorIs(t, err, database.ErrNotFound)
				// Nor was the old Stage's open one asked to abort.
				older, err := store.Get(ctx, "stale", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, "Pending", older.StatusPhase)
				require.Nil(t, older.AbortRequestedAt)
				require.Len(t, forProject(t, events, "stale"), 1)
				// The UID of the Stage the row mirrors is accepted.
				matching := newRollout("prod", "prod.01C.abc")
				matching.StageID = "stale-old-uid"
				created, err := store.Create(ctx, "stale", matching, []uuid.UUID{ids["us-east"]})
				require.NoError(t, err)
				require.Equal(t, "stale-old-uid", created.StageID)
			},
		},
		{
			name: "the newest is the one created last, whenever its transaction began",
			run: func(t *testing.T) {
				seedStage(t, "ordered", "prod", "ordered/prod")
				tx, err := pool.Begin(ctx)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback(ctx) }()
				// The transaction's own clock stops here, before the first
				// VerificationRollout exists.
				_, err = tx.Exec(ctx, "SELECT CURRENT_TIMESTAMP")
				require.NoError(t, err)
				first, err := store.Create(ctx, "ordered", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
				second, err := New(queries.WithTx(tx), nil).Create(
					ctx, "ordered", newRollout("prod", "prod.01B.abc"), nil,
				)
				require.NoError(t, err)
				require.NoError(t, tx.Commit(ctx))
				require.True(t, second.CreatedAt.After(first.CreatedAt))
				require.True(t, second.CreatedAt.Equal(second.UpdatedAt))
				// The second superseded the first, so it must also be the one
				// a Stage finds as its latest.
				superseded, err := store.Get(ctx, "ordered", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, "Aborted", superseded.StatusPhase)
				latest, err := store.List(ctx, "ordered", ListOptions{
					Stage:             "prod",
					FreightCollection: "collection-1",
					Limit:             1,
				})
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01B.abc"}, rolloutNames(latest))
			},
		},
		{
			name: "one created with no Targets has none",
			run: func(t *testing.T) {
				_, err := store.Create(ctx, "empty", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
				recorded, err := store.ListTargets(ctx, "empty", "prod.01A.abc")
				require.NoError(t, err)
				require.Empty(t, recorded)
				// Nor does one that does not exist.
				recorded, err = store.ListTargets(ctx, "empty", "missing")
				require.NoError(t, err)
				require.Empty(t, recorded)
			},
		},
		{
			name: "names are unique within a Project only",
			run: func(t *testing.T) {
				_, err := store.Create(ctx, "unique-a", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
				_, err = store.Create(ctx, "unique-a", newRollout("staging", "prod.01A.abc"), nil)
				require.ErrorIs(t, err, database.ErrAlreadyExists)
				_, err = store.Create(ctx, "unique-b", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
			},
		},
		{
			name: "a Target that cannot be found fails the create and writes nothing",
			run: func(t *testing.T) {
				ids := seedTargets(t, "vanished", "us-east")
				elsewhere := seedTargets(t, "vanished-elsewhere", "eu-west")
				first, err := store.Create(ctx, "vanished", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
				for _, missing := range []uuid.UUID{
					// One that does not exist, and another Project's.
					uuid.New(),
					elsewhere["eu-west"],
				} {
					_, err = store.Create(
						ctx,
						"vanished",
						newRollout("prod", "prod.01B.abc"),
						[]uuid.UUID{ids["us-east"], missing},
					)
					require.ErrorIs(t, err, database.ErrConflict)
					require.ErrorContains(t, err, "no longer exists in the Project")
					_, err = store.Get(ctx, "vanished", "prod.01B.abc")
					require.ErrorIs(t, err, database.ErrNotFound)
				}
				// A create that fails supersedes nothing either.
				fetched, err := store.Get(ctx, "vanished", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, first, fetched)
				require.Len(t, forProject(t, events, "vanished"), 1)
			},
		},
		{
			name: "creating one asks the Stage's older open ones to abort",
			run: func(t *testing.T) {
				create := func(stage, name, by string) database.VerificationRolloutRow {
					row := newRollout(stage, name)
					row.CreatedBy = by
					created, err := store.Create(ctx, "superseded", row, nil)
					require.NoError(t, err)
					return created
				}
				get := func(name string) database.VerificationRolloutRow {
					row, err := store.Get(ctx, "superseded", name)
					require.NoError(t, err)
					return row
				}
				// One of each: finished, Running, and another Stage's.
				create("prod", "prod.01A.abc", "first")
				finished := setPhase(t, "superseded", "prod.01A.abc", "Successful")
				create("prod", "prod.01B.abc", "second")
				// 01B asked nothing of 01A, which had finished.
				require.Equal(t, finished, get("prod.01A.abc"))
				running := setPhase(t, "superseded", "prod.01B.abc", "Running")
				other := create("staging", "staging.01A.abc", "other")

				// A Running one only records the request, in the creator's
				// name, for the reconciler to act on.
				pending := create("prod", "prod.01C.abc", "third")
				asked := get("prod.01B.abc")
				require.Equal(t, "Running", asked.StatusPhase)
				require.NotNil(t, asked.AbortRequestedAt)
				require.Equal(t, "third", asked.AbortRequestedBy)
				require.Nil(t, asked.StatusFinishedAt)
				require.True(t, asked.UpdatedAt.After(running.UpdatedAt))
				require.Equal(t, finished, get("prod.01A.abc"))
				require.Equal(t, other, get("staging.01A.abc"))

				// A Pending one has created nothing, so it ends at once. The
				// request already recorded on the Running one is kept.
				latest := create("prod", "prod.01D.abc", "fourth")
				ended := get("prod.01C.abc")
				require.Equal(t, "Aborted", ended.StatusPhase)
				require.Equal(
					t,
					`Superseded by VerificationRollout "prod.01D.abc" before it started`,
					ended.StatusMessage,
				)
				require.NotNil(t, ended.StatusFinishedAt)
				require.NotNil(t, ended.AbortRequestedAt)
				require.Equal(t, "fourth", ended.AbortRequestedBy)
				require.True(t, ended.UpdatedAt.After(pending.UpdatedAt))
				again := get("prod.01B.abc")
				require.True(t, again.AbortRequestedAt.Equal(*asked.AbortRequestedAt))
				require.Equal(t, "third", again.AbortRequestedBy)

				// The new one is as any other.
				require.Equal(t, "Pending", latest.StatusPhase)
				require.Nil(t, latest.AbortRequestedAt)
				require.Equal(t, latest, get("prod.01D.abc"))
			},
		},
		{
			name: "one goes with its Stage, Targets and all",
			run: func(t *testing.T) {
				ids := seedTargets(t, "recreated", "us-east")
				seedStage(t, "recreated", "prod", "old-uid")
				created, err := store.Create(
					ctx, "recreated", newRollout("prod", "prod.01A.abc"), []uuid.UUID{ids["us-east"]},
				)
				require.NoError(t, err)
				require.Equal(t, "old-uid", created.StageID)
				countTargets := func() int {
					var count int
					require.NoError(t, pool.QueryRow(ctx,
						"SELECT count(*) FROM verification_rollout_targets WHERE target_id = $1",
						ids["us-east"],
					).Scan(&count))
					return count
				}
				require.Equal(t, 1, countTargets())
				// The new Stage's row replaces the old one, which takes the
				// old Stage's VerificationRollouts with it.
				seedStage(t, "recreated", "prod", "new-uid")
				_, err = store.Get(ctx, "recreated", "prod.01A.abc")
				require.ErrorIs(t, err, database.ErrNotFound)
				require.Zero(t, countTargets())
				created, err = store.Create(
					ctx, "recreated", newRollout("prod", "prod.01B.abc"), []uuid.UUID{ids["us-east"]},
				)
				require.NoError(t, err)
				require.Equal(t, "new-uid", created.StageID)
				// Deleting the Stage's row, as the mirror does when the Stage
				// is deleted, deletes them the same way.
				require.NoError(t, queries.DeleteStageByName(ctx, database.DeleteStageByNameParams{
					ProjectName: "recreated",
					Name:        "prod",
				}))
				_, err = store.Get(ctx, "recreated", "prod.01B.abc")
				require.ErrorIs(t, err, database.ErrNotFound)
				require.Zero(t, countTargets())
			},
		},
		{
			name: "a Target's row outlives the Target",
			run: func(t *testing.T) {
				ids := seedTargets(t, "outlives", "us-east", "us-west")
				created, err := store.Create(
					ctx,
					"outlives",
					newRollout("prod", "prod.01A.abc"),
					[]uuid.UUID{ids["us-east"], ids["us-west"]},
				)
				require.NoError(t, err)
				require.NoError(t, targets.Delete(ctx, "outlives", "us-west"))
				recorded, err := store.ListTargets(ctx, "outlives", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, []string{"us-east", "us-west"}, targetNames(recorded))
				require.Equal(t, new(ids["us-east"]), recorded[0].TargetID)
				require.Nil(t, recorded[1].TargetID)
				// It can still be written to.
				_, err = store.UpdateStatus(
					ctx,
					"outlives",
					created,
					[]TargetStatus{{Name: "us-west", Phase: "Error", Message: "Target deleted"}},
				)
				require.NoError(t, err)
				recorded, err = store.ListTargets(ctx, "outlives", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, "Error", recorded[1].Phase)
			},
		},
		{
			name: "lists are paged, newest first, and narrowed to a Stage or its FreightCollection",
			run: func(t *testing.T) {
				create := func(stage, name, collection string) {
					row := newRollout(stage, name)
					row.FreightCollectionID = collection
					_, err := store.Create(ctx, "list", row, nil)
					require.NoError(t, err)
				}
				create("prod", "prod.01A.abc", "collection-1")
				create("staging", "staging.01A.abc", "collection-1")
				create("prod", "prod.01B.abc", "collection-2")
				create("prod", "prod.01C.abc", "collection-1")

				// A Project's, newest first.
				all, err := store.List(ctx, "list", ListOptions{})
				require.NoError(t, err)
				require.Equal(
					t,
					[]string{"prod.01C.abc", "prod.01B.abc", "staging.01A.abc", "prod.01A.abc"},
					rolloutNames(all),
				)
				// A page at a time, continued from where the last one ended.
				page, err := store.List(ctx, "list", ListOptions{Limit: 2})
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01C.abc", "prod.01B.abc"}, rolloutNames(page))
				at := CursorOf(page[1])
				rest, err := store.List(ctx, "list", ListOptions{Before: &at, Limit: 2})
				require.NoError(t, err)
				require.Equal(t, []string{"staging.01A.abc", "prod.01A.abc"}, rolloutNames(rest))

				// A Stage's.
				prod, err := store.List(ctx, "list", ListOptions{Stage: "prod"})
				require.NoError(t, err)
				require.Equal(
					t,
					[]string{"prod.01C.abc", "prod.01B.abc", "prod.01A.abc"},
					rolloutNames(prod),
				)
				before := CursorOf(prod[0])
				older, err := store.List(ctx, "list", ListOptions{Stage: "prod", Before: &before})
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01B.abc", "prod.01A.abc"}, rolloutNames(older))

				// A Stage's verifications of one FreightCollection. The
				// first is the latest, which is all a Stage asks for.
				ofCollection, err := store.List(
					ctx, "list", ListOptions{Stage: "prod", FreightCollection: "collection-1"},
				)
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01C.abc", "prod.01A.abc"}, rolloutNames(ofCollection))
				latest, err := store.List(
					ctx, "list", ListOptions{Stage: "prod", FreightCollection: "collection-1", Limit: 1},
				)
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01C.abc"}, rolloutNames(latest))
				before = CursorOf(latest[0])
				older, err = store.List(
					ctx,
					"list",
					ListOptions{Stage: "prod", FreightCollection: "collection-1", Before: &before},
				)
				require.NoError(t, err)
				require.Equal(t, []string{"prod.01A.abc"}, rolloutNames(older))
				none, err := store.List(
					ctx, "list", ListOptions{Stage: "prod", FreightCollection: "collection-3"},
				)
				require.NoError(t, err)
				require.Empty(t, none)

				// Options that do not go together.
				_, err = store.List(ctx, "list", ListOptions{FreightCollection: "collection-1"})
				require.ErrorContains(t, err, "takes a Stage")

				// A Stage the mirror has not recorded, and a Project with
				// nothing in it.
				none, err = store.List(ctx, "list", ListOptions{Stage: "unmirrored"})
				require.NoError(t, err)
				require.Empty(t, none)
				none, err = store.List(ctx, "nothing-here", ListOptions{})
				require.NoError(t, err)
				require.Empty(t, none)
			},
		},
		{
			name: "open ones are those not in a terminal phase",
			run: func(t *testing.T) {
				for _, name := range []string{"prod.01A.abc", "prod.01B.abc", "prod.01C.abc"} {
					_, err := store.Create(ctx, "open", newRollout("prod", name), nil)
					require.NoError(t, err)
				}
				// Each create ended the Pending one before it.
				setPhase(t, "open", "prod.01A.abc", "Running")
				setPhase(t, "open", "prod.01B.abc", "Inconclusive")
				_, err := store.Create(ctx, "open", newRollout("staging", "staging.01A.abc"), nil)
				require.NoError(t, err)
				keys, err := store.ListOpen(ctx)
				require.NoError(t, err)
				var open []Key
				for _, key := range keys {
					if key.Project == "open" {
						open = append(open, key)
					}
				}
				require.Equal(
					t,
					[]Key{
						{Project: "open", Name: "prod.01A.abc"},
						{Project: "open", Name: "prod.01C.abc"},
						{Project: "open", Name: "staging.01A.abc"},
					},
					open,
				)
			},
		},
		{
			name: "update status advances the version under its preconditions",
			run: func(t *testing.T) {
				created, err := store.Create(ctx, "update", newRollout("prod", "prod.01A.abc"), nil)
				require.NoError(t, err)
				now := time.Now().UTC().Truncate(time.Microsecond)
				row := created
				row.StatusPhase = "Running"
				row.StatusMessage = "0 of 3 Targets verified"
				row.StatusStartedAt = &now
				updated, err := store.UpdateStatus(ctx, "update", row, nil)
				require.NoError(t, err)
				require.True(t, updated.UpdatedAt.After(created.UpdatedAt))
				require.Equal(t, "Running", updated.StatusPhase)
				require.Equal(t, "0 of 3 Targets verified", updated.StatusMessage)
				require.True(t, updated.StatusStartedAt.Equal(now))
				require.Nil(t, updated.StatusFinishedAt)
				fetched, err := store.Get(ctx, "update", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, updated, fetched)

				// The update is announced with the row before and after it.
				published := forProject(t, events, "update")
				require.Len(t, published, 2)
				require.Equal(t, nats.Created, published[0].event.Kind)
				require.Equal(
					t,
					"akuity.kargo.internal.verification.rollout.updated",
					published[1].subject,
				)
				require.Equal(t, nats.Updated, published[1].event.Kind)
				require.Equal(t, Key{Project: "update", Name: "prod.01A.abc"}, published[1].event.Key)
				require.Equal(t, inUTC(created), inUTC(*published[1].event.Old))
				require.Equal(t, inUTC(updated), inUTC(*published[1].event.New))

				// The version the first update was based on is now stale, and
				// a refused update announces nothing.
				_, err = store.UpdateStatus(ctx, "update", row, nil)
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "modified")
				require.Len(t, forProject(t, events, "update"), 2)

				// A different id says it was replaced.
				row = updated
				row.ID = uuid.New()
				_, err = store.UpdateStatus(ctx, "update", row, nil)
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "recreated")

				// Without preconditions the update is unconditional, and
				// announced from the row as it was just before.
				_, err = store.UpdateStatus(
					ctx,
					"update",
					database.VerificationRolloutRow{Name: "prod.01A.abc", StatusPhase: "Failed"},
					nil,
				)
				require.NoError(t, err)
				published = forProject(t, events, "update")
				require.Len(t, published, 3)
				require.Equal(t, nats.Updated, published[2].event.Kind)
				require.Equal(t, "Running", published[2].event.Old.StatusPhase)
				require.Equal(t, "Failed", published[2].event.New.StatusPhase)

				_, err = store.UpdateStatus(
					ctx,
					"update",
					database.VerificationRolloutRow{Name: "missing", StatusPhase: "Failed"},
					nil,
				)
				require.ErrorIs(t, err, database.ErrNotFound)

				_, err = store.UpdateStatus(
					ctx,
					"update",
					database.VerificationRolloutRow{Name: "prod.01A.abc", StatusPhase: "Bogus"},
					nil,
				)
				require.ErrorIs(t, err, database.ErrInvalid)
			},
		},
		{
			name: "update status records the Targets given, with the status or not at all",
			run: func(t *testing.T) {
				ids := seedTargets(t, "targets", "eu-west", "us-east", "us-west")
				created, err := store.Create(
					ctx,
					"targets",
					newRollout("prod", "prod.01A.abc"),
					[]uuid.UUID{ids["eu-west"], ids["us-east"], ids["us-west"]},
				)
				require.NoError(t, err)
				// Another VerificationRollout of the same Targets, which
				// nothing below may touch.
				_, err = store.Create(
					ctx,
					"targets",
					newRollout("staging", "staging.01A.abc"),
					[]uuid.UUID{ids["eu-west"], ids["us-east"], ids["us-west"]},
				)
				require.NoError(t, err)
				list := func(name string) []database.VerificationRolloutTargetRow {
					recorded, listErr := store.ListTargets(ctx, "targets", name)
					require.NoError(t, listErr)
					require.Equal(t, []string{"eu-west", "us-east", "us-west"}, targetNames(recorded))
					return recorded
				}
				untouched := list("staging.01A.abc")

				// The first pass starts two AnalysisRuns and fails to build a
				// third. Only those given are written; a name that is not
				// one of its Targets matches nothing.
				row := created
				row.StatusPhase = "Running"
				running, err := store.UpdateStatus(ctx, "targets", row, []TargetStatus{
					{Name: "eu-west", AnalysisRun: "prod.eu-west.1", Phase: "Pending"},
					{Name: "us-east", Phase: "Error", Message: "no such template"},
					{Name: "ap-south", AnalysisRun: "prod.ap-south.1", Phase: "Running"},
				})
				require.NoError(t, err)
				first := list("prod.01A.abc")
				euWest, usEast, usWest := first[0], first[1], first[2]
				require.Equal(t, "prod.eu-west.1", euWest.AnalysisRunName)
				require.Equal(t, "Pending", euWest.Phase)
				// A row is started when it first has an AnalysisRun, and
				// finished when it first has a terminal phase.
				require.NotNil(t, euWest.StartedAt)
				require.Nil(t, euWest.FinishedAt)
				require.Empty(t, usEast.AnalysisRunName)
				require.Equal(t, "Error", usEast.Phase)
				require.Equal(t, "no such template", usEast.Message)
				require.Nil(t, usEast.StartedAt)
				require.NotNil(t, usEast.FinishedAt)
				require.Equal(
					t,
					database.VerificationRolloutTargetRow{
						VerificationRolloutID: created.ID,
						TargetName:            "us-west",
						TargetID:              new(ids["us-west"]),
					},
					usWest,
				)
				require.Equal(t, untouched, list("staging.01A.abc"))

				// A write based on a version since replaced writes neither
				// the status nor any Target.
				stale := created
				stale.StatusPhase = "Failed"
				_, err = store.UpdateStatus(ctx, "targets", stale, []TargetStatus{
					{Name: "us-west", AnalysisRun: "prod.us-west.1", Phase: "Failed"},
				})
				require.ErrorIs(t, err, database.ErrConflict)
				require.Equal(t, first, list("prod.01A.abc"))
				fetched, err := store.Get(ctx, "targets", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, running, fetched)

				// A later pass sees one finish. The times recorded before
				// are kept.
				finished, err := store.UpdateStatus(ctx, "targets", running, []TargetStatus{
					{Name: "eu-west", AnalysisRun: "prod.eu-west.1", Phase: "Successful"},
					{Name: "us-east", Phase: "Error", Message: "no such template"},
				})
				require.NoError(t, err)
				require.True(t, finished.UpdatedAt.After(running.UpdatedAt))
				second := list("prod.01A.abc")
				require.Equal(t, "Successful", second[0].Phase)
				require.True(t, second[0].StartedAt.Equal(*euWest.StartedAt))
				require.NotNil(t, second[0].FinishedAt)
				require.False(t, second[0].FinishedAt.Before(*second[0].StartedAt))
				require.Equal(t, usEast, second[1])
				require.Equal(t, usWest, second[2])

				// A Target's phase is one of an AnalysisRun's, and a bad one
				// fails the whole write.
				_, err = store.UpdateStatus(ctx, "targets", finished, []TargetStatus{
					{Name: "us-west", Phase: "Bogus"},
				})
				require.ErrorIs(t, err, database.ErrInvalid)
				fetched, err = store.Get(ctx, "targets", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, finished, fetched)
			},
		},
		{
			name: "the database rejects bad values",
			run: func(t *testing.T) {
				insert := func(name, collection, phase string, maxConcurrent, maxFailures int) error {
					_, err := pool.Exec(ctx,
						`INSERT INTO verification_rollouts
						 (project_name, name, stage_id, stage_name, freight_collection_id,
						  status_phase, max_concurrent, max_failures)
						 VALUES ('bad', $1, 'bad/prod', 'prod', $2, $3, $4, $5)`,
						name, collection, phase, maxConcurrent, maxFailures,
					)
					return err
				}
				require.NoError(t, insert("ok", "collection-1", "Pending", 0, 0))
				databasetest.RequirePGError(t, insert("ok", "collection-1", "Pending", 0, 0), "23505")
				databasetest.RequirePGError(t, insert("a", "", "Pending", 0, 0), "23514")
				databasetest.RequirePGError(t, insert("b", "collection-1", "Succeeded", 0, 0), "23514")
				databasetest.RequirePGError(t, insert("c", "collection-1", "Pending", -1, 0), "23514")
				databasetest.RequirePGError(t, insert("d", "collection-1", "Pending", 0, -1), "23514")
				// The Stage reference holds the names to those of the Stage
				// whose id the row carries.
				_, err := pool.Exec(ctx,
					`INSERT INTO verification_rollouts
					 (project_name, name, stage_id, stage_name, freight_collection_id)
					 VALUES ('bad', 'e', 'bad/prod', 'staging', 'collection-1')`,
				)
				databasetest.RequirePGError(t, err, "23503")
				// A Target's row names its Target.
				_, err = pool.Exec(ctx,
					`INSERT INTO verification_rollout_targets (verification_rollout_id, target_name)
					 SELECT id, '' FROM verification_rollouts
					 WHERE project_name = 'bad' AND name = 'ok'`,
				)
				databasetest.RequirePGError(t, err, "23514")
			},
		},
		{
			name: "abort ends a Pending one and asks a Running one to stop",
			run: func(t *testing.T) {
				ids := seedTargets(t, "abort", "us-east")
				create := func(stage, name string) database.VerificationRolloutRow {
					created, err := store.Create(
						ctx, "abort", newRollout(stage, name), []uuid.UUID{ids["us-east"]},
					)
					require.NoError(t, err)
					return created
				}
				updatesOf := func(name string) int {
					count := 0
					for _, event := range forProject(t, events, "abort") {
						if event.event.Kind == nats.Updated && event.event.Key.Name == name {
							count++
						}
					}
					return count
				}

				// A Pending one has created nothing, so it ends at once.
				pending := create("prod", "prod.01A.abc")
				ended, err := store.Abort(ctx, "abort", "prod.01A.abc", "alice")
				require.NoError(t, err)
				require.Equal(t, "Aborted", ended.StatusPhase)
				require.Equal(t, "Aborted by alice before it started", ended.StatusMessage)
				require.NotNil(t, ended.StatusFinishedAt)
				require.Nil(t, ended.StatusStartedAt)
				require.NotNil(t, ended.AbortRequestedAt)
				require.Equal(t, "alice", ended.AbortRequestedBy)
				require.True(t, ended.UpdatedAt.After(pending.UpdatedAt))
				stored, err := store.Get(ctx, "abort", "prod.01A.abc")
				require.NoError(t, err)
				require.Equal(t, inUTC(ended), inUTC(stored))
				require.Equal(t, 1, updatesOf("prod.01A.abc"))
				// Its Targets are left as they were: never verified.
				rows, err := store.ListTargets(ctx, "abort", "prod.01A.abc")
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Empty(t, rows[0].Phase)

				// One that has finished cannot be aborted, however it ended.
				_, err = store.Abort(ctx, "abort", "prod.01A.abc", "bob")
				require.ErrorIs(t, err, database.ErrConflict)
				require.ErrorContains(t, err, "has already finished as Aborted")
				require.Equal(t, 1, updatesOf("prod.01A.abc"))

				// A Running one only records the request: the reconciler
				// owns its status.
				create("staging", "staging.01A.abc")
				running := setPhase(t, "abort", "staging.01A.abc", "Running")
				before := updatesOf("staging.01A.abc")
				asked, err := store.Abort(ctx, "abort", "staging.01A.abc", "alice")
				require.NoError(t, err)
				require.Equal(t, "Running", asked.StatusPhase)
				require.Equal(t, running.StatusMessage, asked.StatusMessage)
				require.Nil(t, asked.StatusFinishedAt)
				require.NotNil(t, asked.AbortRequestedAt)
				require.Equal(t, "alice", asked.AbortRequestedBy)
				require.True(t, asked.UpdatedAt.After(running.UpdatedAt))
				require.Equal(t, before+1, updatesOf("staging.01A.abc"))

				// A reconciler that read the row before the request cannot
				// write over it.
				stale := running
				stale.StatusPhase = "Successful"
				_, err = store.UpdateStatus(ctx, "abort", stale, nil)
				require.ErrorIs(t, err, database.ErrConflict)

				// Asking again keeps the first request, and is not announced.
				again, err := store.Abort(ctx, "abort", "staging.01A.abc", "bob")
				require.NoError(t, err)
				require.True(t, again.AbortRequestedAt.Equal(*asked.AbortRequestedAt))
				require.Equal(t, "alice", again.AbortRequestedBy)
				require.Equal(t, before+1, updatesOf("staging.01A.abc"))

				// One that does not exist, here or in this Project.
				_, err = store.Abort(ctx, "abort", "prod.01Z.abc", "alice")
				require.ErrorIs(t, err, database.ErrNotFound)
				_, err = store.Abort(ctx, "create", "staging.01A.abc", "alice")
				require.ErrorIs(t, err, database.ErrNotFound)
			},
		},
		{
			name: "get reports a missing VerificationRollout",
			run: func(t *testing.T) {
				_, err := store.Get(ctx, "create", "missing")
				require.ErrorIs(t, err, database.ErrNotFound)
				require.ErrorContains(t, err, `VerificationRollout "missing" in Project "create"`)
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, testCase.run)
	}
}

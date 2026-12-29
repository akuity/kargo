//go:build integration && db

package database

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database/databasetest"
)

func TestMuxHardeningIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	ctx := context.Background()
	mux, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test-hardening", 1,
		WithMuxTimeouts(500*time.Millisecond, 200*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(mux.Close)
	reconnects := func() float64 { return testutil.ToFloat64(mux.metrics.reconnects.WithLabelValues("broken")) }

	t.Run("the statement timeout ends a slow query alone", func(t *testing.T) {
		before := reconnects()
		var wg sync.WaitGroup
		var slowErr error
		wg.Go(func() { _, slowErr = mux.Exec(ctx, "SELECT pg_sleep(5)") })
		time.Sleep(50 * time.Millisecond)
		start := time.Now()
		var n int
		require.NoError(t, mux.QueryRow(ctx, "SELECT $1::int", 7).Scan(&n))
		require.Equal(t, 7, n)
		require.Less(t, time.Since(start), 2*time.Second, "waited behind the slow query only until its timeout")
		wg.Wait()
		var pgErr *pgconn.PgError
		require.True(t, errors.As(slowErr, &pgErr), "%v", slowErr)
		require.Equal(t, "57014", pgErr.Code)
		require.Equal(t, before, reconnects(), "the connection survived")
	})

	t.Run("a statement made stale by a schema change recovers", func(t *testing.T) {
		_, err := pool.Exec(ctx, "CREATE TABLE stale (a int)")
		require.NoError(t, err)
		_, err = pool.Exec(ctx, "INSERT INTO stale VALUES (1)")
		require.NoError(t, err)
		const q = "SELECT * FROM stale"
		rows, err := mux.Query(ctx, q)
		require.NoError(t, err)
		rows.Close()
		_, err = pool.Exec(ctx, "ALTER TABLE stale ADD COLUMN b int")
		require.NoError(t, err)
		// The cached plan no longer matches; the first call may fail with
		// 0A000, and every call after it must succeed.
		rows, err = mux.Query(ctx, q)
		if err == nil {
			rows.Close()
		}
		require.Eventually(t, func() bool {
			rows, err := mux.Query(ctx, q)
			if err != nil {
				return false
			}
			defer rows.Close()
			return len(rows.FieldDescriptions()) == 2
		}, 2*time.Second, 10*time.Millisecond)
	})

	t.Run("a connection reconnects after its backend is killed", func(t *testing.T) {
		var pid uint32
		require.NoError(t, mux.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
		_, err := pool.Exec(ctx, "SELECT pg_terminate_backend($1)", pid)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var n int
			return mux.QueryRow(ctx, "SELECT 1").Scan(&n) == nil
		}, 5*time.Second, 20*time.Millisecond)
	})
}

func TestMuxOpenWhileTableLockedIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "LOCK TABLE promotion_rollouts IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	start := time.Now()
	mux, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test-locked", 1,
		WithMuxTimeouts(5*time.Second, time.Second))
	require.NoError(t, err)
	t.Cleanup(mux.Close)
	require.Less(t, time.Since(start), 5*time.Second, "opening does not wait out lock_timeout for each statement")
	var timeout string
	require.NoError(t, mux.QueryRow(ctx, "SELECT current_setting('lock_timeout')").Scan(&timeout))
	require.Equal(t, "1s", timeout)
	_, err = New(mux).ListProjects(ctx)
	require.NoError(t, err, "other tables are readable")

	const locked = "SELECT count(*) FROM promotion_rollouts"
	var n int
	databasetest.RequirePGError(t, mux.QueryRow(ctx, locked).Scan(&n), "55P03")
	require.NoError(t, tx.Rollback(ctx))
	require.NoError(t, mux.QueryRow(ctx, locked).Scan(&n))
}

func TestReadSplitIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	ctx := context.Background()
	mux, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test-split", 1,
		WithMuxTimeouts(5*time.Second, 200*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(mux.Close)
	split := NewReadSplit(mux, pool)
	queries := New(split)
	created := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, queries.UpsertProject(ctx, UpsertProjectParams{ID: "id-split", Name: "split", CreatedAt: created}))
	var name string
	require.NoError(t, split.QueryRow(ctx, projectName, "split").Scan(&name))
	require.Equal(t, "split", name)

	pid := func(db DBTX, sql string) (n uint32) {
		require.NoError(t, db.QueryRow(ctx, sql).Scan(&n))
		return n
	}
	const read = "SELECT pg_backend_pid()"
	const write = "UPDATE projects SET created_at = now() RETURNING pg_backend_pid()"
	require.Equal(t, pid(mux, read), pid(split, read), "reads use the mux")
	require.NotEqual(t, pid(mux, read), pid(split, write), "writes use the pool")

	timeouts := mux.metrics.errors.WithLabelValues("timeout")
	before := testutil.ToFloat64(timeouts)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "LOCK TABLE projects IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	var wg sync.WaitGroup
	var listErr, getErr error
	var projects []ProjectRow
	wg.Go(func() { projects, listErr = queries.ListProjects(ctx) })
	name = ""
	wg.Go(func() { getErr = split.QueryRow(ctx, projectName, "split").Scan(&name) })
	require.Eventually(t, func() bool {
		return testutil.ToFloat64(timeouts) == before+2
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, tx.Rollback(ctx))
	wg.Wait()
	require.NoError(t, listErr)
	require.Len(t, projects, 1)
	require.NoError(t, getErr)
	require.Equal(t, "split", name)
}

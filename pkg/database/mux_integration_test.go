//go:build integration && db

package database

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/akuity/kargo/pkg/database/databasetest"
)

// projectName is a one-row read.
const projectName = "SELECT name FROM projects WHERE name = $1"

func TestMuxIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	ctx := context.Background()
	mux, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test", 2)
	require.NoError(t, err)
	t.Cleanup(mux.Close)
	queries := New(mux)
	created := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)

	t.Run("concurrent writes and reads each get their own result", func(t *testing.T) {
		const n = 200
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := range n {
			wg.Go(func() {
				name := fmt.Sprintf("p-%03d", i)
				if err := queries.UpsertProject(ctx, UpsertProjectParams{
					ID: "id-" + name, Name: name, CreatedAt: created,
				}); err != nil {
					errs <- err
					return
				}
				var got string
				if err := mux.QueryRow(ctx, projectName, name).Scan(&got); err != nil {
					errs <- err
					return
				}
				if got != name {
					errs <- fmt.Errorf("asked for %s, got %s", name, got)
				}
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		projects, err := queries.ListProjects(ctx)
		require.NoError(t, err)
		require.Len(t, projects, n)
	})

	t.Run("a failed query fails alone", func(t *testing.T) {
		const n = 50
		var wg sync.WaitGroup
		results := make([]error, n)
		for i := range n {
			wg.Go(func() {
				if i%5 == 0 {
					_, results[i] = mux.Exec(ctx, "SELECT 1/0")
					return
				}
				var got int
				results[i] = mux.QueryRow(ctx, "SELECT $1::int", i).Scan(&got)
				if results[i] == nil && got != i {
					results[i] = fmt.Errorf("asked for %d, got %d", i, got)
				}
			})
		}
		wg.Wait()
		for i, err := range results {
			if i%5 == 0 {
				var pgErr *pgconn.PgError
				require.True(t, errors.As(err, &pgErr), "query %d: %v", i, err)
				require.Equal(t, "22012", pgErr.Code)
				continue
			}
			require.NoError(t, err, "query %d", i)
		}
	})

	t.Run("a batch reads each result in order", func(t *testing.T) {
		batch := &pgx.Batch{}
		var got []int
		for i := range 3 {
			batch.Queue("SELECT $1::int", i).QueryRow(func(row pgx.Row) error {
				var n int
				if err := row.Scan(&n); err != nil {
					return err
				}
				got = append(got, n)
				return nil
			})
		}
		require.NoError(t, mux.SendBatch(ctx, batch).Close())
		require.Equal(t, []int{0, 1, 2}, got)
	})

	t.Run("a missing row is ErrNoRows", func(t *testing.T) {
		var got string
		require.ErrorIs(t, mux.QueryRow(ctx, projectName, "missing").Scan(&got), pgx.ErrNoRows)
	})

	t.Run("a canceled caller gets its context error", func(t *testing.T) {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := mux.Exec(canceled, "SELECT 1")
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("a closed mux refuses queries", func(t *testing.T) {
		closed, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test", 1)
		require.NoError(t, err)
		closed.Close()
		_, err = closed.Exec(ctx, "SELECT 1")
		require.ErrorIs(t, err, ErrMuxClosed)
	})
}

func TestMuxPrepareAheadIntegration(t *testing.T) {
	t.Parallel()
	pool, _ := databasetest.IsolatedDatabase(t)
	ctx := context.Background()
	opened := newMuxMetrics("kargo-test-prepare", 1).describes.WithLabelValues("open")
	openedBefore := testutil.ToFloat64(opened)
	mux, err := NewMux(ctx, pool.Config().ConnString(), "kargo-test-prepare", 1)
	require.NoError(t, err)
	t.Cleanup(mux.Close)
	require.Equal(t, float64(len(muxStatements)), testutil.ToFloat64(opened)-openedBefore,
		"each sqlc statement is described when the connection opens")
	hot := mux.metrics.describes.WithLabelValues("hot")
	start := testutil.ToFloat64(hot)

	_, err = New(mux).ListProjects(ctx)
	require.NoError(t, err)
	require.Equal(t, start, testutil.ToFloat64(hot), "a sqlc statement needs no describe")

	const adHoc = "SELECT $1::int + 1"
	var n int
	require.NoError(t, mux.QueryRow(ctx, adHoc, 1).Scan(&n))
	require.Equal(t, 2, n)
	require.Equal(t, start+1, testutil.ToFloat64(hot), "a new statement is described once")
	require.NoError(t, mux.QueryRow(ctx, adHoc, 2).Scan(&n))
	require.Equal(t, start+1, testutil.ToFloat64(hot))

	t.Run("a reconnect prepares every statement seen", func(t *testing.T) {
		var pid uint32
		require.NoError(t, mux.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
		_, err := pool.Exec(ctx, "SELECT pg_terminate_backend($1)", pid)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return mux.QueryRow(ctx, adHoc, 3).Scan(&n) == nil
		}, 10*time.Second, 50*time.Millisecond)
		require.Equal(t, 4, n)
		require.Equal(t, start+2, testutil.ToFloat64(hot), "only the pid query was new")
		var newPID uint32
		require.NoError(t, mux.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&newPID))
		require.NotEqual(t, pid, newPID)
		require.Equal(t, start+2, testutil.ToFloat64(hot))
	})
}

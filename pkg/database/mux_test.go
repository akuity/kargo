package database

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

func TestMuxRows(t *testing.T) {
	fields := []pgconn.FieldDescription{
		{Name: "n", DataTypeOID: pgtype.Int4OID, Format: pgtype.TextFormatCode},
		{Name: "s", DataTypeOID: pgtype.TextOID, Format: pgtype.TextFormatCode},
	}
	newRows := func(rows ...[][]byte) *muxRows {
		return &muxRows{fields: fields, rows: rows}
	}

	t.Run("rows scan in order", func(t *testing.T) {
		rows := newRows(
			[][]byte{[]byte("1"), []byte("a")},
			[][]byte{[]byte("2"), nil},
		)
		var ns []int32
		var ss []*string
		for rows.Next() {
			var n int32
			var s *string
			require.NoError(t, rows.Scan(&n, &s))
			ns = append(ns, n)
			ss = append(ss, s)
		}
		require.NoError(t, rows.Err())
		require.Equal(t, []int32{1, 2}, ns)
		require.Equal(t, "a", *ss[0])
		require.Nil(t, ss[1])
		require.False(t, rows.Next())
	})

	t.Run("values decode by type", func(t *testing.T) {
		rows := newRows([][]byte{[]byte("7"), []byte("x")})
		require.True(t, rows.Next())
		vals, err := rows.Values()
		require.NoError(t, err)
		require.Equal(t, []any{int32(7), "x"}, vals)
		rows.Close()
	})

	t.Run("scan error ends the rows", func(t *testing.T) {
		rows := newRows([][]byte{[]byte("x"), []byte("a")}, [][]byte{[]byte("2"), []byte("b")})
		require.True(t, rows.Next())
		var n int32
		var s string
		require.Error(t, rows.Scan(&n, &s))
		require.Error(t, rows.Err())
		require.False(t, rows.Next())
	})

	t.Run("row without rows is ErrNoRows", func(t *testing.T) {
		var n int32
		var s string
		require.ErrorIs(t, muxRow{rows: newRows()}.Scan(&n, &s), pgx.ErrNoRows)
	})

	t.Run("row returns the query error", func(t *testing.T) {
		err := muxRow{rows: &muxRows{err: context.Canceled}}.Scan()
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestMuxBatchResults(t *testing.T) {
	fields := []pgconn.FieldDescription{
		{Name: "n", DataTypeOID: pgtype.Int4OID, Format: pgtype.TextFormatCode},
	}
	replied := func(rows *muxRows) *muxReq {
		req := &muxReq{res: make(chan *muxRows, 1)}
		req.reply(rows)
		return req
	}
	batch := &pgx.Batch{}
	var got []int32
	scan := func(row pgx.Row) error {
		var n int32
		if err := row.Scan(&n); err != nil {
			return err
		}
		got = append(got, n)
		return nil
	}
	batch.Queue("a").QueryRow(scan)
	batch.Queue("b").QueryRow(scan)
	batch.Queue("c")
	batch.Queue("d").QueryRow(scan)
	br := &muxBatchResults{
		ctx:   context.Background(),
		mux:   newTestMux(t),
		batch: batch,
		reqs: []*muxReq{
			replied(&muxRows{fields: fields, rows: [][][]byte{{[]byte("1")}}}),
			replied(&muxRows{err: context.DeadlineExceeded}),
			replied(&muxRows{}),
			replied(&muxRows{fields: fields, rows: [][][]byte{{[]byte("4")}}}),
		},
	}
	require.ErrorIs(t, br.Close(), context.DeadlineExceeded)
	require.Equal(t, []int32{1, 4}, got)
	require.ErrorIs(t, br.Close(), context.DeadlineExceeded)
}

func TestNewMuxSize(t *testing.T) {
	_, err := NewMux(context.Background(), "postgres://localhost/x", "test", 0)
	require.ErrorContains(t, err, "at least 1")
}

func TestNewMuxMetrics(t *testing.T) {
	a := newMuxMetrics("mux-metrics-test", 2)
	b := newMuxMetrics("mux-metrics-test", 3)
	require.Same(t, a.queueSeconds, b.queueSeconds)
	require.Same(t, a.reconnects, b.reconnects)
	require.NotSame(t, a.batchSize, newMuxMetrics("mux-metrics-other", 1).batchSize)
	count, err := testutil.GatherAndCount(ctrlmetrics.Registry, "kargo_db_mux_conns")
	require.NoError(t, err)
	require.GreaterOrEqual(t, count, 2)
}

func TestMuxSpans(t *testing.T) {
	testCases := []struct {
		name      string
		err       error
		wantError bool
	}{
		{name: "success"},
		{name: "rejected data is tolerated", err: &pgconn.PgError{Code: "23505"}},
		{name: "other failures are errors", err: errors.New("connection reset"), wantError: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := installSpanRecorder(t)
			tr := newTestTracer(t)
			conn := &muxConn{reqs: make(chan *muxReq, 1)}
			go func() {
				req := <-conn.reqs
				req.reply(&muxRows{tag: pgconn.NewCommandTag("SELECT 1"), err: testCase.err})
			}()
			m := newTestMux(t, conn)
			m.tracer = &tr
			_, err := m.Exec(context.Background(), "-- name: GetProject :one\nSELECT 1")
			require.ErrorIs(t, err, testCase.err)
			spans := recorder.Ended()
			require.Len(t, spans, 1)
			require.Equal(t, "GetProject", spans[0].Name())
			require.Equal(t, testCase.wantError, spans[0].Status().Code == codes.Error)
		})
	}
}

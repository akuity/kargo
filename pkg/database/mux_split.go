package database

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// batcher is a DBTX that also sends batches, as a pool and a Mux do.
type batcher interface {
	DBTX
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
}

// ReadSplit is a DBTX that sends plain SELECTs to reads, such as a Mux, and
// everything else to writes, such as a pool. Those can wait on a lock, and
// on a shared connection that wait delays every query written after it.
type ReadSplit struct {
	reads  batcher
	writes batcher
}

// NewReadSplit returns a ReadSplit over reads and writes.
func NewReadSplit(reads, writes batcher) *ReadSplit {
	return &ReadSplit{reads: reads, writes: writes}
}

// Exec implements DBTX.
func (s *ReadSplit) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if !isReadOnly(sql) {
		return s.writes.Exec(ctx, sql, args...)
	}
	return s.reads.Exec(ctx, sql, args...)
}

// Query implements DBTX. A read that needs the pool runs again on writes.
func (s *ReadSplit) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if !isReadOnly(sql) {
		return s.writes.Query(ctx, sql, args...)
	}
	rows, err := s.reads.Query(ctx, sql, args...)
	if needsPool(err) {
		return s.writes.Query(ctx, sql, args...)
	}
	return rows, err
}

// QueryRow implements DBTX. A read that needs the pool runs again on writes.
func (s *ReadSplit) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if !isReadOnly(sql) {
		return s.writes.QueryRow(ctx, sql, args...)
	}
	return splitRow{
		Row:   s.reads.QueryRow(ctx, sql, args...),
		again: func() pgx.Row { return s.writes.QueryRow(ctx, sql, args...) },
	}
}

// needsPool reports whether a read failed because of the Mux and may succeed
// on a pool: on its lock_timeout, the size of a result, a connection that is
// broken or not open, or a shared statement that is missing or stale.
func needsPool(err error) bool {
	if errors.Is(err, ErrMuxResultTooLarge) || errors.Is(err, ErrMuxUnavailable) ||
		muxErrorClass(err) == muxClassConnection {
		return true
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "55P03", "26000", "0A000":
		return true
	}
	return false
}

// splitRow is the pgx.Row of a read.
type splitRow struct {
	pgx.Row
	again func() pgx.Row
}

func (r splitRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if needsPool(err) {
		return r.again().Scan(dest...)
	}
	return err
}

// SendBatch sends a batch of plain SELECTs to reads and any other batch to
// writes, where it keeps a pgx batch's single transaction. No query of a
// batch runs again.
func (s *ReadSplit) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	for _, qq := range b.QueuedQueries {
		if !isReadOnly(qq.SQL) {
			return s.writes.SendBatch(ctx, b)
		}
	}
	return s.reads.SendBatch(ctx, b)
}

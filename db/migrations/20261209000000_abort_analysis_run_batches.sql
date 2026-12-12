-- +goose Up

-- A request to abort an AnalysisRunBatch: when, and by whom. The first
-- request is kept. See AbortAnalysisRunBatch.
ALTER TABLE analysis_run_batches
    ADD COLUMN abort_requested_at TIMESTAMPTZ,
    ADD COLUMN abort_requested_by TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE analysis_run_batches
    DROP COLUMN abort_requested_by,
    DROP COLUMN abort_requested_at;

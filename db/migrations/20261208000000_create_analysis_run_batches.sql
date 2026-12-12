-- +goose Up

-- An AnalysisRunBatch verifies the Freight a Stage holds on each of the
-- Stage's Targets: one AnalysisRun per Target, and one result for them all.
-- Rows are authored here, not mirrored, and are deleted with their Stage.
CREATE TABLE analysis_run_batches (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_name TEXT NOT NULL,
    name TEXT NOT NULL,
    stage_id TEXT NOT NULL,
    stage_name TEXT NOT NULL,
    -- The ID of the Stage's FreightCollection being verified.
    freight_collection_id TEXT NOT NULL CHECK (freight_collection_id <> ''),
    -- Informational: the Promotion or PromotionRollout that put the Freight
    -- in the Stage.
    promotion_name TEXT NOT NULL DEFAULT '',
    -- The Argo Rollouts controller instance that runs the AnalysisRuns.
    rollouts_controller_instance_id TEXT NOT NULL DEFAULT '',
    -- Numbers of Targets. A max_concurrent of 0 is no limit.
    max_concurrent BIGINT NOT NULL DEFAULT 0 CHECK (max_concurrent >= 0),
    max_failures BIGINT NOT NULL DEFAULT 0 CHECK (max_failures >= 0),
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    -- Also the row's version: every write advances it.
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    -- The phases a Stage records a verification's result in.
    status_phase TEXT NOT NULL DEFAULT 'Pending' CHECK (
        status_phase IN (
            'Pending', 'Running', 'Successful', 'Failed', 'Error', 'Aborted', 'Inconclusive'
        )
    ),
    status_message TEXT NOT NULL DEFAULT '',
    status_started_at TIMESTAMPTZ,
    status_finished_at TIMESTAMPTZ,
    CONSTRAINT analysis_run_batches_project_name_name_key UNIQUE (project_name, name),
    CONSTRAINT analysis_run_batches_stage_fkey
        FOREIGN KEY (stage_id, project_name, stage_name)
        REFERENCES stages (id, project_name, name) ON DELETE CASCADE
);

-- A Stage's AnalysisRunBatches, newest first, and the cascade from the Stage.
CREATE INDEX analysis_run_batches_stage_idx
    ON analysis_run_batches (stage_id, created_at, id);

-- A Stage's newest verification of one FreightCollection.
CREATE INDEX analysis_run_batches_freight_collection_idx
    ON analysis_run_batches (stage_id, freight_collection_id, created_at, id);

-- Those still in progress, for the reconciler's resync. The predicate must
-- match ListOpenAnalysisRunBatches word for word.
CREATE INDEX analysis_run_batches_open_idx
    ON analysis_run_batches (project_name, name)
    WHERE status_phase IN ('Pending', 'Running');

-- The Targets an AnalysisRunBatch verifies: the Stage's Targets when it was
-- created, one row each. A row outlives its Target: target_id is cleared and
-- target_name is kept.
CREATE TABLE analysis_run_batch_targets (
    analysis_run_batch_id UUID NOT NULL
        REFERENCES analysis_run_batches (id) ON DELETE CASCADE,
    target_name TEXT NOT NULL CHECK (target_name <> ''),
    target_id UUID REFERENCES targets (id) ON DELETE SET NULL,
    -- Empty until the Target's AnalysisRun has been created.
    analysis_run_name TEXT NOT NULL DEFAULT '',
    -- The AnalysisRun's phase, or Error when it could not be created.
    phase TEXT NOT NULL DEFAULT '' CHECK (
        phase IN (
            '', 'Pending', 'Running', 'Successful', 'Failed', 'Error', 'Aborted', 'Inconclusive'
        )
    ),
    message TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    PRIMARY KEY (analysis_run_batch_id, target_name)
);

-- For clearing a deleted Target from the rows that reference it.
CREATE INDEX analysis_run_batch_targets_target_idx
    ON analysis_run_batch_targets (target_id)
    WHERE target_id IS NOT NULL;

-- +goose Down
DROP TABLE analysis_run_batch_targets;
DROP TABLE analysis_run_batches;

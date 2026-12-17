-- Inserts an AnalysisRunBatch and one row for each Target id given.
--
-- The insert selects from the Stage's mirrored row, so when there is none,
-- or stage_id is given and the row is another Stage's, nothing is inserted
-- and no row is returned. A Target id not found in the Project yields a NULL
-- target_name, which the column refuses, so the whole statement fails.
-- name: CreateAnalysisRunBatch :one
WITH stage AS (
    -- clock_timestamp(), not now(): the newest batch must be the one created
    -- last, even in a transaction that began before an older one existed.
    SELECT id AS stage_id, clock_timestamp() AS created_at FROM stages
    WHERE project_name = sqlc.arg(project_name)::text
        AND name = sqlc.arg(stage_name)::text
        AND (sqlc.narg(stage_id)::text IS NULL OR id = sqlc.narg(stage_id)::text)
), batch AS (
    INSERT INTO analysis_run_batches (
        project_name,
        name,
        stage_id,
        stage_name,
        freight_collection_id,
        promotion_name,
        rollouts_controller_instance_id,
        max_concurrent,
        max_failures,
        created_by,
        created_at,
        updated_at
    )
    SELECT
        sqlc.arg(project_name)::text,
        sqlc.arg(name)::text,
        stage.stage_id,
        sqlc.arg(stage_name)::text,
        sqlc.arg(freight_collection_id)::text,
        sqlc.arg(promotion_name)::text,
        sqlc.arg(rollouts_controller_instance_id)::text,
        sqlc.arg(max_concurrent)::bigint,
        sqlc.arg(max_failures)::bigint,
        sqlc.arg(created_by)::text,
        stage.created_at,
        stage.created_at
    FROM stage
    RETURNING *
), snapshot AS (
    INSERT INTO analysis_run_batch_targets (analysis_run_batch_id, target_name, target_id)
    SELECT batch.id, targets.name, requested.id
    FROM batch
    CROSS JOIN unnest(sqlc.arg(target_ids)::uuid[]) AS requested (id)
    LEFT JOIN targets
        ON targets.id = requested.id AND targets.project_name = batch.project_name
)
SELECT * FROM batch;

-- name: GetAnalysisRunBatch :one
SELECT * FROM analysis_run_batches
WHERE project_name = sqlc.arg(project_name) AND name = sqlc.arg(name);

-- The two lists below return one page of a Stage's AnalysisRunBatches,
-- newest first: those before (before_created_at, before_id), or the newest
-- when neither is given. COALESCE, rather than an IS NULL test, lets the
-- index serve both cases.

-- name: ListStageAnalysisRunBatches :many
SELECT * FROM analysis_run_batches
WHERE stage_id = (
    SELECT id FROM stages
    WHERE stages.project_name = sqlc.arg(project_name)
        AND stages.name = sqlc.arg(stage_name)
)
    AND (created_at, id) < (
        COALESCE(sqlc.narg(before_created_at)::timestamptz, 'infinity'::timestamptz),
        COALESCE(sqlc.narg(before_id)::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid)
    )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- name: ListStageAnalysisRunBatchesOfFreightCollection :many
SELECT * FROM analysis_run_batches
WHERE stage_id = (
    SELECT id FROM stages
    WHERE stages.project_name = sqlc.arg(project_name)
        AND stages.name = sqlc.arg(stage_name)
)
    AND freight_collection_id = sqlc.arg(freight_collection_id)
    AND (created_at, id) < (
        COALESCE(sqlc.narg(before_created_at)::timestamptz, 'infinity'::timestamptz),
        COALESCE(sqlc.narg(before_id)::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid)
    )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- For the reconciler's resync. The predicate must match
-- analysis_run_batches_open_idx.
-- name: ListOpenAnalysisRunBatches :many
SELECT project_name, name FROM analysis_run_batches
WHERE status_phase IN ('Pending', 'Running')
ORDER BY project_name, name;

-- Joined through the batch so that a name alone cannot read another
-- Project's rows.
-- name: ListAnalysisRunBatchTargets :many
SELECT recorded.*
FROM analysis_run_batch_targets AS recorded
JOIN analysis_run_batches AS batch ON batch.id = recorded.analysis_run_batch_id
WHERE batch.project_name = sqlc.arg(project_name)
    AND batch.name = sqlc.arg(name)
ORDER BY recorded.target_name;

-- Writes the batch's status and the given Targets' rows in one statement.
--
-- A non-null id or updated_at is a precondition: when it fails, nothing is
-- written and no row is returned. updated_at is the row's version, so every
-- write advances it.
--
-- The four target_* arrays are parallel, one element per Target to write.
-- started_at is set when a Target first has an AnalysisRun and finished_at
-- when it first has a terminal phase.
-- name: UpdateAnalysisRunBatchStatus :one
WITH batch AS (
    UPDATE analysis_run_batches SET
        status_phase = sqlc.arg(status_phase)::text,
        status_message = sqlc.arg(status_message)::text,
        status_started_at = sqlc.narg(status_started_at)::timestamptz,
        status_finished_at = sqlc.narg(status_finished_at)::timestamptz,
        updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
    WHERE project_name = sqlc.arg(project_name)
        AND name = sqlc.arg(name)
        AND (sqlc.narg(id)::uuid IS NULL OR id = sqlc.narg(id))
        AND (
            sqlc.narg(updated_at)::timestamptz IS NULL
            OR updated_at = sqlc.narg(updated_at)
        )
    RETURNING *
), progress AS (
    UPDATE analysis_run_batch_targets AS recorded SET
        analysis_run_name = observed.analysis_run_name,
        phase = observed.phase,
        message = observed.message,
        started_at = COALESCE(
            recorded.started_at,
            CASE WHEN observed.analysis_run_name <> '' THEN clock_timestamp() END
        ),
        finished_at = COALESCE(
            recorded.finished_at,
            CASE
                WHEN observed.phase IN ('Successful', 'Failed', 'Error', 'Aborted', 'Inconclusive')
                    THEN clock_timestamp()
            END
        )
    FROM batch, (
        -- Several unnest calls in one select list zip the arrays.
        SELECT
            unnest(sqlc.arg(target_names)::text[]) AS target_name,
            unnest(sqlc.arg(target_analysis_run_names)::text[]) AS analysis_run_name,
            unnest(sqlc.arg(target_phases)::text[]) AS phase,
            unnest(sqlc.arg(target_messages)::text[]) AS message
    ) AS observed
    WHERE recorded.analysis_run_batch_id = batch.id
        AND recorded.target_name = observed.target_name
)
SELECT * FROM batch;

-- Records a request to abort an AnalysisRunBatch that has not finished and
-- returns the row. One that has finished is left alone and no row is
-- returned. The first request is kept.
--
-- A Pending one has created no AnalysisRuns, so it ends here as Aborted. A
-- Running one keeps its status for the reconciler to end. Either way the
-- version advances, so a status computed before the request cannot be
-- written over it.
-- name: AbortAnalysisRunBatch :one
UPDATE analysis_run_batches SET
    abort_requested_at = COALESCE(abort_requested_at, clock_timestamp()),
    abort_requested_by = CASE
        WHEN abort_requested_at IS NULL THEN sqlc.arg(requested_by)::text
        ELSE abort_requested_by
    END,
    status_phase = CASE
        WHEN status_phase = 'Pending' THEN 'Aborted'
        ELSE status_phase
    END,
    status_message = CASE
        WHEN status_phase = 'Pending' THEN sqlc.arg(status_message)::text
        ELSE status_message
    END,
    status_finished_at = CASE
        WHEN status_phase = 'Pending' THEN clock_timestamp()
        ELSE status_finished_at
    END,
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE project_name = sqlc.arg(project_name)
    AND name = sqlc.arg(name)
    AND status_phase IN ('Pending', 'Running')
RETURNING *;

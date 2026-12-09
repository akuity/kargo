-- VerificationRollouts are addressed by Project name and VerificationRollout
-- name everywhere, in the database as outside it.

-- Inserts the VerificationRollout and the Targets it verifies in one
-- statement, and asks the Stage's older open ones to abort.
--
-- The Stage's mirrored row supplies the id the new row references, so that
-- it is deleted with the Stage. A Stage the mirror has not recorded has no
-- row, so nothing is inserted and nothing is returned. When stage_id is
-- given, the row must be that Stage's: a Stage deleted and created again
-- has a new UID, and until the mirror replaces the old Stage's row a
-- VerificationRollout of the new Stage attached to it would be deleted with
-- it. Such a row counts as no row.
--
-- created_at is read from the clock as the statement runs, not taken from
-- the transaction's start. A Stage's latest VerificationRollout is the one
-- created last, and this statement supersedes the ones it can see, so the
-- one it inserts must sort after them even when its transaction began
-- before they were created.
--
-- The snapshot CTE records one row per Target id given, taking each Target's
-- name from its own row in the same Project. An id with no such row yields a
-- NULL name, which the column refuses, so a Target that no longer exists, or
-- is another Project's, fails the whole create. (An INSERT in a
-- data-modifying CTE always runs, even though the outer SELECT reads only
-- from rollout.)
--
-- The superseded CTE is why a Stage tracks one verification at a time: the
-- one it created last. An older one the Stage stopped tracking would
-- otherwise keep creating AnalysisRuns nobody reads. As for any abort
-- request, a Pending one ends here as Aborted and a Running one is left for
-- the reconciler to stop, and a request already recorded is kept. The
-- statement reads the table as it was when it began, so it does not see the
-- row it inserts, and two creates for one Stage that overlap do not see each
-- other's: both rows stay open. Only the Stage's own controller creates
-- these, one reconcile at a time, so that takes a second writer.
-- name: CreateVerificationRollout :one
WITH stage AS (
    SELECT id AS stage_id, clock_timestamp() AS created_at FROM stages
    WHERE project_name = sqlc.arg(project_name)::text
        AND name = sqlc.arg(stage_name)::text
        AND (sqlc.narg(stage_id)::text IS NULL OR id = sqlc.narg(stage_id)::text)
), superseded AS (
    UPDATE verification_rollouts AS older SET
        abort_requested_at = COALESCE(older.abort_requested_at, clock_timestamp()),
        abort_requested_by = CASE
            WHEN older.abort_requested_at IS NULL THEN sqlc.arg(created_by)::text
            ELSE older.abort_requested_by
        END,
        status_phase = CASE
            WHEN older.status_phase = 'Pending' THEN 'Aborted'
            ELSE older.status_phase
        END,
        status_message = CASE
            WHEN older.status_phase = 'Pending' THEN sqlc.arg(superseded_message)::text
            ELSE older.status_message
        END,
        status_finished_at = CASE
            WHEN older.status_phase = 'Pending' THEN clock_timestamp()
            ELSE older.status_finished_at
        END,
        updated_at = GREATEST(clock_timestamp(), older.updated_at + interval '1 microsecond')
    FROM stage
    WHERE older.stage_id = stage.stage_id
        AND older.status_phase IN ('Pending', 'Running')
), rollout AS (
    INSERT INTO verification_rollouts (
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
    INSERT INTO verification_rollout_targets (verification_rollout_id, target_name, target_id)
    SELECT rollout.id, targets.name, requested.id
    FROM rollout
    CROSS JOIN unnest(sqlc.arg(target_ids)::uuid[]) AS requested (id)
    LEFT JOIN targets
        ON targets.id = requested.id AND targets.project_name = rollout.project_name
)
SELECT * FROM rollout;

-- name: GetVerificationRollout :one
SELECT * FROM verification_rollouts
WHERE project_name = sqlc.arg(project_name) AND name = sqlc.arg(name);

-- A Project or a Stage may have had any number of VerificationRollouts, so
-- none of the lists below is unbounded: each reads a page of at most
-- page_size rows from an index, newest first, and a caller wanting more asks
-- again from where the page ended. Bounds are compared with COALESCE rather
-- than an IS NULL test so that the index serves them whether or not a bound
-- is given. A Stage's are keyed by its row's id, which each list of them
-- finds by the Stage's name first; a Stage the mirror has not recorded has
-- none.

-- A page of a Project's VerificationRollouts: those created before the given
-- one, or the newest when none is given.
-- name: ListProjectVerificationRollouts :many
SELECT * FROM verification_rollouts
WHERE project_name = sqlc.arg(project_name)
    AND (created_at, id) < (
        COALESCE(sqlc.narg(before_created_at)::timestamptz, 'infinity'::timestamptz),
        COALESCE(sqlc.narg(before_id)::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid)
    )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- A page of a Stage's VerificationRollouts, as
-- ListProjectVerificationRollouts.
-- name: ListStageVerificationRollouts :many
SELECT * FROM verification_rollouts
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

-- A page of a Stage's VerificationRollouts of one FreightCollection, as
-- ListProjectVerificationRollouts. The first row of the first page is the
-- Stage's latest verification of that collection.
-- name: ListStageVerificationRolloutsOfFreightCollection :many
SELECT * FROM verification_rollouts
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

-- The keys of every VerificationRollout not yet in a terminal phase, for the
-- reconciler's boot relist and resync. The predicate matches the partial
-- index verification_rollouts_open_idx.
-- name: ListOpenVerificationRollouts :many
SELECT project_name, name FROM verification_rollouts
WHERE status_phase IN ('Pending', 'Running')
ORDER BY project_name, name;

-- The Targets of the named VerificationRollout, with what has become of
-- each, in Target name order. The rows are found through the Project's own
-- VerificationRollout, so a name is not enough to read another Project's.
-- One that does not exist has no rows.
-- name: ListVerificationRolloutTargets :many
SELECT recorded.*
FROM verification_rollout_targets AS recorded
JOIN verification_rollouts AS rollout ON rollout.id = recorded.verification_rollout_id
WHERE rollout.project_name = sqlc.arg(project_name)
    AND rollout.name = sqlc.arg(name)
ORDER BY recorded.target_name;

-- Writes the VerificationRollout's status and, in the same statement, what
-- has become of the Targets given. Both or neither: a Target's row is never
-- written under a status that was not.
--
-- updated_at doubles as the row's version, so it must grow with every write
-- to a row even across a clock step or two writes in one microsecond. A
-- non-null id or updated_at is a precondition; a row that fails one is left
-- alone, as are its Targets, and nothing is returned. Every write of a
-- Target's row goes through here, so the version covers the Targets too: a
-- reader who saw the Targets at one version cannot overwrite what was
-- written at a later one.
--
-- The Targets are given as four arrays of equal length: names, and for each
-- the AnalysisRun, phase and message to record. A caller gives only the
-- Targets that changed, possibly none. A name that is not one of the
-- VerificationRollout's Targets matches nothing. The times are set here, not
-- given: started_at when a row first has an AnalysisRun, finished_at when it
-- first has a terminal phase, and neither changes afterwards.
-- name: UpdateVerificationRolloutStatus :one
WITH rollout AS (
    UPDATE verification_rollouts SET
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
    UPDATE verification_rollout_targets AS recorded SET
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
    FROM rollout, (
        -- Set-returning functions in one select list advance together,
        -- which zips the arrays.
        SELECT
            unnest(sqlc.arg(target_names)::text[]) AS target_name,
            unnest(sqlc.arg(target_analysis_run_names)::text[]) AS analysis_run_name,
            unnest(sqlc.arg(target_phases)::text[]) AS phase,
            unnest(sqlc.arg(target_messages)::text[]) AS message
    ) AS observed
    WHERE recorded.verification_rollout_id = rollout.id
        AND recorded.target_name = observed.target_name
)
SELECT * FROM rollout;

-- Records a request to abort the VerificationRollout and returns the row as
-- it now stands. Only one that has not finished can be aborted; one that has
-- is left alone and nothing is returned. The first request is kept: a second
-- leaves who asked and when as they were.
--
-- A Pending one has created no AnalysisRuns, so it ends here, as Aborted with
-- the given message, never having started. A Running one keeps its status,
-- which the reconciler owns: it acts on the request. Every SET expression
-- reads the row as it was before the update. The version advances either
-- way, so a reconciler that read the row before the request cannot write
-- over it.
-- name: AbortVerificationRollout :one
UPDATE verification_rollouts SET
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

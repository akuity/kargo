-- Freight is soft-deletable, most queries must set deleted_at IS NULL
-- Watch queries are an exception.

-- name: CreateFreight :one
INSERT INTO freight (
    project_name,
    name,
    alias,
    origin_kind,
    origin_name,
    artifacts_data,
    discovered_at,
    metadata
)
VALUES (
    sqlc.arg(project_name)::text,
    sqlc.arg(name)::text,
    sqlc.narg(alias)::text,
    sqlc.arg(origin_kind)::text,
    sqlc.arg(origin_name)::text,
    sqlc.arg(artifacts_data)::text,
    COALESCE(sqlc.narg(discovered_at)::timestamptz, CURRENT_TIMESTAMP),
    sqlc.arg(metadata)::jsonb
)
RETURNING *;

-- name: GetFreight :one
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name) AND name = sqlc.arg(name) AND deleted_at IS NULL;

-- name: GetFreightByAlias :one
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name) AND alias = sqlc.arg(alias) AND deleted_at IS NULL;

-- List freight from project ignoring deleted
-- name: ListProjectFreight :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND deleted_at IS NULL
ORDER BY name;

-- List freight from project for watch, returns freight updated or deleted since continue_time
-- This is the only query returning deleted freight ATM
-- name: ListProjectFreightForWatch :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND GREATEST(updated_at, deleted_at) > sqlc.arg(continue_time)
ORDER BY GREATEST(updated_at, deleted_at);

-- The Freight that originated from one Origin, newest first.
-- name: ListOriginFreight :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND origin_kind = sqlc.arg(origin_kind)
    AND origin_name = sqlc.arg(origin_name)
    AND deleted_at IS NULL
ORDER BY discovered_at DESC, id DESC;

-- ===
-- List queries based on stage relation tables:
-- ===

-- name: ListFreightCurrentlyInStage :many
SELECT freight.* FROM freight
JOIN freight_stages ON freight_stages.freight_id = freight.id
WHERE freight_stages.project_name = sqlc.arg(project_name)
    AND freight_stages.stage_name = sqlc.arg(stage_name)
    AND freight.deleted_at IS NULL
    AND freight_stages.current_since IS NOT NULL
ORDER BY freight.name;

-- ===
-- Updating freight fields:
-- ===

-- name: UpdateFreightAlias :one
UPDATE freight SET
    alias = sqlc.narg(alias)::text,
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE project_name = sqlc.arg(project_name)
    AND name = sqlc.arg(name)
    AND deleted_at IS NULL
RETURNING *;

-- Merges the given keys into the Freight's status metadata, replacing the
-- values of keys it already has and leaving its other keys alone.
-- name: MergeFreightMetadata :one
UPDATE freight SET
    metadata = metadata || sqlc.arg(metadata)::jsonb,
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE project_name = sqlc.arg(project_name) AND name = sqlc.arg(name) AND deleted_at IS NULL
RETURNING *;

-- name: DeleteFreight :execrows
UPDATE freight SET
    deleted_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE project_name = sqlc.arg(project_name)
    AND name = sqlc.arg(name)
    AND deleted_at IS NULL;

-- ===
-- Queries to render freight status including stages status
-- ===

-- The Stage records of the given pieces of Freight.
-- name: ListFreightStages :many
SELECT
    *
    FROM freight_stages
WHERE freight_id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY freight_id, stage_name;

-- ===
-- Modifying stages status tables
-- Each modification updates the freight updated_at to make it watchable
--
-- Each of the writes below finds the Freight by its names. One that does not
-- exist is not written to, and nothing is affected.
--
-- ===

-- name: AddFreightCurrentStage :one
WITH add_current AS (
    INSERT INTO freight_stages (freight_id, project_name, stage_name, current_since)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(current_since)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name)
    DO UPDATE SET
        current_since = EXCLUDED.current_since
    WHERE
        freight_stages.current_since IS NULL
    RETURNING freight_id, freight_stages.verified_at
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM add_current
WHERE id = add_current.freight_id
RETURNING sqlc.embed(freight), add_current.verified_at;

-- Marks freight as no longer current for stage.
-- If verified_at is not null, raises the longest soak to the time it spent in current.
-- name: RemoveFreightCurrentStage :execrows
WITH remove_current AS (
    UPDATE freight_stages SET
        current_since = NULL,
        longest_soak = CASE
            WHEN verified_at IS NOT NULL
                THEN GREATEST(longest_soak, sqlc.arg(sync_time)::timestamptz - current_since)
            ELSE longest_soak
        END
    WHERE freight_stages.freight_id = (
        SELECT id FROM freight
        WHERE freight.project_name = sqlc.arg(project_name)
            AND freight.name = sqlc.arg(name)
            AND freight.deleted_at IS NULL
    )
    AND freight_stages.stage_name = sqlc.arg(stage_name)
    AND freight_stages.current_since IS NOT NULL
    RETURNING freight_id
)
UPDATE freight SET
  updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM remove_current
WHERE id = remove_current.freight_id;

-- name: AddFreightVerifiedStage :one
WITH add_verified AS (
    INSERT INTO freight_stages (freight_id, project_name, stage_name, verified_at)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(verified_at)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name)
    DO UPDATE SET
        verified_at = EXCLUDED.verified_at
    WHERE
        freight_stages.verified_at IS NULL
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM add_verified
WHERE id = add_verified.freight_id
RETURNING freight.*;

-- name: AddFreightApprovedStage :execrows
WITH approve_stage AS (
    INSERT INTO freight_stages (freight_id, project_name, stage_name, approved_at)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(approved_at)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name)
    DO UPDATE SET
        approved_at = EXCLUDED.approved_at
    WHERE
        freight_stages.approved_at IS NULL
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM approve_stage
WHERE id = approve_stage.freight_id;

-- name: ClearStageFreight :exec
WITH remove_stages AS (
    DELETE FROM freight_stages
    WHERE freight_stages.project_name = sqlc.arg(project_name)
        AND freight_stages.stage_name = sqlc.arg(stage_name)
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE id IN (
    SELECT freight_id FROM remove_stages
) AND freight.deleted_at IS NULL;

-- name: ImportFreight :execrows
INSERT INTO freight (
    project_name,
    name,
    alias,
    origin_kind,
    origin_name,
    artifacts_data,
    discovered_at,
    created_at,
    metadata
)
SELECT
    sqlc.arg(project_name)::text,
    sqlc.arg(name)::text,
    sqlc.narg(alias)::text,
    sqlc.arg(origin_kind)::text,
    sqlc.arg(origin_name)::text,
    sqlc.arg(artifacts_data)::text,
    sqlc.arg(discovered_at)::timestamptz,
    sqlc.arg(created_at)::timestamptz,
    sqlc.arg(metadata)::jsonb
WHERE EXISTS (
    SELECT 1
    FROM k8s_migrations
    WHERE k8s_migrations.resource = 'freight' AND k8s_migrations.status = 'in_progress'
)
RETURNING id;

-- name: ImportFreightStage :execrows
INSERT INTO freight_stages (
    freight_id,
    project_name,
    stage_name,
    current_since,
    approved_at,
    verified_at,
    longest_soak
)
SELECT
    freight.id,
    freight.project_name,
    sqlc.arg(stage_name)::text,
    sqlc.narg(current_since)::timestamptz,
    sqlc.narg(approved_at)::timestamptz,
    sqlc.narg(verified_at)::timestamptz,
    sqlc.arg(longest_soak)::interval
FROM freight
WHERE freight.project_name = sqlc.arg(project_name)
    AND freight.name = sqlc.arg(name)
    AND freight.deleted_at IS NULL
    AND EXISTS (
        SELECT 1
        FROM k8s_migrations
        WHERE k8s_migrations.resource = 'freight' AND k8s_migrations.status = 'in_progress'
    )
RETURNING freight_id;

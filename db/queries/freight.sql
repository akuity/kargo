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
JOIN freight_current_stages ON freight_current_stages.freight_id = freight.id
WHERE freight_current_stages.project_name = sqlc.arg(project_name)
    AND freight_current_stages.stage_name = sqlc.arg(stage_name)
    AND freight.deleted_at IS NULL
ORDER BY freight.name;

-- name: ListFreightVerifiedInStage :many
SELECT freight.* FROM freight
JOIN freight_verified_stages ON freight_verified_stages.freight_id = freight.id
WHERE freight_verified_stages.project_name = sqlc.arg(project_name)
    AND freight_verified_stages.stage_name = sqlc.arg(stage_name)
    AND freight.deleted_at IS NULL
ORDER BY freight.name;

-- name: ListFreightApprovedForStage :many
SELECT freight.* FROM freight
JOIN freight_approved_stages ON freight_approved_stages.freight_id = freight.id
WHERE freight_approved_stages.project_name = sqlc.arg(project_name)
    AND freight_approved_stages.stage_name = sqlc.arg(stage_name)
    AND freight.deleted_at IS NULL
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

-- The Stage records of the given pieces of Freight, in Stage name order
-- within each piece.
-- name: ListFreightCurrentStages :many
SELECT * FROM freight_current_stages
WHERE freight_id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY freight_id, stage_name;

-- name: ListFreightVerifiedStages :many
SELECT * FROM freight_verified_stages
WHERE freight_id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY freight_id, stage_name;

-- name: ListFreightApprovedStages :many
SELECT * FROM freight_approved_stages
WHERE freight_id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY freight_id, stage_name;

-- ===
-- Modifying stages status tables
-- Each modification updates the freight updated_at to make it watchable
--
-- Each of the writes below finds the Freight by its names. One that does not
-- exist is not written to, and nothing is affected.
--
-- Recording a Stage the Freight already has a record of keeps the record as
-- it was: the Freight entered the Stage, was verified in it, or was
-- approved for it when it first did.
-- ===

-- name: AddFreightCurrentStage :execrows
WITH add_current AS (
    INSERT INTO freight_current_stages (freight_id, project_name, stage_name, since)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(since)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name) DO NOTHING
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM add_current
WHERE id = add_current.freight_id;

-- name: RemoveFreightCurrentStage :execrows
WITH delete_current AS (
    DELETE FROM freight_current_stages
    WHERE freight_id = (
        SELECT id FROM freight
        WHERE freight.project_name = sqlc.arg(project_name)
            AND freight.name = sqlc.arg(name)
            AND freight.deleted_at IS NULL
    )
    AND stage_name = sqlc.arg(stage_name)
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM delete_current
WHERE id = delete_current.freight_id;

-- name: AddFreightVerifiedStage :execrows
WITH add_verified AS (
    INSERT INTO freight_verified_stages (freight_id, project_name, stage_name, verified_at)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(verified_at)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name) DO NOTHING
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM add_verified
WHERE id = add_verified.freight_id;

-- Raises the longest soak recorded for a Stage the Freight has been verified in to the given one, if it is longer.
-- NOTE: this query is followed by RemoveFreightCurrentStage and cause double bump to updated_at, which is fine
-- we could skip that, but keeping it for consistency.
-- name: RemoveFreightCurrentStageUpdateLongestSoak :execrows
WITH target_freight AS (
  SELECT id FROM freight
  WHERE freight.project_name = sqlc.arg(project_name)
      AND freight.name = sqlc.arg(name)
      AND freight.deleted_at IS NULL
),
update_soak AS (
  UPDATE freight_verified_stages SET
      longest_soak = GREATEST(longest_soak, sqlc.arg(longest_soak)::interval)
  WHERE freight_verified_stages.freight_id = (SELECT id FROM target_freight)
      AND freight_verified_stages.stage_name = sqlc.arg(stage_name)
  RETURNING freight_id
),
delete_current AS (
  DELETE FROM freight_current_stages
  WHERE freight_current_stages.freight_id = (SELECT id FROM target_freight)
      AND freight_current_stages.stage_name = sqlc.arg(stage_name)
  RETURNING freight_id
)
UPDATE freight SET
  updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE id IN (
  SELECT freight_id FROM update_soak
  UNION
  SELECT freight_id FROM delete_current
);

-- name: AddFreightApprovedStage :execrows
WITH approve_stage AS (
    INSERT INTO freight_approved_stages (freight_id, project_name, stage_name, approved_at)
    SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(approved_at)::timestamptz
    FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
    ON CONFLICT (freight_id, stage_name) DO NOTHING
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
FROM approve_stage
WHERE id = approve_stage.freight_id;

-- Removes every record of a Stage from the Project's Freight: which of it is
-- in the Stage, verified in it, or approved for it. A data-modifying CTE
-- always runs, so all three are removed in the one statement.
-- name: ClearStageFreight :exec
WITH current_stages AS (
    DELETE FROM freight_current_stages
    WHERE freight_current_stages.project_name = sqlc.arg(project_name)
        AND freight_current_stages.stage_name = sqlc.arg(stage_name)
    RETURNING freight_id
), verified_stages AS (
    DELETE FROM freight_verified_stages
    WHERE freight_verified_stages.project_name = sqlc.arg(project_name)
        AND freight_verified_stages.stage_name = sqlc.arg(stage_name)
    RETURNING freight_id
), approved_stages AS (
    DELETE FROM freight_approved_stages
    WHERE freight_approved_stages.project_name = sqlc.arg(project_name)
        AND freight_approved_stages.stage_name = sqlc.arg(stage_name)
    RETURNING freight_id
)
UPDATE freight SET
    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE id IN (
    SELECT freight_id FROM current_stages
    UNION SELECT freight_id FROM verified_stages
    UNION SELECT freight_id FROM approved_stages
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
    COALESCE(sqlc.narg(discovered_at)::timestamptz, CURRENT_TIMESTAMP),
    sqlc.arg(created_at)::timestamptz,
    sqlc.arg(metadata)::jsonb
WHERE EXISTS (
    SELECT 1
    FROM k8s_migrations
    WHERE k8s_migrations.resource = 'freight' AND k8s_migrations.status = 'in_progress'
)
RETURNING id;

-- name: ImportFreightCurrentStage :execrows
INSERT INTO freight_current_stages (freight_id, project_name, stage_name, since)
SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(since)::timestamptz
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

-- name: ImportFreightVerifiedStage :execrows
INSERT INTO freight_verified_stages (
    freight_id,
    project_name,
    stage_name,
    verified_at,
    longest_soak
)
SELECT
    freight.id,
    freight.project_name,
    sqlc.arg(stage_name)::text,
    sqlc.arg(verified_at)::timestamptz,
    sqlc.narg(longest_soak)::interval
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

-- name: ImportFreightApprovedStage :execrows
INSERT INTO freight_approved_stages (freight_id, project_name, stage_name, approved_at)
SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(approved_at)::timestamptz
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

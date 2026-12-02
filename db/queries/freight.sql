-- Freight is addressed by Project name and Freight name everywhere, in the
-- database as outside it.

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
    sqlc.arg(discovered_at)::timestamptz,
    sqlc.arg(metadata)::jsonb
)
RETURNING *;

-- The mirrored Project of the given name, for writers that check it exists
-- before writing Freight to it.
-- name: GetProject :one
SELECT * FROM projects WHERE name = sqlc.arg(name);

-- name: GetFreight :one
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name) AND name = sqlc.arg(name) AND deleted_at IS NULL;

-- name: GetFreightByAlias :one
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name) AND alias = sqlc.arg(alias) AND deleted_at IS NULL;

-- The named Freight of a Project, for a reader that already knows which
-- pieces it wants. Names that do not exist are simply absent from the result.
-- name: ListFreightByName :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND name = ANY(sqlc.arg(names)::text[])
    AND deleted_at IS NULL
ORDER BY name;

-- List without continue_time does not return deleted freight
-- name: ListProjectFreight :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND deleted_at IS NULL
ORDER BY name;

-- List with continue_time returns freight deleted since continue_time
-- name: ListProjectFreightNext :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND GREATEST(updated_at, deleted_at) > sqlc.arg(continue_time)
ORDER BY GREATEST(updated_at, deleted_at);

-- The Freight that originated from one Warehouse, or other origin, newest
-- first.
-- name: ListOriginFreight :many
SELECT * FROM freight
WHERE project_name = sqlc.arg(project_name)
    AND origin_kind = sqlc.arg(origin_kind)
    AND origin_name = sqlc.arg(origin_name)
    AND deleted_at IS NULL
ORDER BY discovered_at DESC, id DESC;

-- The Freight currently in a Stage, verified in it, or approved for it, by
-- name.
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

-- Each of the writes below finds the Freight by its names. One that does not
-- exist is not written to, and nothing is affected.
--
-- Recording a Stage the Freight already has a record of keeps the record as
-- it was: the Freight entered the Stage, was verified in it, or was
-- approved for it when it first did.

-- name: AddFreightCurrentStage :execrows
INSERT INTO freight_current_stages (freight_id, project_name, stage_name, since)
SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(since)::timestamptz
FROM freight
WHERE freight.project_name = sqlc.arg(project_name)
    AND freight.name = sqlc.arg(name)
    AND freight.deleted_at IS NULL
ON CONFLICT (freight_id, stage_name) DO NOTHING;

-- name: RemoveFreightCurrentStage :execrows
DELETE FROM freight_current_stages
WHERE freight_id = (
    SELECT id FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
)
    AND stage_name = sqlc.arg(stage_name);

-- name: AddFreightVerifiedStage :execrows
INSERT INTO freight_verified_stages (freight_id, project_name, stage_name, verified_at)
SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(verified_at)::timestamptz
FROM freight
WHERE freight.project_name = sqlc.arg(project_name)
    AND freight.name = sqlc.arg(name)
    AND freight.deleted_at IS NULL
ON CONFLICT (freight_id, stage_name) DO NOTHING;

-- Raises the longest soak recorded for a Stage the Freight has been verified
-- in to the given one, if it is longer.
-- name: UpdateFreightVerifiedStageLongestSoak :execrows
UPDATE freight_verified_stages SET
    longest_soak = GREATEST(longest_soak, sqlc.arg(longest_soak)::interval)
WHERE freight_id = (
    SELECT id FROM freight
    WHERE freight.project_name = sqlc.arg(project_name)
        AND freight.name = sqlc.arg(name)
        AND freight.deleted_at IS NULL
)
    AND stage_name = sqlc.arg(stage_name);

-- name: AddFreightApprovedStage :execrows
INSERT INTO freight_approved_stages (freight_id, project_name, stage_name, approved_at)
SELECT freight.id, freight.project_name, sqlc.arg(stage_name)::text, sqlc.arg(approved_at)::timestamptz
FROM freight
WHERE freight.project_name = sqlc.arg(project_name)
    AND freight.name = sqlc.arg(name)
    AND freight.deleted_at IS NULL
ON CONFLICT (freight_id, stage_name) DO NOTHING;

-- Removes every record of a Stage from the Project's Freight: which of it is
-- in the Stage, verified in it, or approved for it. A data-modifying CTE
-- always runs, so all three are removed in the one statement.
-- name: ClearStageFreight :exec
WITH current_stages AS (
    DELETE FROM freight_current_stages
    WHERE freight_current_stages.project_name = sqlc.arg(project_name)
        AND freight_current_stages.stage_name = sqlc.arg(stage_name)
), verified_stages AS (
    DELETE FROM freight_verified_stages
    WHERE freight_verified_stages.project_name = sqlc.arg(project_name)
        AND freight_verified_stages.stage_name = sqlc.arg(stage_name)
)
DELETE FROM freight_approved_stages
WHERE freight_approved_stages.project_name = sqlc.arg(project_name)
    AND freight_approved_stages.stage_name = sqlc.arg(stage_name);

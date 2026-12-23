-- +goose Up

-- The name is derived from the Freight's contents, so it is unique within
-- the Project, and fixed, like the origin and the artifacts, for the row's
-- lifetime.
CREATE TABLE freight (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_name TEXT NOT NULL,
    name TEXT NOT NULL,
    -- NULL until one is assigned.
    alias TEXT CHECK (alias <> ''),
    origin_kind TEXT NOT NULL CHECK (origin_kind <> ''),
    origin_name TEXT NOT NULL CHECK (origin_name <> ''),
    -- The artifacts the Freight carries -- its commits, images, charts and
    -- other artifacts -- rendered as JSON by whoever writes the row.
    -- Since artifacts are not part of any query and fixed for a lifetime of
    -- a freight, they can be completely opaque to the database.
    artifacts_data TEXT NOT NULL,
    discovered_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at TIMESTAMPTZ NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    CONSTRAINT freight_project_name_fkey
        FOREIGN KEY (project_name) REFERENCES projects (name) ON DELETE CASCADE,
    -- Foreign key to reference freight from stage status tables
    CONSTRAINT freight_id_project_name_key UNIQUE (id, project_name)
);


-- Unique indexes are partial to filter out deleted freight
CREATE UNIQUE INDEX freight_project_name_name_idx ON freight (project_name, name) WHERE deleted_at IS NULL;
-- Alias is nullable, however NULLs are distinct in postgres
CREATE UNIQUE INDEX freight_alias_idx ON freight (project_name, alias) WHERE deleted_at IS NULL;

-- Index to track changed freight. updated_at for live freight, deleted_at for soft-deleted.
CREATE INDEX freight_project_changed_at_idx
      ON freight (project_name, (GREATEST(updated_at, deleted_at)));

-- A Warehouse's Freight, newest first.
CREATE INDEX freight_origin_idx
    ON freight (project_name, origin_kind, origin_name, discovered_at) WHERE deleted_at IS NULL;

-- The Freight's records of Stages: the Stages it is currently in, has been
-- verified in, and has been approved for, one row per Stage.
-- TODO: A Stage is named rather than referenced, currently stages cleanup references
-- manually in the reconciler, we might change that in the future.
-- Since freight is scoped by project, freight_id and stage
-- are sufficient to pick a record (without necessary clarifying project_name).

CREATE TABLE freight_stages (
    freight_id UUID NOT NULL,
    project_name TEXT NOT NULL,
    stage_name TEXT NOT NULL CHECK (stage_name <> ''),
    -- NULL if freight is not current in the stage
    current_since TIMESTAMPTZ,
    -- NULL if freight is not verified for the stage
    verified_at TIMESTAMPTZ,
    longest_soak INTERVAL NOT NULL DEFAULT interval '0' CHECK (longest_soak >= interval '0'),
    -- NULL if freight is not explicitly approved for the stage
    approved_at TIMESTAMPTZ,
    PRIMARY KEY (freight_id, stage_name),
    CONSTRAINT freight_stages_freight_fkey
        FOREIGN KEY (freight_id, project_name)
        REFERENCES freight (id, project_name) ON DELETE CASCADE
);

CREATE INDEX freight_stages_stage_idx
    ON freight_stages (project_name, stage_name);

-- +goose Down
DROP TABLE freight_stages;
DROP TABLE freight;

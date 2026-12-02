-- +goose Up

-- Freight is authored in the database rather than mirrored from Kubernetes,
-- so it carries updated_at rather than synced_at. A piece of Freight
-- references the mirrored row of its Project, so it can only be written to
-- a Project that exists, and deleting the Project deletes its Freight.
--
-- The name is derived from the Freight's contents, so it is unique within
-- the Project, and fixed, like the origin and the artifacts, for the row's
-- lifetime. The alias is a second, human-friendly name, unique across all
-- Projects, and may change.
CREATE TABLE freight (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_name TEXT NOT NULL,
    name TEXT NOT NULL,
    -- NULL until one is assigned.
    alias TEXT CHECK (alias <> ''),
    -- What the Freight originated from: at present, always a Warehouse,
    -- named within the Project.
    origin_kind TEXT NOT NULL CHECK (origin_kind <> ''),
    origin_name TEXT NOT NULL CHECK (origin_name <> ''),
    -- The artifacts the Freight carries -- its commits, images, charts and
    -- other artifacts -- rendered as JSON by whoever writes the row. What an
    -- artifact holds is the API's to say, and nothing here reads into it, so
    -- the rendering is kept as text, exactly as written.
    artifacts_data TEXT NOT NULL,
    discovered_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at TIMESTAMPTZ NULL,
    -- The Freight's status.metadata: arbitrary JSON values by key. Which
    -- Stages the Freight is in, verified in or approved for is recorded in
    -- the tables below.
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    CONSTRAINT freight_project_name_fkey
        FOREIGN KEY (project_name) REFERENCES projects (name) ON DELETE CASCADE,
    -- A foreign key must reference a unique key. The id alone is one, so
    -- this one adds nothing but the target of the references below, which
    -- hold each Stage record to its Freight's Project.
    CONSTRAINT freight_id_project_name_key UNIQUE (id, project_name)
);


-- Unique indexes are partial to filter out deleted freight
CREATE UNIQUE INDEX freight_project_name_name_idx ON freight (project_name, name) WHERE deleted_at IS NULL;
-- NULLs are distinct, so any number of pieces of Freight may have none.
-- TODO: Alias is unique per-cluster right now. We can make it per-project in the future
CREATE UNIQUE INDEX freight_alias_idx ON freight (alias) WHERE deleted_at IS NULL;

-- Index to track changed freight. updated_at for live freight, deleted_at for soft-deleted.
CREATE INDEX freight_project_changed_at_idx
      ON freight (project_name, (GREATEST(updated_at, deleted_at)));

-- A Warehouse's Freight, newest first.
CREATE INDEX freight_origin_idx
    ON freight (project_name, origin_kind, origin_name, discovered_at) WHERE deleted_at IS NULL;

-- The Freight's records of Stages: the Stages it is currently in, has been
-- verified in, and has been approved for, one row per Stage in each. A
-- Stage is named rather than referenced, as by a Promotion: the record of
-- what was verified in or approved for a Stage outlives the Stage's row,
-- and a Stage the mirror has not recorded may still be named. Each row
-- carries its Freight's Project, so that a Stage's Freight is found by the
-- Stage's names alone.

-- The Stages a piece of Freight is currently in, and since when.
CREATE TABLE freight_current_stages (
    freight_id UUID NOT NULL,
    project_name TEXT NOT NULL,
    stage_name TEXT NOT NULL CHECK (stage_name <> ''),
    since TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (freight_id, stage_name),
    CONSTRAINT freight_current_stages_freight_fkey
        FOREIGN KEY (freight_id, project_name)
        REFERENCES freight (id, project_name) ON DELETE CASCADE
);

CREATE INDEX freight_current_stages_stage_idx
    ON freight_current_stages (project_name, stage_name);

-- The Stages a piece of Freight has been verified in. longest_soak is the
-- longest time the Freight was continuously in the Stage, as of the last
-- time it left; NULL until it first has.
CREATE TABLE freight_verified_stages (
    freight_id UUID NOT NULL,
    project_name TEXT NOT NULL,
    stage_name TEXT NOT NULL CHECK (stage_name <> ''),
    verified_at TIMESTAMPTZ NOT NULL,
    longest_soak INTERVAL CHECK (longest_soak >= interval '0'),
    PRIMARY KEY (freight_id, stage_name),
    CONSTRAINT freight_verified_stages_freight_fkey
        FOREIGN KEY (freight_id, project_name)
        REFERENCES freight (id, project_name) ON DELETE CASCADE
);

CREATE INDEX freight_verified_stages_stage_idx
    ON freight_verified_stages (project_name, stage_name);

-- The Stages a piece of Freight has been manually approved for.
CREATE TABLE freight_approved_stages (
    freight_id UUID NOT NULL,
    project_name TEXT NOT NULL,
    stage_name TEXT NOT NULL CHECK (stage_name <> ''),
    approved_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (freight_id, stage_name),
    CONSTRAINT freight_approved_stages_freight_fkey
        FOREIGN KEY (freight_id, project_name)
        REFERENCES freight (id, project_name) ON DELETE CASCADE
);

CREATE INDEX freight_approved_stages_stage_idx
    ON freight_approved_stages (project_name, stage_name);

-- +goose Down
DROP TABLE freight_approved_stages;
DROP TABLE freight_verified_stages;
DROP TABLE freight_current_stages;
DROP TABLE freight;

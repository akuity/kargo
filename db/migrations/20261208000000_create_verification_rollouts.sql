-- +goose Up

-- A VerificationRollout verifies the Freight one Stage holds on each of the
-- Targets the Stage governed when the VerificationRollout was created: one
-- AnalysisRun per Target, and one result summarizing them. It is to a
-- verification what a PromotionRollout is to a promotion. Like
-- PromotionRollouts, VerificationRollouts are authored in the database,
-- belong to the Project of that name, and reference their Stage's mirrored
-- row by its id and names, so they are deleted with the Stage.
--
-- The name is <stage>.<ulid>.<short-hash>. What is verified is the Stage's
-- Freight, identified by freight_collection_id, the ID of the Stage's
-- FreightCollection, which is where the Stage records a verification's
-- result. A Stage may verify one collection more than once, so nothing here
-- is unique per collection. stage_name and freight_collection_id are fixed
-- for the VerificationRollout's lifetime.
CREATE TABLE verification_rollouts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_name TEXT NOT NULL,
    name TEXT NOT NULL,
    stage_id TEXT NOT NULL,
    stage_name TEXT NOT NULL,
    freight_collection_id TEXT NOT NULL CHECK (freight_collection_id <> ''),
    -- The Promotion or PromotionRollout that last put the Freight in the
    -- Stage, if its creator said. A note: nothing reads it to decide
    -- anything.
    promotion_name TEXT NOT NULL DEFAULT '',
    -- The instance ID of the Argo Rollouts controller that is to execute the
    -- AnalysisRuns. Only the creator knows it, so it is recorded here for
    -- whatever creates them.
    rollouts_controller_instance_id TEXT NOT NULL DEFAULT '',
    -- The pace, as numbers of Targets: whoever creates the row resolves any
    -- percentage the Stage gives against the Stage's Targets first, as for a
    -- PromotionRollout. A max_concurrent of 0 is no limit; a max_failures of
    -- 0 tolerates none.
    max_concurrent BIGINT NOT NULL DEFAULT 0 CHECK (max_concurrent >= 0),
    max_failures BIGINT NOT NULL DEFAULT 0 CHECK (max_failures >= 0),
    created_by TEXT NOT NULL DEFAULT '',
    -- When the row was inserted, by the clock, not when its transaction
    -- began: a Stage's VerificationRollouts are ordered by it, newest first,
    -- and the newest must be the one created last.
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    -- The status_* columns are the aggregate result, written by the
    -- reconciler. The phases are the ones a Stage records a verification's
    -- result in, so the Stage needs no mapping.
    status_phase TEXT NOT NULL DEFAULT 'Pending' CHECK (
        status_phase IN (
            'Pending', 'Running', 'Successful', 'Failed', 'Error', 'Aborted', 'Inconclusive'
        )
    ),
    status_message TEXT NOT NULL DEFAULT '',
    status_started_at TIMESTAMPTZ,
    status_finished_at TIMESTAMPTZ,
    -- A request to abort, by whom and when. Once recorded it is kept, and a
    -- second one changes nothing. A Pending row has created no AnalysisRuns,
    -- so the statement that records the request ends it as Aborted; a
    -- Running one keeps its status, which the reconciler owns, and the
    -- reconciler acts on the request. Creating a VerificationRollout
    -- requests this of the Stage's older open ones; see
    -- CreateVerificationRollout.
    abort_requested_at TIMESTAMPTZ,
    abort_requested_by TEXT NOT NULL DEFAULT '',
    CONSTRAINT verification_rollouts_project_name_name_key UNIQUE (project_name, name),
    CONSTRAINT verification_rollouts_stage_fkey
        FOREIGN KEY (stage_id, project_name, stage_name)
        REFERENCES stages (id, project_name, name) ON DELETE CASCADE
);

-- A Project's VerificationRollouts are listed newest first, a page at a
-- time.
CREATE INDEX verification_rollouts_created_idx
    ON verification_rollouts (project_name, created_at, id);

-- A Stage's, newest first, and the cascade from the Stage's row.
CREATE INDEX verification_rollouts_stage_idx
    ON verification_rollouts (stage_id, created_at, id);

-- A Stage's verifications of one FreightCollection, newest first. A Stage
-- asks for the newest every time Freight reaches it, and usually there is
-- none, which the Stage's own index could only say by reading the Stage's
-- whole history.
CREATE INDEX verification_rollouts_freight_collection_idx
    ON verification_rollouts (stage_id, freight_collection_id, created_at, id);

-- The VerificationRollouts still in progress: the reconciler's resync
-- relists them, and creating one looks for the Stage's others. However many
-- a Stage has had, few are ever open at once. The predicate must match the
-- queries' word for word.
CREATE INDEX verification_rollouts_open_idx
    ON verification_rollouts (stage_id)
    WHERE status_phase IN ('Pending', 'Running');

-- The Targets a VerificationRollout verifies, with what has become of each:
-- the Stage's Targets when the VerificationRollout was created, one row per
-- Target. The rows are the record of what was verified where, so unlike a
-- PromotionRollout's snapshot a row outlives its Target: it keeps the
-- Target's name, and its reference to the Target's row is cleared when the
-- Target is deleted. Deleting a VerificationRollout removes its rows.
--
-- analysis_run_name is the AnalysisRun verifying the Freight on the Target,
-- empty until one has been created, and phase is that AnalysisRun's phase.
-- A Target whose AnalysisRun could not be created has a phase and no
-- AnalysisRun. started_at is when the AnalysisRun was recorded here and
-- finished_at when a terminal phase was; see
-- UpdateVerificationRolloutStatus, which sets both.
CREATE TABLE verification_rollout_targets (
    verification_rollout_id UUID NOT NULL
        REFERENCES verification_rollouts (id) ON DELETE CASCADE,
    target_name TEXT NOT NULL CHECK (target_name <> ''),
    target_id UUID REFERENCES targets (id) ON DELETE SET NULL,
    analysis_run_name TEXT NOT NULL DEFAULT '',
    phase TEXT NOT NULL DEFAULT '' CHECK (
        phase IN (
            '', 'Pending', 'Running', 'Successful', 'Failed', 'Error', 'Aborted', 'Inconclusive'
        )
    ),
    message TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    PRIMARY KEY (verification_rollout_id, target_name)
);

-- Serves clearing a deleted Target from the rows that reference it.
CREATE INDEX verification_rollout_targets_target_idx
    ON verification_rollout_targets (target_id)
    WHERE target_id IS NOT NULL;

-- +goose Down
DROP TABLE verification_rollout_targets;
DROP TABLE verification_rollouts;

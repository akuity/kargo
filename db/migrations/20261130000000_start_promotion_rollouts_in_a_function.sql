-- +goose Up

-- Starts a PromotionRollout: moves it from Pending to Running, records its
-- FreightCollection, and returns the row as it now stands, or nothing if the
-- rollout was not started. The StartPromotionRollout query is its one caller
-- and says what is written and when; this says why it is a function.
--
-- The collection copies rows from the Stage's previous rollout, so it must
-- be read once every earlier start of the Stage is visible. One statement
-- cannot promise that. At Read Committed a statement reads from a single
-- snapshot, taken as it begins. If its UPDATE then waits for the rollout's
-- row, a start that commits during the wait is not in that snapshot, and the
-- collection is recorded without what that start recorded.
--
-- A function's statements each take a snapshot of their own. The UPDATE runs
-- first. Once it has made the rollout Running,
-- promotion_rollouts_running_key lets no other rollout of the Stage start
-- until this call's transaction ends. The INSERT that follows therefore
-- reads every collection recorded before this start, and none can be added
-- behind it. To its caller the call is still one statement, so both writes
-- take effect or neither does.
--
-- This holds at Read Committed. In a transaction at a stricter isolation
-- level every statement reads the transaction's snapshot, however the
-- statements are arranged.
-- +goose StatementBegin
CREATE FUNCTION start_promotion_rollout(
    p_project_name text,
    p_name text,
    p_id uuid,
    p_updated_at timestamptz,
    p_status_reason text,
    p_status_message text,
    p_status_started_at timestamptz,
    p_status_finished_at timestamptz,
    p_freight_name text,
    p_origin_kind text,
    p_origin_name text,
    p_reference json,
    p_requested_origin_kinds text[],
    p_requested_origin_names text[]
) RETURNS SETOF promotion_rollouts
LANGUAGE plpgsql AS $$
DECLARE
    started promotion_rollouts%ROWTYPE;
BEGIN
    UPDATE promotion_rollouts SET
        status_phase = 'Running',
        status_reason = p_status_reason,
        status_message = p_status_message,
        status_started_at = p_status_started_at,
        status_finished_at = p_status_finished_at,
        updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
    WHERE promotion_rollouts.project_name = p_project_name
        AND promotion_rollouts.name = p_name
        AND (p_id IS NULL OR promotion_rollouts.id = p_id)
        AND (p_updated_at IS NULL OR promotion_rollouts.updated_at = p_updated_at)
        AND promotion_rollouts.status_phase = 'Pending'
        AND promotion_rollouts.freight_name = p_freight_name
    RETURNING * INTO started;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    INSERT INTO promotion_rollout_freight (
        promotion_rollout_id,
        origin_kind,
        origin_name,
        freight_name,
        reference
    )
    SELECT
        started.id,
        collected.origin_kind,
        collected.origin_name,
        collected.freight_name,
        collected.reference
    FROM (
        SELECT
            p_origin_kind AS origin_kind,
            p_origin_name AS origin_name,
            p_freight_name AS freight_name,
            p_reference AS reference
        UNION ALL
        SELECT
            carried.origin_kind,
            carried.origin_name,
            carried.freight_name,
            carried.reference
        FROM promotion_rollout_freight AS carried
        WHERE carried.promotion_rollout_id = (
            SELECT earlier.id
            FROM promotion_rollouts AS earlier
            WHERE earlier.stage_id = started.stage_id
                AND earlier.number < started.number
                AND EXISTS (
                    SELECT 1 FROM promotion_rollout_freight AS recorded
                    WHERE recorded.promotion_rollout_id = earlier.id
                )
            ORDER BY earlier.number DESC
            LIMIT 1
        )
            -- Set-returning functions in one select list advance together,
            -- which zips the arrays.
            AND (carried.origin_kind, carried.origin_name) IN (
                SELECT
                    unnest(p_requested_origin_kinds),
                    unnest(p_requested_origin_names)
            )
            AND (carried.origin_kind, carried.origin_name)
                <> (p_origin_kind, p_origin_name)
    ) AS collected
    WHERE NOT EXISTS (
        SELECT 1 FROM promotion_rollout_freight AS existing
        WHERE existing.promotion_rollout_id = started.id
    );

    RETURN NEXT started;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION start_promotion_rollout;

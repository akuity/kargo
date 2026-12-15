-- name: StartK8sMigration :one
WITH ins AS (
    INSERT INTO k8s_migrations (
        resource,
        status
    )
    VALUES (
        sqlc.arg(resource)::char(255),
        'in_progress'
    )
    ON CONFLICT (resource) DO NOTHING
    RETURNING *
)
SELECT * FROM ins
UNION ALL
SELECT * FROM k8s_migrations WHERE resource = sqlc.arg(resource);


-- name: FinishK8sMigration :execrows
UPDATE k8s_migrations SET status = 'done', updated_at = CURRENT_TIMESTAMP
WHERE resource = sqlc.arg(resource)
    AND status = 'in_progress';

-- name: GetK8sMigration :one
SELECT * FROM k8s_migrations WHERE resource = sqlc.arg(resource);
-- +goose Up

CREATE TYPE k8s_migration_status AS ENUM ('in_progress', 'done');

-- This table acts as a lock for migration operations from k8s to DB.
-- It is used for migrations, which need to block DB store, such as freight.
-- Migrating stores start by inserting the status as "in_progress" if it does not exist.
-- If status is "in_progress", migration store can run migration.
-- If status is "done", migration store needs to skip migration and return the store.
-- Migration queries ensure that the `status` is "in_progress" and skip migration if it's not.
-- After finishing migration, the store transitions `status` to "done".
CREATE TABLE k8s_migrations (
	resource char(255) PRIMARY KEY,
	status k8s_migration_status NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- +goose Down
DROP TABLE k8s_migrations;

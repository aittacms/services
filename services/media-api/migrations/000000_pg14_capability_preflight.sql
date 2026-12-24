-- Run before every media-api migration. A false result is a hard stop.
SELECT current_setting('server_version_num')::integer >= 140000 AS postgres_14_or_newer;

-- These statements exercise the PostgreSQL capabilities required by req-0004
-- without changing durable schema. They must execute in one transaction and
-- are rolled back unconditionally.
BEGIN;
CREATE TEMP TABLE media_capability_probe (
    id uuid NOT NULL,
    owner varchar(128) NOT NULL,
    parent_id uuid,
    state text NOT NULL,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (owner, id),
    CHECK (updated_at >= created_at)
);
CREATE UNIQUE INDEX media_capability_probe_active_idx
    ON media_capability_probe (owner, lower(state)) WHERE state = 'ACTIVE';
WITH RECURSIVE tree AS (
    SELECT id, parent_id FROM media_capability_probe WHERE parent_id IS NULL
    UNION ALL
    SELECT child.id, child.parent_id FROM media_capability_probe child JOIN tree ON child.parent_id = tree.id
) SELECT count(*) FROM tree;
SELECT pg_try_advisory_xact_lock(1);
SELECT id FROM media_capability_probe FOR UPDATE SKIP LOCKED;
ROLLBACK;

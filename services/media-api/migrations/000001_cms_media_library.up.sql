CREATE TABLE media_folders (
    id uuid PRIMARY KEY,
    owner varchar(128),
    parent_id uuid REFERENCES media_folders(id),
    name varchar(255) NOT NULL CHECK (btrim(name) <> ''),
    path text NOT NULL,
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CHECK (updated_at >= created_at),
    CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE UNIQUE INDEX media_folders_active_root_name_idx
    ON media_folders (lower(name))
    WHERE parent_id IS NULL AND deleted_at IS NULL;

CREATE UNIQUE INDEX media_folders_active_child_name_idx
    ON media_folders (parent_id, lower(name))
    WHERE parent_id IS NOT NULL AND deleted_at IS NULL;

CREATE INDEX media_folders_parent_idx
    ON media_folders (parent_id, deleted_at, created_at);

CREATE TABLE media_assets (
    id uuid PRIMARY KEY,
    owner varchar(128),
    folder_id uuid REFERENCES media_folders(id),
    provider varchar(32) NOT NULL CHECK (provider IN ('local', 'tencent_cos', 'aliyun_oss')),
    visibility varchar(16) NOT NULL DEFAULT 'public' CHECK (visibility IN ('public', 'private')),
    storage_key text NOT NULL UNIQUE,
    original_filename text NOT NULL,
    display_name text NOT NULL,
    alt text NOT NULL DEFAULT '',
    caption text NOT NULL DEFAULT '',
    media_type varchar(32) NOT NULL,
    mime_type varchar(255) NOT NULL,
    ext varchar(32) NOT NULL DEFAULT '',
    byte_size bigint NOT NULL CHECK (byte_size >= 0),
    etag text NOT NULL DEFAULT '',
    checksum_sha256 varchar(64) NOT NULL DEFAULT '',
    width integer NOT NULL DEFAULT 0 CHECK (width >= 0),
    height integer NOT NULL DEFAULT 0 CHECK (height >= 0),
    duration_ms bigint NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    focal_x double precision NOT NULL DEFAULT 0.5 CHECK (focal_x >= 0 AND focal_x <= 1),
    focal_y double precision NOT NULL DEFAULT 0.5 CHECK (focal_y >= 0 AND focal_y <= 1),
    tags text[] NOT NULL DEFAULT '{}'::text[],
    custom_fields jsonb NOT NULL DEFAULT '{}'::jsonb,
    status varchar(32) NOT NULL DEFAULT 'READY' CHECK (status IN ('READY')),
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    deleted_at timestamptz,
    CHECK (updated_at >= created_at)
);

CREATE INDEX media_assets_active_list_idx
    ON media_assets (folder_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;

CREATE INDEX media_assets_trash_list_idx
    ON media_assets (deleted_at DESC, id DESC)
    WHERE deleted_at IS NOT NULL;

CREATE INDEX media_assets_tags_gin_idx
    ON media_assets USING gin (tags);

CREATE INDEX media_assets_custom_fields_gin_idx
    ON media_assets USING gin (custom_fields jsonb_path_ops);

CREATE INDEX media_assets_media_type_idx
    ON media_assets (media_type, mime_type)
    WHERE deleted_at IS NULL;

CREATE INDEX media_assets_sha256_idx
    ON media_assets (checksum_sha256)
    WHERE deleted_at IS NULL AND checksum_sha256 <> '';

CREATE TABLE media_asset_formats (
    id uuid PRIMARY KEY,
    owner varchar(128),
    asset_id uuid NOT NULL REFERENCES media_assets(id) ON DELETE CASCADE,
    name varchar(64) NOT NULL,
    status varchar(32) NOT NULL CHECK (status IN ('PROCESSING', 'READY', 'FAILED', 'SKIPPED')),
    storage_key text NOT NULL DEFAULT '',
    mime_type varchar(255) NOT NULL DEFAULT '',
    ext varchar(32) NOT NULL DEFAULT '',
    byte_size bigint NOT NULL DEFAULT 0 CHECK (byte_size >= 0),
    width integer NOT NULL DEFAULT 0 CHECK (width >= 0),
    height integer NOT NULL DEFAULT 0 CHECK (height >= 0),
    error_message text NOT NULL DEFAULT '',
    policy_version bigint NOT NULL DEFAULT 1 CHECK (policy_version >= 1),
    lease_owner varchar(128),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (updated_at >= created_at),
    UNIQUE (asset_id, name)
);

CREATE INDEX media_asset_formats_worker_idx
    ON media_asset_formats (status, lease_until, created_at)
    WHERE status = 'PROCESSING';

CREATE TABLE media_upload_sessions (
    id uuid PRIMARY KEY,
    owner varchar(128),
    status varchar(32) NOT NULL CHECK (status IN ('PENDING', 'PARTIAL', 'COMPLETED', 'ABORTED', 'EXPIRED', 'FAILED')),
    provider varchar(32) NOT NULL CHECK (provider IN ('local', 'tencent_cos', 'aliyun_oss')),
    total_count integer NOT NULL CHECK (total_count >= 1),
    completed_count integer NOT NULL DEFAULT 0 CHECK (completed_count >= 0),
    failed_count integer NOT NULL DEFAULT 0 CHECK (failed_count >= 0),
    idempotency_key_hash varchar(64),
    request_digest varchar(64),
    context_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    expires_at timestamptz NOT NULL,
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (updated_at >= created_at)
);

CREATE UNIQUE INDEX media_upload_sessions_idem_idx
    ON media_upload_sessions (idempotency_key_hash)
    WHERE idempotency_key_hash IS NOT NULL AND idempotency_key_hash <> '';

CREATE INDEX media_upload_sessions_gc_idx
    ON media_upload_sessions (status, expires_at)
    WHERE status IN ('PENDING', 'PARTIAL');

CREATE TABLE media_upload_items (
    id uuid PRIMARY KEY,
    owner varchar(128),
    upload_id uuid NOT NULL REFERENCES media_upload_sessions(id) ON DELETE CASCADE,
    item_index integer NOT NULL CHECK (item_index >= 0),
    client_id varchar(128) NOT NULL DEFAULT '',
    status varchar(32) NOT NULL CHECK (status IN ('PENDING', 'COMPLETED', 'ABORTED', 'EXPIRED', 'FAILED')),
    provider varchar(32) NOT NULL CHECK (provider IN ('local', 'tencent_cos', 'aliyun_oss')),
    strategy varchar(32) NOT NULL CHECK (strategy IN ('single_put', 'multipart')),
    visibility varchar(16) NOT NULL DEFAULT 'public' CHECK (visibility IN ('public', 'private')),
    storage_key text NOT NULL UNIQUE,
    provider_upload_id text NOT NULL DEFAULT '',
    part_size_bytes bigint NOT NULL DEFAULT 0 CHECK (part_size_bytes >= 0),
    part_count integer NOT NULL DEFAULT 0 CHECK (part_count >= 0),
    original_filename text NOT NULL,
    declared_mime_type varchar(255) NOT NULL,
    declared_size_bytes bigint NOT NULL CHECK (declared_size_bytes >= 0),
    declared_sha256 varchar(64) NOT NULL DEFAULT '',
    folder_id uuid REFERENCES media_folders(id) ON DELETE SET NULL,
    display_name text NOT NULL DEFAULT '',
    alt text NOT NULL DEFAULT '',
    caption text NOT NULL DEFAULT '',
    focal_x double precision NOT NULL DEFAULT 0.5 CHECK (focal_x >= 0 AND focal_x <= 1),
    focal_y double precision NOT NULL DEFAULT 0.5 CHECK (focal_y >= 0 AND focal_y <= 1),
    tags text[] NOT NULL DEFAULT '{}'::text[],
    custom_fields jsonb NOT NULL DEFAULT '{}'::jsonb,
    asset_id uuid REFERENCES media_assets(id) ON DELETE SET NULL,
    error_code varchar(64) NOT NULL DEFAULT '',
    error_message text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (updated_at >= created_at),
    UNIQUE (upload_id, item_index)
);

CREATE INDEX media_upload_items_upload_idx
    ON media_upload_items (upload_id, item_index);

CREATE INDEX media_upload_items_gc_idx
    ON media_upload_items (status, expires_at)
    WHERE status = 'PENDING';

CREATE TABLE media_operations (
    id uuid PRIMARY KEY,
    owner varchar(128),
    kind varchar(32) NOT NULL CHECK (kind IN ('PURGE_ASSET', 'PURGE_FOLDER', 'TRASH_PURGE')),
    status varchar(32) NOT NULL CHECK (status IN ('PENDING', 'RUNNING', 'SUCCEEDED', 'FAILED')),
    idempotency_key_hash varchar(64),
    request_digest varchar(64),
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    result jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_code varchar(64) NOT NULL DEFAULT '',
    error_message text NOT NULL DEFAULT '',
    lease_owner varchar(128),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_by varchar(128) NOT NULL,
    updated_by varchar(128) NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    CHECK (updated_at >= created_at)
);

CREATE INDEX media_operations_worker_idx
    ON media_operations (status, lease_until, created_at)
    WHERE status IN ('PENDING', 'RUNNING');

CREATE UNIQUE INDEX media_operations_idem_idx
    ON media_operations (idempotency_key_hash)
    WHERE idempotency_key_hash IS NOT NULL AND idempotency_key_hash <> '';

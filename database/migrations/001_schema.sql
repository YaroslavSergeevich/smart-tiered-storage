CREATE TABLE IF NOT EXISTS users (
    user_id uuid PRIMARY KEY,
    login varchar NOT NULL UNIQUE,
    password_hash varchar NOT NULL,
    display_name varchar,
    registered_at timestamptz NOT NULL DEFAULT now(),
    role varchar NOT NULL CHECK (role IN ('user', 'admin'))
);

CREATE TABLE IF NOT EXISTS folders (
    folder_id uuid PRIMARY KEY,
    owner_id uuid NOT NULL REFERENCES users (user_id),
    parent_id uuid REFERENCES folders (folder_id),
    name varchar NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    is_deleted boolean NOT NULL DEFAULT false,
    deleted_at timestamptz
);

CREATE TABLE IF NOT EXISTS storages (
    storage_id uuid PRIMARY KEY,
    name varchar NOT NULL UNIQUE,
    type varchar NOT NULL CHECK (type IN ('SSD', 'HDD')),
    capacity_bytes bigint NOT NULL CHECK (capacity_bytes > 0),
    fill_threshold_percent integer NOT NULL DEFAULT 80 CHECK (fill_threshold_percent BETWEEN 1 AND 100),
    is_enabled boolean NOT NULL DEFAULT true
);

CREATE TABLE IF NOT EXISTS files (
    file_id uuid PRIMARY KEY,
    creator_id uuid NOT NULL REFERENCES users (user_id),
    folder_id uuid REFERENCES folders (folder_id),
    object_id uuid NOT NULL,
    name varchar NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    file_type varchar,
    hash varchar NOT NULL CHECK (hash ~ '^[0-9a-f]{64}$'),
    priority varchar NOT NULL DEFAULT 'low' CHECK (priority IN ('low', 'medium', 'high')),
    storage_id uuid NOT NULL REFERENCES storages (storage_id),
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz DEFAULT now(),
    is_deleted boolean NOT NULL DEFAULT false,
    deleted_at timestamptz
);

CREATE TABLE IF NOT EXISTS settings (
    key varchar PRIMARY KEY,
    value varchar NOT NULL,
    description varchar
);

CREATE TABLE IF NOT EXISTS action_log (
    action_id uuid PRIMARY KEY,
    actor_type varchar NOT NULL CHECK (actor_type IN ('user', 'system')),
    user_id uuid REFERENCES users (user_id),
    file_id uuid REFERENCES files (file_id) ON DELETE SET NULL,
    event_type varchar NOT NULL,
    details jsonb,
    occurred_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS orphan_objects (
    storage_id uuid NOT NULL REFERENCES storages (storage_id),
    object_id uuid NOT NULL,
    first_detected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (storage_id, object_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_folders_active_name
    ON folders (owner_id, parent_id, name) NULLS NOT DISTINCT WHERE is_deleted = false;
CREATE UNIQUE INDEX IF NOT EXISTS uq_files_active_name
    ON files (creator_id, folder_id, name) NULLS NOT DISTINCT WHERE is_deleted = false;

CREATE INDEX IF NOT EXISTS idx_files_creator_hash ON files (creator_id, hash);
CREATE INDEX IF NOT EXISTS idx_files_object_id ON files (object_id);
CREATE INDEX IF NOT EXISTS idx_files_storage_object ON files (storage_id, object_id);
CREATE INDEX IF NOT EXISTS idx_files_last_used_at ON files (last_used_at);
CREATE INDEX IF NOT EXISTS idx_files_folder_id ON files (folder_id);
CREATE INDEX IF NOT EXISTS idx_folders_parent_id ON folders (parent_id);
CREATE INDEX IF NOT EXISTS idx_files_deleted_at ON files (deleted_at) WHERE is_deleted = true;
CREATE INDEX IF NOT EXISTS idx_folders_deleted_at ON folders (deleted_at) WHERE is_deleted = true;
CREATE INDEX IF NOT EXISTS idx_action_log_occurred_action ON action_log (occurred_at, action_id);
CREATE INDEX IF NOT EXISTS idx_action_log_file_id ON action_log (file_id);
CREATE INDEX IF NOT EXISTS idx_files_active_creator_name
    ON files (creator_id, lower(name)) WHERE is_deleted = false;

-- +goose Up

-- A version keeps no bytes of its own: its row snapshots an object row, and
-- the key of the bytes is that row's objects.storage_key (ADR-0051,
-- ADR-0052). The column copied the object's client key under a name that
-- promised a storage path, so it went. Dropping it changes the catalog alone.
ALTER TABLE object_versions DROP COLUMN storage_path;

-- +goose Down
ALTER TABLE object_versions ADD COLUMN storage_path text NOT NULL DEFAULT '';

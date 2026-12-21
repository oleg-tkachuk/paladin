-- +goose Up

-- A version records the key of its own bytes (ADR-0054, stage 1). The
-- promote writes it from the object row; a delete marker has none. A row
-- written before this file keeps NULL: it records history whose bytes no
-- version owns. No backfill: the current version of an existing object
-- would take a key that a later promote already releases.
ALTER TABLE object_versions ADD COLUMN storage_key text;

-- +goose Down
ALTER TABLE object_versions DROP COLUMN IF EXISTS storage_key;

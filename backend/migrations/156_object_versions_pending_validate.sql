-- +goose Up
-- +goose StatementBegin

-- Validates what 155 added NOT VALID, on its own transaction: VALIDATE takes
-- SHARE UPDATE EXCLUSIVE, so reads and writes of object_versions go on during
-- the scan (CONVENTIONS.md). Every row from before 155 is AVAILABLE with no
-- anchor.
ALTER TABLE object_versions VALIDATE CONSTRAINT object_versions_state_check;
ALTER TABLE object_versions VALIDATE CONSTRAINT object_versions_pending_anchored;
ALTER TABLE object_versions VALIDATE CONSTRAINT object_versions_upload_bucket_fk;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- A validated constraint cannot be marked NOT VALID again; 155's Down drops
-- them.
SELECT 1;
-- +goose StatementEnd

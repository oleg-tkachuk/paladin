-- +goose Up
-- +goose StatementBegin

-- Validates what 158 added NOT VALID, on its own transaction (CONVENTIONS.md).
-- Every session from before 158 names no version.
ALTER TABLE multipart_uploads VALIDATE CONSTRAINT multipart_uploads_version_fk;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- A validated constraint cannot be marked NOT VALID again; 158's Down drops it.
SELECT 1;
-- +goose StatementEnd

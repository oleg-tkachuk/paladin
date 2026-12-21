-- +goose Up
-- +goose StatementBegin

-- A multipart upload to a key that already exists, in a bucket with
-- versioning on, uploads a new version of the object there (ADR-0054, stage
-- 2b): its session names the PENDING version its parts are assembled into,
-- under the version's own key (multipart_uploads.storage_key). NULL for an
-- upload that creates its object.
--
-- The session's object_id is the version's object: both rows are written in
-- one transaction (MultipartRepo.InitiateVersionSession). ON DELETE CASCADE: a version discarded without its
-- session (its URL expired, the object deleted) takes the session with it,
-- and the abort-debt trigger (010) owes the storage upload's abort. NOT
-- VALID, validated by 159 (CONVENTIONS.md); no row from before has a
-- version.
ALTER TABLE multipart_uploads ADD COLUMN version_id uuid;
ALTER TABLE multipart_uploads ADD CONSTRAINT multipart_uploads_version_fk
    FOREIGN KEY (version_id) REFERENCES object_versions (id)
    ON DELETE CASCADE NOT VALID;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE multipart_uploads DROP CONSTRAINT IF EXISTS multipart_uploads_version_fk;
ALTER TABLE multipart_uploads DROP COLUMN IF EXISTS version_id;
-- +goose StatementEnd

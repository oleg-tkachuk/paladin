-- +goose Up
-- +goose StatementBegin

-- An upload with replace_existing to a key taken in a bucket with versioning
-- off (ADR-0054, decision 4 and stage 5c) is a PENDING version like any
-- other, marked here: its promote deletes the version the object read as
-- until then and owes that version's key to the purge drainer, so the
-- bucket keeps one version's bytes, as a bucket without versioning should.
-- The mark is on the row rather than in the request that made it, so each
-- path that promotes a version (CompleteObject, a multipart completion, a
-- storage event, the reconciler) replaces alike.
ALTER TABLE object_versions ADD COLUMN replaces_current boolean NOT NULL DEFAULT false;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE object_versions DROP COLUMN replaces_current;
-- +goose StatementEnd

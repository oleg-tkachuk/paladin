-- +goose Up
-- +goose StatementBegin

-- A rebind the schema refuses is recorded on the migration (ADR-0051,
-- amendment of 2026-11-28). A collection the bucket rules will not let move
-- takes the whole transition back, so the worker used to retry it every tick
-- and the operator's cancel answered Internal. Now the refusal names the
-- collection, the worker tries again only after a back-off, and the next
-- switch that goes through clears it.
--
-- refused_collection is '' while nothing is refused; refused_at is when the
-- worker last met the refusal, NULL with it.
ALTER TABLE tenant_storage_migrations
    ADD COLUMN refused_collection text NOT NULL DEFAULT '',
    ADD COLUMN refused_at timestamptz;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE tenant_storage_migrations
    DROP COLUMN refused_at,
    DROP COLUMN refused_collection;
-- +goose StatementEnd

-- +goose Up
-- +goose StatementBegin

-- An object's ETag is the one the bucket holding its bytes reports, so it is
-- placement bookkeeping when it changes together with the placement: a
-- storage migration's move records the target's ETag, which differs from the
-- source's across backends or for a multipart copy (ADR-0051). Such an update
-- keeps the row's resource_version, as a change of placement alone already
-- does (129). An ETag changed without the placement is a new write of the
-- object's bytes and bumps it as before. (The CASE's other arm removes a key
-- already removed: a NULL key would make the whole expression NULL.)
DROP TRIGGER objects_bump_resource_version ON objects;
CREATE TRIGGER objects_bump_resource_version BEFORE UPDATE ON objects
    FOR EACH ROW
    WHEN ((to_jsonb(OLD) - 'placement_bucket_id' - 'upload_bucket_id'
            - CASE WHEN OLD.placement_bucket_id IS DISTINCT FROM NEW.placement_bucket_id
                   THEN 'etag' ELSE 'placement_bucket_id' END)
          IS DISTINCT FROM
          (to_jsonb(NEW) - 'placement_bucket_id' - 'upload_bucket_id'
            - CASE WHEN OLD.placement_bucket_id IS DISTINCT FROM NEW.placement_bucket_id
                   THEN 'etag' ELSE 'placement_bucket_id' END))
    EXECUTE FUNCTION bump_resource_version();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER objects_bump_resource_version ON objects;
CREATE TRIGGER objects_bump_resource_version BEFORE UPDATE ON objects
    FOR EACH ROW
    WHEN ((to_jsonb(OLD) - 'placement_bucket_id' - 'upload_bucket_id')
          IS DISTINCT FROM (to_jsonb(NEW) - 'placement_bucket_id' - 'upload_bucket_id'))
    EXECUTE FUNCTION bump_resource_version();
-- +goose StatementEnd

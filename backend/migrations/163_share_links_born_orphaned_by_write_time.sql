-- +goose Up
-- +goose StatementBegin

-- A link made on its object's current version is born ORPHANED when the
-- object's bytes were written again since the read the link was made from:
-- its bytes_written_at is not the object's. 162 compared ETags instead, and
-- an ETag also changes when a storage migration moves the bytes to a store
-- that reports another (ADR-0053, decision 7), which orphaned a link the
-- move must keep ACTIVE. A rewrite in place is made durable by
-- objects_orphan_rewritten_version_links (162), which a move does not fire,
-- since it keeps bytes_written_at.
CREATE OR REPLACE FUNCTION share_links_born_orphaned() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    serves boolean;
    current_version uuid;
    written_at timestamptz;
BEGIN
    SELECT o.state = 'AVAILABLE' AND cardinality(o.taint) = 0, o.current_version_id, o.bytes_written_at
      INTO serves, current_version, written_at
      FROM public.objects o
     WHERE o.tenant_id = NEW.tenant_id AND o.id = NEW.object_id
       FOR SHARE;
    IF serves AND NEW.version_id IS NOT NULL THEN
        PERFORM 1 FROM public.object_versions v
         WHERE v.id = NEW.version_id AND v.object_id = NEW.object_id
           FOR SHARE;
        serves := FOUND;
    END IF;
    IF serves AND NEW.version_id IS NOT DISTINCT FROM current_version
       AND NEW.bytes_written_at IS NOT NULL
       AND NEW.bytes_written_at IS DISTINCT FROM written_at THEN
        serves := false;
    END IF;
    IF NOT coalesce(serves, false) THEN
        NEW.orphaned_at := coalesce(NEW.orphaned_at, now());
    END IF;
    RETURN NEW;
END
$$;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION share_links_born_orphaned() RETURNS trigger
    LANGUAGE plpgsql
    SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    serves boolean;
    current_version uuid;
    object_etag text;
BEGIN
    SELECT o.state = 'AVAILABLE' AND cardinality(o.taint) = 0, o.current_version_id, o.etag
      INTO serves, current_version, object_etag
      FROM public.objects o
     WHERE o.tenant_id = NEW.tenant_id AND o.id = NEW.object_id
       FOR SHARE;
    IF serves AND NEW.version_id IS NOT NULL THEN
        PERFORM 1 FROM public.object_versions v
         WHERE v.id = NEW.version_id AND v.object_id = NEW.object_id
           AND (v.id IS DISTINCT FROM current_version
                OR btrim(v.etag, '"') IS NOT DISTINCT FROM btrim(object_etag, '"'))
           FOR SHARE;
        serves := FOUND;
    END IF;
    IF NOT coalesce(serves, false) THEN
        NEW.orphaned_at := coalesce(NEW.orphaned_at, now());
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

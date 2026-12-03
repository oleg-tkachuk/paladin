-- +goose Up

-- search_object_ids takes the narrowing the generic CEL pushdown extracts for
-- every other list: a set of values, LIKE patterns and exclusions per text
-- column, and a created_at range. Every argument after the collection has a
-- default, so a caller names only what it sets. A new signature, so the old
-- function is dropped.
DROP FUNCTION IF EXISTS search_object_ids(
    uuid, text, text, text, text, text, text, jsonb, jsonb, uuid, integer, boolean, text, boolean, text, text, text);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION search_object_ids(
    p_tenant_id              uuid,
    p_collection             text,
    p_states                 text[]      DEFAULT NULL,
    p_state_exclude          text[]      DEFAULT NULL,
    p_paths                  text[]      DEFAULT NULL,
    p_prefix                 text        DEFAULT NULL,
    p_substr                 text        DEFAULT NULL,
    p_suffix                 text        DEFAULT NULL,
    p_path_exclude           text[]      DEFAULT NULL,
    p_content_types          text[]      DEFAULT NULL,
    p_content_type_like      text        DEFAULT NULL,
    p_content_type_exclude   text[]      DEFAULT NULL,
    p_external_refs          text[]      DEFAULT NULL,
    p_external_ref_like      text        DEFAULT NULL,
    p_external_ref_exclude   text[]      DEFAULT NULL,
    p_tags                   jsonb       DEFAULT NULL,
    p_metadata               jsonb       DEFAULT NULL,
    p_created_gte            timestamptz DEFAULT NULL,
    p_created_lte            timestamptz DEFAULT NULL,
    p_after_id               uuid        DEFAULT NULL,
    p_limit                  integer     DEFAULT NULL,
    p_live_only              boolean     DEFAULT false,
    p_order                  text        DEFAULT NULL,
    p_desc                   boolean     DEFAULT false,
    p_after_value            text        DEFAULT NULL,
    p_level                  text        DEFAULT NULL,
    p_delimiter              text        DEFAULT NULL
) RETURNS SETOF uuid
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    v_collection_id uuid;
    -- The states the enum holds, of those asked for. Cast as text an unknown
    -- one would fail the whole query; compared as text the column would leave
    -- the index. So the set is cut to known values, and cast.
    v_states text[];
    -- The sort key, as an expression over o, and the cursor value cast to
    -- compare with it. Text sorts in byte order (COLLATE "C") whatever the
    -- database's collation, so the order matches the caller's own merge of
    -- several branches. A nullable column is coalesced, so no row sorts
    -- outside the keyset.
    v_key   text;
    v_after text;
    -- Every value reaches the query through USING, at these positions:
    --  $1 tenant         $2 collection id   $3 states          $4 state exclude
    --  $5 paths          $6 prefix          $7 substr          $8 suffix
    --  $9 path exclude   $10 content types  $11 ct like        $12 ct exclude
    --  $13 ext refs      $14 ext ref like   $15 ext ref excl.  $16 tags
    --  $17 metadata      $18 created gte    $19 created lte    $20 after id
    --  $21 limit         $22 after value    $23 level          $24 delimiter
    q text := 'SELECT o.id FROM public.objects o'
           || ' WHERE o.tenant_id = $1 AND o.collection_id = $2';
BEGIN
    -- The order is one of a fixed set, named by the caller's allowlist; its
    -- name never reaches the query text. Checked before anything else, so a
    -- bad argument is refused whoever calls.
    CASE coalesce(p_order, 'id')
        WHEN 'id' THEN
            v_key := NULL;
        WHEN 'key' THEN
            v_key := 'o.path COLLATE "C"';
            v_after := '$22 COLLATE "C"';
        WHEN 'content_type' THEN
            v_key := 'o.content_type COLLATE "C"';
            v_after := '$22 COLLATE "C"';
        WHEN 'state' THEN
            v_key := '(o.state::text) COLLATE "C"';
            v_after := '$22 COLLATE "C"';
        WHEN 'size_bytes' THEN
            v_key := 'coalesce(o.size_bytes, 0)';
            v_after := '$22::bigint';
        WHEN 'created_at' THEN
            v_key := 'o.created_at';
            v_after := '$22::timestamptz';
        WHEN 'terminated_at' THEN
            v_key := 'coalesce(o.terminated_at, ''epoch''::timestamptz)';
            v_after := '$22::timestamptz';
        ELSE
            RAISE EXCEPTION 'search_object_ids: unknown order %', p_order
                USING ERRCODE = 'invalid_parameter_value';
    END CASE;
    IF p_tenant_id IS NULL
       OR NOT (p_tenant_id IS NOT DISTINCT FROM public.paladin_session_tenant_id()
               OR public.paladin_session_cross_tenant()) THEN
        RETURN;
    END IF;
    IF p_limit IS NULL OR p_limit < 1 THEN
        RETURN;
    END IF;
    -- Resolved first rather than joined, so the query below names one known
    -- collection id and can walk idx_objects_keyset_state (030) in id order.
    SELECT c.id INTO v_collection_id
      FROM public.collections c
     WHERE c.tenant_id = p_tenant_id AND c.name = p_collection;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    -- A set of states none of which the enum holds matches no object.
    IF p_states IS NOT NULL THEN
        v_states := ARRAY(
            SELECT s FROM unnest(p_states) s
             WHERE s = ANY (enum_range(NULL::public.object_state)::text[]));
        IF cardinality(v_states) = 0 THEN
            RETURN;
        END IF;
        q := q || ' AND o.state = ANY ($3::public.object_state[])';
    END IF;
    -- LIKE patterns arrive escaped by the caller (backslash, the default);
    -- a prefix, substring or suffix is the bare escaped literal, the rest are
    -- whole patterns. An exclusion compares coalesce(col, ''), since the
    -- filter sees a NULL column as "".
    IF p_state_exclude IS NOT NULL THEN
        q := q || ' AND o.state::text NOT LIKE ALL ($4)';
    END IF;
    -- The live objects only: a filter that does not name state lists no
    -- trashed one. The caller decides, since it alone reads the whole filter.
    IF p_live_only THEN
        q := q || ' AND o.state <> ''DELETED''::public.object_state';
    END IF;
    IF p_paths IS NOT NULL THEN
        q := q || ' AND o.path = ANY ($5)';
    END IF;
    IF p_prefix IS NOT NULL THEN
        q := q || ' AND o.path LIKE $6 || ''%''';
    END IF;
    -- One level of a folder listing: under p_level, with no delimiter in the
    -- rest of the key. p_level arrives raw, not LIKE-escaped: it is measured,
    -- and an escape would shift where the rest begins. p_prefix narrows the
    -- scan through the trigram index; this decides the level.
    IF p_delimiter IS NOT NULL THEN
        q := q || ' AND starts_with(o.path, $23)'
               || ' AND strpos(substr(o.path, char_length($23) + 1), $24) = 0';
    END IF;
    IF p_substr IS NOT NULL THEN
        q := q || ' AND o.path LIKE ''%'' || $7 || ''%''';
    END IF;
    IF p_suffix IS NOT NULL THEN
        q := q || ' AND o.path LIKE ''%'' || $8';
    END IF;
    IF p_path_exclude IS NOT NULL THEN
        q := q || ' AND o.path NOT LIKE ALL ($9)';
    END IF;
    IF p_content_types IS NOT NULL THEN
        q := q || ' AND o.content_type = ANY ($10)';
    END IF;
    IF p_content_type_like IS NOT NULL THEN
        q := q || ' AND o.content_type LIKE $11';
    END IF;
    IF p_content_type_exclude IS NOT NULL THEN
        q := q || ' AND o.content_type NOT LIKE ALL ($12)';
    END IF;
    IF p_external_refs IS NOT NULL THEN
        q := q || ' AND coalesce(o.external_ref, '''') = ANY ($13)';
    END IF;
    IF p_external_ref_like IS NOT NULL THEN
        q := q || ' AND coalesce(o.external_ref, '''') LIKE $14';
    END IF;
    IF p_external_ref_exclude IS NOT NULL THEN
        q := q || ' AND coalesce(o.external_ref, '''') NOT LIKE ALL ($15)';
    END IF;
    IF p_tags IS NOT NULL THEN
        q := q || ' AND o.tags @> $16';
    END IF;
    IF p_metadata IS NOT NULL THEN
        q := q || ' AND o.metadata @> $17';
    END IF;
    IF p_created_gte IS NOT NULL THEN
        q := q || ' AND o.created_at >= $18';
    END IF;
    IF p_created_lte IS NOT NULL THEN
        q := q || ' AND o.created_at <= $19';
    END IF;
    IF v_key IS NULL THEN
        IF p_after_id IS NOT NULL THEN
            q := q || CASE WHEN p_desc THEN ' AND o.id < $20' ELSE ' AND o.id > $20' END;
        END IF;
        q := q || ' ORDER BY o.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END;
    ELSE
        IF p_after_id IS NOT NULL THEN
            q := q || ' AND (' || v_key || ', o.id) '
                   || CASE WHEN p_desc THEN '<' ELSE '>' END
                   || ' (' || v_after || ', $20)';
        END IF;
        q := q || ' ORDER BY ' || v_key || CASE WHEN p_desc THEN ' DESC' ELSE '' END
               || ', o.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END;
    END IF;
    q := q || ' LIMIT $21';
    RETURN QUERY EXECUTE q
        USING p_tenant_id, v_collection_id, v_states, p_state_exclude,
              p_paths, p_prefix, p_substr, p_suffix, p_path_exclude,
              p_content_types, p_content_type_like, p_content_type_exclude,
              p_external_refs, p_external_ref_like, p_external_ref_exclude,
              p_tags, p_metadata, p_created_gte, p_created_lte,
              p_after_id, p_limit, p_after_value,
              coalesce(p_level, ''), p_delimiter;
END
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION search_object_ids(
    uuid, text, text[], text[], text[], text, text, text, text[], text[], text, text[],
    text[], text, text[], jsonb, jsonb, timestamptz, timestamptz, uuid, integer, boolean,
    text, boolean, text, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION search_object_ids(
    uuid, text, text[], text[], text[], text, text, text, text[], text[], text, text[],
    text[], text, text[], jsonb, jsonb, timestamptz, timestamptz, uuid, integer, boolean,
    text, boolean, text, text, text) TO paladin_app;

-- +goose Down
DROP FUNCTION IF EXISTS search_object_ids(
    uuid, text, text[], text[], text[], text, text, text, text[], text[], text, text[],
    text[], text, text[], jsonb, jsonb, timestamptz, timestamptz, uuid, integer, boolean,
    text, boolean, text, text, text);


-- +goose StatementBegin
CREATE OR REPLACE FUNCTION search_object_ids(
    p_tenant_id           uuid,
    p_collection          text,
    p_state               text,
    p_prefix              text,
    p_substr              text,
    p_content_type        text,
    p_content_type_prefix text,
    p_tags                jsonb,
    p_metadata            jsonb,
    p_after_id            uuid,
    p_limit               integer,
    p_live_only           boolean,
    p_order               text,
    p_desc                boolean,
    p_after_value         text,
    p_level               text,
    p_delimiter           text
) RETURNS SETOF uuid
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    v_collection_id uuid;
    -- The sort key, as an expression over o, and the cursor value cast to
    -- compare with it. Text sorts in byte order (COLLATE "C") whatever the
    -- database's collation, so the order matches the caller's own merge of
    -- several branches. A nullable column is coalesced, so no row sorts
    -- outside the keyset.
    v_key   text;
    v_after text;
    q text := 'SELECT o.id FROM public.objects o'
           || ' WHERE o.tenant_id = $1 AND o.collection_id = $12';
BEGIN
    -- The order is one of a fixed set, named by the caller's allowlist; its
    -- name never reaches the query text. Checked before anything else, so a
    -- bad argument is refused whoever calls.
    CASE coalesce(p_order, 'id')
        WHEN 'id' THEN
            v_key := NULL;
        WHEN 'key' THEN
            v_key := 'o.path COLLATE "C"';
            v_after := '$13 COLLATE "C"';
        WHEN 'content_type' THEN
            v_key := 'o.content_type COLLATE "C"';
            v_after := '$13 COLLATE "C"';
        WHEN 'state' THEN
            v_key := '(o.state::text) COLLATE "C"';
            v_after := '$13 COLLATE "C"';
        WHEN 'size_bytes' THEN
            v_key := 'coalesce(o.size_bytes, 0)';
            v_after := '$13::bigint';
        WHEN 'created_at' THEN
            v_key := 'o.created_at';
            v_after := '$13::timestamptz';
        WHEN 'terminated_at' THEN
            v_key := 'coalesce(o.terminated_at, ''epoch''::timestamptz)';
            v_after := '$13::timestamptz';
        ELSE
            RAISE EXCEPTION 'search_object_ids: unknown order %', p_order
                USING ERRCODE = 'invalid_parameter_value';
    END CASE;
    IF p_tenant_id IS NULL
       OR NOT (p_tenant_id IS NOT DISTINCT FROM public.paladin_session_tenant_id()
               OR public.paladin_session_cross_tenant()) THEN
        RETURN;
    END IF;
    IF p_limit IS NULL OR p_limit < 1 THEN
        RETURN;
    END IF;
    -- Resolved first rather than joined, so the query below names one known
    -- collection id and can walk idx_objects_keyset_state (030) in id order.
    -- Joined by name, the planner could not size the collection and sorted
    -- all of it for every page: 13 ms against 4 ms for a page of 500 out of
    -- 5000, growing with the collection.
    SELECT c.id INTO v_collection_id
      FROM public.collections c
     WHERE c.tenant_id = p_tenant_id AND c.name = p_collection;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    -- A state the enum does not hold matches no object. Cast as text, it
    -- would fail the whole query instead; compared as text, the column would
    -- leave the index. So: answer it here, and cast only a known value.
    IF p_state IS NOT NULL THEN
        IF NOT p_state = ANY (enum_range(NULL::public.object_state)::text[]) THEN
            RETURN;
        END IF;
        q := q || ' AND o.state = $3::public.object_state';
    END IF;
    -- LIKE patterns arrive escaped by the caller (backslash, the default).
    -- The live objects only: a filter that does not name state lists no
    -- trashed one. The caller decides, since it alone reads the whole filter.
    IF p_live_only THEN
        q := q || ' AND o.state <> ''DELETED''::public.object_state';
    END IF;
    IF p_prefix IS NOT NULL THEN
        q := q || ' AND o.path LIKE $4 || ''%''';
    END IF;
    -- One level of a folder listing: under p_level, with no delimiter in the
    -- rest of the key. p_level arrives raw, not LIKE-escaped: it is measured,
    -- and an escape would shift where the rest begins. p_prefix narrows the
    -- scan through the trigram index; this decides the level.
    IF p_delimiter IS NOT NULL THEN
        q := q || ' AND starts_with(o.path, $14)'
               || ' AND strpos(substr(o.path, char_length($14) + 1), $15) = 0';
    END IF;
    IF p_substr IS NOT NULL THEN
        q := q || ' AND o.path LIKE ''%'' || $5 || ''%''';
    END IF;
    IF p_content_type IS NOT NULL THEN
        q := q || ' AND o.content_type = $6';
    END IF;
    IF p_content_type_prefix IS NOT NULL THEN
        q := q || ' AND o.content_type LIKE $7 || ''%''';
    END IF;
    IF p_tags IS NOT NULL THEN
        q := q || ' AND o.tags @> $8';
    END IF;
    IF p_metadata IS NOT NULL THEN
        q := q || ' AND o.metadata @> $9';
    END IF;
    IF v_key IS NULL THEN
        IF p_after_id IS NOT NULL THEN
            q := q || CASE WHEN p_desc THEN ' AND o.id < $10' ELSE ' AND o.id > $10' END;
        END IF;
        q := q || ' ORDER BY o.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END;
    ELSE
        IF p_after_id IS NOT NULL THEN
            q := q || ' AND (' || v_key || ', o.id) '
                   || CASE WHEN p_desc THEN '<' ELSE '>' END
                   || ' (' || v_after || ', $10)';
        END IF;
        q := q || ' ORDER BY ' || v_key || CASE WHEN p_desc THEN ' DESC' ELSE '' END
               || ', o.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END;
    END IF;
    q := q || ' LIMIT $11';
    RETURN QUERY EXECUTE q
        USING p_tenant_id, p_collection, p_state, p_prefix, p_substr,
              p_content_type, p_content_type_prefix, p_tags, p_metadata,
              p_after_id, p_limit, v_collection_id, p_after_value,
              coalesce(p_level, ''), p_delimiter;
END
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION search_object_ids(
    uuid, text, text, text, text, text, text, jsonb, jsonb, uuid, integer, boolean, text, boolean, text, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION search_object_ids(
    uuid, text, text, text, text, text, text, jsonb, jsonb, uuid, integer, boolean, text, boolean, text, text, text) TO paladin_app;

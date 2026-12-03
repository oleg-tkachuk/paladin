-- +goose Up

-- An audit filter's text predicates reach SQL as column hints: the shared
-- pushdown's values, LIKE patterns and exclusions per field, which
-- audit_entry_hints_hold applies to the list and to its facet counts alike.
-- The indexed predicates (actor, action, time) stay parameters of their own.
-- +goose StatementBegin
-- An audit entry's value for a filter field, as the filter sees it: a NULL
-- column reads as "", and `search` is cel.SearchText over the entry's text,
-- spelled as the handler builds it. A field it does not know is NULL, which
-- audit_entry_hints_hold reads as no constraint.
CREATE FUNCTION audit_hint_value(a public.audit_log, p_field text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE p_field
        WHEN 'action'         THEN a.action
        WHEN 'actor_subject'  THEN a.actor_subject
        WHEN 'actor_audience' THEN a.actor_audience
        WHEN 'resource_name'  THEN a.resource_name
        WHEN 'request_id'     THEN a.request_id
        WHEN 'source_ip'      THEN coalesce(a.source_ip, '')
        WHEN 'relayed_by'     THEN coalesce(a.relayed_by, '')
        WHEN 'user_agent'     THEN coalesce(a.user_agent, '')
        WHEN 'search'         THEN
            lower(a.action COLLATE "C") || chr(10) ||
            lower(a.actor_subject COLLATE "C") || chr(10) ||
            lower(a.actor_audience COLLATE "C") || chr(10) ||
            lower(a.resource_name COLLATE "C") || chr(10) ||
            lower(a.request_id COLLATE "C") || chr(10) ||
            lower(coalesce(a.source_ip, '') COLLATE "C") || chr(10) ||
            lower(coalesce(a.error_message, '') COLLATE "C") || chr(10) ||
            lower(coalesce(a.relayed_by, '') COLLATE "C") || chr(10) ||
            lower(coalesce(a.user_agent, '') COLLATE "C")
    END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Whether an entry holds a filter's column hints: every field with values
-- takes one of them, every LIKE pattern matches, no exclusion does. The list
-- (list_audit_entry_ids) and its facet counts both read it, so the two never
-- narrow differently.
CREATE FUNCTION audit_entry_hints_hold(
    a                  public.audit_log,
    p_in_columns       text[],
    p_in_values        text[],
    p_like_columns     text[],
    p_like_patterns    text[],
    p_exclude_columns  text[],
    p_exclude_patterns text[]
) RETURNS boolean
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT NOT EXISTS (
               SELECT 1 FROM (SELECT DISTINCT c FROM unnest(p_in_columns) c) f
                WHERE NOT (public.audit_hint_value(a, f.c) = ANY (ARRAY(
                      SELECT h.v FROM unnest(p_in_columns, p_in_values) h(c, v) WHERE h.c = f.c))))
       AND NOT EXISTS (
               SELECT 1 FROM unnest(p_like_columns, p_like_patterns) h(c, p)
                WHERE NOT (public.audit_hint_value(a, h.c) LIKE h.p))
       AND NOT EXISTS (
               SELECT 1 FROM unnest(p_exclude_columns, p_exclude_patterns) h(c, p)
                WHERE public.audit_hint_value(a, h.c) LIKE h.p)
$$;
-- +goose StatementEnd

GRANT EXECUTE ON FUNCTION audit_hint_value(public.audit_log, text) TO paladin_app;
GRANT EXECUTE ON FUNCTION audit_entry_hints_hold(public.audit_log, text[], text[], text[], text[], text[], text[]) TO paladin_app;

DROP FUNCTION list_audit_entry_ids(text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION list_audit_entry_ids(
    p_actor_subject   text,
    p_actor_tenant_id uuid,
    p_trail_tenant_id uuid,
    p_action_eq       text,
    p_action_prefix   text,
    p_at_gte          timestamptz,
    p_at_lte          timestamptz,
    p_audiences       text[],
    p_is_error        boolean,
    p_services        text[],
    p_order           text,
    p_desc            boolean,
    p_after_value     text,
    p_after_id        uuid,
    p_limit           integer,
    -- A filter's column hints (148): parallel arrays of an audit_hint_value
    -- field and a value it must take, a LIKE pattern it must match, or one
    -- it must match none of. Read by audit_entry_hints_hold.
    p_in_columns       text[] DEFAULT NULL,
    p_in_values        text[] DEFAULT NULL,
    p_like_columns     text[] DEFAULT NULL,
    p_like_patterns    text[] DEFAULT NULL,
    p_exclude_columns  text[] DEFAULT NULL,
    p_exclude_patterns text[] DEFAULT NULL
) RETURNS SETOF uuid
    LANGUAGE plpgsql STABLE SECURITY INVOKER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    -- The sort key over a, and the cursor value cast to compare with it. Text
    -- sorts bytewise (COLLATE "C"), as the caller's comparison does.
    v_key   text;
    v_after text;
    q text := 'SELECT a.id FROM public.audit_log a WHERE true';
BEGIN
    -- One of a fixed set, named by the caller's allowlist; its name never
    -- reaches the query text.
    CASE p_order
        WHEN 'at' THEN
            v_key := 'a.at';
            v_after := '$11::timestamptz';
        WHEN 'action' THEN
            v_key := 'a.action COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        WHEN 'actor_subject' THEN
            v_key := 'a.actor_subject COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        WHEN 'resource_name' THEN
            v_key := 'a.resource_name COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        -- NULL, a call that sent no User-Agent, sorts as empty: the keyset
        -- compares (value, id), and a NULL value would compare as neither.
        WHEN 'user_agent' THEN
            v_key := 'COALESCE(a.user_agent, '''') COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        ELSE
            RAISE EXCEPTION 'list_audit_entry_ids: unknown order %', p_order
                USING ERRCODE = 'invalid_parameter_value';
    END CASE;
    IF p_limit IS NULL OR p_limit < 1 THEN
        RETURN;
    END IF;
    IF p_actor_subject IS NOT NULL THEN
        q := q || ' AND a.actor_subject = $1';
    END IF;
    IF p_actor_tenant_id IS NOT NULL THEN
        q := q || ' AND a.actor_tenant_id = $2';
    END IF;
    -- A tenant's trail: what its principals did, and what was done to it.
    IF p_trail_tenant_id IS NOT NULL THEN
        q := q || ' AND (a.actor_tenant_id = $3 OR a.resource_tenant_id = $3)';
    END IF;
    IF p_action_eq IS NOT NULL THEN
        q := q || ' AND a.action = $4';
    END IF;
    -- Arrives LIKE-escaped by the caller (backslash, the default).
    IF p_action_prefix IS NOT NULL THEN
        q := q || ' AND a.action LIKE $5';
    END IF;
    IF p_at_gte IS NOT NULL THEN
        q := q || ' AND a.at >= $6';
    END IF;
    IF p_at_lte IS NOT NULL THEN
        q := q || ' AND a.at <= $7';
    END IF;
    -- The facets: each a set of answers an entry gives one of.
    IF p_audiences IS NOT NULL THEN
        q := q || ' AND a.actor_audience = ANY($8)';
    END IF;
    IF p_is_error IS NOT NULL THEN
        q := q || ' AND (COALESCE(a.error_message, '''') <> '''') = $9';
    END IF;
    IF p_services IS NOT NULL THEN
        q := q || ' AND public.audit_service(a.action) = ANY($10)';
    END IF;
    IF p_in_columns IS NOT NULL OR p_like_columns IS NOT NULL OR p_exclude_columns IS NOT NULL THEN
        q := q || ' AND public.audit_entry_hints_hold(a, $14, $15, $16, $17, $18, $19)';
    END IF;
    IF p_after_id IS NOT NULL THEN
        q := q || ' AND (' || v_key || ', a.id) '
               || CASE WHEN p_desc THEN '<' ELSE '>' END
               || ' (' || v_after || ', $12)';
    END IF;
    q := q || ' ORDER BY ' || v_key || CASE WHEN p_desc THEN ' DESC' ELSE '' END
           || ', a.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END
           || ' LIMIT $13';
    RETURN QUERY EXECUTE q
        USING p_actor_subject, p_actor_tenant_id, p_trail_tenant_id,
              p_action_eq, p_action_prefix, p_at_gte, p_at_lte,
              p_audiences, p_is_error, p_services,
              p_after_value, p_after_id, p_limit,
              p_in_columns, p_in_values, p_like_columns, p_like_patterns,
              p_exclude_columns, p_exclude_patterns;
END
$$;
-- +goose StatementEnd


REVOKE ALL ON FUNCTION list_audit_entry_ids(
    text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer, text[], text[], text[], text[], text[], text[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION list_audit_entry_ids(
    text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer, text[], text[], text[], text[], text[], text[]) TO paladin_app;


-- +goose Down

DROP FUNCTION list_audit_entry_ids(text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer, text[], text[], text[], text[], text[], text[]);
DROP FUNCTION audit_entry_hints_hold(public.audit_log, text[], text[], text[], text[], text[], text[]);
DROP FUNCTION audit_hint_value(public.audit_log, text);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION list_audit_entry_ids(
    p_actor_subject   text,
    p_actor_tenant_id uuid,
    p_trail_tenant_id uuid,
    p_action_eq       text,
    p_action_prefix   text,
    p_at_gte          timestamptz,
    p_at_lte          timestamptz,
    p_audiences       text[],
    p_is_error        boolean,
    p_services        text[],
    p_order           text,
    p_desc            boolean,
    p_after_value     text,
    p_after_id        uuid,
    p_limit           integer
) RETURNS SETOF uuid
    LANGUAGE plpgsql STABLE SECURITY INVOKER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
DECLARE
    -- The sort key over a, and the cursor value cast to compare with it. Text
    -- sorts bytewise (COLLATE "C"), as the caller's comparison does.
    v_key   text;
    v_after text;
    q text := 'SELECT a.id FROM public.audit_log a WHERE true';
BEGIN
    -- One of a fixed set, named by the caller's allowlist; its name never
    -- reaches the query text.
    CASE p_order
        WHEN 'at' THEN
            v_key := 'a.at';
            v_after := '$11::timestamptz';
        WHEN 'action' THEN
            v_key := 'a.action COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        WHEN 'actor_subject' THEN
            v_key := 'a.actor_subject COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        WHEN 'resource_name' THEN
            v_key := 'a.resource_name COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        -- NULL, a call that sent no User-Agent, sorts as empty: the keyset
        -- compares (value, id), and a NULL value would compare as neither.
        WHEN 'user_agent' THEN
            v_key := 'COALESCE(a.user_agent, '''') COLLATE "C"';
            v_after := '$11 COLLATE "C"';
        ELSE
            RAISE EXCEPTION 'list_audit_entry_ids: unknown order %', p_order
                USING ERRCODE = 'invalid_parameter_value';
    END CASE;
    IF p_limit IS NULL OR p_limit < 1 THEN
        RETURN;
    END IF;
    IF p_actor_subject IS NOT NULL THEN
        q := q || ' AND a.actor_subject = $1';
    END IF;
    IF p_actor_tenant_id IS NOT NULL THEN
        q := q || ' AND a.actor_tenant_id = $2';
    END IF;
    -- A tenant's trail: what its principals did, and what was done to it.
    IF p_trail_tenant_id IS NOT NULL THEN
        q := q || ' AND (a.actor_tenant_id = $3 OR a.resource_tenant_id = $3)';
    END IF;
    IF p_action_eq IS NOT NULL THEN
        q := q || ' AND a.action = $4';
    END IF;
    -- Arrives LIKE-escaped by the caller (backslash, the default).
    IF p_action_prefix IS NOT NULL THEN
        q := q || ' AND a.action LIKE $5';
    END IF;
    IF p_at_gte IS NOT NULL THEN
        q := q || ' AND a.at >= $6';
    END IF;
    IF p_at_lte IS NOT NULL THEN
        q := q || ' AND a.at <= $7';
    END IF;
    -- The facets: each a set of answers an entry gives one of.
    IF p_audiences IS NOT NULL THEN
        q := q || ' AND a.actor_audience = ANY($8)';
    END IF;
    IF p_is_error IS NOT NULL THEN
        q := q || ' AND (COALESCE(a.error_message, '''') <> '''') = $9';
    END IF;
    IF p_services IS NOT NULL THEN
        q := q || ' AND public.audit_service(a.action) = ANY($10)';
    END IF;
    IF p_after_id IS NOT NULL THEN
        q := q || ' AND (' || v_key || ', a.id) '
               || CASE WHEN p_desc THEN '<' ELSE '>' END
               || ' (' || v_after || ', $12)';
    END IF;
    q := q || ' ORDER BY ' || v_key || CASE WHEN p_desc THEN ' DESC' ELSE '' END
           || ', a.id' || CASE WHEN p_desc THEN ' DESC' ELSE '' END
           || ' LIMIT $13';
    RETURN QUERY EXECUTE q
        USING p_actor_subject, p_actor_tenant_id, p_trail_tenant_id,
              p_action_eq, p_action_prefix, p_at_gte, p_at_lte,
              p_audiences, p_is_error, p_services,
              p_after_value, p_after_id, p_limit;
END
$$;
-- +goose StatementEnd


REVOKE ALL ON FUNCTION list_audit_entry_ids(
    text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION list_audit_entry_ids(
    text, uuid, uuid, text, text, timestamptz, timestamptz, text[], boolean, text[], text, boolean, text, uuid, integer) TO paladin_app;


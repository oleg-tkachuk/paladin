-- +goose Up

-- An audit filter narrows on actor_tenant_id and is_error too, through the
-- column hints audit_entry_hints_hold applies to the list and its facet
-- counts alike. Same signature, so the function is replaced in place.
-- +goose StatementBegin
-- An audit entry's value for a filter field, as the filter sees it: a NULL
-- column reads as "", a NULL actor tenant as the nil UUID, is_error as
-- 'true' or 'false', and `search` is cel.SearchText over the entry's text,
-- spelled as the handler builds it. A field it does not know is NULL, which
-- audit_entry_hints_hold reads as no constraint.
CREATE OR REPLACE FUNCTION audit_hint_value(a public.audit_log, p_field text) RETURNS text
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
        WHEN 'actor_tenant_id' THEN
            coalesce(a.actor_tenant_id::text, '00000000-0000-0000-0000-000000000000')
        WHEN 'is_error'       THEN
            CASE WHEN coalesce(a.error_message, '') <> '' THEN 'true' ELSE 'false' END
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

-- +goose Down
-- +goose StatementBegin
-- An audit entry's value for a filter field, as the filter sees it: a NULL
-- column reads as "", and `search` is cel.SearchText over the entry's text,
-- spelled as the handler builds it. A field it does not know is NULL, which
-- audit_entry_hints_hold reads as no constraint.
CREATE OR REPLACE FUNCTION audit_hint_value(a public.audit_log, p_field text) RETURNS text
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

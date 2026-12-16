-- +goose Up

-- Share links (ADR-0053, specs/005-share-links). A link is a row that points
-- at a limes capability: the capability holds the limits (expiry, download
-- ceiling, IP range), the row what limes does not know — the secret's hash,
-- the object and the version it was made for, and who made it.

-- A tenant's share roots: the server-held capabilities every link capability
-- is delegated from. One is current; a new one replaces it once less than
-- limits.share.max_ttl of its life is left, and the earlier ones stay until
-- their last link ends.
CREATE TABLE share_roots (
    capability_id uuid        PRIMARY KEY,
    tenant_id     uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);
CREATE INDEX share_roots_tenant_expiry_idx ON share_roots (tenant_id, expires_at DESC);

CREATE TABLE share_links (
    id                   uuid        PRIMARY KEY,
    tenant_id            uuid        NOT NULL,
    collection_id        uuid        NOT NULL,
    object_id            uuid        NOT NULL,
    -- objects.current_version_id when the link was made; NULL on a
    -- collection that keeps no versions.
    version_id           uuid,
    -- objects.bytes_written_at when the link was made: a later write under
    -- the key orphans the link rather than serve new bytes to an old
    -- recipient. NULL for an object promoted before 111.
    bytes_written_at     timestamptz,
    capability_id        uuid        NOT NULL UNIQUE,
    root_capability_id   uuid        NOT NULL,
    -- The caller's capability, when it was one: its revocation, or an
    -- ancestor's, revokes the link (explicit cascade).
    parent_capability_id uuid,
    -- SHA-256 of the URL's secret. The secret itself is never stored.
    secret_hash          bytea       NOT NULL CHECK (octet_length(secret_hash) = 32),
    created_by           text        NOT NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    expires_at           timestamptz NOT NULL,
    -- NULL: no download limit.
    max_downloads        bigint      CHECK (max_downloads IS NULL OR max_downloads >= 1),
    source_ip_cidr       text[]      NOT NULL DEFAULT '{}',
    content_disposition  text        NOT NULL DEFAULT 'attachment'
                                     CHECK (content_disposition IN ('attachment', 'inline')),
    note                 text        NOT NULL DEFAULT '' CHECK (char_length(note) <= 256),
    revoked_at           timestamptz,
    revoke_reason        text,
    -- Set when the link was found unable to serve its pinned bytes.
    orphaned_at          timestamptz,
    -- Set once its last download was charged, for the exhausted event.
    exhausted_at         timestamptz,
    CHECK ((revoked_at IS NULL) = (revoke_reason IS NULL)),
    FOREIGN KEY (tenant_id, object_id) REFERENCES objects (tenant_id, id) ON DELETE CASCADE
);
CREATE INDEX share_links_tenant_created_idx ON share_links (tenant_id, created_at DESC, id DESC);
CREATE INDEX share_links_object_idx ON share_links (object_id);
CREATE INDEX share_links_collection_idx ON share_links (tenant_id, collection_id);
CREATE INDEX share_links_parent_capability_idx ON share_links (parent_capability_id)
    WHERE parent_capability_id IS NOT NULL;
CREATE INDEX share_links_root_idx ON share_links (root_capability_id);
-- The share_links_active quota counts these.
CREATE INDEX share_links_live_idx ON share_links (tenant_id, expires_at)
    WHERE revoked_at IS NULL AND orphaned_at IS NULL;

-- Download sessions: one download is one session, so a Range resume after
-- the presigned URL expired is redirected again without a charge.
CREATE TABLE share_link_sessions (
    id            uuid        PRIMARY KEY,
    tenant_id     uuid        NOT NULL,
    share_link_id uuid        NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
    -- SHA-256 of the cookie's token.
    token_hash    bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);
CREATE INDEX share_link_sessions_link_idx ON share_link_sessions (share_link_id);
CREATE INDEX share_link_sessions_expiry_idx ON share_link_sessions (expires_at);

ALTER TABLE share_roots ENABLE ROW LEVEL SECURITY;
ALTER TABLE share_roots FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON share_roots FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

ALTER TABLE share_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE share_links FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON share_links FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

ALTER TABLE share_link_sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE share_link_sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON share_link_sessions FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

-- A redemption arrives with no credential, so no tenant to scope the
-- session by: this tells it the tenant of one link, and nothing else, so the
-- rest of the redemption runs scoped to that tenant. The secret is checked
-- after, under RLS.
-- +goose StatementBegin
CREATE FUNCTION share_link_tenant(p_id uuid) RETURNS uuid
    LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path TO 'pg_catalog', 'pg_temp'
    AS $$
    SELECT tenant_id FROM public.share_links WHERE id = p_id
$$;
-- +goose StatementEnd

-- A SECURITY DEFINER function is executable by PUBLIC unless revoked.
REVOKE ALL ON FUNCTION share_link_tenant(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION share_link_tenant(uuid) TO paladin_app;

-- +goose Down
DROP FUNCTION IF EXISTS share_link_tenant(uuid);
DROP TABLE IF EXISTS share_link_sessions;
DROP TABLE IF EXISTS share_links;
DROP TABLE IF EXISTS share_roots;

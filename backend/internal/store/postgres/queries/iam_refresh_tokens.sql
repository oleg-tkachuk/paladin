-- name: InsertRefreshToken :exec
-- parent_id is the token this one was rotated from, NULL for a login. The
-- oauth_* columns record the OAuth grant, NULL for a console login.
INSERT INTO refresh_tokens (id, user_id, tenant_id, family_id, issued_at, expires_at, parent_id,
                            oauth_client_id, oauth_audience, oauth_scopes)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.narg(parent_id),
        sqlc.narg(oauth_client_id), sqlc.narg(oauth_audience), sqlc.narg(oauth_scopes)::text[]);

-- name: GetRefreshToken :one
SELECT id, user_id, tenant_id, family_id, issued_at, expires_at, revoked, superseded_at,
       parent_id, first_used_at, oauth_client_id, oauth_audience, oauth_scopes
FROM refresh_tokens
WHERE id = $1;

-- name: MarkRefreshTokenUsed :exec
-- Record the first presentation. Once set, this token is no longer a lost
-- successor its parent's holder may recover.
UPDATE refresh_tokens
SET first_used_at = now()
WHERE id = $1 AND first_used_at IS NULL;

-- name: GetUnusedRefreshSuccessor :one
-- The successor a rotation of $1 minted and nobody has presented yet: what a
-- client that lost the rotation response never received. A revoked successor
-- (its family killed) is not offered.
SELECT id, user_id, tenant_id, family_id, issued_at, expires_at, revoked, superseded_at,
       parent_id, first_used_at, oauth_client_id, oauth_audience, oauth_scopes
FROM refresh_tokens
WHERE parent_id = $1 AND first_used_at IS NULL AND revoked = FALSE
ORDER BY issued_at DESC
LIMIT 1;

-- name: RevokeRefreshToken :exec
-- Revocation FOR CAUSE — logout. Leaves superseded_at NULL, so this token is
-- never mistaken for one that was merely rotated.
UPDATE refresh_tokens
SET revoked = TRUE
WHERE id = $1;

-- name: SupersedeRefreshToken :execrows
-- Rotation: the holder traded this token for a successor. Distinct from
-- RevokeRefreshToken so a superseded token can be tolerated briefly (the
-- holder is racing its own rotation) while a revoked one never is.
--
-- `revoked = FALSE` is the load-bearing clause, and :execrows is why it can be:
-- this UPDATE is how the database ARBITRATES a rotation race. Two requests
-- carrying one live token both read it as valid — the reads cannot see each
-- other — so without the guard both would supersede it and both would mint a
-- successor, forking the family into two live chains that reuse detection can
-- no longer reason about. With it, exactly one caller updates a row; the other
-- gets zero and knows it lost. That verdict is atomic and it is in the
-- database, which is what lets any number of BFF replicas rotate safely
-- without sharing anything.
UPDATE refresh_tokens
SET revoked = TRUE, superseded_at = now()
WHERE id = $1 AND revoked = FALSE;

-- name: RevokeRefreshTokensForUser :execrows
UPDATE refresh_tokens
SET revoked = TRUE
WHERE user_id = $1 AND revoked = FALSE;

-- name: RevokeRefreshTokenFamily :execrows
-- Kill a whole session: reuse detection (ADR-0009) and logout both land here.
-- The family of the given id only — the compromised or ended chain, never all
-- of the user's sessions.
--
-- Two effects, and the second is not decoration. Clearing superseded_at across
-- the family is what tells the supersession grace window that this session was
-- DELIBERATELY ended rather than merely rotated. That stamp is written once by
-- rotation and was never revisited, so a predecessor stayed "recently
-- superseded" after its family was killed and the window kept honouring it for
-- the rest of its thirty seconds: a logged-out session still minted access
-- tokens, and so did one that reuse detection had just revoked on suspicion of
-- theft. Reproduced on a live stack — log in, load a page, log out, present
-- the pre-rotation token — before it was closed.
--
-- Asking a family-liveness question instead would have been wrong: rotation
-- supersedes the old token and inserts the new one in two statements, so there
-- is an instant where the family legitimately has no live member, and a
-- concurrent sibling would have been refused for a race rather than a
-- revocation. The fact belongs on the row, written by the revocation itself.
--
-- Touches already-revoked members too, so the row count is members affected
-- rather than sessions ended.
UPDATE refresh_tokens
SET revoked = TRUE, superseded_at = NULL
WHERE family_id = (SELECT rt.family_id FROM refresh_tokens AS rt WHERE rt.id = $1)
  AND (revoked = FALSE OR superseded_at IS NOT NULL);

-- name: PurgeExpiredRefreshTokens :execrows
-- Bounded batch (10k). Worker loops until result is 0.
DELETE FROM refresh_tokens
WHERE ctid IN (
    SELECT rt.ctid FROM refresh_tokens AS rt
    WHERE rt.expires_at < $1
    ORDER BY rt.expires_at
    LIMIT 10000
);

-- name: ListOAuthGrantsForUser :many
-- The OAuth grants a user holds: one row per family of OAuth refresh tokens,
-- carrying its newest member — whose state is the grant's, as a rotation
-- revokes the token it replaces — and when the family began, the consent.
-- Only live grants unless include_inactive. A console login is no grant and
-- is left out.
WITH newest AS (
    SELECT DISTINCT ON (rt.family_id)
           rt.family_id, rt.oauth_client_id, rt.oauth_audience, rt.oauth_scopes,
           rt.issued_at, rt.expires_at, rt.revoked,
           (SELECT min(f.issued_at) FROM refresh_tokens AS f WHERE f.family_id = rt.family_id)::timestamptz AS granted_at
    FROM refresh_tokens AS rt
    WHERE rt.user_id = sqlc.arg(user_id)
      AND rt.oauth_client_id IS NOT NULL
    ORDER BY rt.family_id, rt.issued_at DESC
)
SELECT newest.family_id, newest.oauth_client_id, newest.oauth_audience, newest.oauth_scopes,
       newest.issued_at, newest.expires_at, newest.revoked, newest.granted_at,
       oc.client_name
FROM newest
JOIN oauth_clients AS oc ON oc.client_id = newest.oauth_client_id
WHERE sqlc.arg(include_inactive)::boolean
   OR (newest.revoked = FALSE AND newest.expires_at > sqlc.arg(now)::timestamptz)
ORDER BY newest.granted_at DESC, newest.family_id;

-- name: ListOAuthClientNames :many
-- What the named clients call themselves; one no longer registered is absent.
SELECT client_id, client_name
FROM oauth_clients
WHERE client_id = ANY(sqlc.arg(client_ids)::text[]);

-- name: RevokeOAuthGrant :execrows
-- End one OAuth grant: the family, as RevokeRefreshTokenFamily does, but
-- named by its id and only when it is this user's and an OAuth one — the
-- caller names a grant it was shown, never a console session.
UPDATE refresh_tokens
SET revoked = TRUE, superseded_at = NULL
WHERE family_id = $1
  AND user_id = $2
  AND oauth_client_id IS NOT NULL
  AND (revoked = FALSE OR superseded_at IS NOT NULL);

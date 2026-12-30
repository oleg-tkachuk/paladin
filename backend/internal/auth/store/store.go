// Package store defines the persistence seams for IAM.
//
// The interfaces are deliberately small — a User row, a RefreshToken row.
// Postgres adapters live in internal/store/postgres/iam.
package store

import (
	"context"
	"errors"
	"time"
	"uuid"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// ─── User ───────────────────────────────────────────────────────────────────

type User struct {
	UserID          uuid.UUID
	TenantID        uuid.UUID
	Subject         string
	DisplayName     string
	PasswordHash    []byte // bcrypt; empty for federated users
	Roles           []string
	Scopes          []auth.Scope
	Disabled        bool
	ResourceVersion int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastLoginAt     *time.Time
}

type UserRepository interface {
	Create(ctx context.Context, u User) (User, error)
	GetByID(ctx context.Context, id uuid.UUID) (User, error)
	GetBySubject(ctx context.Context, tenantID uuid.UUID, subject string) (User, error)
	// FindBySubjectGlobal looks up users across all tenants by subject. Returns
	// 0/1/many — caller resolves ambiguity. Capped to 5 rows so a malicious
	// scan cannot enumerate the user table via repeated calls.
	FindBySubjectGlobal(ctx context.Context, subject string) ([]User, error)
	// ListMembershipsBySubject returns one page of the tenants a subject
	// belongs to, ordered by membership creation, with the cursor being the
	// previous page's last (created_at, id). FindBySubjectGlobal caps its
	// result — it exists to detect an ambiguous login, not to enumerate — so
	// this is a separate query.
	//
	// Callers that need to answer "is this subject a member of tenant X"
	// should use GetBySubject instead of scanning this: SwitchTenant used to
	// walk the whole list, which is why it broke when an earlier version
	// capped the query at five rows.
	ListMembershipsBySubject(ctx context.Context, subject string, afterCreated time.Time, afterID uuid.UUID, limit int32) ([]User, error)
	Update(ctx context.Context, u User, expectedVersion int64) (User, error)
	Delete(ctx context.Context, id uuid.UUID, expectedVersion int64) error
	List(ctx context.Context, args ListUsersArgs) ([]User, string, error)
	UpdatePasswordHash(ctx context.Context, id uuid.UUID, hash []byte) error
	TouchLogin(ctx context.Context, id uuid.UUID, at time.Time) error
}

type ListUsersArgs struct {
	TenantID  uuid.UUID // uuid.Nil = cross-tenant (platform-admin)
	PageSize  int32
	PageToken string
	// Filter is the caller's CEL expression. The store pushes its
	// SQL-expressible conjuncts into the query so the predicate selects from
	// the table rather than from one page; userh still evaluates the whole
	// expression over the returned rows, which stays authoritative.
	//
	// It sat here unread for a long time before that — the field existed at
	// every layer and was applied at none, so the RPC accepted a filter that
	// did nothing.
	Filter string
}

// ─── Refresh tokens ─────────────────────────────────────────────────────────

// RefreshTokenRepository tracks issued refresh tokens so the IAM service can
// revoke them on rotation, password change, or logout. The hashed `jti` is
// the primary key — never store the token value itself.
type RefreshTokenRepository interface {
	Insert(ctx context.Context, t RefreshToken) error
	Get(ctx context.Context, jti uuid.UUID) (RefreshToken, error)
	Revoke(ctx context.Context, jti uuid.UUID) error

	// Supersede marks a token as rotated for a successor. Distinct from Revoke
	// on purpose: revocation for cause must never be tolerated, while a token
	// its own holder just traded in may be, briefly, by the non-consuming
	// paths — see ExchangeAudience.
	//
	// Returns ErrAlreadyRotated when the token was ALREADY superseded or
	// revoked, which is how a rotation race is decided: the update is
	// conditional on the row still being live, so exactly one of two
	// concurrent callers wins and the other is told so. The loser has not
	// found a stolen token — it holds a token a sibling traded in moments
	// ago — so it must not trigger reuse detection.
	Supersede(ctx context.Context, jti uuid.UUID) error

	// GetAny returns the row whether or not it is revoked. Get refuses a
	// revoked token, which is right for the consuming paths and useless for a
	// caller that needs to ask WHY it was revoked.
	GetAny(ctx context.Context, jti uuid.UUID) (RefreshToken, error)
	RevokeForUser(ctx context.Context, userID uuid.UUID) (int64, error)

	// MarkUsed records the token's first presentation; later calls change
	// nothing. A used successor is never handed to its parent's holder.
	MarkUsed(ctx context.Context, jti uuid.UUID) error
	// UnusedSuccessor returns the live, never-presented token a rotation of
	// parent minted, or ErrNotFound. That is the token a client which lost the
	// rotation response never received.
	UnusedSuccessor(ctx context.Context, parent uuid.UUID) (RefreshToken, error)

	// RevokeFamilyOf ends a whole session: every token sharing the family of
	// the given jti (ADR-0009). Reuse detection and logout both use it.
	//
	// It also CLEARS supersession across the family, which is what stops the
	// grace window from honouring a predecessor of a killed session — see the
	// query's own comment. Returns the number of members affected.
	RevokeFamilyOf(ctx context.Context, jti uuid.UUID) (int64, error)
	PurgeExpired(ctx context.Context, olderThan time.Time) (int64, error)
}

type RefreshToken struct {
	JTI uuid.UUID
	// FamilyID groups a login + all its subsequent rotations. A new login
	// starts a family; each rotation inherits it. Reuse-detection revokes by
	// family so only the compromised chain dies (ADR-0009).
	FamilyID  uuid.UUID
	UserID    uuid.UUID
	TenantID  uuid.UUID
	IssuedAt  time.Time
	ExpiresAt time.Time
	Revoked   bool
	// SupersededAt is set only when this token was ROTATED for a successor —
	// never by logout and never by reuse detection. It is what lets a handler
	// tell "the holder traded this in three seconds ago" from "this token was
	// killed for cause", which the Revoked boolean alone cannot express.
	SupersededAt *time.Time
	// ParentID is the token this one was rotated from; uuid.Nil for a login.
	ParentID uuid.UUID
	// FirstUsedAt is when this token was first presented; nil until then. A
	// rotated token still unused is what a lost rotation response leaves
	// behind, and the only kind its parent's holder may recover.
	FirstUsedAt *time.Time
	// OAuth is the grant the OAuth Authorization Server issued this token
	// under; nil for a console login. Each flow redeems only its own tokens
	// (ADR-0035).
	OAuth *OAuthGrant
}

// OAuthGrant is what a user consented to at /oauth/authorize: the client,
// the audience and the scopes. A rotation re-issues the same grant.
type OAuthGrant struct {
	ClientID string
	Audience string
	Scopes   []string
}

// UserOAuthGrant is one grant a user holds: a family of OAuth refresh
// tokens, named by its family id. GrantedAt is when the user consented,
// RefreshedAt when the client last rotated, ExpiresAt when the newest token
// lapses unless rotated again, State whether it still lets its client in.
// ClientName is what the client calls itself.
type UserOAuthGrant struct {
	ID          uuid.UUID
	Grant       OAuthGrant
	ClientName  string
	GrantedAt   time.Time
	RefreshedAt time.Time
	ExpiresAt   time.Time
	State       OAuthGrantState
}

// OAuthGrantState is a grant's standing, read off its newest refresh token:
// a rotation revokes the token it replaces, so only the newest one speaks
// for the grant.
type OAuthGrantState int

const (
	// OAuthGrantActive is a grant whose client may still refresh.
	OAuthGrantActive OAuthGrantState = iota + 1
	// OAuthGrantRevoked was ended by the user, an admin or reuse detection.
	OAuthGrantRevoked
	// OAuthGrantExpired lapsed because its client stopped rotating.
	OAuthGrantExpired
)

// OAuthGrantStateOf classifies a grant by its newest token. A revoked token
// is a revoked grant even past its expiry: the revoke is what ended it.
func OAuthGrantStateOf(revoked bool, expiresAt, now time.Time) OAuthGrantState {
	switch {
	case revoked:
		return OAuthGrantRevoked
	case !expiresAt.After(now):
		return OAuthGrantExpired
	default:
		return OAuthGrantActive
	}
}

// OAuthGrantStore lists and ends the OAuth grants a user holds. Ending one
// revokes its refresh tokens; an access token already issued lives out its
// short lifetime.
type OAuthGrantStore interface {
	// ListOAuthGrants lists the user's live grants as of now, and with
	// includeInactive the revoked and expired ones its rows still hold.
	ListOAuthGrants(ctx context.Context, userID uuid.UUID, now time.Time, includeInactive bool) ([]UserOAuthGrant, error)
	// OAuthClientNames is what each of the clients calls itself, by client
	// id; a client no longer registered is absent.
	OAuthClientNames(ctx context.Context, clientIDs []string) (map[string]string, error)
	// RevokeOAuthGrant ends the user's grant id, and reports whether there
	// was one: a grant of another user, or no grant at all, is not touched.
	RevokeOAuthGrant(ctx context.Context, userID, grantID uuid.UUID) (bool, error)
}

// ─── Common errors ──────────────────────────────────────────────────────────

var (
	ErrNotFound        = errors.New("resource not found")
	ErrVersionMismatch = errors.New("resource_version mismatch")
	ErrSubjectTaken    = errors.New("subject already exists in tenant")
	ErrTokenRevoked    = errors.New("refresh token revoked")
	// ErrAlreadyRotated means a conditional Supersede matched no row: the
	// token was already traded in (or revoked) by the time this caller got
	// there. Distinct from ErrTokenRevoked, which describes a token found
	// revoked on READ; this one describes losing a WRITE race, and the
	// difference matters because only the latter is provably concurrent.
	ErrAlreadyRotated = errors.New("refresh token already rotated")
	// ErrInvalidPageToken is a listing's answer to a page token it did not
	// mint: the caller's to fix, not the store's failure.
	ErrInvalidPageToken = errors.New("invalid page_token")
)

// Register the IAM store sentinels with the central error→Connect-code mapper
// (ADR-0002). ErrNotFound→NotFound is the generic mapping; authh deliberately
// maps it to Unauthenticated INLINE on the login/refresh paths (so it never
// reaches MapError), which is why both coexist. ErrTokenRevoked is handled
// inline (reuse-detection) and intentionally not registered.
func init() {
	apiutil.RegisterError(ErrNotFound, connect.CodeNotFound, commonv1.ErrorReason_ERROR_REASON_NOT_FOUND)
	apiutil.RegisterError(ErrVersionMismatch, connect.CodeAborted, commonv1.ErrorReason_ERROR_REASON_VERSION_CONFLICT)
	apiutil.RegisterError(ErrSubjectTaken, connect.CodeAlreadyExists, commonv1.ErrorReason_ERROR_REASON_SUBJECT_TAKEN)
	apiutil.RegisterError(ErrInvalidPageToken, connect.CodeInvalidArgument, commonv1.ErrorReason_ERROR_REASON_INVALID_ARGUMENT)
}

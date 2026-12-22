package adapters

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// ShareLinkRepo satisfies sharelink.Store.
type ShareLinkRepo struct {
	q    *sqlc.Queries
	pool *pgxpool.Pool
}

func NewShareLinkRepo(q *sqlc.Queries, pool *pgxpool.Pool) *ShareLinkRepo {
	return &ShareLinkRepo{q: q, pool: pool}
}

var _ sharelink.Store = (*ShareLinkRepo)(nil)

// inTx runs fn on a transaction scoped as ctx is.
func (r *ShareLinkRepo) inTx(ctx context.Context, fn func(q *sqlc.Queries, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(r.q.WithTx(tx), tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func shareRootFrom(row sqlc.ShareRoot) sharelink.Root {
	return sharelink.Root{CapabilityID: uuidFrom(row.CapabilityID), TenantID: uuidFrom(row.TenantID), ExpiresAt: timeFrom(row.ExpiresAt)}
}

func (r *ShareLinkRepo) CurrentRoot(ctx context.Context, tenantID uuid.UUID, minExpiry time.Time) (sharelink.Root, bool, error) {
	row, err := r.q.CurrentShareRoot(ctx, pgUUID(tenantID), pgTS(minExpiry))
	if errors.Is(err, pgx.ErrNoRows) {
		return sharelink.Root{}, false, nil
	}
	if err != nil {
		return sharelink.Root{}, false, err
	}
	return shareRootFrom(row), true, nil
}

func (r *ShareLinkRepo) NewRoot(ctx context.Context, tenantID uuid.UUID, minExpiry time.Time, issue func(ctx context.Context) (sharelink.Root, error)) (sharelink.Root, error) {
	var out sharelink.Root
	err := r.inTx(ctx, func(q *sqlc.Queries, _ pgx.Tx) error {
		if err := q.LockShareRoots(ctx, tenantID.String()); err != nil {
			return fmt.Errorf("lock share roots: %w", err)
		}
		row, err := q.CurrentShareRoot(ctx, pgUUID(tenantID), pgTS(minExpiry))
		if err == nil {
			out = shareRootFrom(row)
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		root, err := issue(ctx)
		if err != nil {
			return err
		}
		if err := q.InsertShareRoot(ctx, pgUUID(root.CapabilityID), pgUUID(tenantID), pgTS(time.Now().UTC()), pgTS(root.ExpiresAt)); err != nil {
			return fmt.Errorf("record share root: %w", err)
		}
		out = root
		return nil
	})
	return out, err
}

func (r *ShareLinkRepo) InsertLink(ctx context.Context, l sharelink.Link, onTx sharelink.TxHook) error {
	var maxDownloads *int64
	if l.MaxDownloads > 0 {
		maxDownloads = &l.MaxDownloads
	}
	cidrs := l.SourceIPCIDR
	if cidrs == nil {
		cidrs = []string{}
	}
	return r.inTx(ctx, func(q *sqlc.Queries, tx pgx.Tx) error {
		if err := q.InsertShareLink(ctx, pgUUID(l.ID), pgUUID(l.TenantID), pgUUID(l.CollectionID), pgUUID(l.ObjectID),
			pgUUID(l.VersionID), pgTS(l.BytesWrittenAt), pgUUID(l.CapabilityID), pgUUID(l.RootCapabilityID),
			pgUUID(l.ParentCapabilityID), l.SecretHash, l.CreatedBy, pgTS(l.CreatedAt), pgTS(l.ExpiresAt),
			maxDownloads, cidrs, l.Disposition, l.Note); err != nil {
			return err
		}
		if onTx != nil {
			return onTx(ctx, tx)
		}
		return nil
	})
}

// shareLinkFrom is the link row holds; objectCurrent is the version its
// object reads as, for whether the link still serves that one.
func shareLinkFrom(row sqlc.ShareLink, collection, key string, objectCurrent pgtype.UUID) sharelink.Link {
	l := sharelink.Link{
		ID: uuidFrom(row.ID), TenantID: uuidFrom(row.TenantID), CollectionID: uuidFrom(row.CollectionID),
		Collection: collection, ObjectID: uuidFrom(row.ObjectID), ObjectKey: key,
		VersionID: uuidFrom(row.VersionID), BytesWrittenAt: timeFrom(row.BytesWrittenAt),
		CapabilityID: uuidFrom(row.CapabilityID), RootCapabilityID: uuidFrom(row.RootCapabilityID),
		ParentCapabilityID: uuidFrom(row.ParentCapabilityID), SecretHash: row.SecretHash,
		CreatedBy: row.CreatedBy, CreatedAt: timeFrom(row.CreatedAt),
		SourceIPCIDR: slices.Clone(row.SourceIpCidr), Disposition: row.ContentDisposition, Note: row.Note,
		RevokeReason: derefStr(row.RevokeReason),
		// A link with no version of its own serves only the current bytes.
		VersionCurrent: !row.VersionID.Valid || uuidFrom(row.VersionID) == uuidFrom(objectCurrent),
		Marks: sharelink.Marks{
			ExpiresAt: timeFrom(row.ExpiresAt), RevokedAt: timeFrom(row.RevokedAt),
			OrphanedAt: timeFrom(row.OrphanedAt), ExhaustedAt: timeFrom(row.ExhaustedAt),
		},
	}
	if row.MaxDownloads != nil {
		l.MaxDownloads = *row.MaxDownloads
	}
	return l
}

func (r *ShareLinkRepo) GetLink(ctx context.Context, id uuid.UUID) (sharelink.Link, error) {
	row, err := r.q.GetShareLink(ctx, pgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return sharelink.Link{}, sharelink.ErrNotFound
	}
	if err != nil {
		return sharelink.Link{}, err
	}
	return shareLinkFrom(sqlc.ShareLink{
		ID: row.ID, TenantID: row.TenantID, CollectionID: row.CollectionID, ObjectID: row.ObjectID,
		VersionID: row.VersionID, BytesWrittenAt: row.BytesWrittenAt, CapabilityID: row.CapabilityID,
		RootCapabilityID: row.RootCapabilityID, ParentCapabilityID: row.ParentCapabilityID,
		SecretHash: row.SecretHash, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt,
		MaxDownloads: row.MaxDownloads, SourceIpCidr: row.SourceIpCidr, ContentDisposition: row.ContentDisposition,
		Note: row.Note, RevokedAt: row.RevokedAt, RevokeReason: row.RevokeReason, OrphanedAt: row.OrphanedAt,
		ExhaustedAt: row.ExhaustedAt,
	}, row.CollectionName, row.ObjectPath, row.ObjectCurrentVersionID), nil
}

func (r *ShareLinkRepo) ListLinks(ctx context.Context, lq sharelink.ListQuery) ([]sharelink.Link, error) {
	var after pgtype.Timestamptz
	var afterID pgtype.UUID
	if lq.After != nil {
		after, afterID = pgTS(lq.After.CreatedAt), pgUUID(lq.After.ID)
	}
	want := func(s sharelink.State) bool { return slices.Contains(lq.States, s) }
	var collection *string
	if lq.Collection != "" {
		collection = &lq.Collection
	}
	rows, err := r.q.ListShareLinks(ctx, pgUUID(lq.TenantID), collection, pgUUID(lq.ObjectID),
		after, afterID, len(lq.States) == 0,
		want(sharelink.StateRevoked), want(sharelink.StateOrphaned), want(sharelink.StateExhausted),
		want(sharelink.StateExpired), pgTS(lq.Now), want(sharelink.StateActive), int32(lq.Limit))
	if err != nil {
		return nil, err
	}
	out := make([]sharelink.Link, 0, len(rows))
	for _, row := range rows {
		out = append(out, shareLinkFrom(sqlc.ShareLink{
			ID: row.ID, TenantID: row.TenantID, CollectionID: row.CollectionID, ObjectID: row.ObjectID,
			VersionID: row.VersionID, BytesWrittenAt: row.BytesWrittenAt, CapabilityID: row.CapabilityID,
			RootCapabilityID: row.RootCapabilityID, ParentCapabilityID: row.ParentCapabilityID,
			SecretHash: row.SecretHash, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt,
			MaxDownloads: row.MaxDownloads, SourceIpCidr: row.SourceIpCidr, ContentDisposition: row.ContentDisposition,
			Note: row.Note, RevokedAt: row.RevokedAt, RevokeReason: row.RevokeReason, OrphanedAt: row.OrphanedAt,
			ExhaustedAt: row.ExhaustedAt,
		}, row.CollectionName, row.ObjectPath, row.ObjectCurrentVersionID))
	}
	return out, nil
}

func (r *ShareLinkRepo) CountLive(ctx context.Context, tenantID uuid.UUID, now time.Time) (int64, *int64, error) {
	row, err := r.q.CountLiveShareLinks(ctx, pgUUID(tenantID), pgTS(now))
	if err != nil {
		return 0, nil, err
	}
	return row.Live, row.Ceiling, nil
}

func (r *ShareLinkRepo) RevokeLink(ctx context.Context, id uuid.UUID, reason string, now time.Time, onRevoked func(ctx context.Context, tx pgx.Tx, l sharelink.Link) error) (sharelink.Link, error) {
	var out sharelink.Link
	// Postgres keeps microseconds: the time compared below is the one stored.
	now = now.Truncate(time.Microsecond)
	err := r.inTx(ctx, func(q *sqlc.Queries, tx pgx.Tx) error {
		row, err := q.RevokeShareLink(ctx, pgTS(now), &reason, pgUUID(id))
		if errors.Is(err, pgx.ErrNoRows) {
			return sharelink.ErrNotFound
		}
		if err != nil {
			return err
		}
		full, err := q.GetShareLink(ctx, row.ID)
		if err != nil {
			return err
		}
		out = shareLinkFrom(sqlc.ShareLink{
			ID: full.ID, TenantID: full.TenantID, CollectionID: full.CollectionID, ObjectID: full.ObjectID,
			VersionID: full.VersionID, BytesWrittenAt: full.BytesWrittenAt, CapabilityID: full.CapabilityID,
			RootCapabilityID: full.RootCapabilityID, ParentCapabilityID: full.ParentCapabilityID,
			SecretHash: full.SecretHash, CreatedBy: full.CreatedBy, CreatedAt: full.CreatedAt, ExpiresAt: full.ExpiresAt,
			MaxDownloads: full.MaxDownloads, SourceIpCidr: full.SourceIpCidr, ContentDisposition: full.ContentDisposition,
			Note: full.Note, RevokedAt: full.RevokedAt, RevokeReason: full.RevokeReason, OrphanedAt: full.OrphanedAt,
			ExhaustedAt: full.ExhaustedAt,
		}, full.CollectionName, full.ObjectPath, full.ObjectCurrentVersionID)
		// Revoked by this call: its revoked_at is the one it set.
		if onRevoked != nil && out.RevokedAt.Equal(now) {
			return onRevoked(ctx, tx, out)
		}
		return nil
	})
	return out, err
}

func (r *ShareLinkRepo) LinksUnder(ctx context.Context, ids []uuid.UUID) ([]sharelink.LinkRef, error) {
	pg := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		pg[i] = pgUUID(id)
	}
	rows, err := r.q.ShareLinksUnderCapabilities(auth.WithCrossTenantRead(ctx), pg)
	if err != nil {
		return nil, err
	}
	out := make([]sharelink.LinkRef, 0, len(rows))
	for _, row := range rows {
		out = append(out, sharelink.LinkRef{
			ID: uuidFrom(row.ID), TenantID: uuidFrom(row.TenantID), CapabilityID: uuidFrom(row.CapabilityID), ByRoot: row.ByRoot,
		})
	}
	return out, nil
}

func (r *ShareLinkRepo) MarkOrphaned(ctx context.Context, id uuid.UUID, now time.Time) error {
	return r.q.MarkShareLinkOrphaned(ctx, pgTS(now), pgUUID(id))
}

func (r *ShareLinkRepo) MarkExhausted(ctx context.Context, id uuid.UUID, now time.Time, onTx sharelink.TxHook) (bool, error) {
	marked := false
	err := r.inTx(ctx, func(q *sqlc.Queries, tx pgx.Tx) error {
		_, err := q.MarkShareLinkExhausted(ctx, pgTS(now), pgUUID(id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		marked = true
		if onTx != nil {
			return onTx(ctx, tx)
		}
		return nil
	})
	return marked, err
}

func (r *ShareLinkRepo) LinkTenant(ctx context.Context, id uuid.UUID) (uuid.UUID, bool, error) {
	t, err := r.q.ShareLinkTenant(ctx, pgUUID(id))
	if err != nil {
		return uuid.Nil(), false, err
	}
	return uuidFrom(t), t.Valid, nil
}

func (r *ShareLinkRepo) PinnedObject(ctx context.Context, objectID, versionID uuid.UUID) (sharelink.PinnedObject, bool, error) {
	row, err := r.q.ShareLinkObject(ctx, pgUUID(versionID), pgUUID(objectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return sharelink.PinnedObject{}, false, nil
	}
	if err != nil {
		return sharelink.PinnedObject{}, false, err
	}
	var size int64
	if row.SizeBytes != nil {
		size = *row.SizeBytes
	}
	obj := sharelink.PinnedObject{
		Available:        row.State == sqlc.ObjectStateAVAILABLE,
		Tainted:          len(row.Taint) > 0,
		CurrentVersionID: uuidFrom(row.CurrentVersionID),
		BytesWrittenAt:   timeFrom(row.BytesWrittenAt),
		ContentType:      row.ContentType,
		SizeBytes:        size,
		CollectionID:     uuidFrom(row.CollectionID),
		Collection:       row.CollectionName,
		Key:              row.Path,
		StorageKey:       row.StorageKey,
	}
	pinVersion(&obj, versionID, row)
	return obj, true, nil
}

// pinVersion records what row found of the version versionID: its bytes,
// served in place of the current ones, a version from before keys, or none.
func pinVersion(obj *sharelink.PinnedObject, versionID uuid.UUID, row sqlc.ShareLinkObjectRow) {
	switch {
	case versionID == uuid.Nil():
		obj.Version = sharelink.VersionNotAsked
	case !row.PinnedVersionID.Valid:
		obj.Version = sharelink.VersionGone
	case row.PinnedStorageKey == nil:
		obj.Version = sharelink.VersionWithoutKey
	case uuidFrom(row.CurrentVersionID) == versionID &&
		statemachine.NormalizeETag(derefStr(row.Etag)) != statemachine.NormalizeETag(derefStr(row.PinnedEtag)):
		obj.Version = sharelink.VersionRewritten
	default:
		obj.Version = sharelink.VersionWithBytes
		obj.StorageKey = *row.PinnedStorageKey
		if row.PinnedSizeBytes != nil {
			obj.SizeBytes = *row.PinnedSizeBytes
		}
		if row.PinnedContentType != nil {
			obj.ContentType = *row.PinnedContentType
		}
	}
}

func (r *ShareLinkRepo) InsertSession(ctx context.Context, s sharelink.Session) error {
	if err := r.q.DeleteExpiredShareLinkSessions(ctx, pgUUID(s.LinkID), pgTS(s.CreatedAt)); err != nil {
		return err
	}
	return r.q.InsertShareLinkSession(ctx, pgUUID(s.ID), pgUUID(s.TenantID), pgUUID(s.LinkID), s.TokenHash[:],
		pgTS(s.CreatedAt), pgTS(s.ExpiresAt))
}

func (r *ShareLinkRepo) LiveSession(ctx context.Context, linkID uuid.UUID, hash sharelink.Hash, now time.Time) (bool, error) {
	_, err := r.q.LiveShareLinkSession(ctx, pgUUID(linkID), hash[:], pgTS(now))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

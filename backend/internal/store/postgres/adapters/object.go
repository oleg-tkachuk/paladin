package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"go.uber.org/zap"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/keyset"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/purgedebt"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// ObjectRepo satisfies object.Repository. BucketCompletionMode walks the
// collection → storage_backend path, so the adapter needs the raw pool.
type ObjectRepo struct {
	q    *sqlc.Queries
	pool *pgxpool.Pool
	// reads serves the lag-tolerant reads — ListObjects, CountObjects,
	// ListDistinctTags — from the read replica when one is enabled. Every
	// other method, writes and point lookups alike, stays on q/pool.
	reads Reader
}

// Reader runs a read on whichever database should serve it;
// postgres.ReadRouter is the production one.
type Reader interface {
	Read(ctx context.Context, fn func(db sqlc.DBTX) error) error
}

// primaryReader is the Reader for a repo with no replica.
type primaryReader struct{ db sqlc.DBTX }

func (p primaryReader) Read(_ context.Context, fn func(db sqlc.DBTX) error) error { return fn(p.db) }

func NewObjectRepo(q *sqlc.Queries, pool *pgxpool.Pool) *ObjectRepo {
	r := &ObjectRepo{q: q, pool: pool}
	if pool != nil {
		r.reads = primaryReader{db: pool}
	}
	return r
}

// WithReads routes the repo's lag-tolerant reads through rd. A nil rd keeps
// them on the primary.
func (r *ObjectRepo) WithReads(rd Reader) *ObjectRepo {
	if rd != nil {
		r.reads = rd
	}
	return r
}

// read runs fn through the configured Reader, or on q when the repo was built
// without a pool (unit tests over a mocked Querier).
func (r *ObjectRepo) read(ctx context.Context, fn func(q sqlc.Querier, db sqlc.DBTX) error) error {
	if r.reads == nil {
		return fn(r.q, r.pool)
	}
	return r.reads.Read(ctx, func(db sqlc.DBTX) error { return fn(sqlc.New(db), db) })
}

var _ objecth.Repository = (*ObjectRepo)(nil)

func (r *ObjectRepo) CreateObject(ctx context.Context, args objecth.CreateObjectArgs) (objecth.Object, error) {
	// Every handler admits the key where it enters; a caller that did not is
	// refused here, before a row claims a path its bytes could not have.
	if _, err := storagepath.Compose(args.TenantID, args.Collection, args.Key); err != nil {
		return objecth.Object{}, fmt.Errorf("create object: %w", err)
	}
	if args.Path.IsZero() {
		return objecth.Object{}, fmt.Errorf("create object: %w", ErrNoObjectPath)
	}
	if args.ObjectID == uuid.Nil() {
		return objecth.Object{}, fmt.Errorf("create object: %w", ErrNoObjectID)
	}
	objectID := args.ObjectID
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return objecth.Object{}, fmt.Errorf("begin create object: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := r.q.WithTx(tx)
	// The collection is known by name here; CreateObject stores its id.
	// Resolved rather than joined because sqlc rejects a parameter used only
	// inside a subquery in VALUES.
	collectionID, err := qtx.ResolveCollectionID(ctx, pgUUID(args.TenantID), args.Collection)
	if err != nil {
		return objecth.Object{}, fmt.Errorf("resolve collection %q: %w", args.Collection, err)
	}
	uploadBucketID, err := resolveUploadBucket(ctx, qtx, args.UploadBackendID, args.UploadBucket)
	if err != nil {
		return objecth.Object{}, err
	}
	if err := qtx.CreateObject(ctx,
		pgUUID(objectID),
		pgUUID(args.TenantID),
		collectionID,
		args.Key,
		sqlc.ObjectStatePENDING,
		args.ContentType,
		args.SizeBytes,
		checksumAlgoInt(args.ChecksumAlgo),
		strPtr(args.ChecksumValue),
		encodeMap(args.Metadata),
		encodeMap(args.Tags),
		strPtr(args.ExternalRef),
		pgTS(args.PresignExpiresAt),
		args.PublicURL,
		pgUUID(args.CreatedByOperation),
		uploadBucketID,
		args.Path.String(),
	); err != nil {
		return objecth.Object{}, fmt.Errorf("create object: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return objecth.Object{}, fmt.Errorf("commit create object: %w", err)
	}
	return r.getByID(ctx, args.TenantID, objectID)
}

// ErrNoObjectID is a new object created without the id its path was minted
// for (objecth.NewObjectPath).
var ErrNoObjectID = errors.New("the object names no id")

// ErrNoObjectPath is a new object created without the path its bytes are
// written at (objecth.NewObjectPath).
var ErrNoObjectPath = errors.New("the object names no path for its bytes")

// ErrNoUploadBucket is an upload whose URL names no bucket. Its PENDING row
// would be anchored nowhere, which the schema refuses
// (objects_pending_anchored, migration 132).
var ErrNoUploadBucket = errors.New("the upload names no bucket its URL is signed for")

// resolveUploadBucket is the id of the bucket an upload's URL is signed for,
// by the names the URL carries: the PENDING row's anchor (migration 113).
// No names is ErrNoUploadBucket, logged: every caller signs for a bucket.
func resolveUploadBucket(ctx context.Context, q *sqlc.Queries, backendID, bucket string) (pgtype.UUID, error) {
	if backendID == "" || bucket == "" {
		logger.FromContext(ctx).Error("refusing an upload that names no bucket its URL is signed for",
			zap.String("backend_id", backendID), zap.String("bucket", bucket))
		return pgtype.UUID{}, ErrNoUploadBucket
	}
	id, err := q.ResolveUploadBucketID(ctx, backendID, bucket)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("resolve upload bucket %s/%s: %w", backendID, bucket, err)
	}
	return id, nil
}

// FindByName reads one of the tenant's objects; objecth.ErrObjectNotFound
// when it has none by that id — an id that does not parse names none either.
func (r *ObjectRepo) FindByName(ctx context.Context, tenantID uuid.UUID, collection, objectID string) (objecth.Object, error) {
	id, err := uuid.Parse(objectID)
	if err != nil {
		return objecth.Object{}, objecth.ErrObjectNotFound
	}
	obj, err := r.getByID(ctx, tenantID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return objecth.Object{}, objecth.ErrObjectNotFound
	}
	return obj, err
}

func (r *ObjectRepo) ObjectLock(ctx context.Context, tenantID, objectID uuid.UUID) (objecth.ObjectLock, error) {
	row, err := r.q.GetObjectLockState(ctx, pgUUID(tenantID), pgUUID(objectID))
	if err != nil {
		// No-rows is unexpected here — the delete path already resolved
		// the object via FindByName — so surface it as a plain error.
		return objecth.ObjectLock{}, fmt.Errorf("get object lock state: %w", err)
	}
	return objecth.ObjectLock{
		Mode:        lockModeFromSQL(row.LockMode),
		RetainUntil: timePtr(row.LockRetainUntil),
		LegalHold:   row.LegalHold,
	}, nil
}

func (r *ObjectRepo) VersionLocks(ctx context.Context, tenantID, objectID uuid.UUID) ([]objecth.ObjectLock, error) {
	rows, err := r.q.ListObjectVersionLocks(ctx, pgUUID(tenantID), pgUUID(objectID))
	if err != nil {
		return nil, fmt.Errorf("list object version locks: %w", err)
	}
	out := make([]objecth.ObjectLock, 0, len(rows))
	for _, row := range rows {
		out = append(out, objecth.ObjectLock{
			Mode:        lockModeFromSQL(row.LockMode),
			RetainUntil: timePtr(row.LockRetainUntil),
			LegalHold:   row.LegalHold,
		})
	}
	return out, nil
}

func (r *ObjectRepo) FindByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]objecth.Object, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	pgIDs := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		pgIDs[i] = pgUUID(id)
	}
	rows, err := r.q.GetObjectsByIDs(ctx, pgUUID(tenantID), pgIDs)
	if err != nil {
		return nil, fmt.Errorf("get objects by ids: %w", err)
	}
	out := make([]objecth.Object, 0, len(rows))
	for _, row := range rows {
		obj := objectFromSQLC(row.Object, row.CollectionName)
		obj.Upload = bucketRefFrom(row.UploadBackendName, row.UploadBucketName,
			row.UploadEnabled, row.UploadReadOnly, row.UploadProvisionState)
		obj.Stored = bucketRefFrom(row.PlacementBackendName, row.PlacementBucketName,
			row.PlacementEnabled, row.PlacementReadOnly, row.PlacementProvisionState)
		out = append(out, obj)
	}
	return out, nil
}

// FindByPath reads the live object at a path; objecth.ErrObjectNotFound when
// there is none — a trashed object still holds its key but is not live.
func (r *ObjectRepo) FindByPath(ctx context.Context, tenantID uuid.UUID, collection, key string) (objecth.Object, error) {
	row, err := r.q.LookupObjectByKey(ctx, pgUUID(tenantID), collection, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return objecth.Object{}, fmt.Errorf("object at %s/%s: %w", collection, key, objecth.ErrObjectNotFound)
	}
	if err != nil {
		return objecth.Object{}, fmt.Errorf("look up object by key: %w", err)
	}
	return objectFromSQLC(row.Object, row.CollectionName), nil
}

func (r *ObjectRepo) UpdateMetadata(ctx context.Context, args objecth.UpdateMetadataArgs) (objecth.Object, error) {
	return r.updateMetadata(ctx, r.q, args)
}

// UpdateMetadataTx runs UpdateMetadata on the caller's transaction so the
// handler can write the paladin.object.updated outbox rows atomically with the
// row update — closing the dual-write crash window (ADR-0003).
func (r *ObjectRepo) UpdateMetadataTx(ctx context.Context, tx pgx.Tx, args objecth.UpdateMetadataArgs) (objecth.Object, error) {
	return r.updateMetadata(ctx, r.q.WithTx(tx), args)
}

func (r *ObjectRepo) updateMetadata(ctx context.Context, q *sqlc.Queries, args objecth.UpdateMetadataArgs) (objecth.Object, error) {
	var metadata, tags []byte
	var extRef *string
	for _, field := range args.UpdatedFields {
		switch field {
		case objecth.FieldMetadata:
			metadata = encodeMap(args.Metadata)
		case objecth.FieldTags:
			tags = encodeMap(args.Tags)
		case objecth.FieldExternalRef:
			e := args.ExternalRef
			extRef = &e
		}
	}
	rows, err := q.UpdateObjectMetadata(ctx,
		pgUUID(args.TenantID),
		pgUUID(args.ObjectID),
		metadata,
		tags,
		extRef,
		args.ResourceVersion,
	)
	if err != nil {
		return objecth.Object{}, fmt.Errorf("update metadata: %w", err)
	}
	if rows == 0 {
		return objecth.Object{}, objecth.ErrVersionMismatch
	}
	return r.getByIDWith(ctx, q, args.TenantID, args.ObjectID)
}

func (r *ObjectRepo) ListObjects(ctx context.Context, args objecth.ListObjectsArgs) ([]objecth.Object, string, error) {
	pageSize := pageSizeOrDefault(args.PageSize)
	// No order named is id order, as the handler resolves an empty order_by.
	if args.Order.Field == "" {
		args.Order.Field = objectOrderByID
	}
	var after *keyset.Cursor
	if args.PageToken != "" {
		c, err := keyset.Decode(args.PageToken, args.Order)
		if err != nil {
			return nil, "", fmt.Errorf("list objects: %w", err)
		}
		after = &c
	}

	branches := withLevel(narrowToPrefix(objectBranchHints(args.Filter), args.Prefix), args.Prefix, args.Delimiter)
	rows, nextCursor, more, err := r.candidates(ctx, args.TenantID, args.Collection,
		branches, liveObjectsOnly(args.Filter), args.Order, after, pageSize)
	if err != nil {
		return nil, "", fmt.Errorf("list objects: %w", err)
	}
	out := make([]objecth.Object, 0, len(rows))
	for _, row := range rows {
		o := objectFromSQLC(row.Object, row.CollectionName)
		o.Stored = bucketRefFrom(row.PlacementBackendName, row.PlacementBucketName,
			row.PlacementEnabled, row.PlacementReadOnly, row.PlacementProvisionState)
		// The SQL hints narrow; this decides, as the CEL pass does.
		if !atLevel(o.Key, args.Prefix, args.Delimiter) {
			continue
		}
		if args.CompiledCEL != nil && !rowMatches(args.CompiledCEL, o) {
			continue
		}
		out = append(out, o)
	}
	// Page token advances by the last FETCHED candidate, NOT the last
	// matching one. Deriving it from `out` truncated the listing when a
	// full DB page was entirely CEL-filtered (len(out)==0 → empty token →
	// caller stops, missing matches further on) and re-scanned the
	// filtered rows on the next page.
	var next string
	if more {
		next = keyset.Encode(nextCursor)
	}
	return out, next, nil
}

// ListCommonPrefixes returns the folders one level under args.Prefix. They
// hold objects in the state the filter names, or live ones when it names
// none; one more than MaxCommonPrefixes is asked for, to learn that the list
// was cut.
func (r *ObjectRepo) ListCommonPrefixes(ctx context.Context, args objecth.ListPrefixesArgs) ([]string, bool, error) {
	var folders []string
	err := r.read(ctx, func(q sqlc.Querier, _ sqlc.DBTX) error {
		var err error
		folders, err = q.ListObjectPrefixes(ctx, pgUUID(args.TenantID), args.Collection,
			args.Prefix, args.Delimiter, filterState(args.Filter), liveObjectsOnly(args.Filter),
			objecth.MaxCommonPrefixes+1)
		return err
	})
	if err != nil {
		return nil, false, fmt.Errorf("list common prefixes: %w", err)
	}
	if len(folders) > objecth.MaxCommonPrefixes {
		return folders[:objecth.MaxCommonPrefixes], true, nil
	}
	return folders, false, nil
}

// filterState is the one state every branch of filter names, or nil when
// a branch names none or several, or the branches differ.
func filterState(filter string) *string {
	var state *string
	for i, h := range objectBranchHints(filter) {
		switch {
		case len(h.states) != 1:
			return nil
		case i == 0:
			state = &h.states[0]
		case h.states[0] != *state:
			return nil
		}
	}
	return state
}

// countScanCap bounds how many rows CountObjects will scan when a CEL
// filter is supplied. Above this limit the partial match count is returned
// with exact=false so the caller can render "N+ matches" rather than lie.
const countScanCap = 10000

// CountObjects returns the number of matching rows. No filter → single
// COUNT(*) query (exact). With filter → paginated keyset scan applying CEL
// in-process, capped at countScanCap.
func (r *ObjectRepo) CountObjects(ctx context.Context, args objecth.CountObjectsArgs) (int64, bool, error) {
	if args.CompiledCEL == nil {
		var n int64
		err := r.read(ctx, func(q sqlc.Querier, _ sqlc.DBTX) error {
			var err error
			n, err = q.CountObjects(ctx, pgUUID(args.TenantID), args.Collection, nil, true)
			return err
		})
		if err != nil {
			return 0, false, fmt.Errorf("count objects: %w", err)
		}
		return n, true, nil
	}

	// The same pushdown as ListObjects: the scan cap counts rows READ, so
	// every row the query drops is headroom for one that might match, and a
	// selective filter that used to stop at "10000+" is now counted exactly.
	branches := objectBranchHints(args.Filter)
	const pageSize int32 = 500
	var (
		matched int64
		scanned int64
		after   *keyset.Cursor
	)
	order := keyset.Order{Field: objectOrderByID}
	for {
		rows, next, more, err := r.candidates(ctx, args.TenantID, args.Collection, branches, liveObjectsOnly(args.Filter), order, after, pageSize)
		if err != nil {
			return 0, false, fmt.Errorf("count objects scan: %w", err)
		}
		for _, row := range rows {
			o := objectFromSQLC(row.Object, row.CollectionName)
			if rowMatches(args.CompiledCEL, o) {
				matched++
			}
			scanned++
			if scanned >= countScanCap {
				return matched, false, nil
			}
		}
		if !more {
			return matched, true, nil
		}
		after = &next
	}
}

// TallyObjects counts the listing's objects by state and content type, and
// their tags: the
// candidates ListObjects would fetch, at the same prefix and folder level,
// each kept only if the compiled filter accepts it. It scans at most
// countScanCap rows, as CountObjects does, and says when it stopped there.
func (r *ObjectRepo) TallyObjects(ctx context.Context, args objecth.TallyObjectsArgs) (objecth.ObjectTally, error) {
	tally := objecth.NewObjectTally()
	branches := withLevel(narrowToPrefix(objectBranchHints(args.Filter), args.Prefix), args.Prefix, args.Delimiter)
	liveOnly := liveObjectsOnly(args.Filter) && !args.IncludeDeleted
	order := keyset.Order{Field: objectOrderByID}
	var (
		scanned int64
		after   *keyset.Cursor
	)
	for {
		rows, next, more, err := r.candidates(ctx, args.TenantID, args.Collection, branches, liveOnly, order, after, tallyPageSize)
		if err != nil {
			return objecth.ObjectTally{}, fmt.Errorf("tally objects: %w", err)
		}
		for _, row := range rows {
			o := objectFromSQLC(row.Object, row.CollectionName)
			scanned++
			if atLevel(o.Key, args.Prefix, args.Delimiter) &&
				(args.CompiledCEL == nil || rowMatches(args.CompiledCEL, o)) {
				tally.Tally(o.State, o.ContentType, o.Tags, args.Tags)
			}
			if scanned >= countScanCap {
				return tally, nil
			}
		}
		if !more {
			tally.Exact = true
			return tally, nil
		}
		after = &next
	}
}

// tallyPageSize is how many candidates TallyObjects fetches per query.
const tallyPageSize int32 = 500

// objectStateField is the ObjectSchema field holding an object's state.
const objectStateField = "state"

// liveObjectsOnly reports whether a list under filter leaves trashed objects
// out: it does unless the filter names state, which is how the trash, or a
// caller who wants both, asks for them. A filter that does not parse names
// nothing here; the compiled program rejects it before any row is read.
func liveObjectsOnly(filter string) bool {
	mentions, err := cel.ObjectFilterMentions(filter, objectStateField)
	return err == nil && !mentions
}

// candidates returns one keyset page of objects that may match: those after
// the cursor in order, admitted by at least one branch.
//
// One branch is one query. Several — a filter with `||` or `in` — are one
// query each, merged by mergeCandidatePages.
//
// more reports that rows may follow; next is the cursor for them.
func (r *ObjectRepo) candidates(
	ctx context.Context, tenantID uuid.UUID, collection string,
	branches []objectHints, liveOnly bool, order keyset.Order, after *keyset.Cursor, pageSize int32,
) (rows []sqlc.ListObjectsRow, next keyset.Cursor, more bool, err error) {
	afterID := pgtype.UUID{}
	var afterValue *string
	if after != nil {
		afterID = pgUUID(after.ID)
		if order.Field != objectOrderByID {
			afterValue = &after.Value
		}
	}
	err = r.read(ctx, func(q sqlc.Querier, _ sqlc.DBTX) error {
		rows, next, more = nil, keyset.Cursor{}, false
		pages := make([][]sqlc.ListObjectsRow, 0, len(branches))
		for _, h := range branches {
			page, err := q.ListObjects(ctx, sqlc.ListObjectsParams{
				Collection: collection, TenantID: pgUUID(tenantID),
				States: h.states, StateExclude: h.stateExclude,
				Paths: h.paths, Prefix: h.prefix, Substr: h.substr, Suffix: h.suffix,
				PathExclude:  h.pathExclude,
				ContentTypes: h.contentTypes, ContentTypeLike: h.contentTypeLike,
				ContentTypeExclude: h.contentTypeExclude,
				ExternalRefs:       h.externalRefs, ExternalRefLike: h.externalRefLike,
				ExternalRefExclude: h.externalRefExclude,
				TagsContains:       h.tags, MetadataContains: h.metadata,
				CreatedGte: h.createdGTE, CreatedLte: h.createdLTE,
				SizeGte: h.sizeGTE, SizeLte: h.sizeLTE,
				CommittedGte: h.committedGTE, CommittedLte: h.committedLTE,
				UpdatedGte: h.updatedGTE, UpdatedLte: h.updatedLTE,
				AfterID: afterID, PageSize: pageSize, LiveOnly: liveOnly,
				OrderBy: order.Field, SortDesc: order.Desc, AfterValue: afterValue,
				Level: h.level, Delimiter: h.delimiter,
			})
			if err != nil {
				return err
			}
			pages = append(pages, page)
		}
		rows, next, more = mergeCandidatePages(pages, int(pageSize), order)
		return nil
	})
	return rows, next, more, err
}

// mergeCandidatePages merges per-branch keyset pages (each in order, each at
// most pageSize long) into one page: the union, in order, cut to pageSize.
// A single branch is sorted too: the query's ANY() keeps no order.
//
// The cut is what keeps the walk from skipping rows. A branch that filled its
// page may have more after its last row; but its pageSize rows are all in the
// union, so the union's first pageSize rows never pass that last row, and
// nothing that branch has not yet returned can sort before the cursor. That
// holds for any total order, which (sort key, id) is.
// more is set when any branch filled its page or the union was cut.
func mergeCandidatePages(pages [][]sqlc.ListObjectsRow, pageSize int, order keyset.Order) (rows []sqlc.ListObjectsRow, next keyset.Cursor, more bool) {
	seen := map[[16]byte]bool{}
	for _, page := range pages {
		for _, row := range page {
			if id := row.Object.ID.Bytes; !seen[id] {
				seen[id] = true
				rows = append(rows, row)
			}
		}
		if len(page) == pageSize {
			more = true
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return compareObjectRows(order, rows[i].Object, rows[j].Object) < 0
	})
	if len(rows) > pageSize {
		rows, more = rows[:pageSize], true
	}
	if more && len(rows) > 0 {
		last := rows[len(rows)-1].Object
		return rows, keyset.Cursor{Order: order, Value: objectSortValue(order.Field, last), ID: uuid.UUID(last.ID.Bytes)}, true
	}
	return rows, keyset.Cursor{}, false
}

// ListDistinctTags returns one page of tag facets for the Collection's live
// objects, sorted in SQL.
//
// Two axes are unbounded in the underlying data and both are capped here. The
// number of distinct KEYS is paged with a keyset cursor (afterKey, exclusive);
// the number of VALUES under one key is capped by valueLimit, because a single
// key can hold more values than a whole page of keys. The window function does
// the value cap inside the same scan rather than aggregating everything and
// slicing in Go — the point is to not build the full array in the first place.
//
// Both limits fetch one extra row to detect "there is more" without a second
// count query. A single pass over the rows via LATERAL jsonb_each_text; the
// per-Collection scope bounds the scan, and idx_objects_tags_gin covers tag
// predicates on the same table.
func (r *ObjectRepo) ListDistinctTags(
	ctx context.Context, tenantID uuid.UUID, collection, afterKey string, keyLimit, valueLimit int32,
) (objecth.DistinctTagPage, error) {
	if keyLimit <= 0 {
		keyLimit = 50
	}
	if valueLimit <= 0 {
		valueLimit = 100
	}
	var page objecth.DistinctTagPage
	err := r.read(ctx, func(_ sqlc.Querier, db sqlc.DBTX) error {
		// Built inside the closure: a replica failure re-runs it on the
		// primary, which must start from an empty page.
		page = objecth.DistinctTagPage{
			Values:    map[string][]string{},
			Truncated: map[string]bool{},
		}
		rows, err := db.Query(ctx,
			`WITH ranked AS (
			   SELECT DISTINCT t.key, t.value,
			          dense_rank() OVER (PARTITION BY t.key ORDER BY t.value) AS vrank
			     FROM objects o
			     JOIN collections c ON c.id = o.collection_id,
			          LATERAL jsonb_each_text(o.tags) AS t(key, value)
			    WHERE o.tenant_id = $1
			      AND c.name      = $2
			      AND o.state <> 'DELETED'
			      AND ($3 = '' OR t.key > $3)
			 ),
			 keys AS (
			   SELECT DISTINCT key FROM ranked ORDER BY key LIMIT $4
			 )
			 SELECT r.key,
			        array_agg(r.value ORDER BY r.value) FILTER (WHERE r.vrank <= $5) AS vals,
			        bool_or(r.vrank > $5) AS more
			   FROM ranked r
			   JOIN keys k ON k.key = r.key
			  GROUP BY r.key
			  ORDER BY r.key`,
			pgUUID(tenantID), collection, afterKey, keyLimit+1, valueLimit,
		)
		if err != nil {
			return fmt.Errorf("list distinct tags: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			var values []string
			var more bool
			if err := rows.Scan(&key, &values, &more); err != nil {
				return fmt.Errorf("scan distinct tag: %w", err)
			}
			page.Keys = append(page.Keys, key)
			page.Values[key] = values
			page.Truncated[key] = more
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate distinct tags: %w", err)
		}
		return nil
	})
	if err != nil {
		return objecth.DistinctTagPage{}, err
	}

	// The extra key proves there is another page; drop it and cursor on the
	// last key actually RETURNED, not the overflow one.
	if len(page.Keys) > int(keyLimit) {
		overflow := page.Keys[keyLimit]
		page.Keys = page.Keys[:keyLimit]
		delete(page.Values, overflow)
		delete(page.Truncated, overflow)
		page.NextKey = page.Keys[len(page.Keys)-1]
	}
	return page, nil
}

// LookupBucket returns the physical S3 bucket bound to a tenant's
// Collection. Hits idx_collections_bucket_routing. After the schema baseline (001_initial_schema.sql)
// bucket_name is NOT NULL so a successful lookup always returns a
// non-empty string.
func (r *ObjectRepo) LookupBucket(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (string, string, error) {
	// The query and the three gates live in bucket_resolver.go, shared with
	// the presign and multipart repos.
	return resolveBucket(ctx, r.pool, tenantID, collection, access)
}

// LookupBucketMeta returns the bucket binding plus versioning + lock flags
// in one trip. Hot-path call on every promote / delete; the JOIN hits
// idx_collections_bucket and the buckets PK.
//
// Versioning + Object Lock can be OVERRIDDEN per collection via the
// `collections.constraints` JSONB field. Override semantics:
//
//   - `versioning_enabled` boolean — when set, takes precedence over the
//     parent bucket flag. true → force-on (even on a non-versioned bucket
//     — the object_versions rows just won't have S3 versionId metadata
//     until the bucket is also versioned). false → force-off.
//   - Missing key → fall through to bucket.versioning_enabled.
//   - `object_lock_enabled` follows the same overlay logic.
//
// This lets a tenant turn versioning on for one namespace within a
// shared bucket without touching the bucket's global config.
func (r *ObjectRepo) LookupBucketMeta(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (objecth.BucketMeta, error) {
	// JOIN storage_backends so a disabled backend is refused here too —
	// the resolution chokepoint covers every promote/delete/version path.
	// access decides how the read_only (drain) and provision gates answer.
	const q = `
		SELECT sb.name, bk.name,
		       bk.versioning_enabled,
		       bk.object_lock_enabled,
		       bk.object_lock_default_mode,
		       bk.object_lock_default_retention_seconds,
		       c.constraints, sb.enabled, sb.read_only, sb.events_enabled,
		       bk.provision_state, bk.constraints,
		       c.public_read, c.cache_control, bk.public_base_url
		FROM collections c
		JOIN buckets bk          ON bk.id = c.bucket_id
		JOIN storage_backends sb ON sb.id = bk.backend_id
		WHERE c.tenant_id = $1 AND c.name = $2
	`
	var (
		meta             objecth.BucketMeta
		constraintsJSON  []byte
		state            bucketgate.State
		defaultMode      *string
		retentionSeconds int64
		bucketConstraint []byte
	)
	if err := r.pool.QueryRow(ctx, q, pgUUID(tenantID), collection).Scan(
		&meta.BackendID, &meta.BucketName, &meta.VersioningEnabled, &meta.ObjectLockEnabled,
		&defaultMode, &retentionSeconds,
		&constraintsJSON, &state.Enabled, &state.ReadOnly, &meta.EventsEnabled, &state.ProvisionState, &bucketConstraint,
		&meta.PublicRead, &meta.CacheControl, &meta.PublicBaseURL,
	); err != nil {
		if isNoRows(err) {
			return objecth.BucketMeta{}, fmt.Errorf("collection %q %w", collection, apiutil.ErrNotFound)
		}
		return objecth.BucketMeta{}, fmt.Errorf("lookup bucket meta: %w", err)
	}
	if err := bucketgate.Check(access, state); err != nil {
		return objecth.BucketMeta{}, err
	}
	// Fail closed on a document that does not decode: these are limits the
	// bucket owner set, and reading a broken one as "no limits" would admit
	// exactly what they were set to refuse.
	if len(bucketConstraint) > 0 {
		if err := json.Unmarshal(bucketConstraint, &meta.Constraints); err != nil {
			return objecth.BucketMeta{}, fmt.Errorf("bucket %q constraints: %w", meta.BucketName, err)
		}
	}
	overlayVersioningAndLock(&meta, constraintsJSON, defaultMode, retentionSeconds)
	return meta, nil
}

// The collection constraints keys that override the bucket's flags.
const (
	constraintVersioningEnabled = "versioning_enabled"
	constraintObjectLockEnabled = "object_lock_enabled"
)

// overlayVersioningAndLock applies a collection's versioning and Object Lock
// overrides (constraintsJSON) over the bucket's flags in meta, and the
// bucket's default lock mode and retention, as LookupBucketMeta documents.
func overlayVersioningAndLock(meta *objecth.BucketMeta, constraintsJSON []byte, defaultMode *string, retentionSeconds int64) {
	if v, ok := readBoolOverride(constraintsJSON, constraintVersioningEnabled); ok {
		meta.VersioningEnabled = v
	}
	if v, ok := readBoolOverride(constraintsJSON, constraintObjectLockEnabled); ok {
		meta.ObjectLockEnabled = v
	}
	if defaultMode != nil {
		meta.ObjectLockDefaultMode = *defaultMode
	}
	if retentionSeconds > 0 {
		meta.ObjectLockDefaultRetention = time.Duration(retentionSeconds) * time.Second
	}
}

// readBoolOverride extracts a top-level bool field from the constraints
// JSONB blob. Returns (value, true) when the key exists with a bool value;
// (false, false) when missing or wrong type. Liberal in input — malformed
// JSON degrades open (no override applied).
func readBoolOverride(raw []byte, key string) (bool, bool) {
	if len(raw) == 0 {
		return false, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false, false
	}
	v, ok := m[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

// HardDeleteWithBypass mirrors HardDelete but wraps the call in a
// transaction with `SET LOCAL paladin.bypass_governance_retention = 'on'`. The
// enforce_object_version_lock trigger on object_versions reads this GUC.
//
// Compliance-mode rows still raise — by design.
// RunInTx runs fn inside a single transaction on the repo's pool. Event-
// producing handlers use it to write a lifecycle mutation and its outbox
// rows atomically (ADR-0003): fn does the repo write via the *Tx methods
// and the dispatch on the same tx; an error from either rolls back both.
func (r *ObjectRepo) RunInTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// HardDeleteWithBypassTx performs the bypass delete on the caller's tx,
// setting the governance-bypass GUC on that same tx (so the object_versions
// trigger permits removal of GOVERNANCE-locked rows). Used by the permanent-
// delete handler to enqueue paladin.object.deleted atomically (ADR-0003).
func (r *ObjectRepo) HardDeleteWithBypassTx(ctx context.Context, tx pgx.Tx, tenantID, objectID uuid.UUID, expectedVersion int64) error {
	if _, err := tx.Exec(ctx, statemachine.OverrideGovernanceRetention); err != nil {
		return fmt.Errorf("set bypass GUC: %w", err)
	}
	if err := hardDeleteObject(ctx, r.q.WithTx(tx), tenantID, objectID, expectedVersion); err != nil {
		return fmt.Errorf("hard delete (bypass): %w", err)
	}
	return nil
}

// HardDeleteTx runs HardDelete on the caller's tx so the permanent-delete
// handler can enqueue paladin.object.deleted atomically with the row removal
// (ADR-0003). The DELETE keeps its non-bypassable lock guard.
func (r *ObjectRepo) HardDeleteTx(ctx context.Context, tx pgx.Tx, tenantID, objectID uuid.UUID, expectedVersion int64) error {
	return hardDeleteObject(ctx, r.q.WithTx(tx), tenantID, objectID, expectedVersion)
}

// EnqueuePurgeTx records the byte-reclaim debt on the caller's tx — the same
// tx that removes the objects row, so the handle outlives the row it describes.
//
// While the tenant migrates storage, the copies the migration made in its
// other bucket are owed too, on the same tx (package purgedebt).
func (r *ObjectRepo) EnqueuePurgeTx(ctx context.Context, tx pgx.Tx, p objecth.PurgeDebt) error {
	qtx := r.q.WithTx(tx)
	if err := qtx.InsertPendingPurge(ctx,
		pgUUID(p.PurgeID), pgUUID(p.TenantID), pgUUID(p.ObjectID),
		p.BackendID, p.BucketName, p.Collection, p.Key, p.StorageKey,
	); err != nil {
		return fmt.Errorf("enqueue purge: %w", err)
	}
	if err := oweMigrationCopies(ctx, qtx, p.TenantID, p.ObjectID); err != nil {
		return fmt.Errorf("enqueue purge: %w", err)
	}
	return nil
}

// OweMigrationCopiesTx owes, on tx, the migration's copies of what tx owes
// for the object already (see objecth.Repository).
func (r *ObjectRepo) OweMigrationCopiesTx(ctx context.Context, tx pgx.Tx, tenantID, objectID uuid.UUID) error {
	return oweMigrationCopies(ctx, r.q.WithTx(tx), tenantID, objectID)
}

func oweMigrationCopies(ctx context.Context, q *sqlc.Queries, tenantID, objectID uuid.UUID) error {
	copies, err := purgedebt.RecordMigrationCopies(ctx, q, purgedebt.Purge{TenantID: tenantID, ObjectID: objectID})
	if err != nil {
		return err
	}
	if copies > 0 {
		logger.FromContext(ctx).Info("the tenant is migrating storage; the copies in its other bucket are owed too",
			zap.String("object_id", objectID.String()), zap.String("tenant_id", tenantID.String()),
			zap.Int64("copies", copies))
	}
	return nil
}

// SettlePurgeTx clears one debt row. A zero-row result is not an error: the
// purge drainer may have settled the same debt first, which is the expected
// outcome of a race, not a fault.
func (r *ObjectRepo) SettlePurgeTx(ctx context.Context, tx pgx.Tx, purgeID uuid.UUID) error {
	if _, err := r.q.WithTx(tx).DeletePendingPurge(ctx, pgUUID(purgeID)); err != nil {
		return fmt.Errorf("settle purge: %w", err)
	}
	return nil
}

func hardDeleteObject(ctx context.Context, q *sqlc.Queries, tenantID, objectID uuid.UUID, expectedVersion int64) error {
	rows, err := q.HardDeleteObject(ctx, pgUUID(tenantID), pgUUID(objectID), expectedVersion)
	if err != nil {
		return fmt.Errorf("hard delete: %w", err)
	}
	if rows == 0 {
		return objecth.ErrVersionMismatch
	}
	return nil
}

// ErasedIDs reports which of ids were permanently deleted from the tenant's
// collection, within the tombstones' retention. Read from the primary, not through the configured
// reader: the erasure it looks for may be seconds old.
func (r *ObjectRepo) ErasedIDs(ctx context.Context, tenantID uuid.UUID, collection string, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	pgIDs := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		pgIDs[i] = pgUUID(id)
	}
	rows, err := r.q.ListErasedObjects(ctx, pgUUID(tenantID), collection, pgIDs)
	if err != nil {
		return nil, fmt.Errorf("list erased objects: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(rows))
	for _, id := range rows {
		out[uuidFrom(id)] = true
	}
	return out, nil
}

// PurgeErasedBefore drops one bounded batch of tombstones older than cutoff.
func (r *ObjectRepo) PurgeErasedBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := r.q.PurgeErasedObjects(ctx, pgTS(cutoff))
	if err != nil {
		return 0, fmt.Errorf("purge erased objects: %w", err)
	}
	return n, nil
}

// AdoptPending hands a PENDING row from the operation that created it to
// adopter and moves its presign deadline to deadline. False when the row is
// no longer PENDING, or another operation adopted it first.
func (r *ObjectRepo) AdoptPending(ctx context.Context, tenantID, objectID, creator, adopter uuid.UUID, deadline time.Time) (bool, error) {
	n, err := r.q.AdoptPendingObject(ctx, pgUUID(tenantID), pgUUID(objectID), pgUUID(adopter), pgTS(deadline), pgUUID(creator))
	if err != nil {
		return false, fmt.Errorf("adopt pending object: %w", err)
	}
	return n == 1, nil
}

// LiveCollision reports whether a non-DELETED row exists at (tenant, collection, key).
func (r *ObjectRepo) LiveCollision(ctx context.Context, tenantID uuid.UUID, collection, key string) (bool, error) {
	exists, err := r.q.CheckLiveCollision(ctx, pgUUID(tenantID), collection, key)
	if err != nil {
		return false, fmt.Errorf("live collision check: %w", err)
	}
	return exists, nil
}

func (r *ObjectRepo) getByID(ctx context.Context, tenantID, objectID uuid.UUID) (objecth.Object, error) {
	return r.getByIDWith(ctx, r.q, tenantID, objectID)
}

func (r *ObjectRepo) getByIDWith(ctx context.Context, q *sqlc.Queries, tenantID, objectID uuid.UUID) (objecth.Object, error) {
	row, err := q.GetObject(ctx, pgUUID(tenantID), pgUUID(objectID))
	if err != nil {
		return objecth.Object{}, err
	}
	obj := objectFromSQLC(row.Object, row.CollectionName)
	obj.Upload = bucketRefFrom(row.UploadBackendName, row.UploadBucketName,
		row.UploadEnabled, row.UploadReadOnly, row.UploadProvisionState)
	obj.Stored = bucketRefFrom(row.PlacementBackendName, row.PlacementBucketName,
		row.PlacementEnabled, row.PlacementReadOnly, row.PlacementProvisionState)
	return obj, nil
}

// bucketRefFrom is a bucket a query LEFT JOINed for an object row — the one
// its upload URL was signed for, or the one its bytes are in — with the
// bucket gate's state there; nil when the row names none.
func bucketRefFrom(backend, bucket *string, enabled, readOnly *bool, provisionState *string) *objecth.BucketRef {
	if backend == nil || bucket == nil {
		return nil
	}
	return &objecth.BucketRef{
		BackendID: *backend,
		Bucket:    *bucket,
		State: bucketgate.State{
			Enabled:        enabled != nil && *enabled,
			ReadOnly:       readOnly != nil && *readOnly,
			ProvisionState: derefStr(provisionState),
		},
	}
}

func objectFromSQLC(o sqlc.Object, collectionName string) objecth.Object {
	var size int64
	if o.SizeBytes != nil {
		size = *o.SizeBytes
	}
	return objecth.Object{
		ObjectID:              uuidFrom(o.ID),
		TenantID:              uuidFrom(o.TenantID),
		Collection:            collectionName,
		Key:                   o.Path,
		StorageKey:            o.StorageKey,
		State:                 statemachine.State(string(o.State)),
		ContentType:           o.ContentType,
		SizeBytes:             size,
		ETag:                  derefStr(o.Etag),
		ChecksumAlgo:          checksumAlgoName(o.ChecksumAlgorithm),
		Checksum:              derefStr(o.Checksum),
		ChecksumPartSizeBytes: derefInt64(o.ChecksumPartSizeBytes),
		Sequencer:             derefStr(o.Sequencer),
		Metadata:              decodeMap(o.Metadata),
		Tags:                  decodeMap(o.Tags),
		ExternalRef:           derefStr(o.ExternalRef),
		ResourceVersion:       o.ResourceVersion,
		CreatedAt:             timeFrom(o.CreatedAt),
		UpdatedAt:             timeFrom(o.UpdatedAt),
		CommittedAt:           timePtr(o.CommittedAt),
		TerminatedAt:          timePtr(o.TerminatedAt),
		PresignExpiresAt:      timePtr(o.PresignExpiresAt),
		Taint:                 o.Taint,
		PublicURL:             o.PublicUrl,
		CreatedByOperation:    uuidFrom(o.CreatedByOperation),
		CurrentVersionID:      uuidFrom(o.CurrentVersionID),
	}
}

// likeEscape returns s with the LIKE metacharacters (%, _, \) escaped by a
// backslash — Postgres' default LIKE escape — so the pattern matches s
// literally. ok is false for an empty s, which narrows nothing.
//
// Escaping rather than dropping matters for search: object keys are full of
// underscores (`report_2026_q3.pdf`), and a dropped hint sent the console's
// search to an unfiltered page scan.
func likeEscape(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	if !strings.ContainsAny(s, `%_\`) {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// objectBranchHints extracts the pushdown from a raw CEL filter: one
// objectHints per disjunct of cel.ExtractPushdownBranches, at least one. The
// compiled program stays authoritative over every fetched row, so a hint may
// only narrow; a parse error (reported by the handler's own compile) yields a
// single branch that narrows nothing.
func objectBranchHints(filter string) []objectHints {
	branches, err := cel.ExtractPushdownBranches(cel.ObjectSchema, filter)
	if err != nil || len(branches) == 0 {
		return []objectHints{{}}
	}
	out := make([]objectHints, len(branches))
	for i, pd := range branches {
		out[i] = hintsFrom(pd)
	}
	return out
}

// The ObjectSchema fields search_object_ids (149) narrows on. Mutable ones
// (size_bytes, updated_at) are safe to narrow on because the ids and the rows
// the CEL pass reads come from one statement (ListObjects): both see the same
// version of each row.
const (
	objectKeyField         = "key"
	objectContentTypeField = "content_type"
	objectExternalRefField = "external_ref"
	objectTagsField        = "tags"
	objectMetadataField    = "metadata"
	objectCreatedAtField   = "created_at"
	objectCommittedAtField = "committed_at"
	objectUpdatedAtField   = "updated_at"
	objectSizeBytesField   = "size_bytes"
)

func hintsFrom(pd cel.Pushdown) objectHints {
	h := objectHints{
		states:             pd.In[objectStateField],
		stateExclude:       pd.ExcludeHint(objectStateField),
		paths:              pd.In[objectKeyField],
		pathExclude:        pd.ExcludeHint(objectKeyField),
		contentTypes:       pd.In[objectContentTypeField],
		contentTypeLike:    likeHint(pd, objectContentTypeField),
		contentTypeExclude: pd.ExcludeHint(objectContentTypeField),
		externalRefs:       pd.In[objectExternalRefField],
		externalRefLike:    likeHint(pd, objectExternalRefField),
		externalRefExclude: pd.ExcludeHint(objectExternalRefField),
		tags:               pd.MapContainsHint(objectTagsField),
		metadata:           pd.MapContainsHint(objectMetadataField),
	}
	prefix, contains, suffix := pd.PatternLiterals(objectKeyField)
	if p, ok := likeEscape(prefix); ok {
		h.prefix = &p
		h.rawPrefix = prefix
	}
	if p, ok := likeEscape(contains); ok {
		h.substr = &p
	}
	if p, ok := likeEscape(suffix); ok {
		h.suffix = &p
	}
	gte, lte := pd.TimeHint(objectCreatedAtField)
	h.createdGTE, h.createdLTE = pgTimestamptz(gte), pgTimestamptz(lte)
	gte, lte = pd.TimeHint(objectCommittedAtField)
	h.committedGTE, h.committedLTE = pgTimestamptz(gte), pgTimestamptz(lte)
	gte, lte = pd.TimeHint(objectUpdatedAtField)
	h.updatedGTE, h.updatedLTE = pgTimestamptz(gte), pgTimestamptz(lte)
	h.sizeGTE, h.sizeLTE = pd.IntHint(objectSizeBytesField)
	return h
}

// likeHint is the one LIKE pattern a column without its own prefix, substring
// and suffix parameters takes: the first of the three pushed, escaped. One
// pattern, since "p%s" for a prefix and a suffix together would reject a value
// where the two overlap.
func likeHint(pd cel.Pushdown, field string) *string {
	prefix, contains, suffix := pd.PatternLiterals(field)
	if p, ok := likeEscape(prefix); ok {
		pat := p + "%"
		return &pat
	}
	if p, ok := likeEscape(contains); ok {
		pat := "%" + p + "%"
		return &pat
	}
	if p, ok := likeEscape(suffix); ok {
		pat := "%" + p
		return &pat
	}
	return nil
}

func pgTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

// objectHints is the SQL-expressible subset of an object filter, in the shape
// search_object_ids (149) takes. The zero value narrows nothing. Patterns are
// LIKE-escaped; a prefix, substring or suffix is the bare literal.
type objectHints struct {
	// states reach the function as text: it (147) drops the ones the enum
	// does not hold, so the adapter must neither drop nor normalise them.
	states       []string
	stateExclude []string

	paths       []string
	prefix      *string
	substr      *string
	suffix      *string
	pathExclude []string

	contentTypes       []string
	contentTypeLike    *string
	contentTypeExclude []string

	externalRefs       []string
	externalRefLike    *string
	externalRefExclude []string

	tags     []byte // jsonb object for `tags @>`; nil = no predicate
	metadata []byte // jsonb object for `metadata @>`

	createdGTE pgtype.Timestamptz
	createdLTE pgtype.Timestamptz

	committedGTE pgtype.Timestamptz
	committedLTE pgtype.Timestamptz
	updatedGTE   pgtype.Timestamptz
	updatedLTE   pgtype.Timestamptz

	sizeGTE *int64
	sizeLTE *int64

	// rawPrefix is prefix before escaping, kept to narrow it further.
	rawPrefix string
	// level and delimiter cut a folder listing to one level (089); raw, not
	// escaped, since the level is measured.
	level     *string
	delimiter *string
}

// narrowToPrefix adds the request's prefix to every branch. A branch whose
// own key prefix extends it keeps its own; one that contradicts it — neither
// extends the other — can match nothing and is dropped, which leaves no
// branch, and so no rows, when every one contradicts it.
func narrowToPrefix(branches []objectHints, prefix string) []objectHints {
	if prefix == "" {
		return branches
	}
	out := branches[:0:0]
	for _, h := range branches {
		narrowed, ok := longerPrefix(h.rawPrefix, prefix)
		if !ok {
			continue
		}
		h.rawPrefix = narrowed
		escaped, _ := likeEscape(narrowed)
		h.prefix = &escaped
		out = append(out, h)
	}
	return out
}

// longerPrefix is the prefix both a and b demand: the longer, when it starts
// with the shorter. ok is false when they contradict.
func longerPrefix(a, b string) (string, bool) {
	switch {
	case strings.HasPrefix(a, b):
		return a, true
	case strings.HasPrefix(b, a):
		return b, true
	default:
		return "", false
	}
}

// withLevel sets a folder listing's level on every branch; no delimiter
// leaves them listing every level.
func withLevel(branches []objectHints, prefix, delimiter string) []objectHints {
	if delimiter == "" {
		return branches
	}
	for i := range branches {
		branches[i].level = &prefix
		branches[i].delimiter = &delimiter
	}
	return branches
}

// atLevel reports whether key is listed at the level prefix and delimiter
// name: under the prefix and, with a delimiter, holding none past it.
func atLevel(key, prefix, delimiter string) bool {
	rest, ok := strings.CutPrefix(key, prefix)
	if !ok {
		return false
	}
	return delimiter == "" || !strings.Contains(rest, delimiter)
}

// celVars is the object as a filter sees it — cel.ObjectVars, shared with the
// lifecycle worker so a rule and a listing filter can never disagree.
func celVars(o objecth.Object) map[string]any {
	return cel.ObjectVars(cel.ObjectRow{
		Key:         o.Key,
		State:       string(o.State),
		ContentType: o.ContentType,
		SizeBytes:   o.SizeBytes,
		Tags:        o.Tags,
		Metadata:    o.Metadata,
		ExternalRef: o.ExternalRef,
		CreatedAt:   o.CreatedAt,
		UpdatedAt:   o.UpdatedAt,
		CommittedAt: o.CommittedAt,
	})
}

// rowMatches evaluates a filter against one object. An evaluation error is a
// non-match, not a failed request: the expression was type-checked when it
// was compiled, so what remains is a value this object does not have — a tag
// key it lacks, a committed_at it has not got yet. Failing the whole page on
// that made `tags["env"] == "prod"` unusable on any collection where one
// object was untagged. The lifecycle worker has always treated it this way.
func rowMatches(prog cel.Program, o objecth.Object) bool {
	ok, err := cel.Match(prog, celVars(o))
	return err == nil && ok
}

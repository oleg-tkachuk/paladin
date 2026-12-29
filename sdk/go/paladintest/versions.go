package paladintest

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// The server's answers to the versioning calls (ADR-0054), word for word, so
// a test matching one passes against both.
const (
	msgKeyTaken           = "an object already exists at this key in the collection"
	msgVersionNotInFlight = "the version is not an upload of this object in flight"
	msgVersionNotOfObject = "version does not belong to the named object"
	msgNotUploaded        = "object not uploaded yet"
	msgEtagMismatch       = "etag mismatch"
	msgVersionChecksum    = "checksum_value differs from the checksum the object was registered with"
	msgVersionObjectGone  = "the object is not available; its new version cannot be completed"
	msgNoVersionBytes     = "the object has no version by that id with bytes to read"
	msgVersionNotFound    = "object version not found"
	msgObjectNotFound     = "object not found"
	msgMalformedToken     = "page_token: malformed page token"
	msgRVRequired         = "resource_version is required"
	msgVersionTrashed     = "the object is in the trash; restore it with RestoreObject first"
	msgVersionIsMarker    = "the version is a delete marker; RestoreObject drops it"
	msgVersionNoBytes     = "the version has no bytes of its own to restore"
	msgLastVersion        = "the version is the object's last one with bytes; delete the object with DeleteObject"
)

const (
	// versionQuery names the version a storage URL reads or writes.
	versionQuery = "version"
	// The server's page of versions: a size outside 1..maxVersionPageSize
	// reads as defaultVersionPageSize.
	defaultVersionPageSize = 50
	maxVersionPageSize     = 1000
	// versionCursorSep joins a page token's created_at and version id.
	versionCursorSep = "/"
)

// version is one version of an object: promoted, with the bytes it keeps (a
// delete marker keeps none), or an upload in flight.
type version struct {
	msg  *datav1.ObjectVersion
	body []byte
	// put is what the version's PUT stored, before its completion.
	put   []byte
	bound binding
	// replaces is an upload with replace_existing to a bucket with
	// versioning off: its promote deletes the version it replaces.
	replaces bool
}

// SetVersioning turns versioning on or off for collection, as
// BucketService.SetVersioning does for its bucket on the server. It is off
// until set. With it on, an upload to a key taken makes a new version, the
// first completion records the object's first version, and a soft delete
// records a delete marker; with it off, an upload to a key taken needs
// replace_existing. Turning it off keeps the versions there are.
func (s *Server) SetVersioning(collection paladin.CollectionName, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versioned[collection.String()] = on
}

// versionedLocked reports whether o's collection has versioning on. The
// caller holds mu.
func (s *Server) versionedLocked(o *object) bool {
	parent, _, _ := strings.Cut(o.msg.GetName(), objectsSegment)
	return s.versioned[parent]
}

// objectsSegment separates a collection's name from its object's id.
const objectsSegment = "/objects/"

// newVersionLocked registers an upload to o's key, which o holds: a new
// version with versioning on, a replacement with it off and replace set,
// and ALREADY_EXISTS otherwise or while o is not AVAILABLE. A replacement is
// also a delete of o. The caller holds mu.
func (s *Server) newVersionLocked(h http.Header, req proto.Message, o *object, contentType string, metadata, tags map[string]string, replace bool) (*version, error) {
	if o.msg.GetState() != datav1.ObjectState_OBJECT_STATE_AVAILABLE {
		return nil, withErrorReason(connect.NewError(connect.CodeAlreadyExists, msgKeyTaken), commonv1.ErrorReason_ERROR_REASON_OBJECT_EXISTS)
	}
	versioned := s.versionedLocked(o)
	if !versioned && !replace {
		return nil, withErrorReason(connect.NewError(connect.CodeAlreadyExists, msgKeyTaken), commonv1.ErrorReason_ERROR_REASON_OBJECT_EXISTS)
	}
	if !versioned {
		if err := s.allowLocked(h, req, objectURI(o), paladin.OpDelete); err != nil {
			return nil, err
		}
	}
	id := uuid.NewV7().String()
	v := &version{
		msg: &datav1.ObjectVersion{
			Name: o.msg.GetName() + versionsSegment + id, VersionId: id, ObjectId: o.msg.GetObjectId(),
			ContentType: contentType, Metadata: maps.Clone(metadata), Tags: maps.Clone(tags),
		},
		replaces: !versioned,
	}
	o.pending[id] = v
	return v, nil
}

// versionsSegment separates an object's name from its version's id.
const versionsSegment = "/versions/"

// versionURL is the storage URL of version id of o.
func (s *Server) versionURL(o *object, id, method string, query url.Values) *commonv1.PresignedUrl {
	if query == nil {
		query = url.Values{}
	}
	query.Set(versionQuery, id)
	return s.signed(o.msg.GetObjectId()+"?"+query.Encode(), method)
}

// snapshot records the bytes o reads as as a version of their own,
// dated when they were committed, as the server does for bytes no version
// holds.
func snapshot(o *object) *version {
	id := uuid.NewV7().String()
	return &version{
		msg: &datav1.ObjectVersion{
			Name: o.msg.GetName() + versionsSegment + id, VersionId: id, ObjectId: o.msg.GetObjectId(),
			SizeBytes: o.msg.GetSizeBytes(), Etag: o.msg.GetEtag(), Checksum: proto.Clone(o.msg.GetChecksum()).(*datav1.ChecksumDigest),
			ContentType: o.msg.GetContentType(), Metadata: maps.Clone(o.msg.GetMetadata()), Tags: maps.Clone(o.msg.GetTags()),
			CreatedAt: timestamppb.New(o.committedAt),
		},
		body: o.body,
	}
}

// recordFirstVersion makes the bytes o was just committed with its first
// version, when its collection keeps versions. The caller holds mu.
func (s *Server) recordFirstVersion(o *object) {
	if !s.versionedLocked(o) || len(o.versions) > 0 {
		return
	}
	v := snapshot(o)
	o.versions = append(o.versions, v)
	o.current = v.msg.GetVersionId()
}

// promoteLocked makes v, stored and checked, o's current version: o reads as
// its bytes and fields, and a replacement drops the version it replaced. The
// caller holds mu.
func (s *Server) promoteLocked(o *object, v *version) {
	if len(o.versions) == 0 {
		first := snapshot(o)
		o.versions = append(o.versions, first)
		o.current = first.msg.GetVersionId()
	}
	if v.replaces && !s.versionedLocked(o) {
		o.versions = slices.DeleteFunc(o.versions, func(old *version) bool { return old.msg.GetVersionId() == o.current })
	}
	v.msg.CreatedAt = timestamppb.Now()
	delete(o.pending, v.msg.GetVersionId())
	o.versions = append(o.versions, v)
	pointAt(o, v)
	bump(o)
}

// pointAt makes o read as v.
func pointAt(o *object, v *version) {
	o.current = v.msg.GetVersionId()
	o.body = v.body
	o.msg.Etag, o.msg.SizeBytes = v.msg.GetEtag(), v.msg.GetSizeBytes()
	o.msg.Checksum = proto.Clone(v.msg.GetChecksum()).(*datav1.ChecksumDigest)
	o.msg.Metadata, o.msg.Tags = maps.Clone(v.msg.GetMetadata()), maps.Clone(v.msg.GetTags())
	if ct := v.msg.GetContentType(); ct != "" {
		o.msg.ContentType = ct
	}
}

// storeVersion fills v from the bytes stored for it.
func storeVersion(v *version, body []byte, algo, checksum string) {
	v.body = body
	v.msg.SizeBytes, v.msg.Etag = int64(len(body)), etagOf(body)
	v.msg.Checksum = &datav1.ChecksumDigest{Algorithm: algo, Value: checksum}
}

// promoted is o's version id, nil if o has none by it.
func promoted(o *object, id string) *version {
	for _, v := range o.versions {
		if v.msg.GetVersionId() == id {
			return v
		}
	}
	return nil
}

// versionElsewhereLocked reports whether another object than o has a version
// id, in flight or promoted. The caller holds mu.
func (s *Server) versionElsewhereLocked(o *object, id string) bool {
	for _, other := range s.objects {
		if other == o {
			continue
		}
		if _, ok := other.pending[id]; ok || promoted(other, id) != nil {
			return true
		}
	}
	return false
}

// parseVersionID refuses an id that is not a UUID, as the server does.
func parseVersionID(id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", connect.Errorf(connect.CodeInvalidArgument, "version_id: not a version id: %v", err)
	}
	return parsed.String(), nil
}

// completeVersionLocked is CompleteObject of version_id: the version's
// promote, or o as it reads when the version was promoted already. The
// caller holds mu.
func (s *Server) completeVersionLocked(o *object, req *datav1.CompleteObjectRequest) (*datav1.Object, error) {
	id, err := parseVersionID(req.GetVersionId())
	if err != nil {
		return nil, err
	}
	if promoted(o, id) != nil {
		return o.msg, nil
	}
	v, ok := o.pending[id]
	if !ok {
		if s.versionElsewhereLocked(o, id) {
			return nil, connect.NewError(connect.CodeNotFound, msgVersionNotOfObject)
		}
		return nil, connect.NewError(connect.CodeNotFound, msgVersionNotInFlight)
	}
	if v.put == nil {
		return nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgNotUploaded), commonv1.ErrorReason_ERROR_REASON_OBJECT_NOT_UPLOADED)
	}
	if etag := req.GetEtag(); etag != "" && etag != etagOf(v.put) {
		return nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgEtagMismatch), commonv1.ErrorReason_ERROR_REASON_CONTENT_MISMATCH)
	}
	if sum := req.GetChecksumValue(); sum != "" && sum != v.bound.checksum {
		return nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionChecksum), commonv1.ErrorReason_ERROR_REASON_CONTENT_MISMATCH)
	}
	if o.msg.GetState() != datav1.ObjectState_OBJECT_STATE_AVAILABLE {
		return nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionObjectGone), commonv1.ErrorReason_ERROR_REASON_OBJECT_STATE)
	}
	storeVersion(v, v.put, v.bound.algo, v.bound.checksum)
	s.promoteLocked(o, v)
	return o.msg, nil
}

// versionBytes is o's version id with bytes a download can read. The
// caller holds mu.
func versionBytes(o *object, id string) (*version, error) {
	id, err := parseVersionID(id)
	if err != nil {
		return nil, err
	}
	v := promoted(o, id)
	if v == nil || v.msg.GetIsDeleteMarker() || v.body == nil {
		return nil, connect.NewError(connect.CodeNotFound, msgNoVersionBytes)
	}
	return v, nil
}

// readAs is the bytes, ETag and storage query a download of o reads: those
// of version id, or o's own when id is "".
func readAs(o *object, id string) (etag string, query url.Values, err error) {
	query = url.Values{}
	if id == "" {
		return o.msg.GetEtag(), query, nil
	}
	v, err := versionBytes(o, id)
	if err != nil {
		return "", nil, err
	}
	query.Set(versionQuery, v.msg.GetVersionId())
	return v.msg.GetEtag(), query, nil
}

// storedVersionLocked is the version of o a storage request names, and
// whether the request names one.
func (s *Server) storedVersionLocked(o *object, r *http.Request) (v *version, named bool) {
	id := r.URL.Query().Get(versionQuery)
	if id == "" {
		return nil, false
	}
	if v, ok := o.pending[id]; ok {
		return v, true
	}
	return promoted(o, id), true
}

// putVersion stores a version's PUT, refusing one that breaks its binding or
// would overwrite what an earlier PUT stored (If-None-Match: *).
func putVersion(w http.ResponseWriter, r *http.Request, v *version, body []byte) bool {
	if v == nil || v.msg.GetCreatedAt() != nil {
		if v != nil {
			http.Error(w, "an object is already at the key", http.StatusPreconditionFailed)
			return false
		}
		http.NotFound(w, r)
		return false
	}
	if v.put != nil {
		http.Error(w, "an object is already at the key", http.StatusPreconditionFailed)
		return false
	}
	if why := v.bound.refuses(r, body); why != "" {
		http.Error(w, why, http.StatusBadRequest)
		return false
	}
	v.put = body
	return true
}

// versionMessage is v as the RPCs answer it, of o.
func versionMessage(o *object, v *version) *datav1.ObjectVersion {
	msg := proto.Clone(v.msg).(*datav1.ObjectVersion)
	msg.IsCurrent = v.msg.GetVersionId() == o.current
	msg.HasBytes = !v.msg.GetIsDeleteMarker() && v.body != nil
	return msg
}

// newestFirst is o's versions, newest first, as the server lists them.
func newestFirst(o *object) []*version {
	out := slices.Clone(o.versions)
	slices.SortStableFunc(out, func(a, b *version) int {
		if c := b.msg.GetCreatedAt().AsTime().Compare(a.msg.GetCreatedAt().AsTime()); c != 0 {
			return c
		}
		return strings.Compare(b.msg.GetVersionId(), a.msg.GetVersionId())
	})
	return out
}

// versionCursor is the page token after v.
func versionCursor(v *version) string {
	return v.msg.GetCreatedAt().AsTime().UTC().Format(time.RFC3339Nano) + versionCursorSep + v.msg.GetVersionId()
}

// afterCursor is the versions of sorted, newest first, past token.
func afterCursor(sorted []*version, token string) ([]*version, error) {
	if token == "" {
		return sorted, nil
	}
	at, id, ok := strings.Cut(token, versionCursorSep)
	created, err := time.Parse(time.RFC3339Nano, at)
	if _, idErr := uuid.Parse(id); !ok || err != nil || idErr != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, msgMalformedToken)
	}
	for i, v := range sorted {
		c := v.msg.GetCreatedAt().AsTime().Compare(created)
		if c < 0 || (c == 0 && v.msg.GetVersionId() < id) {
			return sorted[i:], nil
		}
	}
	return nil, nil
}

// objectOfLocked is the object called name in any state, the trash
// included, as the versioning RPCs find it. The caller holds mu.
func (s *Server) objectOfLocked(name string) (*object, error) {
	o, ok := s.objects[name]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, msgObjectNotFound)
	}
	return o, nil
}

// ListObjectVersions lists an object's promoted versions, newest first, a
// delete marker among them; an object in the trash is listed too.
func (s *Server) ListObjectVersions(ctx context.Context, req *datav1.ListObjectVersionsRequest) (*datav1.ListObjectVersionsResponse, error) {
	if _, err := paladin.ParseObjectName(req.GetParent()); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.objectOfLocked(req.GetParent())
	if err != nil {
		return nil, err
	}
	if err := s.allowLocked(requestHeader(ctx), req, objectURI(o), paladin.OpGet); err != nil {
		return nil, err
	}
	page, err := afterCursor(newestFirst(o), req.GetPage().GetPageToken())
	if err != nil {
		return nil, err
	}
	size := int(req.GetPage().GetPageSize())
	if size <= 0 || size > maxVersionPageSize {
		size = defaultVersionPageSize
	}
	resp := &datav1.ListObjectVersionsResponse{Page: &commonv1.PageResponse{}}
	for _, v := range page[:min(size, len(page))] {
		resp.Versions = append(resp.Versions, versionMessage(o, v))
	}
	// As the server: a full page has a next one, empty if nothing follows.
	if len(page) >= size {
		resp.Page.NextPageToken = versionCursor(page[size-1])
	}
	return resp, nil
}

// GetObjectVersion reads one promoted version of an object, in the trash or
// not.
func (s *Server) GetObjectVersion(ctx context.Context, req *datav1.GetObjectVersionRequest) (*datav1.ObjectVersion, error) {
	name, err := paladin.ParseObjectVersionName(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.objectOfLocked(name.ObjectName.String())
	if err != nil {
		return nil, err
	}
	if err := s.allowLocked(requestHeader(ctx), req, objectURI(o), paladin.OpGet); err != nil {
		return nil, err
	}
	v := promoted(o, name.Version)
	if v == nil {
		if s.versionElsewhereLocked(o, name.Version) {
			return nil, connect.NewError(connect.CodeNotFound, msgVersionNotOfObject)
		}
		return nil, connect.NewError(connect.CodeNotFound, msgVersionNotFound)
	}
	return versionMessage(o, v), nil
}

// repointableLocked is the object and its version a restore or a delete of a
// version names, refused as the server refuses: the resource_version first,
// then op, then a version that is not the object's, the trash, a delete
// marker, and a version without bytes; a stale resource_version last. The
// caller holds mu.
func (s *Server) repointableLocked(ctx context.Context, req proto.Message, nameOf, rv string, op paladin.Op) (*object, *version, error) {
	if rv == "" {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, msgRVRequired)
	}
	if n, err := strconv.ParseInt(rv, 10, 64); err != nil {
		return nil, nil, connect.Errorf(connect.CodeInvalidArgument, "invalid resource_version: %v", err)
	} else if n < 1 {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, msgRVRequired)
	}
	name, err := paladin.ParseObjectVersionName(nameOf)
	if err != nil {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	o, err := s.objectOfLocked(name.ObjectName.String())
	if err != nil {
		return nil, nil, err
	}
	if err := s.allowLocked(requestHeader(ctx), req, objectURI(o), op); err != nil {
		return nil, nil, err
	}
	v := promoted(o, name.Version)
	switch {
	case v == nil:
		return nil, nil, connect.NewError(connect.CodeNotFound, msgVersionNotOfObject)
	case o.msg.GetState() != datav1.ObjectState_OBJECT_STATE_AVAILABLE:
		return nil, nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionTrashed), commonv1.ErrorReason_ERROR_REASON_OBJECT_STATE)
	case v.msg.GetIsDeleteMarker():
		return nil, nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionIsMarker), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
	case v.body == nil:
		return nil, nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgVersionNoBytes), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
	case rv != o.msg.GetResourceVersion():
		return nil, nil, withReason(connect.Errorf(connect.CodeAborted,
			"object version conflict: expected %s, current %s", rv, o.msg.GetResourceVersion()))
	}
	return o, v, nil
}

// RestoreObjectVersion makes a version with bytes the object's current one
// again; restoring the current one changes nothing.
func (s *Server) RestoreObjectVersion(ctx context.Context, req *datav1.RestoreObjectVersionRequest) (*datav1.Object, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, v, err := s.repointableLocked(ctx, req, req.GetName(), req.GetResourceVersion(), paladin.OpPut)
	if err != nil {
		return nil, err
	}
	if v.msg.GetVersionId() != o.current {
		pointAt(o, v)
		bump(o)
	}
	return o.msg, nil
}

// DeleteObjectVersion removes one version and its bytes. Deleting the
// current one makes the newest other version with bytes current; the last
// one with bytes is refused. The fake keeps no locks, so none refuses it.
func (s *Server) DeleteObjectVersion(ctx context.Context, req *datav1.DeleteObjectVersionRequest) (*datav1.DeleteObjectVersionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, v, err := s.repointableLocked(ctx, req, req.GetName(), req.GetResourceVersion(), paladin.OpDelete)
	if err != nil {
		return nil, err
	}
	if v.msg.GetVersionId() == o.current {
		var next *version
		for _, other := range newestFirst(o) {
			if other != v && !other.msg.GetIsDeleteMarker() && other.body != nil {
				next = other
				break
			}
		}
		if next == nil {
			return nil, withErrorReason(connect.NewError(connect.CodeFailedPrecondition, msgLastVersion), commonv1.ErrorReason_ERROR_REASON_OBJECT_VERSION_STATE)
		}
		pointAt(o, next)
		bump(o)
	}
	o.versions = slices.DeleteFunc(o.versions, func(old *version) bool { return old == v })
	return &datav1.DeleteObjectVersionResponse{Object: o.msg}, nil
}

// recordDeleteMarker makes a delete marker o's current version, as a soft
// delete in a collection with versioning on does. The caller holds mu.
func (s *Server) recordDeleteMarker(o *object) {
	if !s.versionedLocked(o) {
		return
	}
	id := uuid.NewV7().String()
	marker := &version{msg: &datav1.ObjectVersion{
		Name: o.msg.GetName() + versionsSegment + id, VersionId: id, ObjectId: o.msg.GetObjectId(),
		IsDeleteMarker: true, ContentType: o.msg.GetContentType(), CreatedAt: timestamppb.Now(),
	}}
	o.versions = append(o.versions, marker)
	o.current = id
}

// bodyOfLocked is what a GET of o reads: the version the request names, or o's
// own bytes.
func (s *Server) bodyOfLocked(o *object, r *http.Request) (content []byte, etag string) {
	if v, named := s.storedVersionLocked(o, r); named {
		if v == nil || v.msg.GetCreatedAt() == nil {
			return nil, ""
		}
		return v.body, v.msg.GetEtag()
	}
	return o.body, o.msg.GetEtag()
}

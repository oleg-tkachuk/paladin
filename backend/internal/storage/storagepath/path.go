package storagepath

import (
	"fmt"
	"strings"
	"uuid"
)

// StoredPathRule is the fixed sentence a refused stored path is answered
// with.
var StoredPathRule = fmt.Sprintf(`a stored path is its row's tenant id, "/" and a key, at most %d bytes in all`, MaxPathBytes)

// reasonOutsideTenant is why a stored path that does not start with its
// row's tenant id is refused.
const reasonOutsideTenant = "it is outside the tenant's prefix"

// Path is an object's path inside its bucket: what the S3 adapter reads and
// writes bytes at. It is either composed for an object (ComposePath) or read
// back from the row that recorded it (StoredPath, ADR-0052), so a value of
// this type has passed one of the two. The zero Path names nothing, and the
// adapter refuses it.
type Path struct{ s string }

// String is the path as the store names it.
func (p Path) String() string { return p.s }

// IsZero reports whether p names nothing.
func (p Path) IsZero() bool { return p.s == "" }

// ComposePath is Compose as a Path.
func ComposePath(tenantID uuid.UUID, collection, key string) (Path, error) {
	s, err := Compose(tenantID, collection, key)
	if err != nil {
		return Path{}, err
	}
	return Path{s: s}, nil
}

// StoredPath is the path a row of tenantID records (objects.storage_key),
// whichever layout composed it. It is held to what Compose guaranteed by
// construction: the tenant's prefix, a rest no store or reader would
// normalise into another path, and the store's MaxPathBytes. A row whose
// recorded path fails them is refused rather than read at another path.
func StoredPath(tenantID uuid.UUID, stored string) (Path, error) {
	rest, ok := strings.CutPrefix(stored, tenantID.String()+Separator)
	if !ok {
		return Path{}, &Error{Rule: StoredPathRule, Reason: reasonOutsideTenant}
	}
	if reason := storedKeyReason(rest); reason != "" {
		return Path{}, &Error{Rule: StoredPathRule, Reason: reason}
	}
	if len(stored) > MaxPathBytes {
		return Path{}, &Error{Rule: StoredPathRule, Reason: tooLongReason(len(stored), MaxPathBytes)}
	}
	return Path{s: stored}, nil
}

// RowSegmentPrefix starts the segment a row's own path puts after its
// tenant. The collection grammar admits no "_", so no path of the earlier
// layout, whose second segment is a collection, equals a row's.
const RowSegmentPrefix = "_"

// RowPath is the path a new row's bytes are written at:
// "<tenant_id>/_<object_id>/<key>" (ADR-0052). The row's id makes it the
// row's alone, so a deleted row's upload URL writes a path no newer row
// reads; the key stays its tail, so a public URL keeps its file name. A key
// no object can have a path under, or a path over MaxPathBytes, is refused.
func RowPath(tenantID, objectID uuid.UUID, key string) (Path, error) {
	if reason := storedKeyReason(key); reason != "" {
		return Path{}, &Error{Rule: KeyRule, Reason: reason}
	}
	path := tenantID.String() + Separator + RowSegmentPrefix + objectID.String() + Separator + key
	if len(path) > MaxPathBytes {
		return Path{}, &Error{Rule: PathRule, Reason: tooLongReason(len(path), MaxPathBytes)}
	}
	return Path{s: path}, nil
}

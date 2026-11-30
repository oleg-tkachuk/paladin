package objecth

import (
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// NewObjectPath is the path the bytes of a new object, objectID, are written
// at, which its row records (CreateObjectArgs.Path): the row's own,
// storagepath.RowPath. It is the one place a new object's path is chosen:
// every upload, copy and multipart upload mints the row's id and takes the
// path from here before it signs a URL, composes a public URL or initiates an
// upload (ADR-0052).
func NewObjectPath(tenantID, objectID uuid.UUID, key string) (storagepath.Path, error) {
	return storagepath.RowPath(tenantID, objectID, key)
}

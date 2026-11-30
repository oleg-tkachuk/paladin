package objecth

import (
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// NewObjectPath is the path a new object's bytes are written at, which its
// row records (CreateObjectArgs.Path). It is the one place a new object's
// path is chosen: every upload, copy and multipart upload takes it from here
// before it signs a URL, composes a public URL or initiates an upload
// (ADR-0052).
func NewObjectPath(tenantID uuid.UUID, collection, key string) (storagepath.Path, error) {
	return storagepath.ComposePath(tenantID, collection, key)
}

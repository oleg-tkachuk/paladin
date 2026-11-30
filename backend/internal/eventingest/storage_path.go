package eventingest

import (
	"strings"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// bucketPathFields is the subject of an event that names path, a path inside
// a bucket: the tenant its first segment names, and the path whole, which an
// object row records as its storage_key (ADR-0052). The path is not split
// into a collection and a key: which layout composed it is the row's, and a
// row is found by the path exactly. A first segment that is no tenant id —
// the gateway's own .system records — or a path no object can be at
// (storagepath.StoredPath) is no Paladin object.
func bucketPathFields(path string) (SubjectFields, bool) {
	tenant, _, found := strings.Cut(path, storagepath.Separator)
	if !found {
		return SubjectFields{}, false
	}
	id, err := uuid.Parse(tenant)
	if err != nil {
		return SubjectFields{}, false
	}
	if _, err := storagepath.StoredPath(id, path); err != nil {
		return SubjectFields{}, false
	}
	return SubjectFields{TenantID: tenant, StoragePath: path}, true
}

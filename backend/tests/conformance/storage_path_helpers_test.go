//go:build conformance

package conformance

import (
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// pathOf is the path an object of (tenantID, collection, key) is at in the
// layout every row records today: what a test that addresses its bytes
// directly reads and writes.
func pathOf(tenantID uuid.UUID, collection, key string) storagepath.Path {
	p, err := storagepath.ComposePath(tenantID, collection, key)
	if err != nil {
		panic(err)
	}
	return p
}

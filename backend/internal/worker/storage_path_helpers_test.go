package worker

import (
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// mustStoredPath is the storage path a row of tenantID records as stored.
func mustStoredPath(t *testing.T, tenantID uuid.UUID, stored string) storagepath.Path {
	t.Helper()
	p, err := storagepath.StoredPath(tenantID, stored)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// mustComposePath is the path (tenantID, collection, key) composes to.
func mustComposePath(t *testing.T, tenantID uuid.UUID, collection, key string) storagepath.Path {
	t.Helper()
	p, err := storagepath.ComposePath(tenantID, collection, key)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

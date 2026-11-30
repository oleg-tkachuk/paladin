package objecth

import (
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// rowKey is the path a test object's row records: the row's own layout,
// "<tenant>/_<object id>/<key>", which no composition of its collection and
// key gives, so a call at it proves the handler read the row's path
// (ADR-0052).
func rowKey(obj Object) string {
	key := obj.Key
	if key == "" {
		key = fixtureKey
	}
	return obj.TenantID.String() + "/_" + obj.ObjectID.String() + "/" + key
}

// fixtureKey is the key rowKey records for a fixture that names none.
const fixtureKey = "object"

// recorded is obj as the store reads it: every row records the path of its
// bytes (objects.storage_key is NOT NULL). A fixture that set none gets
// rowKey's.
func recorded(obj Object) Object {
	if obj.StorageKey == "" {
		obj.StorageKey = rowKey(obj)
	}
	return obj
}

// rowPath is obj's recorded path as a storage path.
func rowPath(t *testing.T, obj Object) storagepath.Path {
	t.Helper()
	p, err := storagepath.StoredPath(obj.TenantID, obj.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

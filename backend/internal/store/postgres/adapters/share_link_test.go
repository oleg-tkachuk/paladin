package adapters

import (
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

func TestPinVersion(t *testing.T) {
	const (
		currentKey, versionKey   = "t/docs/a.pdf/current", "t/docs/a.pdf/pinned"
		currentType, versionType = "application/pdf", "text/plain"
		currentSize, versionSize = int64(10), int64(7)
	)
	pinned := uuid.NewV7()
	found := pgtype.UUID{Bytes: pinned, Valid: true}
	vKey, vType, vSize := versionKey, versionType, versionSize
	recorded, quoted, rewritten := "abc", `"abc"`, "def"
	cases := []struct {
		name      string
		versionID uuid.UUID
		row       sqlc.ShareLinkObjectRow
		want      sharelink.PinnedObject
	}{
		{"no version asked", uuid.Nil(), sqlc.ShareLinkObjectRow{},
			sharelink.PinnedObject{Version: sharelink.VersionNotAsked, StorageKey: currentKey, ContentType: currentType, SizeBytes: currentSize}},
		{"the version is gone", pinned, sqlc.ShareLinkObjectRow{},
			sharelink.PinnedObject{Version: sharelink.VersionGone, StorageKey: currentKey, ContentType: currentType, SizeBytes: currentSize}},
		{"a version from before keys", pinned, sqlc.ShareLinkObjectRow{PinnedVersionID: found},
			sharelink.PinnedObject{Version: sharelink.VersionWithoutKey, StorageKey: currentKey, ContentType: currentType, SizeBytes: currentSize}},
		{"a version with bytes of its own", pinned,
			sqlc.ShareLinkObjectRow{PinnedVersionID: found, PinnedStorageKey: &vKey, PinnedContentType: &vType, PinnedSizeBytes: &vSize},
			sharelink.PinnedObject{Version: sharelink.VersionWithBytes, StorageKey: versionKey, ContentType: versionType, SizeBytes: versionSize}},
		{"the current version, its bytes as recorded", pinned,
			sqlc.ShareLinkObjectRow{PinnedVersionID: found, PinnedStorageKey: &vKey, CurrentVersionID: found, Etag: &quoted, PinnedEtag: &recorded},
			sharelink.PinnedObject{Version: sharelink.VersionWithBytes, StorageKey: versionKey, ContentType: currentType, SizeBytes: currentSize}},
		{"the current version, its bytes written again", pinned,
			sqlc.ShareLinkObjectRow{PinnedVersionID: found, PinnedStorageKey: &vKey, CurrentVersionID: found, Etag: &rewritten, PinnedEtag: &recorded},
			sharelink.PinnedObject{Version: sharelink.VersionRewritten, StorageKey: currentKey, ContentType: currentType, SizeBytes: currentSize}},
		{"a version with a key and no recorded type or size", pinned,
			sqlc.ShareLinkObjectRow{PinnedVersionID: found, PinnedStorageKey: &vKey},
			sharelink.PinnedObject{Version: sharelink.VersionWithBytes, StorageKey: versionKey, ContentType: currentType, SizeBytes: currentSize}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := sharelink.PinnedObject{StorageKey: currentKey, ContentType: currentType, SizeBytes: currentSize}
			pinVersion(&got, c.versionID, c.row)
			if got != c.want {
				t.Errorf("pinVersion = %+v, want %+v", got, c.want)
			}
		})
	}
}

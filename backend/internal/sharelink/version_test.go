package sharelink

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"
)

func TestLinkServes(t *testing.T) {
	pinned, other := uuid.NewV7(), uuid.NewV7()
	written := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	versioned := Link{VersionID: pinned, BytesWrittenAt: written}
	legacy := Link{BytesWrittenAt: written}
	cases := []struct {
		name string
		link Link
		obj  PinnedObject
		want bool
	}{
		{"the pinned version, current", versioned,
			PinnedObject{Available: true, Version: VersionWithBytes, CurrentVersionID: pinned, BytesWrittenAt: written}, true},
		{"the pinned version after an overwrite", versioned,
			PinnedObject{Available: true, Version: VersionWithBytes, CurrentVersionID: other, BytesWrittenAt: written.Add(time.Hour)}, true},
		{"the pinned version written again in place", versioned,
			PinnedObject{Available: true, Version: VersionRewritten, CurrentVersionID: pinned}, false},
		{"the pinned version deleted", versioned,
			PinnedObject{Available: true, Version: VersionGone, CurrentVersionID: other}, false},
		{"the object in the trash", versioned,
			PinnedObject{Version: VersionWithBytes, CurrentVersionID: pinned, BytesWrittenAt: written}, false},
		{"the object tainted", versioned,
			PinnedObject{Available: true, Tainted: true, Version: VersionWithBytes, CurrentVersionID: pinned}, false},
		{"a version without a key, still current", versioned,
			PinnedObject{Available: true, Version: VersionWithoutKey, CurrentVersionID: pinned, BytesWrittenAt: written}, true},
		{"a version without a key, replaced", versioned,
			PinnedObject{Available: true, Version: VersionWithoutKey, CurrentVersionID: other, BytesWrittenAt: written}, false},
		{"no version pinned, bytes unchanged", legacy,
			PinnedObject{Available: true, Version: VersionNotAsked, BytesWrittenAt: written}, true},
		{"no version pinned, bytes rewritten", legacy,
			PinnedObject{Available: true, Version: VersionNotAsked, BytesWrittenAt: written.Add(time.Hour)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.link.Serves(c.obj); got != c.want {
				t.Errorf("Serves = %v, want %v", got, c.want)
			}
		})
	}
}

// A link redeemed after its object moved on to another version signs the
// pinned version's key, at that version's size, not the current one's.
func TestRedemptionSignsThePinnedVersionsKey(t *testing.T) {
	r := newRig(t)
	pinned := uuid.NewV7()
	o := r.store.objects[r.object]
	o.CurrentVersionID = pinned
	r.store.objects[r.object] = o
	obj := r.obj()
	obj.VersionID = pinned
	_, u, err := r.svc.Create(context.Background(), obj, Creator{Subject: "alice"}, Request{TTL: time.Hour})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// The object now reads as another version; the store answers the pinned
	// one's key, as it does for a version with bytes of its own.
	const versionKey = "tenant/reports/2026/q3.pdf/pinned"
	o.CurrentVersionID = uuid.NewV7()
	o.Version = VersionWithBytes
	o.StorageKey = versionKey
	r.store.objects[r.object] = o

	w := r.do(http.MethodPost, u)
	if w.Code != http.StatusFound {
		t.Fatalf("redeem after an overwrite: %d, want 302", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "key="+versionKey) {
		t.Errorf("redirect %q, want one signing the pinned version's key %s", loc, versionKey)
	}

	o.Version = VersionGone
	r.store.objects[r.object] = o
	if w := r.do(http.MethodPost, u); w.Code != http.StatusGone {
		t.Fatalf("redeem after the pinned version was deleted: %d, want 410", w.Code)
	}
}

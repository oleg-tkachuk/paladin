package storagepath

import (
	"errors"
	"strings"
	"testing"
	"uuid"
)

var otherTenant = uuid.MustParse("00000000-0000-0000-0000-0000000000bb")

func TestComposePathIsCompose(t *testing.T) {
	want, err := Compose(testTenant, "invoices/2026", "a/b.pdf")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ComposePath(testTenant, "invoices/2026", "a/b.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != want || got.IsZero() {
		t.Errorf("ComposePath = %q (zero %v), Compose %q", got, got.IsZero(), want)
	}
	if _, err := ComposePath(testTenant, "Not_A_Collection", "k"); !errors.Is(err, ErrNotCanonical) {
		t.Errorf("a collection outside the grammar: %v, want ErrNotCanonical", err)
	}
}

func TestStoredPath(t *testing.T) {
	prefix := testTenant.String() + Separator
	long := prefix + strings.Repeat("k", MaxPathBytes-len(prefix))
	for _, tc := range []struct {
		name   string
		stored string
		reason string // "" accepts
	}{
		{"the earlier layout", prefix + "docs/a/b.pdf", ""},
		{"the row's own layout", prefix + "_0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b/a/b.pdf", ""},
		{"a path at the store's limit", long, ""},
		{"a path over it", long + "k", tooLongReason(len(long)+1, MaxPathBytes)},
		{"another tenant's path", otherTenant.String() + Separator + "docs/k", reasonOutsideTenant},
		{"the tenant alone", testTenant.String(), reasonOutsideTenant},
		{"nothing after the tenant", prefix, reasonEmpty},
		{"an empty path", "", reasonOutsideTenant},
		{"an empty segment", prefix + "docs//k", reasonEmptySegment},
		{"a parent segment", prefix + "docs/../k", reasonParentSegment},
		{"a trailing separator", prefix + "docs/k/", reasonTrailing},
		{"not UTF-8", prefix + "docs/\xff", reasonInvalidUTF8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := StoredPath(testTenant, tc.stored)
			if tc.reason == "" {
				if err != nil || p.String() != tc.stored {
					t.Fatalf("StoredPath(%q) = %q, %v; want it back", tc.stored, p, err)
				}
				return
			}
			var e *Error
			if !errors.As(err, &e) || e.Reason != tc.reason {
				t.Fatalf("StoredPath(%q) = %v; want the reason %q", tc.stored, err, tc.reason)
			}
			if !errors.Is(err, ErrNotCanonical) || !p.IsZero() {
				t.Errorf("a refusal is ErrNotCanonical with the zero Path; got %v and %q", err, p)
			}
		})
	}
}

func TestTheZeroPathNamesNothing(t *testing.T) {
	var p Path
	if !p.IsZero() || p.String() != "" {
		t.Errorf("the zero Path is %q, zero %v", p, p.IsZero())
	}
}

func TestRowPath(t *testing.T) {
	objectID := uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b")
	got, err := RowPath(testTenant, objectID, "a/b.pdf")
	if err != nil {
		t.Fatal(err)
	}
	want := testTenant.String() + "/_" + objectID.String() + "/a/b.pdf"
	if got.String() != want {
		t.Fatalf("RowPath = %q, want %q", got, want)
	}
	// What a row records reads back as itself.
	if back, err := StoredPath(testTenant, got.String()); err != nil || back != got {
		t.Errorf("StoredPath(RowPath) = %q, %v; want it back", back, err)
	}
	for _, key := range []string{"", "a//b", "../a", "a/", "\xff"} {
		if _, err := RowPath(testTenant, objectID, key); !errors.Is(err, ErrNotCanonical) {
			t.Errorf("RowPath(%q) = %v, want ErrNotCanonical", key, err)
		}
	}
	// The longest key any collection admits has a row path too.
	if _, err := RowPath(testTenant, objectID, strings.Repeat("k/", MaxKeyBytes/2)+"k"); err != nil {
		t.Errorf("the longest key: %v", err)
	}
}

// A row's own segment is never a collection's, so no path of the earlier
// layout equals one of a row's (ADR-0052).
func TestARowSegmentIsNoCollectionSegment(t *testing.T) {
	segment := RowSegmentPrefix + uuid.New().String()
	if _, err := ParseCollectionSegment(segment); err == nil {
		t.Fatalf("%q decodes to a collection", segment)
	}
	if err := ValidateCollection(segment); err == nil {
		t.Fatalf("%q is a collection name", segment)
	}
}

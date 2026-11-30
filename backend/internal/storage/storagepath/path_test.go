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

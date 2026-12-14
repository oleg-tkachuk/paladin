package apiutil

import (
	"testing"
	"uuid"
)

var rnTID = uuid.MustParse("0a8c0000-0000-7000-8000-000000000f12")

func TestParseCollectionName(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"valid", "collections/assets-prod", "assets-prod", false},
		{"valid-with-slash-in-key", "collections/a/b/c", "a/b/c", false},
		{"missing-prefix", "assets-prod", "", true},
		{"wrong-prefix", "buckets/x", "", true},
		{"prefix-only", "collections/", "", true},
		{"empty", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCollectionName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseCollectionName(%q) = %q, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseCollectionName(%q): unexpected error %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ParseCollectionName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseTenantName(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    uuid.UUID
		wantErr bool
	}{
		{"prefixed-uuid", "tenants/" + rnTID.String(), rnTID, false},
		{"bare-uuid", rnTID.String(), rnTID, false},
		{"prefixed-non-uuid", "tenants/acme-corp", uuid.Nil(), true},
		{"garbage", "not-a-uuid", uuid.Nil(), true},
		{"empty", "", uuid.Nil(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTenantName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseTenantName(%q) = %s, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTenantName(%q): unexpected error %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ParseTenantName(%q) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

// ParseTenantNameRef is covered by slug_test.go (UUID / slug / error cases);
// HasID is covered by TestTenantRefHasID below.

func TestParseOperationName(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    uuid.UUID
		wantErr bool
	}{
		{"prefixed", "operations/" + rnTID.String(), rnTID, false},
		{"bare", rnTID.String(), rnTID, false},
		{"invalid", "operations/nope", uuid.Nil(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseOperationName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseOperationName(%q) = %s, want error", tc.in, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("ParseOperationName(%q) = %s err=%v, want %s", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestTenantRefHasID(t *testing.T) {
	if (TenantRef{ID: rnTID}).HasID() != true {
		t.Error("HasID() should be true when ID is set")
	}
	if (TenantRef{Slug: "acme"}).HasID() != false {
		t.Error("HasID() should be false for a slug-only ref")
	}
	if (TenantRef{}).HasID() != false {
		t.Error("HasID() should be false for the zero ref")
	}
}

// Every shape a resource name takes in the audit log: the tenant itself, a
// child of it, and a collection nested under its bucket.
func TestTenantInResourceName(t *testing.T) {
	id := rnTID.String()
	cases := []struct {
		name   string
		in     string
		wantOK bool
	}{
		{"tenant", "tenants/" + id, true},
		{"child", "tenants/" + id + "/quota", true},
		{"grandchild", "tenants/" + id + "/users/" + uuid.New().String(), true},
		{"under a bucket", "storageBackends/primary/buckets/b/tenants/" + id + "/collections/e2e/k", true},
		{"empty", "", false},
		{"no tenant", "storageBackends/primary/buckets/b", false},
		{"slug", "tenants/platform", false},
		{"segment without a value", "storageBackends/primary/tenants", false},
		{"look-alike segment", "mytenants/" + id, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := TenantInResourceName(tc.in)
			if ok != tc.wantOK {
				t.Fatalf("TenantInResourceName(%q) ok = %v, want %v", tc.in, ok, tc.wantOK)
			}
			if ok && got != rnTID {
				t.Errorf("TenantInResourceName(%q) = %s, want %s", tc.in, got, rnTID)
			}
			if !ok && got != uuid.Nil() {
				t.Errorf("TenantInResourceName(%q) = %s on a miss, want uuid.Nil", tc.in, got)
			}
		})
	}
}

func TestParseOperationResource(t *testing.T) {
	tenant, op := uuid.New(), uuid.New()
	cases := []struct {
		in         string
		wantTenant uuid.UUID
		ok         bool
	}{
		{"operations/" + op.String(), uuid.Nil(), true},
		{"tenants/" + tenant.String() + "/operations/" + op.String(), tenant, true},
		{op.String(), uuid.Nil(), false},
		{"operations/", uuid.Nil(), false},
		{"operations/nope", uuid.Nil(), false},
		{"tenants/" + tenant.String(), uuid.Nil(), false},
		{"tenants/" + tenant.String() + "/operations/", uuid.Nil(), false},
		{"tenants/acme/operations/" + op.String(), uuid.Nil(), false},
		{"tenants/" + tenant.String() + "/collections/" + op.String(), uuid.Nil(), false},
	}
	for _, tc := range cases {
		gotTenant, gotID, err := ParseOperationResource(tc.in)
		if !tc.ok {
			if err == nil {
				t.Errorf("%q: accepted", tc.in)
			}
			continue
		}
		if err != nil || gotID != op || gotTenant != tc.wantTenant {
			t.Errorf("%q = %v, %v, %v; want %v, %v", tc.in, gotTenant, gotID, err, tc.wantTenant, op)
		}
	}
}

// The name a caller is given parses back to the tenant and id it was made
// from: bare in the caller's own tenant, qualified in another.
func TestOperationNameRoundTrips(t *testing.T) {
	own, other, op := uuid.New(), uuid.New(), uuid.New()
	if got, want := OperationName(own, own, op), "operations/"+op.String(); got != want {
		t.Errorf("own tenant = %q, want %q", got, want)
	}
	name := OperationName(own, other, op)
	if want := "tenants/" + other.String() + "/operations/" + op.String(); name != want {
		t.Errorf("another tenant = %q, want %q", name, want)
	}
	tenant, id, err := ParseOperationResource(name)
	if err != nil || tenant != other || id != op {
		t.Errorf("parsed %q = %v, %v, %v", name, tenant, id, err)
	}
	// The data plane's interceptor acts on the tenant a name carries
	// (middleware.ActOnNamedTenant): it must find this one.
	if got, ok := TenantInResourceName(name); !ok || got != other {
		t.Errorf("TenantInResourceName(%q) = %v, %v", name, got, ok)
	}
}

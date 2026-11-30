package eventingest

import "testing"

const testTenant = "0192f6a4-0000-7000-8000-000000000001"

func TestBucketPathFields(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		ok         bool
	}{
		{"the earlier layout", testTenant + "/docs/a/b.txt", true},
		{"a nested collection's segment", testTenant + "/invoices.2026.q1/report.pdf", true},
		{"a row's own layout", testTenant + "/_0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b/a.txt", true},
		{"no path past the tenant", testTenant, false},
		{"an empty path past the tenant", testTenant + "/", false},
		{"no tenant", "/docs/a", false},
		{"a tenant that is no id", "t/docs/a", false},
		{"the gateway's own records", ".system/x/y", false},
		{"an empty segment", testTenant + "//a", false},
		{"a parent segment", testTenant + "/docs/../a", false},
		{"a trailing separator", testTenant + "/docs/", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ok := bucketPathFields(tc.path)
			if ok != tc.ok {
				t.Fatalf("bucketPathFields(%q) ok = %v, want %v", tc.path, ok, tc.ok)
			}
			if ok && (f.TenantID != testTenant || f.StoragePath != tc.path || f.Collection != "" || f.Key != "") {
				t.Errorf("bucketPathFields(%q) = %+v, want the tenant and the path whole", tc.path, f)
			}
		})
	}
}

// Every source adapter reports a bucket path whole, whichever layout composed
// it.
func TestSourcesReportTheBucketPathWhole(t *testing.T) {
	for _, path := range []string{
		testTenant + "/invoices.2026.q1/report.pdf",
		testTenant + "/_0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b/report.pdf",
	} {
		check := func(name string, f SubjectFields, ok bool) {
			t.Helper()
			if !ok || f.TenantID != testTenant || f.StoragePath != path {
				t.Errorf("%s(%q): %+v, %v", name, path, f, ok)
			}
		}
		f, ok := parseStoragePath(path)
		check("s3", f, ok)
		f, ok = parseSeaweedFSPath("/buckets/b/"+path, "b")
		check("seaweedfs", f, ok)
		f, ok = parseCloudEventsSubject(path)
		check("cloudevents", f, ok)
	}
}

func TestSubjectFieldsComplete(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    SubjectFields
		want bool
	}{
		{"a bucket path", SubjectFields{TenantID: testTenant, StoragePath: testTenant + "/c/k"}, true},
		{"an object's name", SubjectFields{TenantID: testTenant, Collection: "c", Key: "k"}, true},
		{"no tenant", SubjectFields{StoragePath: testTenant + "/c/k"}, false},
		{"a collection without a key", SubjectFields{TenantID: testTenant, Collection: "c"}, false},
		{"a key without a collection", SubjectFields{TenantID: testTenant, Key: "k"}, false},
		{"nothing past the tenant", SubjectFields{TenantID: testTenant}, false},
	} {
		if got := tc.f.complete(); got != tc.want {
			t.Errorf("%s: complete = %v, want %v", tc.name, got, tc.want)
		}
	}
}

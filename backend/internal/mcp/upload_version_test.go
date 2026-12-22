package mcp

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

// The upload tools carry what a new version needs: replace_existing to the
// upload, the answered version_id to its completion. Without version_id a
// completion promotes nothing, and the version waits for the reconciler.
func TestUploadToolsCarryReplaceAndVersion(t *testing.T) {
	const versionID = "0190a3b2-7c4d-7e8f-9a0b-cccccccccccc"
	var (
		mu       sync.Mutex
		upload   datav1.UploadObjectRequest
		complete datav1.CompleteObjectRequest
	)
	plane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/UploadObject"):
			_ = proto.Unmarshal(body, &upload)
		case strings.HasSuffix(r.URL.Path, "/CompleteObject"):
			_ = proto.Unmarshal(body, &complete)
		}
		w.Header().Set("Content-Type", "application/proto")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(plane.Close)
	cs := dialInProcess(t, mustClients(t)(NewClients(plane.Client(), plane.URL, plane.URL, plane.URL, "tok")))

	if _, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: "paladin_upload_object", Arguments: map[string]any{
		"parent": "tenants/t1/collections/c1", "key": "k", "content_type": "text/plain", "size_bytes": 0,
		"checksum_value": "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=", "replace_existing": true,
	}}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := cs.CallTool(t.Context(), &mcpsdk.CallToolParams{Name: "paladin_complete_object", Arguments: map[string]any{
		"name": "tenants/t1/collections/c1/objects/o1", "version_id": versionID, "etag": "e",
	}}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !upload.GetReplaceExisting() {
		t.Error("UploadObject got no replace_existing")
	}
	if complete.GetVersionId() != versionID {
		t.Errorf("CompleteObject got version %q, want %q", complete.GetVersionId(), versionID)
	}
}

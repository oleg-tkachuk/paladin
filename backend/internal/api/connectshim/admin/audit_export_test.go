package admin

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/audith"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// exportingAudit answers ExportAuditLog with result.
type exportingAudit struct {
	failingAudit
	result *audith.ExportAuditLogResult
}

func (e exportingAudit) ExportAuditLog(context.Context, string) (*audith.ExportAuditLogResult, error) {
	return e.result, nil
}

// The export used to answer an Any of a type no schema declares, which the
// JSON codec cannot encode: every JSON client got an error for a successful
// export. The answer has to survive the codec, entries included.
func TestExportAuditLogAnswersInJSON(t *testing.T) {
	srv := &AuditServer{H: exportingAudit{result: &audith.ExportAuditLogResult{
		GeneratedAt: time.Unix(1_767_225_600, 0).UTC(),
		Truncated:   true,
		Entries:     []admindomain.AuditEntry{{EntryID: ansID, RequestJSON: []byte(`{"a":1}`)}},
	}}}
	resp, err := srv.ExportAuditLog(context.Background(), &pb.ExportAuditLogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	body, err := protojson.Marshal(resp)
	if err != nil {
		t.Fatalf("the answer does not encode: %v", err)
	}
	var got pb.ExportAuditLogResponse
	if err := protojson.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&got, resp) || got.GetEntries()[0].GetEntryId() != ansID.String() || !got.GetTruncated() {
		t.Errorf("answer = %v", &got)
	}
}

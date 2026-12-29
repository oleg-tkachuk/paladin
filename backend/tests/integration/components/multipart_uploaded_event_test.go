//go:build integration

package components

import (
	"testing"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// uploadedEvents reads the recorded paladin.object.uploaded events of
// objectID, oldest first.
func (v versionedFixture) uploadedEvents(t *testing.T, objectID uuid.UUID) []worker.Event {
	t.Helper()
	rows, err := v.pool.Query(v.ctx, `
		SELECT event_payload FROM event_outbox
		 WHERE tenant_id = $1 AND event_type = $2 AND event_payload->'payload'->>'object_id' = $3
		 ORDER BY id`, v.f.tenantID, eventtype.ObjectUploaded, objectID.String())
	if err != nil {
		t.Fatalf("read the events: %v", err)
	}
	defer rows.Close()
	var out []worker.Event
	for rows.Next() {
		var evt worker.Event
		if err := rows.Scan(&evt); err != nil {
			t.Fatalf("scan an event: %v", err)
		}
		out = append(out, evt)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the events: %v", err)
	}
	return out
}

// CompleteMultipartUpload announces the upload it promotes, once, as
// CompleteObject does: for a new object, and for a new version of one.
func TestCompletingAMultipartUploadAnnouncesIt(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	mp := multipartVersionHandler(t, v)
	mp.SetEventProducer(worker.NewEventRecorder(zap.NewNop()))

	var objectID uuid.UUID
	for i, body := range [][]byte{[]byte("first upload"), []byte("second upload, a new version")} {
		sess := uploadMultipart(t, v.ctx, mp, v.f, body)
		if isVersion := sess.VersionID != uuid.Nil(); isVersion != (i > 0) {
			t.Fatalf("upload %d: is a version = %v", i+1, isVersion)
		}
		objectID = sess.ObjectID

		events := v.uploadedEvents(t, objectID)
		if len(events) != i+1 {
			t.Fatalf("after upload %d: %d upload events, want %d", i+1, len(events), i+1)
		}
		evt := events[i]
		wantName := "storageBackends/" + v.f.backend + "/buckets/" + v.f.bucket + "/tenants/" + v.f.tenantID.String() +
			"/collections/" + v.f.collection + "/objects-by-key/" + versionUploadKey
		if evt.ResourceName != wantName || evt.ActorSubject != versionUploadSubject {
			t.Errorf("event names %q by %q, want %q by %q", evt.ResourceName, evt.ActorSubject, wantName, versionUploadSubject)
		}
		p := evt.Payload
		if p[eventtype.PayloadSizeBytes] != float64(len(body)) || p[eventtype.PayloadContentType] != urlKeyContentType ||
			p[eventtype.PayloadKey] != versionUploadKey || p[eventtype.PayloadETag] == "" || p[eventtype.PayloadETag] == nil {
			t.Errorf("payload = %v, want the %d uploaded bytes described", p, len(body))
		}
	}
}

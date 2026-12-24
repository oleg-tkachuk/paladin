package data

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/presignh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/sharelinkh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/storagebootstraph"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink/sharelinktest"
)

// ansID identifies what the answering doubles return.
var ansID = uuid.MustParse("99999999-9999-4999-8999-999999999999")

const (
	answeredKey = "answered-key"
	answeredURL = "https://s3.example/answered"
	nextPage    = "next-page"
)

func answeredObject() *objecth.Object {
	return &objecth.Object{
		ObjectID: ansID, TenantID: tenantA, Collection: "c1", Key: answeredKey,
		Tags: map[string]string{"answered-tag": "v"},
	}
}

type answeringObjects struct{ failingHandler }

func (answeringObjects) UploadObject(context.Context, objecth.UploadObjectInput) (*objecth.UploadObjectOutput, error) {
	return &objecth.UploadObjectOutput{Object: *answeredObject(), URL: answeredURL, Method: "PUT"}, nil
}
func (answeringObjects) CompleteObject(context.Context, objecth.CompleteObjectInput) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) ListObjects(context.Context, objecth.ListObjectsInput) ([]objecth.Object, string, error) {
	return []objecth.Object{*answeredObject()}, nextPage, nil
}
func (answeringObjects) CountObjects(context.Context, objecth.CountObjectsInput) (*objecth.CountObjectsOutput, error) {
	return &objecth.CountObjectsOutput{ApproximateCount: 4242, Exact: true}, nil
}
func (answeringObjects) GetObject(context.Context, string, string) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) LookupObject(context.Context, string, string) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) DownloadObject(context.Context, string, string, string, time.Duration, string, bool) (*objecth.DownloadObjectOutput, error) {
	return &objecth.DownloadObjectOutput{Object: *answeredObject(), URL: answeredURL}, nil
}
func (answeringObjects) UpdateObject(context.Context, objecth.UpdateObjectInput) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) DeleteObject(context.Context, string, string, string, bool, bool) error {
	return nil
}
func (answeringObjects) RestoreObject(context.Context, string, string, string) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) CopyObject(context.Context, objecth.CopyObjectInput) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) RestoreObjectVersion(context.Context, string, string) (*objecth.Object, error) {
	return answeredObject(), nil
}
func (answeringObjects) DeleteObjectVersion(context.Context, string, string, bool) (*objecth.Object, error) {
	return answeredObject(), nil
}

// ListDistinctTags is the tag server's; the rest of its calls are the
// object server's too.
func (answeringObjects) ListDistinctTags(context.Context, string, string, int32) (objecth.DistinctTagPage, error) {
	return objecth.DistinctTagPage{Keys: []string{"env"}, Values: map[string][]string{"env": {"prod"}}, NextKey: nextPage}, nil
}

type answeringVersions struct{}

func (answeringVersions) ListVersions(context.Context, objecth.ListVersionsInput) ([]objecth.ObjectVersion, string, error) {
	return []objecth.ObjectVersion{{VersionID: ansID, ObjectID: objUUID}}, nextPage, nil
}
func (answeringVersions) GetVersion(context.Context, string) (*objecth.ObjectVersion, error) {
	return &objecth.ObjectVersion{VersionID: ansID, ObjectID: objUUID}, nil
}

type answeringLocks struct{}

func (answeringLocks) SetRetention(context.Context, objecth.SetRetentionInput) (objecth.ObjectLock, error) {
	return objecth.ObjectLock{Mode: objecth.LockModeCompliance}, nil
}
func (answeringLocks) SetLegalHold(context.Context, string, string, bool) (objecth.ObjectLock, error) {
	return objecth.ObjectLock{Mode: objecth.LockModeCompliance, LegalHold: true}, nil
}
func (answeringLocks) GetLock(context.Context, string, string) (objecth.ObjectLock, error) {
	return objecth.ObjectLock{Mode: objecth.LockModeCompliance}, nil
}

type answeringTaints struct{}

func (answeringTaints) SetTaint(context.Context, string, string, []string) (*objecth.Object, error) {
	return answeredObject(), nil
}

type answeringBatch struct{}

func (answeringBatch) BatchDelete(context.Context, batchh.BatchDeleteArgs) (uuid.UUID, error) {
	return ansID, nil
}
func (answeringBatch) BatchCopy(context.Context, batchh.BatchCopyArgs) (uuid.UUID, error) {
	return ansID, nil
}
func (answeringBatch) BatchRestoreObjects(context.Context, batchh.BatchRestoreObjectsArgs) (uuid.UUID, error) {
	return ansID, nil
}
func (answeringBatch) BatchUpdateTags(context.Context, batchh.BatchUpdateTagsArgs) (uuid.UUID, error) {
	return ansID, nil
}

type answeringMultipart struct{}

func (answeringMultipart) InitiateMultipartUpload(context.Context, multiparth.InitiateArgs) (*multiparth.Session, error) {
	return &multiparth.Session{UploadID: "answered-upload", ObjectID: ansID, TenantID: tenantA, Collection: "c1", Key: answeredKey}, nil
}
func (answeringMultipart) PresignPart(context.Context, string, int32, time.Duration, string, multiparth.SessionRef) (string, map[string]string, time.Time, error) {
	return answeredURL, nil, time.Now(), nil
}
func (answeringMultipart) ListParts(context.Context, string, int32, string, multiparth.SessionRef) ([]multiparth.Part, string, error) {
	return []multiparth.Part{{PartNumber: 3, ETag: "answered-etag"}}, nextPage, nil
}
func (answeringMultipart) CompleteMultipartUpload(context.Context, multiparth.CompleteArgs) (objecth.Object, error) {
	return *answeredObject(), nil
}
func (answeringMultipart) AbortMultipartUpload(context.Context, string, multiparth.SessionRef) error {
	return nil
}

type answeringPresign struct{}

func (answeringPresign) PresignGet(context.Context, string, string, string, time.Duration, string, bool) (string, map[string]string, time.Time, error) {
	return answeredURL, nil, time.Now(), nil
}
func (answeringPresign) RegenerateUploadURL(context.Context, string, string, time.Duration) (presignh.UploadURL, error) {
	return presignh.UploadURL{URL: answeredURL}, nil
}

type answeringOperations struct{ failingOperations }

func (answeringOperations) GetOperation(context.Context, uuid.UUID) (*operationh.Operation, error) {
	return &operationh.Operation{OperationID: ansID, TenantID: tenantA}, nil
}
func (answeringOperations) ListOperations(context.Context, operationh.ListInput) ([]operationh.Operation, string, error) {
	return []operationh.Operation{{OperationID: ansID, TenantID: tenantA}}, nextPage, nil
}
func (answeringOperations) DismissOperations(context.Context, []uuid.UUID) (int64, error) {
	return 23, nil
}
func (answeringOperations) CancelOperation(context.Context, uuid.UUID) error { return nil }

type answeringBootstrap struct{}

func (answeringBootstrap) EnsureTenantStorage(context.Context, string, string, []string) (*storagebootstraph.Result, error) {
	return &storagebootstraph.Result{CollectionsCreated: []string{"answered-collection"}}, nil
}

// answeringLinks serves one link, objUUID, on the object objUUID.
func answeringLinks(t *testing.T) *ShareLinkServer {
	t.Helper()
	backend, svc := sharelinktest.New(t)
	backend.Objects[objUUID] = sharelink.PinnedObject{Available: true, Collection: "c1", Key: "k", CurrentVersionID: ansID}
	backend.Links[objUUID] = sharelink.Link{
		ID: objUUID, TenantID: tenantA, Collection: "c1", ObjectID: objUUID, ObjectKey: "k", Note: "for-the-auditor",
		Marks: sharelink.Marks{ExpiresAt: time.Now().Add(time.Hour)},
	}
	return NewShareLinkServer(sharelinkh.NewHandler(svc, backend, allowAll{}))
}

func TestDataShimsCarryTheHandlersAnswer(t *testing.T) {
	requests := dataRequests()
	id := ansID.String()
	object := []string{id, answeredKey}
	operation := []string{"operations/" + id}
	for name, tc := range map[string]struct {
		server  any
		answers shimtest.Answers
	}{
		"Object": {&ObjectServer{H: answeringObjects{}, Versions: answeringVersions{}, Locks: answeringLocks{}, Taints: answeringTaints{}}, shimtest.Answers{
			"UploadObject":         {id, answeredURL},
			"CompleteObject":       object,
			"GetObject":            object,
			"LookupObject":         object,
			"DownloadObject":       {id, answeredURL},
			"ListObjects":          {id, nextPage},
			"CountObjects":         {"4242", "true"},
			"UpdateObject":         object,
			"DeleteObject":         {objUUID.String()},
			"RestoreObject":        object,
			"CopyObject":           object,
			"ListObjectVersions":   {id, nextPage},
			"GetObjectVersion":     {id},
			"RestoreObjectVersion": object,
			"DeleteObjectVersion":  object,
			"SetObjectRetention":   {objecth.LockModeCompliance},
			"SetObjectLegalHold":   {objecth.LockModeCompliance, "true"},
			"GetObjectLock":        {objecth.LockModeCompliance},
			"SetObjectTaint":       object,
		}},
		"Batch": {&BatchServer{H: answeringBatch{}}, shimtest.Answers{
			"BatchDeleteObjects":  operation,
			"BatchCopyObjects":    operation,
			"BatchRestoreObjects": operation,
			"BatchUpdateTags":     operation,
		}},
		"Multipart": {&MultipartServer{H: answeringMultipart{}}, shimtest.Answers{
			"InitiateMultipartUpload": {"answered-upload", id},
			"PresignPart":             {answeredURL},
			"CompleteMultipartUpload": object,
			"AbortMultipartUpload":    nil,
			"ListParts":               {"answered-etag", nextPage},
		}},
		"ObjectTag": {&ObjectTagServer{H: answeringObjects{}}, shimtest.Answers{
			"GetObjectTags":    {"answered-tag"},
			"PutObjectTags":    {"answered-tag"},
			"DeleteObjectTags": {"answered-tag"},
			"ListDistinctTags": {"env", "prod", nextPage},
		}},
		"Presign": {&PresignServer{H: answeringPresign{}}, shimtest.Answers{
			"PresignDownload":     {answeredURL},
			"RegenerateUploadUrl": {answeredURL},
		}},
		"Operation": {&OperationServer{H: answeringOperations{}}, shimtest.Answers{
			"GetOperation":      operation,
			"ListOperations":    {operation[0], nextPage},
			"CancelOperation":   operation,
			"DismissOperations": {"23"},
		}},
		"ShareLink": {answeringLinks(t), shimtest.Answers{
			"CreateShareLink": {sharelinktest.BaseURL, objUUID.String(), "SHARE_LINK_STATE_ACTIVE"},
			"GetShareLink":    {"for-the-auditor", "SHARE_LINK_STATE_ACTIVE"},
			"ListShareLinks":  {"for-the-auditor"},
			"RevokeShareLink": {"for-the-auditor", "SHARE_LINK_STATE_REVOKED"},
		}},
		"StorageBootstrap": {&StorageBootstrapServer{H: answeringBootstrap{}}, shimtest.Answers{
			"EnsureTenantStorage": {"answered-collection"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			shimtest.CarriesAnswers(ctxTenant(tenantA), t, tc.server, requests[name], tc.answers)
		})
	}
}

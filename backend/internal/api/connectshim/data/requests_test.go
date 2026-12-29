package data

import (
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/shimtest"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

// dataRequests is a request each RPC of each server accepts, by server.
func dataRequests() map[string]shimtest.Requests {
	tenant := "tenants/" + tenantA.String()
	collection := tenant + "/collections/c1"
	object := collection + "/objects/" + objUUID.String()
	version := object + "/versions/44444444-4444-4444-4444-444444444444"
	operation := "operations/" + objUUID.String()
	link := tenant + "/shareLinks/" + objUUID.String()
	selector := &pb.ObjectSelector{Names: []string{object}}

	return map[string]shimtest.Requests{
		"Object": {
			"UploadObject":         &pb.UploadObjectRequest{Parent: collection, Key: "k"},
			"CompleteObject":       &pb.CompleteObjectRequest{Name: object, Etag: "e"},
			"GetObject":            &pb.GetObjectRequest{Name: object},
			"LookupObject":         &pb.LookupObjectRequest{Parent: collection, Key: "k"},
			"DownloadObject":       &pb.DownloadObjectRequest{Name: object},
			"ListObjects":          &pb.ListObjectsRequest{Parent: collection},
			"CountObjects":         &pb.CountObjectsRequest{Parent: collection},
			"UpdateObject":         &pb.UpdateObjectRequest{Name: object, ResourceVersion: "1"},
			"DeleteObject":         &pb.DeleteObjectRequest{Name: object},
			"RestoreObject":        &pb.RestoreObjectRequest{Name: object},
			"CopyObject":           &pb.CopyObjectRequest{SourceName: object, DestinationCollection: collection, DestinationKey: "copy"},
			"ListObjectVersions":   &pb.ListObjectVersionsRequest{Parent: object},
			"GetObjectVersion":     &pb.GetObjectVersionRequest{Name: version},
			"RestoreObjectVersion": &pb.RestoreObjectVersionRequest{Name: version},
			"DeleteObjectVersion":  &pb.DeleteObjectVersionRequest{Name: version},
			"SetObjectRetention":   &pb.SetObjectRetentionRequest{Name: object, Mode: commonpb.ObjectLockMode_OBJECT_LOCK_MODE_GOVERNANCE, RetainUntil: timestamppb.New(time.Now().Add(time.Hour))},
			"SetObjectLegalHold":   &pb.SetObjectLegalHoldRequest{Name: object, LegalHold: true},
			"GetObjectLock":        &pb.GetObjectLockRequest{Name: object},
			"SetObjectTaint":       &pb.SetObjectTaintRequest{Name: object},
		},
		"Batch": {
			"BatchDeleteObjects":  &pb.BatchDeleteObjectsRequest{Parent: collection, Selector: selector},
			"BatchCopyObjects":    &pb.BatchCopyObjectsRequest{SourceParent: collection, DestinationCollection: collection, Selector: selector},
			"BatchRestoreObjects": &pb.BatchRestoreObjectsRequest{Parent: collection, Selector: selector},
			"BatchUpdateTags":     &pb.BatchUpdateTagsRequest{Parent: collection, Selector: selector, Tags: map[string]string{"k": "v"}},
		},
		"Multipart": {
			"InitiateMultipartUpload": &pb.InitiateMultipartUploadRequest{Parent: collection, Key: "k"},
			"PresignPart":             &pb.PresignPartRequest{ObjectName: object, UploadId: "u1", PartNumber: 1},
			"CompleteMultipartUpload": &pb.CompleteMultipartUploadRequest{ObjectName: object, UploadId: "u1"},
			"AbortMultipartUpload":    &pb.AbortMultipartUploadRequest{ObjectName: object, UploadId: "u1"},
			"ListParts":               &pb.ListPartsRequest{ObjectName: object, UploadId: "u1"},
		},
		"ObjectTag": {
			"GetObjectTags":    &pb.GetObjectTagsRequest{Name: object},
			"PutObjectTags":    &pb.PutObjectTagsRequest{Name: object, ResourceVersion: "1"},
			"DeleteObjectTags": &pb.DeleteObjectTagsRequest{Name: object, ResourceVersion: "1", Keys: []string{"k"}},
			"ListDistinctTags": &pb.ListDistinctTagsRequest{Parent: collection},
		},
		"Presign": {
			"PresignDownload":     &pb.PresignDownloadRequest{Name: object},
			"RegenerateUploadUrl": &pb.RegenerateUploadUrlRequest{Name: object},
		},
		"Operation": {
			"GetOperation":      &pb.GetOperationRequest{Name: operation},
			"ListOperations":    &pb.ListOperationsRequest{},
			"CancelOperation":   &pb.CancelOperationRequest{Name: operation},
			"DismissOperations": &pb.DismissOperationsRequest{Names: []string{operation}},
		},
		"ShareLink": {
			"CreateShareLink": &pb.CreateShareLinkRequest{Object: object, Ttl: durationpb.New(time.Hour), DownloadCeiling: &pb.CreateShareLinkRequest_MaxDownloads{MaxDownloads: 1}},
			"GetShareLink":    &pb.GetShareLinkRequest{Name: link},
			"ListShareLinks":  &pb.ListShareLinksRequest{Parent: tenant, Collection: collection, Object: object},
			"RevokeShareLink": &pb.RevokeShareLinkRequest{Name: link},
		},
		"StorageBootstrap": {
			"EnsureTenantStorage": &pb.EnsureTenantStorageRequest{BackendId: "primary", Bucket: "b"},
		},
	}
}

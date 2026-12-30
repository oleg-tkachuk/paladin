// Package admin wires generated paladin.admin.v1 Connect server stubs onto the
// internal/api/admin/v1/<service>h handler packages, and onto
// internal/api/data/v1/operationh for platform operations.
package admin

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/sinkkind"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/apitokenh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// ─── ts helpers ─────────────────────────────────────────────────────────────

// ─── StorageBackend ↔ proto ─────────────────────────────────────────────────

func backendToProto(b *admindomain.StorageBackend) *pb.StorageBackend {
	if b == nil {
		return nil
	}
	return &pb.StorageBackend{
		Name:                          fmt.Sprintf("storageBackends/%s", b.BackendID),
		BackendId:                     b.BackendID,
		DisplayName:                   b.DisplayName,
		Kind:                          storageKindProto(b.Kind),
		Provider:                      b.Provider,
		Endpoint:                      b.Endpoint,
		PublicEndpoint:                b.PublicEndpoint,
		Region:                        b.Region,
		ForcePathStyle:                b.ForcePathStyle,
		CredentialsSecretRef:          b.CredentialsSecretRef,
		Sse:                           sseToProto(b.SSE),
		Events:                        eventsToProto(b.Events),
		CedarPolicy:                   b.CedarPolicy,
		Enabled:                       b.Enabled,
		ReadOnly:                      b.ReadOnly,
		Maintenance:                   b.Maintenance,
		HealthStatus:                  b.HealthStatus,
		HealthMessage:                 b.HealthMessage,
		HealthCheckedAt:               convx.TsProto(b.HealthCheckedAt),
		PreviousCredentialsSecretRef:  b.PreviousCredentialsSecretRef,
		PreviousCredentialsValidUntil: convx.TsProto(b.PreviousCredentialsValidUntil),
		ResourceVersion:               convx.ResourceVersion(b.ResourceVersion),
		CreatedAt:                     convx.TsProto(b.CreatedAt),
		UpdatedAt:                     convx.TsProto(b.UpdatedAt),
		Features:                      featuresToProto(b.Features),
		Compatibility:                 compatibilityToProto(b.Features),
		Declared:                      b.Declared,
	}
}

func backendFromProto(p *pb.StorageBackend) admindomain.StorageBackend {
	if p == nil {
		return admindomain.StorageBackend{}
	}
	return admindomain.StorageBackend{
		BackendID:            p.GetBackendId(),
		DisplayName:          p.GetDisplayName(),
		Kind:                 storageKindFromProto(p.GetKind()),
		Provider:             p.GetProvider(),
		Endpoint:             p.GetEndpoint(),
		PublicEndpoint:       p.GetPublicEndpoint(),
		Region:               p.GetRegion(),
		ForcePathStyle:       p.GetForcePathStyle(),
		CredentialsSecretRef: p.GetCredentialsSecretRef(),
		SSE:                  sseFromProto(p.GetSse()),
		Events:               eventsFromProto(p.GetEvents()),
		CedarPolicy:          p.GetCedarPolicy(),
	}
}

func storageKindProto(s string) pb.StorageKind {
	switch s {
	case "aws-s3":
		return pb.StorageKind_STORAGE_KIND_AWS_S3
	case "s3-compatible":
		return pb.StorageKind_STORAGE_KIND_S3_COMPATIBLE
	case "gcs":
		return pb.StorageKind_STORAGE_KIND_GCS
	}
	return pb.StorageKind_STORAGE_KIND_UNSPECIFIED
}

func storageKindFromProto(k pb.StorageKind) string {
	switch k {
	case pb.StorageKind_STORAGE_KIND_AWS_S3:
		return "aws-s3"
	case pb.StorageKind_STORAGE_KIND_S3_COMPATIBLE:
		return "s3-compatible"
	case pb.StorageKind_STORAGE_KIND_GCS:
		return "gcs"
	}
	return ""
}

func sseToProto(s admindomain.ServerSideEncryption) *pb.ServerSideEncryption {
	out := &pb.ServerSideEncryption{KeyId: s.KeyID}
	switch s.Type {
	case "AES256":
		out.Type = pb.SseType_SSE_TYPE_AES256
	case admindomain.SSETypeKMS:
		out.Type = pb.SseType_SSE_TYPE_KMS
	case "":
		out.Type = pb.SseType_SSE_TYPE_NONE
	}
	return out
}

func sseFromProto(p *pb.ServerSideEncryption) admindomain.ServerSideEncryption {
	if p == nil {
		return admindomain.ServerSideEncryption{}
	}
	out := admindomain.ServerSideEncryption{KeyID: p.GetKeyId()}
	switch p.GetType() {
	case pb.SseType_SSE_TYPE_AES256:
		out.Type = "AES256"
	case pb.SseType_SSE_TYPE_KMS:
		out.Type = admindomain.SSETypeKMS
	}
	return out
}

func eventsToProto(e admindomain.EventSourceConfig) *pb.EventSourceConfig {
	out := &pb.EventSourceConfig{
		Enabled:      e.Enabled,
		QueueUrl:     e.QueueURL,
		PollInterval: durationpb.New(e.PollInterval),
	}
	switch e.Target {
	case sinkkind.SQS:
		out.Target = pb.EventTarget_EVENT_TARGET_SQS
	case "redis":
		out.Target = pb.EventTarget_EVENT_TARGET_REDIS
	default:
		out.Target = pb.EventTarget_EVENT_TARGET_NONE
	}
	return out
}

func eventsFromProto(p *pb.EventSourceConfig) admindomain.EventSourceConfig {
	if p == nil {
		return admindomain.EventSourceConfig{}
	}
	out := admindomain.EventSourceConfig{
		Enabled:      p.GetEnabled(),
		QueueURL:     p.GetQueueUrl(),
		PollInterval: p.GetPollInterval().AsDuration(),
	}
	switch p.GetTarget() {
	case pb.EventTarget_EVENT_TARGET_SQS:
		out.Target = "sqs"
	case pb.EventTarget_EVENT_TARGET_REDIS:
		out.Target = "redis"
	}
	return out
}

// ─── Bucket ↔ proto ─────────────────────────────────────────────────────────

func bucketToProto(b *admindomain.Bucket) *pb.Bucket {
	if b == nil {
		return nil
	}
	return &pb.Bucket{
		Name:             bucketResourceName(b.BackendID, b.BucketName),
		BackendId:        b.BackendID,
		BucketId:         b.BucketName,
		DisplayName:      b.DisplayName,
		Region:           b.Region,
		OwnerTenantId:    uuidStrEmpty(b.OwnerTenantID.String()),
		GrantedTenantIds: uuidStrings(b.GrantedTenantIDs),
		CedarPolicy:      b.CedarPolicy,
		Constraints:      constraintsToProto(b.Constraints),
		LifecycleRules:   lifecycleToProto(b.LifecycleRules),
		ObjectLock:       lockToProto(b.ObjectLock),
		Versioning:       versioningToProto(b.Versioning),
		Replication:      replicationToProto(b.Replication),
		Labels:           b.Labels,
		ResourceVersion:  convx.ResourceVersion(b.ResourceVersion),
		CreatedAt:        convx.TsProto(b.CreatedAt),
		UpdatedAt:        convx.TsProto(b.UpdatedAt),
		ProvisionState:   b.ProvisionState,
		PublicRead:       b.PublicRead,
		PublicBaseUrl:    b.PublicBaseURL,
		CreatedOnBackend: b.CreatedOnBackend,
	}
}

func uuidStrEmpty(s string) string {
	if s == uuid.Nil().String() {
		return ""
	}
	return s
}

// uuidStrings renders ids as their string forms, in order.
func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}

func constraintsToProto(c admindomain.BucketConstraints) *pb.BucketConstraints {
	out := &pb.BucketConstraints{
		MaxObjectSizeBytes:  c.MaxObjectSizeBytes,
		MinPartSizeBytes:    c.MinPartSizeBytes,
		MaxPartSizeBytes:    c.MaxPartSizeBytes,
		MaxParts:            c.MaxParts,
		AllowedContentTypes: c.AllowedContentTypes,
	}
	if c.MaxPresignPutTTL > 0 {
		out.MaxPresignPutTtl = durationpb.New(c.MaxPresignPutTTL)
	}
	if c.MaxPresignGetTTL > 0 {
		out.MaxPresignGetTtl = durationpb.New(c.MaxPresignGetTTL)
	}
	switch c.RequiredChecksumAlgorithm {
	case "CRC32C":
		out.RequiredChecksumAlgorithm = commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_CRC32C
	case "SHA256":
		out.RequiredChecksumAlgorithm = commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256
	case "MD5":
		out.RequiredChecksumAlgorithm = commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_MD5
	}
	return out
}

func constraintsFromProto(p *pb.BucketConstraints) admindomain.BucketConstraints {
	if p == nil {
		return admindomain.BucketConstraints{}
	}
	out := admindomain.BucketConstraints{
		MaxObjectSizeBytes:  p.GetMaxObjectSizeBytes(),
		MinPartSizeBytes:    p.GetMinPartSizeBytes(),
		MaxPartSizeBytes:    p.GetMaxPartSizeBytes(),
		MaxParts:            p.GetMaxParts(),
		AllowedContentTypes: p.GetAllowedContentTypes(),
		MaxPresignPutTTL:    p.GetMaxPresignPutTtl().AsDuration(),
		MaxPresignGetTTL:    p.GetMaxPresignGetTtl().AsDuration(),
	}
	switch p.GetRequiredChecksumAlgorithm() {
	case commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_CRC32C:
		out.RequiredChecksumAlgorithm = "CRC32C"
	case commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_SHA256:
		out.RequiredChecksumAlgorithm = "SHA256"
	case commonpb.ChecksumAlgorithm_CHECKSUM_ALGORITHM_MD5:
		out.RequiredChecksumAlgorithm = "MD5"
	}
	return out
}

func lifecycleToProto(rules []admindomain.LifecycleRule) []*pb.LifecycleRule {
	out := make([]*pb.LifecycleRule, 0, len(rules))
	for _, r := range rules {
		pr := &pb.LifecycleRule{Id: r.ID, Enabled: r.Enabled, Match: r.Match}
		if r.Transition != nil {
			pr.Action = &pb.LifecycleRule_Transition{
				Transition: &pb.LifecycleTransition{
					After:        durationpb.New(r.Transition.After),
					StorageClass: r.Transition.StorageClass,
				},
			}
		} else if r.Expiration != nil {
			pr.Action = &pb.LifecycleRule_Expiration{
				Expiration: &pb.LifecycleExpiration{After: durationpb.New(r.Expiration.After)},
			}
		} else if n := r.NoncurrentExpiration; n != nil {
			pr.Action = &pb.LifecycleRule_NoncurrentExpiration{
				NoncurrentExpiration: &pb.LifecycleNoncurrentExpiration{
					After: durationpb.New(n.After), KeepNewest: n.KeepNewest,
				},
			}
		}
		out = append(out, pr)
	}
	return out
}

func lifecycleFromProto(rules []*pb.LifecycleRule) []admindomain.LifecycleRule {
	out := make([]admindomain.LifecycleRule, 0, len(rules))
	for _, r := range rules {
		dr := admindomain.LifecycleRule{ID: r.GetId(), Enabled: r.GetEnabled(), Match: r.GetMatch()}
		if t := r.GetTransition(); t != nil {
			dr.Transition = &admindomain.LifecycleTransition{
				After:        t.GetAfter().AsDuration(),
				StorageClass: t.GetStorageClass(),
			}
		}
		if e := r.GetExpiration(); e != nil {
			dr.Expiration = &admindomain.LifecycleExpiration{After: e.GetAfter().AsDuration()}
		}
		if n := r.GetNoncurrentExpiration(); n != nil {
			dr.NoncurrentExpiration = &admindomain.LifecycleNoncurrentExpiration{
				After: n.GetAfter().AsDuration(), KeepNewest: n.GetKeepNewest(),
			}
		}
		out = append(out, dr)
	}
	return out
}

func lockToProto(l admindomain.ObjectLockConfig) *pb.ObjectLockConfig {
	return &pb.ObjectLockConfig{
		Enabled:          l.Enabled,
		DefaultMode:      convx.LockModeProto(l.DefaultMode),
		DefaultRetention: durationpb.New(l.DefaultRetention),
	}
}

func lockFromProto(p *pb.ObjectLockConfig) admindomain.ObjectLockConfig {
	if p == nil {
		return admindomain.ObjectLockConfig{}
	}
	return admindomain.ObjectLockConfig{
		Enabled:          p.GetEnabled(),
		DefaultMode:      convx.LockModeFromProto(p.GetDefaultMode()),
		DefaultRetention: p.GetDefaultRetention().AsDuration(),
	}
}

func versioningToProto(v admindomain.BucketVersioning) *pb.BucketVersioning {
	return &pb.BucketVersioning{Enabled: v.Enabled, KeepDeletesForever: v.KeepDeletesForever}
}

func versioningFromProto(p *pb.BucketVersioning) admindomain.BucketVersioning {
	if p == nil {
		return admindomain.BucketVersioning{}
	}
	return admindomain.BucketVersioning{Enabled: p.GetEnabled(), KeepDeletesForever: p.GetKeepDeletesForever()}
}

func replicationToProto(r admindomain.BucketReplication) *pb.BucketReplication {
	return &pb.BucketReplication{
		Enabled:           r.Enabled,
		DestinationBucket: r.DestinationBucket,
		Filter:            r.Filter,
	}
}

func replicationFromProto(p *pb.BucketReplication) admindomain.BucketReplication {
	if p == nil {
		return admindomain.BucketReplication{}
	}
	return admindomain.BucketReplication{
		Enabled:           p.GetEnabled(),
		DestinationBucket: p.GetDestinationBucket(),
		Filter:            p.GetFilter(),
	}
}

// ─── Audit / Quota / EventSubscription ↔ proto ──────────────────────────────

func auditEntryToProto(e *admindomain.AuditEntry) *pb.AuditLogEntry {
	if e == nil {
		return nil
	}
	return &pb.AuditLogEntry{
		EntryId:         e.EntryID.String(),
		At:              convx.TsProto(e.At),
		ActorSubject:    e.ActorSubject,
		ActorTenantId:   uuidStrEmpty(e.ActorTenantID.String()),
		ActorAudience:   e.ActorAudience,
		Action:          e.Action,
		ResourceName:    e.ResourceName,
		RequestId:       e.RequestID,
		SourceIp:        e.SourceIP,
		RequestJson:     e.RequestJSON,
		StateBeforeJson: e.StateBefore,
		StateAfterJson:  e.StateAfter,
		ErrorMessage:    e.ErrorMessage,
		// CapabilityID is uuid.Nil for JWT/api-token paths;
		// uuidStrEmpty maps the zero UUID to "" so the wire payload
		// is tight and the UI can render with a falsy check.
		CapabilityId: uuidStrEmpty(e.CapabilityID.String()),
		RelayedBy:    e.RelayedBy,
		UserAgent:    e.UserAgent,
	}
}

// QuotaNoRowVersion is the resource_version of a tenant's quota that was never
// set: the one SetQuota takes to create it.
const QuotaNoRowVersion = "0"

// quotaToProto is q on the wire. A quota never set counts nothing, so it has no
// usage rather than a usage of zero.
func quotaToProto(q *admindomain.Quota) *pb.Quota {
	if q == nil {
		return nil
	}
	var name string
	switch {
	case q.TenantID != uuid.Nil():
		name = fmt.Sprintf("tenants/%s/quota", q.TenantID)
	case q.BackendID != "" && q.BucketName != "":
		name = fmt.Sprintf("storageBackends/%s/buckets/%s/quota", q.BackendID, q.BucketName)
	}
	out := &pb.Quota{
		Name:                name,
		MaxTotalBytes:       q.MaxTotalBytes,
		MaxObjectCount:      q.MaxObjectCount,
		MaxBytesPerDay:      q.MaxBytesPerDay,
		MaxObjectsPerDay:    q.MaxObjectsPerDay,
		MaxShareLinksActive: q.MaxShareLinksActive,
	}
	if q.QuotaID == uuid.Nil() {
		out.ResourceVersion = QuotaNoRowVersion
		return out
	}
	out.Usage = &pb.QuotaUsage{
		TotalBytes:   q.UsageTotalBytes,
		ObjectCount:  q.UsageObjectCount,
		BytesToday:   q.UsageBytesToday,
		ObjectsToday: q.UsageObjectsToday,
		LastResetAt:  convx.TsPtrProto(q.LastResetAt),
	}
	out.ResourceVersion = convx.ResourceVersion(q.ResourceVersion)
	out.UpdatedAt = convx.TsProto(q.UpdatedAt)
	return out
}

func eventSubToProto(s *admindomain.EventSubscription) *pb.EventSubscription {
	if s == nil {
		return nil
	}
	out := &pb.EventSubscription{
		Name:            subscriptionName(s.TenantID, s.SubscriptionID),
		TenantId:        s.TenantID.String(),
		Filter:          s.CELFilter,
		Disabled:        s.Disabled,
		ResourceVersion: convx.ResourceVersion(s.ResourceVersion),
		CreatedAt:       convx.TsProto(s.CreatedAt),
		UpdatedAt:       convx.TsProto(s.UpdatedAt),
	}
	out.Sink = sinkFromConfig(s.SinkKind, s.SinkConfig)
	return out
}

func sinkFromConfig(kind string, cfg []byte) *pb.EventSink {
	out := &pb.EventSink{}
	switch kind {
	case sinkkind.HTTP:
		var v pb.HttpSink
		_ = json.Unmarshal(cfg, &v)
		out.Target = &pb.EventSink_Http{Http: &v}
	case sinkkind.Kafka:
		var v pb.KafkaSink
		_ = json.Unmarshal(cfg, &v)
		out.Target = &pb.EventSink_Kafka{Kafka: &v}
	case sinkkind.SQS:
		var v pb.SqsSink
		_ = json.Unmarshal(cfg, &v)
		out.Target = &pb.EventSink_Sqs{Sqs: &v}
	case sinkkind.NATS:
		var v pb.NatsSink
		_ = json.Unmarshal(cfg, &v)
		out.Target = &pb.EventSink_Nats{Nats: &v}
	case sinkkind.RabbitMQ:
		var v pb.RabbitMqSink
		_ = json.Unmarshal(cfg, &v)
		out.Target = &pb.EventSink_Rabbitmq{Rabbitmq: &v}
	}
	return out
}

func sinkToConfig(sink *pb.EventSink) (kind string, cfg []byte) {
	if sink == nil {
		return "", nil
	}
	switch t := sink.GetTarget().(type) {
	case *pb.EventSink_Http:
		b, _ := json.Marshal(t.Http)
		return sinkkind.HTTP, b
	case *pb.EventSink_Kafka:
		b, _ := json.Marshal(t.Kafka)
		return sinkkind.Kafka, b
	case *pb.EventSink_Sqs:
		b, _ := json.Marshal(t.Sqs)
		return sinkkind.SQS, b
	case *pb.EventSink_Nats:
		b, _ := json.Marshal(t.Nats)
		return sinkkind.NATS, b
	case *pb.EventSink_Rabbitmq:
		b, _ := json.Marshal(t.Rabbitmq)
		return sinkkind.RabbitMQ, b
	}
	return "", nil
}

// ─── Resource-name helpers ──────────────────────────────────────────────────

func backendIDFromName(name string) (string, error) {
	const prefix = "storageBackends/"
	if !strings.HasPrefix(name, prefix) || len(name) <= len(prefix) {
		return "", fmt.Errorf("invalid backend name %q", name)
	}
	rest := name[len(prefix):]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return "", fmt.Errorf("invalid backend name %q (has child segment)", name)
	}
	return rest, nil
}

// bucketNameParts parses "storageBackends/{backend}/buckets/{bucket}".
func bucketNameParts(name string) (backend, bucket string, err error) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "storageBackends" || parts[2] != "buckets" {
		return "", "", fmt.Errorf("invalid bucket name %q", name)
	}
	return parts[1], parts[3], nil
}

// subscriptionName is the resource name of tenant's event subscription id,
// which subscriptionFromName splits.
func subscriptionName(tenant, id uuid.UUID) string {
	return fmt.Sprintf("tenants/%s/eventSubscriptions/%s", tenant, id)
}

// subscriptionFromName splits "tenants/{tenant}/eventSubscriptions/{id}".
// The tenant segment is returned, not discarded: the handler authorises
// against it and scopes the connection to it before reading, so a
// cross-tenant read is checked rather than filtered away to a confusing
// "not found".
func subscriptionFromName(name string) (apiutil.TenantRef, string, error) {
	parts := strings.Split(name, "/")
	if len(parts) != 4 || parts[0] != "tenants" || parts[2] != "eventSubscriptions" {
		return apiutil.TenantRef{}, "", fmt.Errorf("invalid subscription name %q", name)
	}
	ref, err := apiutil.ParseTenantNameRef(parts[1])
	if err != nil {
		return apiutil.TenantRef{}, "", fmt.Errorf("invalid subscription name %q: %w", name, err)
	}
	return ref, parts[3], nil
}

// bucketResourceName is a bucket's resource name:
// "storageBackends/{backend_id}/buckets/{bucket_id}".
func bucketResourceName(backendID, bucketName string) string {
	return fmt.Sprintf("storageBackends/%s/buckets/%s", backendID, bucketName)
}

func bucketGrantToProto(backendID, bucketName string, g admindomain.BucketGrant) *pb.BucketGrant {
	return &pb.BucketGrant{
		Bucket:    bucketResourceName(backendID, bucketName),
		TenantId:  g.TenantID.String(),
		GrantedBy: g.GrantedBy,
		GrantedAt: timestamppb.New(g.GrantedAt),
	}
}

// purgePreviewToProto is p, tenant's purge preview, as the contract answers
// it: blockers only for a kind the tenant holds any of, in the order they are
// removed in.
func purgePreviewToProto(tenant uuid.UUID, p *tenanth.PurgePreview) *pb.PreviewPurgeTenantResponse {
	out := &pb.PreviewPurgeTenantResponse{
		ApiTokenCount:          p.APITokenCount,
		EventSubscriptionCount: p.SubscriptionCount,
		CapabilityCount:        p.CapabilityCount,
	}
	for _, t := range p.APITokens {
		out.ApiTokens = append(out.ApiTokens, &pb.PurgedResource{Name: apitokenh.TokenName(tenant, t.ID), DisplayName: t.Name})
	}
	for _, s := range p.Subscriptions {
		out.EventSubscriptions = append(out.EventSubscriptions, &pb.PurgedResource{Name: subscriptionName(tenant, s.ID), DisplayName: s.SinkKind})
	}
	for _, b := range []struct {
		kind  pb.PurgeBlockerKind
		count int64
	}{
		// The migration first: the bucket it holds cannot go before it does.
		{pb.PurgeBlockerKind_PURGE_BLOCKER_KIND_STORAGE_MIGRATION, p.Blockers.StorageMigrations},
		{pb.PurgeBlockerKind_PURGE_BLOCKER_KIND_COLLECTIONS, p.Blockers.Collections},
		{pb.PurgeBlockerKind_PURGE_BLOCKER_KIND_BUCKETS, p.Blockers.Buckets},
		{pb.PurgeBlockerKind_PURGE_BLOCKER_KIND_USERS, p.Blockers.Users},
		{pb.PurgeBlockerKind_PURGE_BLOCKER_KIND_BUCKETS_DELETING, p.Blockers.BucketsDeleting},
	} {
		if b.count > 0 {
			out.Blockers = append(out.Blockers, &pb.PurgeBlocker{Kind: b.kind, Count: b.count})
		}
	}
	return out
}

// retiredSlugPageToProto is a page of retired slugs on the wire.
func retiredSlugPageToProto(p tenanth.RetiredSlugPage) *pb.ListRetiredTenantSlugsResponse {
	out := &pb.ListRetiredTenantSlugsResponse{
		RetiredSlugs:        make([]*pb.RetiredTenantSlug, 0, len(p.Slugs)),
		Page:                &commonpb.PageResponse{NextPageToken: p.NextToken},
		ReservationEnforced: p.Enforced,
	}
	for _, r := range p.Slugs {
		out.RetiredSlugs = append(out.RetiredSlugs, &pb.RetiredTenantSlug{
			Name:           tenanth.RetiredSlugNamePrefix + r.Slug,
			Slug:           r.Slug,
			FormerTenantId: r.FormerTenantID.String(),
			RetireTime:     timestamppb.New(r.RetiredAt),
			ReleaseTime:    optionalTimestamp(r.ReleaseAt),
		})
	}
	return out
}

// optionalTimestamp is t on the wire, or no field when t is nil.
func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

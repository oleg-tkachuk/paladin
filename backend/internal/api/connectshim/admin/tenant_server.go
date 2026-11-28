package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

// TenantServer wraps the existing v1 tenant.Handler under the new admin proto.
type TenantServer struct {
	paladinadminv1connect.UnimplementedTenantServiceHandler
	H tenantHandler
	// TrashRetention is admin.tenants.trash_retention: how long a trashed
	// tenant waits before it is surfaced for purge (Tenant.purge_eligible_at).
	// Zero leaves purge_eligible_at unset.
	TrashRetention time.Duration
}

func NewTenantServer(h *tenanth.Handler, trashRetention time.Duration) *TenantServer {
	return &TenantServer{H: h, TrashRetention: trashRetention}
}

func (s *TenantServer) CreateTenant(ctx context.Context, req *pb.CreateTenantRequest) (*pb.Tenant, error) {
	if err := requireCompilablePolicy(req.GetTenant().GetInheritedCedarPolicy()); err != nil {
		return nil, err
	}
	args, err := parseCreateTenantArgs(req)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	t, err := s.H.CreateTenant(ctx, args)
	if err != nil {
		return nil, err
	}
	return tenantDomainToProto(t, s.TrashRetention), nil
}

// parseCreateTenantArgs is the pure proto→domain translator. Extracted
// so field_mapping_test.go can pin every field's mapping without
// spinning up auth/Cedar/DB. Any new field on CreateTenantRequest or
// its nested Tenant message that needs to reach the handler MUST land
// here — the field-mapping test fails until it does.
func parseCreateTenantArgs(m *pb.CreateTenantRequest) (tenanth.CreateTenantArgs, error) {
	src := m.GetTenant()
	args := tenanth.CreateTenantArgs{
		Slug:                 src.GetSlug(),
		DisplayName:          src.GetDisplayName(),
		InheritedCedarPolicy: src.GetInheritedCedarPolicy(),
		StorageLayout:        src.GetStorageLayout(),
	}
	if id := m.GetTenantId(); id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return args, fmt.Errorf("tenant_id: %w", err)
		}
		args.TenantID = parsed
	}
	if labels := src.GetLabels(); len(labels) > 0 {
		b, _ := json.Marshal(labels)
		args.Labels = b
	}
	if name := m.GetDefaultBucket(); name != "" {
		backend, bucket, err := bucketNameParts(name)
		if err != nil {
			return args, fmt.Errorf("default_bucket: %w", err)
		}
		args.DefaultBackendID = backend
		args.DefaultBucketName = bucket
	}
	return args, nil
}

func (s *TenantServer) GetTenant(ctx context.Context, req *pb.GetTenantRequest) (*pb.Tenant, error) {
	// Resource name format is `tenants/{tenant_id_or_slug}` — accept
	// either form. apiutil.ParseTenantNameRef returns a TenantRef
	// carrying exactly one of {ID, Slug}; we route to the matching
	// handler entry-point.
	ref, err := apiutil.ParseTenantNameRef(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	var t *tenanth.Tenant
	if ref.HasID() {
		t, err = s.H.GetTenant(ctx, ref.ID)
	} else {
		t, err = s.H.GetTenantBySlug(ctx, ref.Slug)
	}
	if err != nil {
		return nil, err
	}
	return tenantDomainToProto(t, s.TrashRetention), nil
}

func storageMigrationToProto(m *tenanth.StorageMigration) *pb.StorageMigrationStatus {
	return &pb.StorageMigrationStatus{
		Tenant:            "tenants/" + m.TenantID.String(),
		State:             m.State,
		ObjectsTotal:      m.ObjectsTotal,
		ObjectsCopied:     m.ObjectsCopied,
		SourceBucket:      migrationBucketName(m.SourceBackendName, m.SourceBucketName),
		TargetBucket:      migrationBucketName(m.TargetBackendName, m.TargetBucketName),
		Error:             m.Error,
		ResourceVersion:   convx.ResourceVersion(m.ResourceVersion),
		RefusedCollection: m.RefusedCollection,
	}
}

// migrationBucketName is a migration's bucket as a resource name, or empty
// once the bucket was deleted after the migration finished.
func migrationBucketName(backend, bucket string) string {
	if bucket == "" {
		return ""
	}
	return "storageBackends/" + backend + "/buckets/" + bucket
}

func (s *TenantServer) CancelTenantStorageMigration(ctx context.Context, req *pb.CancelTenantStorageMigrationRequest) (*pb.StorageMigrationStatus, error) {
	id, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(req.GetResourceVersion())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	m, err := s.H.CancelTenantStorageMigration(ctx, id, rv)
	if err != nil {
		return nil, err
	}
	return storageMigrationToProto(m), nil
}

func (s *TenantServer) MigrateTenantStorageLayout(ctx context.Context, req *pb.MigrateTenantStorageLayoutRequest) (*pb.StorageMigrationStatus, error) {
	id, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	m, err := s.H.MigrateTenantStorageLayout(ctx, id, req.GetTargetBackendId(), req.GetCleanupRetentionSeconds())
	if err != nil {
		return nil, err
	}
	return storageMigrationToProto(m), nil
}

func (s *TenantServer) GetTenantStorageMigration(ctx context.Context, req *pb.GetTenantStorageMigrationRequest) (*pb.StorageMigrationStatus, error) {
	id, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	m, err := s.H.GetTenantStorageMigration(ctx, id)
	if err != nil {
		return nil, err
	}
	return storageMigrationToProto(m), nil
}

// updateTenantPaths are the Tenant fields UpdateTenant applies; tenant_id and
// slug are refused above with their own messages.
var updateTenantPaths = []string{"display_name", "labels", "inherited_cedar_policy"}

func (s *TenantServer) UpdateTenant(ctx context.Context, req *pb.UpdateTenantRequest) (*pb.Tenant, error) {
	if err := requireCompilablePolicy(req.GetTenant().GetInheritedCedarPolicy()); err != nil {
		return nil, err
	}
	m := req
	id, err := s.resolveTenantID(ctx, m.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(m.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	args := tenanth.UpdateTenantArgs{TenantID: id, ExpectedVersion: rv}
	mask := m.GetUpdateMask().GetPaths()
	// Reject attempts to mutate immutable fields. `003_triggers.sql` also
	// enforces this at the DB level via a trigger, but catching it
	// here gives a clearer error and avoids burning a tx.
	for _, path := range mask {
		switch path {
		case "tenant_id":
			return nil, connect.Errorf(connect.CodeInvalidArgument,
				"tenant_id is immutable")
		case "slug":
			return nil, connect.Errorf(connect.CodeInvalidArgument,
				"slug is immutable")
		}
	}
	if err := convx.CheckMask(mask, updateTenantPaths); err != nil {
		return nil, err
	}
	src := m.GetTenant()
	if slices.Contains(mask, "display_name") {
		v := src.GetDisplayName()
		args.DisplayName = &v
	}
	if slices.Contains(mask, "labels") {
		b, _ := json.Marshal(src.GetLabels())
		args.Labels = b
	}
	if slices.Contains(mask, "inherited_cedar_policy") {
		v := src.GetInheritedCedarPolicy()
		args.InheritedCedarPolicy = &v
	}
	t, err := s.H.UpdateTenant(ctx, args)
	if err != nil {
		return nil, err
	}
	return tenantDomainToProto(t, s.TrashRetention), nil
}

func (s *TenantServer) DeleteTenant(ctx context.Context, req *pb.DeleteTenantRequest) (*pb.DeleteTenantResponse, error) {
	id, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(req.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	// The OCC guard is required. A race-delete is otherwise silent: caller A
	// reads version 7, caller B deletes without a version, and A's next
	// mutation returns 404 with no signal that the row was concurrently
	// removed.
	if rv == 0 {
		return nil, connect.Errorf(connect.CodeInvalidArgument,
			"resource_version is required")
	}
	// Always the trash. Hard deletion is PurgeTenant, which is a separate
	// call because it is a separate decision.
	if err := s.H.DeleteTenant(ctx, id, rv); err != nil {
		return nil, err
	}
	return &pb.DeleteTenantResponse{}, nil
}

// RestoreTenant — soft-delete recovery. Operator-facing — see proto
// commentary for the failure modes (ALREADY_EXISTS on slug collision,
// FAILED_PRECONDITION on already-active rows).
func (s *TenantServer) RestoreTenant(ctx context.Context, req *pb.RestoreTenantRequest) (*pb.Tenant, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	t, err := s.H.RestoreTenant(ctx, tid)
	if err != nil {
		return nil, err
	}
	return tenantDomainToProto(t, s.TrashRetention), nil
}

// PurgeTenant — hard-delete on a trashed row. Refuses to operate on
// an active tenant.
func (s *TenantServer) PurgeTenant(ctx context.Context, req *pb.PurgeTenantRequest) (*pb.PurgeTenantResponse, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.H.PurgeTenant(ctx, tid); err != nil {
		return nil, err
	}
	return &pb.PurgeTenantResponse{}, nil
}

// PreviewPurgeTenant — what a purge would remove and what would refuse it,
// changing nothing.
func (s *TenantServer) PreviewPurgeTenant(ctx context.Context, req *pb.PreviewPurgeTenantRequest) (*pb.PreviewPurgeTenantResponse, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	p, err := s.H.PreviewPurgeTenant(ctx, tid)
	if err != nil {
		return nil, err
	}
	return purgePreviewToProto(tid, p), nil
}

// ListRetiredTenantSlugs — the slugs purges recorded, and whether they are
// refused to a new tenant.
func (s *TenantServer) ListRetiredTenantSlugs(ctx context.Context, req *pb.ListRetiredTenantSlugsRequest) (*pb.ListRetiredTenantSlugsResponse, error) {
	page, err := s.H.ListRetiredTenantSlugs(ctx, req.GetPage().GetPageSize(), req.GetPage().GetPageToken())
	if err != nil {
		return nil, err
	}
	return retiredSlugPageToProto(page), nil
}

// ReleaseTenantSlug — forget a retired slug so a new tenant can take it.
func (s *TenantServer) ReleaseTenantSlug(ctx context.Context, req *pb.ReleaseTenantSlugRequest) (*pb.ReleaseTenantSlugResponse, error) {
	if err := s.H.ReleaseTenantSlug(ctx, req.GetName()); err != nil {
		return nil, err
	}
	return &pb.ReleaseTenantSlugResponse{}, nil
}

func (s *TenantServer) ListTenants(ctx context.Context, req *pb.ListTenantsRequest) (*pb.ListTenantsResponse, error) {
	m := req
	args := tenanth.ListTenantsArgs{
		PageSize:       m.GetPage().GetPageSize(),
		IncludeTrashed: m.GetIncludeTrashed(),
		OnlyTrashed:    m.GetOnlyTrashed(),
		Filter:         m.GetFilter(),
	}
	list, next, err := s.H.ListTenants(ctx, args, m.GetPage().GetPageToken())
	if err != nil {
		return nil, err
	}
	out := &pb.ListTenantsResponse{Page: convx.PageResponseProto(next)}
	for i := range list {
		out.Tenants = append(out.Tenants, tenantDomainToProto(&list[i], s.TrashRetention))
	}
	return out, nil
}

func (s *TenantServer) SetInheritedPolicy(ctx context.Context, req *pb.SetInheritedPolicyRequest) (*pb.Tenant, error) {
	m := req
	id, err := s.resolveTenantID(ctx, m.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(m.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	policy := m.GetCedarPolicy()
	if err := requireCompilablePolicy(policy); err != nil {
		return nil, err
	}
	t, err := s.H.UpdateTenant(ctx, tenanth.UpdateTenantArgs{
		TenantID:             id,
		ExpectedVersion:      rv,
		InheritedCedarPolicy: &policy,
	})
	if err != nil {
		return nil, err
	}
	return tenantDomainToProto(t, s.TrashRetention), nil
}

var _ paladinadminv1connect.TenantServiceHandler = (*TenantServer)(nil)

// tenantDomainToProto maps a domain tenant onto the wire. trashRetention is
// admin.tenants.trash_retention, the one input the domain row does not carry:
// it turns deleted_at into purge_eligible_at. Zero leaves that field unset.
func tenantDomainToProto(t *tenanth.Tenant, trashRetention time.Duration) *pb.Tenant {
	if t == nil {
		return nil
	}
	out := &pb.Tenant{
		Name:     fmt.Sprintf("tenants/%s", t.TenantID),
		TenantId: t.TenantID.String(),
		// Domain Tenant.Slug is populated by Repository reads
		// (see migrations/001_initial_schema.sql + handler.CreateTenant
		// fallback). Front-end uses it to render slug-first URLs and
		// canonicalise UUID URLs to it; empty slug is impossible
		// after the schema baseline (001_initial_schema.sql) backfilled every row, but we surface
		// whatever's there rather than synthesise.
		Slug:                 t.Slug,
		DisplayName:          t.DisplayName,
		InheritedCedarPolicy: t.InheritedCedarPolicy,
		ResourceVersion:      convx.ResourceVersion(t.ResourceVersion),
		CreatedAt:            convx.TsProto(t.CreatedAt),
		UpdatedAt:            convx.TsProto(t.UpdatedAt),
		DefaultBucket:        t.DefaultBucket,
		StorageLayout:        t.StorageLayout,
	}
	if !t.DeletedAt.IsZero() {
		out.DeletedAt = convx.TsProto(t.DeletedAt)
	}
	if at := t.RetentionLapsesAt(trashRetention); !at.IsZero() {
		out.PurgeEligibleAt = convx.TsProto(at)
	}
	if len(t.Labels) > 0 {
		var m map[string]string
		if err := json.Unmarshal(t.Labels, &m); err == nil {
			out.Labels = m
		}
	}
	return out
}

// ─── Tenant default binding (ADR-0014 Phase 3) ──────────────────────────────

// resolveTenantID maps a "tenants/{id_or_slug}" name to a tenant UUID, using
// GetTenantBySlug for the slug form (its authz layer gates visibility). Every
// RPC that names one tenant goes through it, so a slug works wherever the
// proto documents the name.
func (s *TenantServer) resolveTenantID(ctx context.Context, name string) (uuid.UUID, error) {
	return resolveTenantName(ctx, s.H, name)
}

func (s *TenantServer) GetTenantDefaultBinding(ctx context.Context, req *pb.GetTenantDefaultBindingRequest) (*pb.TenantDefaultBinding, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	b, err := s.H.GetDefaultBinding(ctx, tid)
	if err != nil {
		return nil, err
	}
	return defaultBindingToProto(b), nil
}

func (s *TenantServer) SetTenantDefaultBinding(ctx context.Context, req *pb.SetTenantDefaultBindingRequest) (*pb.TenantDefaultBinding, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	b, err := s.H.SetDefaultBinding(ctx, tid, req.GetBucket())
	if err != nil {
		return nil, err
	}
	return defaultBindingToProto(b), nil
}

func (s *TenantServer) ClearTenantDefaultBinding(ctx context.Context, req *pb.ClearTenantDefaultBindingRequest) (*pb.ClearTenantDefaultBindingResponse, error) {
	tid, err := s.resolveTenantID(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.H.ClearDefaultBinding(ctx, tid); err != nil {
		return nil, err
	}
	return &pb.ClearTenantDefaultBindingResponse{}, nil
}

func defaultBindingToProto(b *tenanth.DefaultBinding) *pb.TenantDefaultBinding {
	return &pb.TenantDefaultBinding{
		Name: "tenants/" + b.TenantID.String() + "/defaultBinding",
		// One reference, one field: "storageBackends/{backend}/buckets/{bucket}".
		Bucket: "storageBackends/" + b.BackendName + "/buckets/" + b.BucketName,
		SetAt:  timestamppb.New(b.SetAt),
		SetBy:  b.SetBy,
	}
}

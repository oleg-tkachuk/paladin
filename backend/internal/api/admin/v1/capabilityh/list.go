package capabilityh

import (
	"context"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/meter"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// WithRecords wires List and Get: capabilities with their dispositions.
// Without it both RPCs answer Unavailable.
func (h *Handler) WithRecords(records limes.RecordReporter) *Handler {
	h.records = records
	return h
}

// ListCapabilities pages through a tenant's capabilities, each with its disposition.
func (h *Handler) ListCapabilities(ctx context.Context, req *adminv1.ListCapabilitiesRequest) (*adminv1.ListCapabilitiesResponse, error) {
	caller, err := h.authorize(ctx, cedar.ActionReadCapability)
	if err != nil {
		return nil, err
	}
	if h.records == nil {
		return nil, connect.Errorf(connect.CodeUnavailable, "capability record listing not wired")
	}

	listing, ctx, err := listScope(ctx, caller, req.GetTenantId())
	if err != nil {
		return nil, err
	}
	run, err := listRun(req.GetRunId())
	if err != nil {
		return nil, err
	}
	page, err := h.records.ListRecords(ctx, limes.ListRecordsRequest{
		TenantID:      listing.TenantID,
		AllTenants:    listing.AllTenants,
		PrincipalType: protoToPrincipalKind(req.GetPrincipalKind()),
		Subject:       req.GetSubject(),
		SubjectPrefix: req.GetSubjectPrefix(),
		Session:       req.GetSession(),
		RunID:         run,
		Dispositions:  listDispositions(req),
		Order:         listOrder(req.GetSortOrder()),
		Cursor:        req.GetPage().GetPageToken(),
		Limit:         int(req.GetPage().GetPageSize()),
	})
	if err != nil {
		return nil, h.answer("list", err, auth.ListExceptions)
	}

	out := make([]*adminv1.Capability, 0, len(page.Items))
	for i := range page.Items {
		c := recordToProto(&page.Items[i].Record)
		c.Disposition = dispositionToProto(page.Items[i].Disposition)
		out = append(out, c)
	}
	resp := &adminv1.ListCapabilitiesResponse{
		Capabilities: out,
		Page:         &commonv1.PageResponse{NextPageToken: page.Next},
	}
	if req.GetIncludeUsage() {
		if resp.Usage, err = h.listedUsage(ctx, page.Items); err != nil {
			return nil, err
		}
	}
	if req.GetIncludeLeases() {
		if resp.Leases, err = h.listedLeases(ctx, page.Items); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// listedUsage is the usage of each of items that has any. The stores read one
// capability at a time, so a page costs one indexed read each.
func (h *Handler) listedUsage(ctx context.Context, items []limes.RecordListing) ([]*adminv1.GetCapabilityUsageResponse, error) {
	if h.usage == nil {
		return nil, connect.Errorf(connect.CodeUnavailable, "capability runtime counter store not wired")
	}
	var out []*adminv1.GetCapabilityUsageResponse
	for i := range items {
		u, err := h.usage.GetUsage(ctx, items[i].Record.Capability.ID)
		if isCode(err, meter.CodeUsageNotFound) {
			continue
		}
		if err != nil {
			return nil, h.answer("list usage", err, recordExceptions)
		}
		out = append(out, usageToProto(u))
	}
	return out, nil
}

// listedLeases is the lease each active one of items holds: a revoke settles
// a capability's, and an expired one's charges nothing more. None when the
// deployment has leasing off.
func (h *Handler) listedLeases(ctx context.Context, items []limes.RecordListing) ([]*adminv1.CapabilityLease, error) {
	if h.leases == nil {
		return nil, nil
	}
	var out []*adminv1.CapabilityLease
	for i := range items {
		if items[i].Disposition != limes.RecordDispositionActive {
			continue
		}
		lease, err := h.leases.GetLease(ctx, items[i].Record.Capability.ID)
		if isCode(err, meter.CodeLeaseNotFound) {
			continue
		}
		if err != nil {
			return nil, h.answer("list leases", err, leaseExceptions)
		}
		out = append(out, leaseToProto(lease))
	}
	return out, nil
}

// isCode reports whether err is the capability library's error code.
func isCode(err error, code limes.Code) bool {
	got, ok := limes.CodeOf(err)
	return ok && got == code
}

// errListAllTenantsDenied answers a listing of every tenant from a caller
// confined to its own.
const errListAllTenantsDenied = "listing every tenant's capabilities requires platform.admin or platform.capability-issuer"

// listScope is the tenant a listing reads, or every tenant when tenant is
// empty, and ctx scoped to read it.
func listScope(ctx context.Context, caller *auth.Principal, tenant string) (limes.ListRecordsRequest, context.Context, error) {
	if tenant == "" {
		if !spansTenants(caller) {
			return limes.ListRecordsRequest{}, ctx, connect.NewError(connect.CodePermissionDenied, errListAllTenantsDenied)
		}
		// A platform-wide read: every tenant's rows, and no write.
		return limes.ListRecordsRequest{AllTenants: true}, auth.WithCrossTenantRead(ctx), nil
	}
	tenantID, err := uuid.Parse(tenant)
	if err != nil {
		return limes.ListRecordsRequest{}, ctx, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("tenant_id: %w", err))
	}
	// Same gate as Issue: ReadCapability in a tenant's own policy must not become a
	// read of every other tenant's capabilities. Cedar above authorised the
	// ACTION against the caller's own tenant, not against this one.
	if tenantID != caller.TenantID && !spansTenants(caller) {
		return limes.ListRecordsRequest{}, ctx, connect.NewError(connect.CodePermissionDenied, "listing another tenant's capabilities requires platform.admin or platform.capability-issuer")
	}
	// Capability records are RLS-isolated, so reading another tenant's rows
	// needs the connection scoped to that tenant. Without this the admin
	// console renders an empty list instead of an error — RLS filters.
	return limes.ListRecordsRequest{TenantID: tenantID}, auth.WithActingTenant(ctx, tenantID), nil
}

// listRun is the agent run a listing narrows to; none when run is empty.
func listRun(run string) (uuid.UUID, error) {
	if run == "" {
		return uuid.Nil(), nil
	}
	id, err := uuid.Parse(run)
	if err != nil {
		return uuid.Nil(), rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("run_id: %w", err))
	}
	return id, nil
}

// listDispositions is what req lists: its dispositions, or, when it names
// none, the active capabilities and those its deprecated include flags add.
func listDispositions(req *adminv1.ListCapabilitiesRequest) []limes.RecordDisposition {
	if named := req.GetDispositions(); len(named) > 0 {
		out := make([]limes.RecordDisposition, 0, len(named))
		for _, d := range named {
			out = append(out, protoToDisposition(d))
		}
		return out
	}
	out := []limes.RecordDisposition{limes.RecordDispositionActive}
	if req.GetIncludeExpired() { //nolint:staticcheck // SA1019: the deprecated flags still widen a request that names no dispositions
		out = append(out, limes.RecordDispositionExpired)
	}
	if req.GetIncludeRevoked() { //nolint:staticcheck // SA1019: as above
		out = append(out, limes.RecordDispositionRevoked)
	}
	return out
}

// listOrder is the id order of a sort order: descending for DESC, else
// ascending, the order List paged in before it took one.
func listOrder(o commonv1.SortOrder) limes.ListOrder {
	if o == commonv1.SortOrder_SORT_ORDER_DESC {
		return limes.ListOrderDescending
	}
	return limes.ListOrderAscending
}

func protoToDisposition(d adminv1.CapabilityDisposition) limes.RecordDisposition {
	switch d {
	case adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_ACTIVE:
		return limes.RecordDispositionActive
	case adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_EXPIRED:
		return limes.RecordDispositionExpired
	case adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_REVOKED:
		return limes.RecordDispositionRevoked
	default:
		return limes.RecordDispositionUnspecified
	}
}

func dispositionToProto(d limes.RecordDisposition) adminv1.CapabilityDisposition {
	switch d {
	case limes.RecordDispositionActive:
		return adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_ACTIVE
	case limes.RecordDispositionExpired:
		return adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_EXPIRED
	case limes.RecordDispositionRevoked:
		return adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_REVOKED
	default:
		return adminv1.CapabilityDisposition_CAPABILITY_DISPOSITION_UNSPECIFIED
	}
}

package admin

import (
	"context"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	policyh "github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/policyh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/internal/safecast"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

type PolicyServer struct {
	paladinadminv1connect.UnimplementedPolicyServiceHandler
	H policyHandler
}

func NewPolicyServer(h *policyh.Handler) *PolicyServer { return &PolicyServer{H: h} }

func (s *PolicyServer) Validate(ctx context.Context, req *pb.ValidateRequest) (*pb.ValidateResponse, error) {
	res, err := s.H.ValidatePolicy(ctx, req.GetCedarPolicy())
	if err != nil {
		return nil, err
	}
	out := &pb.ValidateResponse{Ok: res.OK}
	for _, d := range res.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, &pb.PolicyDiagnostic{Severity: d.Severity, Message: d.Message})
	}
	return out, nil
}

func (s *PolicyServer) SimulateAuthz(ctx context.Context, req *pb.SimulateAuthzRequest) (*pb.SimulateAuthzResponse, error) {
	m := req
	var tenantID uuid.UUID
	if m.GetPrincipalTenantId() != "" {
		id, err := uuid.Parse(m.GetPrincipalTenantId())
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
		}
		tenantID = id
	}
	out, err := s.H.SimulateAuthz(ctx, policyh.SimulateAuthzInput{
		PrincipalSubject:  m.GetPrincipalSubject(),
		PrincipalTenantID: tenantID,
		PrincipalRoles:    m.GetPrincipalRoles(),
		PrincipalKind:     m.GetPrincipalKind(),
		Action:            m.GetAction(),
		ResourceName:      m.GetResourceName(),
	})
	if err != nil {
		// The handler answers with its own codes, as GetEffectivePolicy's
		// does: a malformed question is the caller's, not a server fault.
		return nil, err
	}
	return &pb.SimulateAuthzResponse{
		Allowed:     out.Allowed,
		Explanation: out.Explanation,
	}, nil
}

func (s *PolicyServer) GetEffectivePolicy(ctx context.Context, req *pb.GetEffectivePolicyRequest) (*pb.GetEffectivePolicyResponse, error) {
	// Caller-tenant fallback when the resource name does not embed one
	// (e.g. backend-only resources): use the JWT principal's tenant.
	var fallback uuid.UUID
	if p, perr := auth.PrincipalFromContext(ctx); perr == nil {
		fallback = p.TenantID
	}
	out, err := s.H.GetEffectivePolicy(ctx, req.GetResourceName(), fallback)
	if err != nil {
		// The handler answers with its own codes; wrapping them all as
		// Internal turned a refused caller into a server fault.
		return nil, err
	}
	resp := &pb.GetEffectivePolicyResponse{
		MergedCedarPolicy: out.MergedCedarPolicy,
	}
	for _, layer := range out.Layers {
		resp.Layers = append(resp.Layers, &pb.PolicyLayer{
			Source:               layer.Source,
			CedarPolicy:          layer.CedarPolicy,
			Frozen:               layer.Frozen,
			EvaluatedCedarPolicy: layer.EvaluatedCedarPolicy,
		})
	}
	return resp, nil
}

var _ paladinadminv1connect.PolicyServiceHandler = (*PolicyServer)(nil)

func (s *PolicyServer) ListPolicyVersions(ctx context.Context, req *pb.ListPolicyVersionsRequest) (*pb.ListPolicyVersionsResponse, error) {
	page, err := s.H.ListPolicyVersions(ctx, req.GetResourceName(), req.GetPage().GetPageSize(), req.GetPage().GetPageToken())
	if err != nil {
		return nil, err
	}
	resp := &pb.ListPolicyVersionsResponse{Page: convx.PageResponseProto(page.NextPageToken)}
	for _, v := range page.Versions {
		pv := &pb.PolicyVersion{
			Version:     v.Version,
			CedarPolicy: v.CedarPolicy,
			WrittenBy:   v.WrittenBy,
			WrittenAt:   timestamppb.New(v.WrittenAt),
		}
		if v.WrittenByTenant != nil {
			id := v.WrittenByTenant.String()
			pv.WrittenByTenantId = &id
		}
		resp.Versions = append(resp.Versions, pv)
	}
	return resp, nil
}

func (s *PolicyServer) ReplayPolicy(ctx context.Context, req *pb.ReplayPolicyRequest) (*pb.ReplayPolicyResponse, error) {
	in := policyh.ReplayInput{ResourceName: req.GetResourceName(), CedarPolicy: req.GetCedarPolicy()}
	if t := req.GetStartTime(); t != nil {
		in.From = t.AsTime()
	}
	if t := req.GetEndTime(); t != nil {
		in.To = t.AsTime()
	}
	out, err := s.H.ReplayPolicy(ctx, in)
	if err != nil {
		return nil, err
	}
	c := out.Coverage
	resp := &pb.ReplayPolicyResponse{
		TruncatedChanges: safecast.Int32(out.Truncated),
		Coverage: &pb.ReplayCoverage{
			RecordedFrom:            convx.TsPtrProto(c.RecordedFrom),
			Calls:                   c.Calls,
			CallsNotRecorded:        c.CallsNotRecorded,
			HoursWithoutRecording:   safecast.Int32(c.HoursWithoutRecording),
			Groups:                  safecast.Int32(c.Groups),
			GroupsNotReplayed:       safecast.Int32(c.GroupsNotReplayed),
			InputsReplayed:          safecast.Int32(c.InputsReplayed),
			InputsUndetermined:      safecast.Int32(c.InputsUndetermined),
			GroupsWithoutCollection: safecast.Int32(c.GroupsWithoutCollection),
			InputsUnfaithful:        safecast.Int32(c.InputsUnfaithful),
			FiltersListings:         c.FiltersListings,
		},
	}
	for _, d := range out.Diagnostics {
		resp.Diagnostics = append(resp.Diagnostics, &pb.PolicyDiagnostic{Severity: d.Severity, Message: d.Message})
	}
	for i := range out.Changes {
		resp.Changes = append(resp.Changes, policyChangeProto(&out.Changes[i]))
	}
	return resp, nil
}

func policyChangeProto(c *replay.Change) *pb.PolicyChange {
	out := &pb.PolicyChange{
		Kind:             pb.PolicyChangeKind_POLICY_CHANGE_KIND_NEWLY_DENIED,
		TenantId:         c.TenantID.String(),
		PrincipalSubject: c.Principal,
		PrincipalKind:    c.PrincipalKind,
		Action:           c.Action,
		Collection:       c.Collection,
		Calls:            c.Calls,
		InputsReplayed:   safecast.Int32(c.Replayed),
		InputsChanged:    safecast.Int32(c.Changed),
		LastSeen:         convx.TsProto(c.LastSeen),
	}
	if c.Allowed {
		out.Kind = pb.PolicyChangeKind_POLICY_CHANGE_KIND_NEWLY_ALLOWED
	}
	for i := range c.DecidedBy {
		s := &c.DecidedBy[i]
		out.DecidedBy = append(out.DecidedBy, &pb.PolicyStatementRef{
			Source: policyh.SourceOf(c, s), Line: safecast.Int32(s.Line), CedarPolicy: s.Text, Error: s.Error, Stored: s.Stored,
		})
	}
	for i := range c.Examples {
		e := &c.Examples[i]
		ex := &pb.ReplayExample{
			Key:               e.Request.Resource.Key,
			ClientIp:          e.Request.Context.IP,
			PrincipalTenantId: e.Request.Principal.TenantID.String(),
			PrincipalRoles:    e.Request.Principal.Roles,
			LastSeen:          convx.TsProto(e.LastSeen),
		}
		if id := e.Request.Resource.ObjectID; id != uuid.Nil() {
			ex.ObjectId = id.String()
		}
		out.Examples = append(out.Examples, ex)
	}
	return out
}

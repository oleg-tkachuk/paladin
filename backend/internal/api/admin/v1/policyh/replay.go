package policyh

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// defaultReplayInterval is how far back a replay reads when not told.
const defaultReplayInterval = 7 * 24 * time.Hour

// Replayer runs a policy replay (*replay.Runner).
type Replayer interface {
	Run(ctx context.Context, req replay.Request) (*replay.Report, error)
}

// SetReplayer wires ReplayPolicy. Unset, there is no record to replay.
func (h *Handler) SetReplayer(r Replayer) { h.replayer = r }

// ReplayInput is what ReplayPolicy is asked. A zero To is now, a zero From
// defaultReplayInterval before To.
type ReplayInput struct {
	ResourceName string
	CedarPolicy  string
	From, To     time.Time
}

// ReplayOutput is a replay's report and the schema findings on the candidate.
type ReplayOutput struct {
	replay.Report
	Diagnostics []Diagnostic
}

// SourceOf is the resource name owning the layer s is in, as
// EffectivePolicyOutput names it, for a change on c's resources.
func SourceOf(c *replay.Change, s *replay.Statement) string {
	tenant := apiutil.TenantNamePrefix + c.TenantID.String()
	switch s.Layer {
	case cedar.LayerTenant:
		return tenant
	case cedar.LayerCollection:
		return tenant + collectionsSegment + c.Collection
	case cedar.LayerBucket:
		return s.BucketName
	}
	return BuiltinLayerSource
}

// ReplayPolicy reports what in's candidate would change for the calls made in
// its interval. It shows policy text and who called what, so the caller needs
// both InspectPolicy and ReadAuditLog, and to be a platform admin for anything
// that reaches past its own tenant.
func (h *Handler) ReplayPolicy(ctx context.Context, in ReplayInput) (*ReplayOutput, error) {
	ref, err := parseLayerName(in.ResourceName)
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, err)
	}
	req := replay.Request{
		TenantID: ref.TenantID, Collection: ref.Collection, Backend: ref.Backend, Bucket: ref.Bucket,
		Candidate: in.CedarPolicy, From: in.From, To: in.To,
	}
	switch ref.Layer {
	case LayerTenant:
		req.Layer = cedar.LayerTenant
	case LayerCollection:
		req.Layer = cedar.LayerCollection
	case LayerBucket:
		req.Layer = cedar.LayerBucket
	default:
		return nil, connect.Errorf(connect.CodeInvalidArgument, "%q: no request is decided by a storage backend's policy, so there is nothing to replay", in.ResourceName)
	}
	if err := h.authorizeReplay(ctx, ref); err != nil {
		return nil, err
	}
	if req.To.IsZero() {
		req.To = time.Now()
	}
	if req.From.IsZero() {
		req.From = req.To.Add(-defaultReplayInterval)
	}
	if !req.From.Before(req.To) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "start_time must be before end_time")
	}
	checked, err := h.check(in.CedarPolicy)
	if err != nil {
		return nil, err
	}
	if !checked.OK {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "cedar_policy: %s", checked.Diagnostics[0].Message)
	}
	if h.replayer == nil {
		return nil, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, "authorization decisions are not recorded: features.authz_decision_log is off"), commonv1.ErrorReason_ERROR_REASON_FEATURE_DISABLED)
	}
	report, err := h.replayer.Run(ctx, req)
	if err != nil {
		return nil, h.replayError(in.ResourceName, err)
	}
	return &ReplayOutput{Report: *report, Diagnostics: checked.Diagnostics}, nil
}

func (h *Handler) authorizeReplay(ctx context.Context, ref LayerRef) error {
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	if ref.TenantID != p.TenantID && !p.HasRole(apiutil.RolePlatformAdmin) {
		return connect.Errorf(connect.CodePermissionDenied, "role %q required to replay a policy that reaches past your tenant", apiutil.RolePlatformAdmin)
	}
	if err := h.authorizeLayer(ctx, ref); err != nil {
		return err
	}
	tenant := ref.TenantID
	if tenant == uuid.Nil() {
		tenant = p.TenantID
	}
	_, err = apiutil.Authorize(ctx, h.engine, cedar.ActionReadAuditLog, &cedar.Resource{TenantID: tenant})
	return err
}

func (h *Handler) replayError(resource string, err error) error {
	switch {
	case errors.Is(err, replay.ErrNoLayer):
		return connect.Errorf(connect.CodeNotFound, "%q does not exist", resource).WithCause(err)
	case errors.Is(err, replay.ErrBusy):
		return rpcerr.WithReason(connect.NewError(connect.CodeResourceExhausted, err.Error()+"; try again shortly"), commonv1.ErrorReason_ERROR_REASON_RATE_LIMITED).WithCause(err)
	case errors.Is(err, replay.ErrTooLong):
		return connect.NewError(connect.CodeDeadlineExceeded, err.Error()+"; choose a shorter interval").WithCause(err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	h.log.Error("policy replay failed", zap.String("resource", resource), zap.Error(err))
	return rpcerr.New(connect.CodeInternal, fmt.Errorf("policy replay: %w", err))
}

// Package capabilityh implements the admin CapabilityService — Issue /
// Delegate / Revoke / List for capability tokens. Wraps internal/capability
// (the in-process types + Issuer + Store) into a Connect handler suitable
// for mux registration.
//
// Authorisation:
//
//   - Issue / Revoke / List / GetCapabilityUsage are gated by Cedar (IssueCapability,
//     RevokeCapability, ReadCapability). The built-in policy grants them to
//     platform.admin and platform.capability-issuer.
//   - Delegate narrows the capability the caller presents, whose own
//     caveats include OpShare and whose ID matches the requested
//     parent_id — the MCP `share`-tool path, agents minting
//     sub-capabilities for downstream callers without going through an
//     admin. Only a presented, verified capability can be delegated from,
//     and Cedar is asked DelegateCapability with that capability as the
//     principal, so a tenant policy can forbid delegation.
package capabilityh

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"go.uber.org/zap"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/limes/meter"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// TokenVerifier verifies a capability token, as limes.Verifier does. The
// handler verifies what it has just minted to seal it as a Biscuit:
// Issuer.Biscuit takes only a capability a verifier accepted.
type TokenVerifier interface {
	Verify(ctx context.Context, req limes.VerifyRequest) (limes.VerifiedCapability, error)
}

// Handler wires the dependencies the four RPCs need.
type Handler struct {
	issuer   *limes.Issuer
	verifier TokenVerifier
	store    limes.Store
	usage    meter.UsageStore
	policy   cedar.Authorizer
	// revoker carries out Revoke: the store, or a limes.Revoker that logs
	// each revocation and clears this process's cache of it (WithRevoker).
	revoker CapabilityRevoker

	// copier and copies serve RevokeBiscuit; see WithBiscuitCopies.
	copier BiscuitCopier
	copies BiscuitRevoker
	// copyUsage serves GetBiscuitUsage; see WithCopyUsage.
	copyUsage meter.CopyUsageReader
	// records serves List and Get; see WithRecords.
	records limes.RecordReporter
	// holds releases a revoked capability's holds; see WithHoldRelease.
	holds HoldReleaser
	// runs revokes an agent run's capabilities; see WithRunRevocation.
	runs RunRevoker
	// log records how each operation ended; see WithLogger.
	log *zap.Logger
	// leases serves Lease, GetLease and SettleLease; see WithLeases.
	leases meter.Leaser
	// lineage names a capability's ancestors for a presented capability's
	// lease call; see WithLineage.
	lineage limes.RevocationLineageLookup

	// currency is the platform's (capability.currency): what a root
	// capability's budget is in when it names none. See WithCurrency.
	currency string
}

// HoldReleaser releases at once the holds of a revoked capability, which
// would otherwise count against its tenant's budget until they expire;
// auth.BulkRevocation implements it.
type HoldReleaser interface {
	ReleaseRevoked(ctx context.Context, tenant, capability uuid.UUID) (int64, error)
}

// WithHoldRelease has Revoke release the revoked capability's holds.
// Without it, as with metering off, they lapse at their expiry.
func (h *Handler) WithHoldRelease(holds HoldReleaser) *Handler {
	h.holds = holds
	return h
}

// WithCurrency sets the platform's currency, capability.currency. Without it
// a budget that names none is in platformUnit, as limes reads one.
func (h *Handler) WithCurrency(unit string) *Handler {
	h.currency = unit
	return h
}

// NewHandler builds the Handler. issuer / verifier / store / policy are
// required; passing nil panics — wiring bugs should fail loud at boot. usage
// may be nil when the operator hasn't wired the runtime-counter store —
// GetCapabilityUsage then returns CodeUnavailable so the misconfig is visible.
func NewHandler(
	issuer *limes.Issuer,
	verifier TokenVerifier,
	store limes.Store,
	usage meter.UsageStore,
	policy cedar.Authorizer,
) *Handler {
	if issuer == nil || verifier == nil || store == nil || policy == nil {
		panic("capabilityh: issuer / verifier / store / policy are required")
	}
	return &Handler{issuer: issuer, verifier: verifier, store: store, revoker: store, usage: usage, policy: policy, currency: apiutil.NoUnit, log: zap.NewNop()}
}

// WithLogger sets where the handler records each capability issued and each
// operation refused or failed. No line carries a token.
func (h *Handler) WithLogger(l *zap.Logger) *Handler {
	h.log = l
	return h
}

// answer maps a capability error for the caller, as auth.AnswerCapabilityError
// does, and logs it by what it is: a refusal the caller can act on at warn,
// a failure of the store or the signer at error.
func (h *Handler) answer(op string, err error, except auth.Exceptions) error {
	mapped := auth.AnswerCapabilityError(err, except)
	if mapped == nil {
		return nil
	}
	code := connect.CodeOf(mapped)
	switch code {
	case connect.CodeInternal, connect.CodeUnavailable, connect.CodeUnknown, connect.CodeDataLoss:
		h.log.Error("capability operation failed", zap.String("op", op), zap.String("code", code.String()), zap.Error(err))
	default:
		h.log.Warn("capability operation refused", zap.String("op", op), zap.String("code", code.String()), zap.Error(err))
	}
	return mapped
}

// CapabilityRevoker revokes one capability. limes.Store and limes.Revoker
// implement it.
type CapabilityRevoker interface {
	Revoke(ctx context.Context, req limes.RevokeRequest) (limes.RevokeResult, error)
}

// WithRevoker has Revoke carried out by r — a limes.Revoker, which logs and
// reports each revocation and clears this process's revocation cache of it at
// once, rather than when the revocation watcher next hears of it.
func (h *Handler) WithRevoker(r CapabilityRevoker) *Handler {
	h.revoker = r
	return h
}

// authorize gates an RPC against Cedar, with the caller's own tenant as the
// resource. platform.admin and platform.capability-issuer are admitted by the
// built-in policy (cedar.builtinPolicy); a tenant policy may grant the actions
// to its own members. Reaching another tenant is the handler's call
// (spansTenants), never Cedar's.
func (h *Handler) authorize(ctx context.Context, action cedar.Action) (*auth.Principal, error) {
	return apiutil.AuthorizeOwnTenant(ctx, h.policy, action)
}

// DirectClientID is the OAuth client a capability is granted to (RFC 9068
// client_id) when its issuer acts for none — a console session, an API token
// — and so asks Paladin itself.
const DirectClientID = "paladin"

// clientID is the OAuth client a capability the caller issues is granted to:
// the one the caller acts for, or Paladin. It describes the grant; limes
// restricts nothing by it.
func clientID(caller *auth.Principal) string {
	if caller.ActsForOAuthClient() {
		return caller.OAuthClientID
	}
	return DirectClientID
}

// spansTenants reports whether the caller may manage capabilities of tenants
// other than its own: platform.admin, or platform.capability-issuer — the
// narrow grant for a consumer that mints a capability per tenant it serves.
func spansTenants(caller *auth.Principal) bool {
	return caller.HasRole(apiutil.RolePlatformAdmin) || caller.HasRole(apiutil.RoleCapabilityIssuer)
}

// actOnCapabilitysTenant scopes ctx to the tenant that owns capability id, for
// a caller that spans tenants. Revoke and GetCapabilityUsage name a capability by id
// alone, and its rows are RLS-isolated by its own tenant, so on the caller's
// connection a platform admin saw nothing and every call answered NotFound.
//
// The owner is read under the cross-tenant flag, which widens that one read
// and lets nothing write. A caller confined to its own tenant gets ctx back
// unchanged: RLS keeps scoping it, and another tenant's id stays NotFound
// rather than becoming an oracle. An id nobody owns is left to the store call,
// which answers NotFound the same way.
func (h *Handler) actOnCapabilitysTenant(ctx context.Context, caller *auth.Principal, id uuid.UUID) (context.Context, error) {
	if !spansTenants(caller) {
		return ctx, nil
	}
	rec, err := h.store.GetRecord(auth.WithCrossTenantRead(ctx), id)
	switch {
	case errors.Is(err, limes.ErrNotFound):
		return ctx, nil
	case err != nil:
		return nil, h.answer("resolve tenant", err, nil)
	}
	// spansTenants is the gate that admits the caller to the owner's tenant.
	apiutil.AdmitTenant(ctx, rec.Capability.Subject.TenantID)
	return auth.WithActingTenant(ctx, rec.Capability.Subject.TenantID), nil
}

// IssueCapability mints a top-level capability. Gated by IssueCapability; issuing for
// another tenant additionally requires a role that spans tenants.
func (h *Handler) IssueCapability(ctx context.Context, req *adminv1.IssueCapabilityRequest) (*adminv1.IssueCapabilityResponse, error) {
	caller, err := h.authorize(ctx, cedar.ActionIssueCapability)
	if err != nil {
		return nil, err
	}

	terms, err := issuanceTerms(req, caller, h.currency)
	if err != nil {
		return nil, err
	}
	subj := terms.subject

	// issuanceTerms admitted the subject's tenant: the caller's own, or one a
	// caller spanning tenants named.
	apiutil.AdmitTenant(ctx, subj.TenantID)
	ctx = auth.WithActingTenant(ctx, subj.TenantID)
	res, err := h.issuer.Issue(ctx, limes.IssueRequest{
		Subject: subj,
		// Who ASKED for this capability, as opposed to who it authorises.
		// Taken from the authorized caller so it cannot be spoofed by the
		// request body.
		IssuedBy: limes.Principal{
			TenantID: caller.TenantID,
			Subject:  caller.Subject,
			Type:     limes.PrincipalTypeUser,
		},
		Audience:        req.GetAudience(),
		Caveats:         terms.caveats,
		TTL:             terms.ttl,
		NotBefore:       terms.notBefore,
		ConfirmationJKT: req.GetConfirmationJkt(),
		ClientID:        clientID(caller),
	})
	if err != nil {
		// By kind: a malformed request, a tenant that is not (or no longer)
		// there, or the store or signer failing — which is not the caller's
		// fault and must not read as a request to stop retrying.
		return nil, h.answer("issue", err, issuanceExceptions)
	}

	apiutil.StashResource(ctx, capabilityResourceName(res.Capability.Subject.TenantID, res.Capability.ID))
	return h.issued(ctx, res)
}

// DelegateCapability narrows the capability the caller presents. Only a presented
// capability can be delegated from: Issuer.Delegate takes the parent as the
// verifier accepted it, never as a record reads, so the token that grants
// what is narrowed is the one checked — signature, expiry, revocation and
// the attenuation of a Biscuit copy. The caller presents it via the
// X-Paladin-Capability header, alone or beside a JWT. Its caveats MUST
// include `OpShare`, AND `parent_id` MUST equal its own ID, so an agent
// cannot delegate off some other principal's capability. Cedar then decides
// DelegateCapability (authorizeDelegation).
//
// Caveat narrowing is enforced downstream by Issuer.Delegate
// (ErrDelegationTooWide); this handler only gates *who* may delegate.
func (h *Handler) DelegateCapability(ctx context.Context, req *adminv1.DelegateCapabilityRequest) (*adminv1.IssueCapabilityResponse, error) {
	verified, err := presentedParent(ctx, req.GetParentId())
	if err != nil {
		return nil, err
	}
	parent := verified.Capability()
	if err := h.authorizeDelegation(ctx, &parent); err != nil {
		return nil, err
	}
	terms, err := delegationTerms(req, parent, h.currency)
	if err != nil {
		return nil, err
	}
	nbf := terms.notBefore

	if req.GetRequireBiscuit() {
		// The child as limes will mint it: bound to the parent's key unless
		// it names its own.
		jkt := req.GetConfirmationJkt()
		if jkt == "" {
			jkt = parent.ConfirmationJKT
		}
		if err := requireBiscuit(jkt, nbf); err != nil {
			return nil, err
		}
	}

	// The child is recorded in the parent's tenant, where the parent's own
	// record is: the request's principal may be bound to another (an admin's
	// to the platform tenant), and the store is scoped by the tenant the
	// request acts on. The presented capability is the grant for acting there.
	ctx = auth.WithActingTenant(ctx, parent.Subject.TenantID)
	res, err := h.issuer.Delegate(ctx, limes.DelegateRequest{
		Parent:          verified,
		Subject:         terms.subject,
		Audience:        terms.audience,
		Caveats:         terms.caveats,
		InheritCaveats:  terms.inherit,
		TTL:             terms.ttl,
		NotBefore:       nbf,
		ConfirmationJKT: req.GetConfirmationJkt(),
	})
	if err != nil {
		return nil, h.answer("delegate", err, delegationExceptions)
	}
	apiutil.StashResource(ctx, capabilityResourceName(res.Capability.Subject.TenantID, res.Capability.ID))
	return h.issued(ctx, res)
}

// RevokeCapability adds the capability ID to the revocation list. Idempotent for a
// capability the caller can see; NotFound for one it cannot.
func (h *Handler) RevokeCapability(ctx context.Context, req *adminv1.RevokeCapabilityRequest) (*adminv1.RevokeCapabilityResponse, error) {
	caller, err := h.authorize(ctx, cedar.ActionRevokeCapability)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("id: %w", err))
	}
	ctx, err = h.actOnCapabilitysTenant(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	res, err := h.revoker.Revoke(ctx, limes.RevokeRequest{
		CapabilityID:    id,
		Note:            req.GetReason(),
		Actor:           caller.Subject,
		CascadeChildren: req.GetCascadeChildren(),
	})
	if err != nil {
		// The store scopes the revoke to capabilities the caller can see, so
		// a not-found here covers both "no such id" and "belongs to another
		// tenant". Both answer NotFound: telling the caller which one it was
		// would turn this endpoint into an id oracle.
		return nil, h.answer("revoke", err, recordExceptions)
	}
	if err := h.releaseHolds(ctx, id); err != nil {
		return nil, err
	}
	stashCapabilityInScope(ctx, id)
	return &adminv1.RevokeCapabilityResponse{
		AlreadyRevoked: res.AlreadyRevoked,
		Revocation:     revocationToProto(res.Revocation),
		Before:         dispositionToProto(res.PriorDisposition),
	}, nil
}

// releaseHolds releases the holds of the capability Revoke revoked, in the
// tenant ctx acts on: the capability's. It runs on a repeat too, so a revoke
// retried after its release failed finishes the release.
func (h *Handler) releaseHolds(ctx context.Context, id uuid.UUID) error {
	if h.holds == nil {
		return nil
	}
	tenant, err := auth.EffectiveTenant(ctx)
	if err != nil {
		return rpcerr.New(connect.CodeInternal, fmt.Errorf("release the holds of capability %s: %w", id, err))
	}
	if _, err := h.holds.ReleaseRevoked(ctx, tenant, id); err != nil {
		return h.answer("release holds", fmt.Errorf("release the holds of capability %s: %w", id, err), nil)
	}
	return nil
}

// revocationToProto is a revocation entry as the API carries it.
func revocationToProto(r limes.Revocation) *adminv1.CapabilityRevocation {
	return &adminv1.CapabilityRevocation{
		RevokedAt: timestamppb.New(r.RevokedAt), Reason: r.Note, Actor: r.Actor, Cascade: r.Cascaded,
	}
}

// GetCapability returns one capability as it is on record. Gated as List and GetCapabilityUsage
// are, and scoped to the capability's tenant the way GetCapabilityUsage is.
func (h *Handler) GetCapability(ctx context.Context, req *adminv1.GetCapabilityRequest) (*adminv1.GetCapabilityResponse, error) {
	caller, err := h.authorize(ctx, cedar.ActionReadCapability)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("id: %w", err))
	}
	ctx, err = h.actOnCapabilitysTenant(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	if h.records == nil {
		return nil, connect.Errorf(connect.CodeUnavailable, "capability record listing not wired")
	}
	// The record with its disposition by the store's rules — revoked through
	// an ancestor too, though the record holds only its own entry.
	listed, err := h.records.GetRecordListing(ctx, id)
	if err != nil {
		return nil, h.answer("get", err, recordExceptions)
	}
	rec := listed.Record
	out := &adminv1.GetCapabilityResponse{
		Capability: recordToProto(&rec),
		IssuedBy:   principalToProto(rec.IssuedBy),
	}
	out.Capability.Disposition = dispositionToProto(listed.Disposition)
	if r := rec.Revocation; r != nil {
		out.Revocation = revocationToProto(*r)
	}
	if by := listed.StoppedBy; by != nil {
		out.StoppedBy = &adminv1.CapabilityStoppedBy{
			CapabilityId: by.CapabilityID.String(),
			Revocation:   revocationToProto(by.Revocation),
		}
	}
	return out, nil
}

// GetCapabilityUsage returns the runtime counters (request_count, spent_usd)
// for a capability. NOT_FOUND when the cap has never been used —
// distinct from "exists but unused" (the caller's List having
// returned the cap proves it exists; an absent usage row just
// means no Charge / no BumpRequest has fired yet).
//
// Authorization: same Cedar action as List (read-side admin), so
// the operator who can List a tenant's caps can also see their
// usage.
func (h *Handler) GetCapabilityUsage(ctx context.Context, req *adminv1.GetCapabilityUsageRequest) (*adminv1.GetCapabilityUsageResponse, error) {
	caller, err := h.authorize(ctx, cedar.ActionReadCapability)
	if err != nil {
		return nil, err
	}
	if h.usage == nil {
		return nil, connect.Errorf(connect.CodeUnavailable, "capability runtime counter store not wired")
	}
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("id: %w", err))
	}
	ctx, err = h.actOnCapabilitysTenant(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	u, err := h.usage.GetUsage(ctx, id)
	if err != nil {
		return nil, h.answer("get usage", err, recordExceptions)
	}
	return usageToProto(u), nil
}

func usageToProto(u meter.Usage) *adminv1.GetCapabilityUsageResponse {
	return &adminv1.GetCapabilityUsageResponse{
		CapabilityId: u.CapabilityID.String(),
		RequestCount: u.RequestCount,
		Spent:        apiutil.MoneyOf(u.UnitCode, u.SpentAmount),
		// updated_at not surfaced today — the UsageStore.Get value
		// doesn't carry it consistently across the postgres /
		// metering decorators. Add when telemetry needs it.
	}
}

// ─── proto ↔ domain converters ──────────────────────────────────────────────

func protoToPrincipal(p *adminv1.CapabilityPrincipal) (limes.Principal, error) {
	if p == nil {
		return limes.Principal{}, errors.New("principal required")
	}
	tenantID, err := uuid.Parse(p.GetTenantId())
	if err != nil {
		return limes.Principal{}, fmt.Errorf("subject.tenant_id: %w", err)
	}
	out := limes.Principal{
		Type:     protoToPrincipalKind(p.GetKind()),
		TenantID: tenantID,
		Subject:  p.GetSubject(),
	}
	if p.GetKind() == adminv1.PrincipalKind_PRINCIPAL_KIND_AGENT {
		out.Agent = &limes.AgentPrincipal{
			AgentType:    p.GetAgentType(),
			AgentVersion: p.GetAgentVersion(),
			Model:        p.GetModel(),
			MCPClient:    p.GetMcpClient(),
		}
		if rid := p.GetRunId(); rid != "" {
			parsed, err := uuid.Parse(rid)
			if err != nil {
				return limes.Principal{}, fmt.Errorf("subject.run_id: %w", err)
			}
			out.Agent.RunID = parsed
		}
		if pid := p.GetParentRunId(); pid != "" {
			parsed, err := uuid.Parse(pid)
			if err != nil {
				return limes.Principal{}, fmt.Errorf("subject.parent_run_id: %w", err)
			}
			out.Agent.ParentRunID = parsed
		}
	}
	return out, nil
}

func protoToPrincipalKind(k adminv1.PrincipalKind) limes.PrincipalType {
	switch k {
	case adminv1.PrincipalKind_PRINCIPAL_KIND_USER:
		return limes.PrincipalTypeUser
	case adminv1.PrincipalKind_PRINCIPAL_KIND_AGENT:
		return limes.PrincipalTypeAgent
	case adminv1.PrincipalKind_PRINCIPAL_KIND_SERVICE:
		return limes.PrincipalTypeService
	default:
		return ""
	}
}

// capabilitiesSegment names a tenant's capabilities in a resource name.
const capabilitiesSegment = "/capabilities/"

// capabilityResourceName is the name the audit log files a capability under,
// `tenants/{tenant}/capabilities/{id}`: the API addresses a capability by id
// alone, which names no tenant, and the tenant is what puts the row in that
// tenant's trail.
func capabilityResourceName(tenantID, id uuid.UUID) string {
	return apiutil.TenantNamePrefix + tenantID.String() + capabilitiesSegment + id.String()
}

// stashCapabilityInScope names, for the audit log, a capability the request
// acted on by id. Its tenant is the one actOnCapabilitysTenant switched to,
// or the caller's own — the only one a caller confined to it can act in.
func stashCapabilityInScope(ctx context.Context, id uuid.UUID) {
	if tenantID, err := auth.EffectiveTenant(ctx); err == nil {
		apiutil.StashResource(ctx, capabilityResourceName(tenantID, id))
	}
}

// issued answers Issue and Delegate: the capability, its JWT, and the same
// capability as a Biscuit its holder can narrow offline — or why not.
func (h *Handler) issued(ctx context.Context, res limes.IssueResult) (*adminv1.IssueCapabilityResponse, error) {
	fields := []zap.Field{
		zap.String("capability_id", res.Capability.ID.String()),
		zap.String("tenant_id", res.Capability.Subject.TenantID.String()),
	}
	bisc, status, err := h.seal(ctx, res)
	if err != nil {
		h.log.Error("capability issued but not sealed", append(fields, zap.Error(err))...)
		return nil, connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
	}
	h.log.Info("capability issued", fields...)
	return &adminv1.IssueCapabilityResponse{
		Capability:    capabilityToProto(&res.Capability),
		Token:         res.Token,
		Biscuit:       bisc,
		BiscuitStatus: status,
	}, nil
}

// biscuitStatusOf is whether a capability bound to the key jkt names and
// valid from nbf can be sealed as a Biscuit at now, and why not. A key-bound
// one verifies only with a proof of its holder's key, which the server does
// not have, and one valid only from a later not-before verifies only then:
// their holders present the JWT. Share is not needed: a copy narrowed from
// the Biscuit allows no more than the JWT, which its bearer could hand on as
// it is, and a copy with limits of its own is counted against the
// capability's copy quota.
func biscuitStatusOf(jkt string, nbf, now time.Time) adminv1.BiscuitStatus {
	switch {
	case jkt != "":
		return adminv1.BiscuitStatus_BISCUIT_STATUS_KEY_BOUND
	case nbf.After(now):
		return adminv1.BiscuitStatus_BISCUIT_STATUS_NOT_YET_VALID
	default:
		return adminv1.BiscuitStatus_BISCUIT_STATUS_ISSUED
	}
}

// biscuitRefusals says, for require_biscuit, why each status leaves a
// capability without its Biscuit.
var biscuitRefusals = map[adminv1.BiscuitStatus]string{
	adminv1.BiscuitStatus_BISCUIT_STATUS_KEY_BOUND:     "it is bound to a key, and only its holder can prove it; present the token",
	adminv1.BiscuitStatus_BISCUIT_STATUS_NOT_YET_VALID: "it is valid only from a later not_before",
}

// requireBiscuit refuses, before anything is issued, a capability that could
// not be sealed as a Biscuit, as FailedPrecondition naming why.
func requireBiscuit(jkt string, nbf time.Time) error {
	status := biscuitStatusOf(jkt, nbf, time.Now())
	if status == adminv1.BiscuitStatus_BISCUIT_STATUS_ISSUED {
		return nil
	}
	return rpcerr.WithReason(connect.Errorf(connect.CodeFailedPrecondition,
		"require_biscuit: the capability cannot be sealed as a Biscuit (%s): %s", status, biscuitRefusals[status]), commonv1.ErrorReason_ERROR_REASON_BISCUIT_UNAVAILABLE)
}

// seal is the capability just minted as a Biscuit its holder can narrow
// offline, with its status, or no Biscuit and the status that says why.
// Issuer.Biscuit seals only a capability a verifier accepted, so the token is
// verified first, for an audience it names.
func (h *Handler) seal(ctx context.Context, res limes.IssueResult) (string, adminv1.BiscuitStatus, error) {
	c := res.Capability
	status := biscuitStatusOf(c.ConfirmationJKT, c.NotBefore, time.Now())
	if status != adminv1.BiscuitStatus_BISCUIT_STATUS_ISSUED {
		return "", status, nil
	}
	verified, err := h.verifier.Verify(ctx, limes.VerifyRequest{Token: res.Token, Audience: c.Audience[0]})
	if errors.Is(err, limes.ErrNotYetValid) {
		// A not-before the clock reached between the check and the verify.
		return "", adminv1.BiscuitStatus_BISCUIT_STATUS_NOT_YET_VALID, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("capabilityh: verify the minted capability: %w", err)
	}
	b, err := h.issuer.Biscuit(ctx, limes.BiscuitRequest{Capability: verified})
	if err != nil {
		return "", 0, err
	}
	return b.Token, status, nil
}

// protoToCaveats reads c. A ceiling c leaves unset is parent's, in parent's
// unit; with no parent the caller has refused that already (requireCeilings).
// A budget that names no currency is in parent's unit — a delegate counts in
// what it draws from — or, at the root, in currency, the platform's.
func protoToCaveats(c *adminv1.CapabilityCaveats, parent *limes.Caveats, currency string) (limes.Caveats, error) {
	if c == nil {
		return limes.Caveats{}, nil
	}
	if err := apiutil.RefuseRemovedFields(c); err != nil {
		return limes.Caveats{}, err
	}
	var inherited limes.Caveats
	if parent != nil {
		inherited = *parent
	}
	requests, ok := requestCeilingOf(c)
	if !ok {
		requests = inherited.Requests
	}
	budget, err := budgetFor(c, parent, currency)
	if err != nil {
		return limes.Caveats{}, err
	}
	copies := copiesFor(c, parent)
	out := limes.Caveats{
		ResourcePrefixes:       c.GetResourcePrefixes(),
		ResourceURIs:           c.GetResourceUris(),
		Requests:               requests,
		Budget:                 budget,
		Copies:                 copies,
		AllowTaintedRead:       c.GetAllowTaintedRead(),
		IdempotencyKeyRequired: c.GetIdempotencyKeyRequired(),
		SourceIPCIDR:           c.GetSourceIpCidr(),
	}
	for _, op := range c.GetOps() {
		out.Ops = append(out.Ops, limes.Op(op))
	}
	return out, nil
}

// issuance is what an Issue request asks for, checked against its caller.
type issuance struct {
	subject   limes.Principal
	caveats   limes.Caveats
	notBefore time.Time
	ttl       time.Duration
}

// issuanceTerms reads and checks an Issue request: a subject in the caller's
// tenant unless the caller spans tenants, the ceilings every issue must set,
// the caveats, and a Biscuit only when one can be sealed.
func issuanceTerms(req *adminv1.IssueCapabilityRequest, caller *auth.Principal, currency string) (issuance, error) {
	subj, err := protoToPrincipal(req.GetSubject())
	if err != nil {
		return issuance{}, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	if subj.TenantID != caller.TenantID && !spansTenants(caller) {
		return issuance{}, connect.NewError(connect.CodePermissionDenied, "issuing a capability for another tenant requires platform.admin or platform.capability-issuer")
	}
	if err := requireCeilings(req.GetCaveats()); err != nil {
		return issuance{}, err
	}
	caveats, err := protoToCaveats(req.GetCaveats(), nil, currency)
	if err != nil {
		return issuance{}, err
	}
	ttl, err := ttlOf(req.GetTtlSeconds())
	if err != nil {
		return issuance{}, err
	}
	var nbf time.Time
	if t := req.GetNotBefore(); t.IsValid() {
		nbf = t.AsTime()
	}
	if req.GetRequireBiscuit() {
		if err := requireBiscuit(req.GetConfirmationJkt(), nbf); err != nil {
			return issuance{}, err
		}
	}
	return issuance{subject: subj, caveats: caveats, notBefore: nbf, ttl: ttl}, nil
}

// Refusals of a Delegate call by the capability it presents.
const (
	errDelegateNotPresented = "delegation narrows a presented capability; send it in the " + auth.HeaderCapability + " header"
	errDelegateNotOwnParent = "parent_id must be the id of the presented capability"
	errDelegateByCopy       = "the presented capability is a Biscuit copy, which cannot delegate; attenuate it instead"
)

// PresentedRefusals is every message a lease or Delegate call is refused
// with for the capability it presents, outside limes's own answers.
func PresentedRefusals() []string {
	return []string{
		errLeaseByCopy, errLeaseWithoutShare, errLeaseNotBelow, errLeaseNoLineage,
		errDelegateNotPresented, errDelegateNotOwnParent, errDelegateByCopy,
	}
}

// presentedParent is the capability a Delegate narrows: the one the caller
// presents, which the request must name. Whether it may share is
// authorizeDelegation's to decide.
func presentedParent(ctx context.Context, parentIDStr string) (limes.VerifiedCapability, error) {
	parentID, err := uuid.Parse(parentIDStr)
	if err != nil {
		return limes.VerifiedCapability{}, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("parent_id: %w", err))
	}
	verified, ok := auth.VerifiedCapabilityFromContext(ctx)
	if !ok {
		return limes.VerifiedCapability{}, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, errDelegateNotPresented), commonv1.ErrorReason_ERROR_REASON_CAPABILITY_NO_CREDENTIALS)
	}
	if verified.Capability().ID != parentID {
		return limes.VerifiedCapability{}, connect.NewError(connect.CodePermissionDenied, errDelegateNotOwnParent)
	}
	// A Biscuit copy's attenuation, and any limits of its own, are not in a
	// token the issuer can extend: a child would shed them. Its holder
	// narrows offline instead. Issuer.Delegate refuses it too, as
	// ErrDelegationTooWide; asking first answers with a precondition the
	// caller can act on, not a permission denial.
	if verified.FromBiscuit() {
		return limes.VerifiedCapability{}, rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, errDelegateByCopy), commonv1.ErrorReason_ERROR_REASON_BISCUIT_COPY_NOT_ALLOWED)
	}
	return verified, nil
}

// The lines authorizeDelegation logs a refused or unchecked delegation with.
const (
	msgDelegationWithoutShare = "delegation refused: the capability does not allow share"
	msgDelegationDenied       = "delegation refused by policy"
	msgDelegationUnchecked    = "delegation could not be authorized"
)

// authorizeDelegation decides whether the presented capability parent may
// delegate. Its caveats must allow share (auth.AssertCapabilityShare, which
// sets context.capability_op), and Cedar must allow DelegateCapability with
// the capability as the principal and its own tenant as the resource: the
// built-in policy permits that in its own tenant, and a tenant policy may
// forbid it. The principal is the capability, not whoever else the request
// authenticates as, because the capability is the authority a delegation
// exercises.
func (h *Handler) authorizeDelegation(ctx context.Context, parent *limes.Capability) error {
	fields := []zap.Field{
		zap.String("capability_id", parent.ID.String()),
		zap.String("tenant_id", parent.Subject.TenantID.String()),
	}
	if err := auth.AssertCapabilityShare(ctx); err != nil {
		h.log.Warn(msgDelegationWithoutShare, append(fields, zap.Error(err))...)
		return err
	}
	principal := apiutil.CedarPrincipal(auth.CapabilityPrincipal(parent, auth.AudienceAdmin))
	resource := &cedar.Resource{TenantID: parent.Subject.TenantID}
	err := apiutil.Decide(ctx, h.policy, principal, cedar.ActionDelegateCapability, resource, cedar.RequestContext{})
	switch code := connect.CodeOf(err); {
	case err == nil:
		return nil
	case code == connect.CodePermissionDenied:
		h.log.Warn(msgDelegationDenied, append(fields, zap.Error(err))...)
	default:
		h.log.Error(msgDelegationUnchecked, append(fields, zap.String("code", code.String()), zap.Error(err))...)
	}
	return err
}

// delegation is what a Delegate request asks of the child, settled against
// its parent.
type delegation struct {
	caveats   limes.Caveats
	inherit   bool
	audience  []string
	notBefore time.Time
	subject   limes.Principal
	ttl       time.Duration
}

// delegationTerms settles a Delegate request against its parent. No caveats
// means "the parent's, unchanged" — asked for explicitly, so caveats which
// ARE sent are never silently replaced; a ceiling left unset keeps the
// parent's, in the parent's unit. The audience and the subject are the
// request's when it names them, else the parent's.
func delegationTerms(req *adminv1.DelegateCapabilityRequest, parent limes.Capability, currency string) (delegation, error) {
	d := delegation{inherit: req.GetCaveats() == nil, audience: parent.Audience, subject: parent.Subject}
	ttl, err := ttlOf(req.GetTtlSeconds())
	if err != nil {
		return delegation{}, err
	}
	d.ttl = ttl
	if !d.inherit {
		caveats, err := protoToCaveats(req.GetCaveats(), &parent.Caveats, currency)
		if err != nil {
			return delegation{}, err
		}
		d.caveats = caveats
	}
	if a := req.GetAudience(); len(a) > 0 {
		d.audience = a
	}
	if t := req.GetNotBefore(); t.IsValid() {
		d.notBefore = t.AsTime()
	}
	if msg := req.GetSubject(); msg != nil {
		subject, err := protoToPrincipal(msg)
		if err != nil {
			return delegation{}, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
		}
		d.subject = subject
	}
	return d, nil
}

// ttlSecondsField names the request's lifetime in a refusal.
const ttlSecondsField = "ttl_seconds"

// ttlOf is the lifetime ttl_seconds asks for; 0 is the issuer's default.
func ttlOf(seconds int64) (time.Duration, error) {
	ttl, err := apiutil.TTLOf(ttlSecondsField, seconds)
	if err != nil {
		return 0, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return ttl, nil
}

// budgetFor is the budget a capability gets: the one the request sets, else
// its parent's. A budget with no unit takes the parent's unit when the parent
// has one, else the deployment's currency.
func budgetFor(c *adminv1.CapabilityCaveats, parent *limes.Caveats, currency string) (limes.BudgetCeiling, error) {
	budget, ok, err := budgetCeilingOf(c)
	if err != nil {
		return limes.BudgetCeiling{}, err
	}
	if !ok && parent != nil {
		budget = budgetCeiling{ceiling: parent.Budget, unit: parent.Budget.UnitCode}
	}
	if budget.unit == "" {
		budget.unit = currency
		if parent != nil && parent.Budget.UnitCode != "" {
			budget.unit = parent.Budget.UnitCode
		}
	}
	budget.ceiling.UnitCode = budget.unit
	return budget.ceiling, nil
}

// copiesFor is the Biscuit copy quota a capability gets: the one the request
// sets, else its parent's, else unlimited.
func copiesFor(c *adminv1.CapabilityCaveats, parent *limes.Caveats) limes.CopyQuota {
	if copies, ok := copyQuotaOf(c); ok {
		return copies
	}
	if parent != nil {
		return parent.Copies
	}
	return limes.CopyQuota{Unlimited: true}
}

func principalToProto(p limes.Principal) *adminv1.CapabilityPrincipal {
	out := &adminv1.CapabilityPrincipal{
		Kind:     principalKindToProto(p.Type),
		TenantId: p.TenantID.String(),
		Subject:  p.Subject,
	}
	if p.Agent != nil {
		out.AgentType = p.Agent.AgentType
		out.AgentVersion = p.Agent.AgentVersion
		out.Model = p.Agent.Model
		out.McpClient = p.Agent.MCPClient
		if p.Agent.RunID != uuid.Nil() {
			out.RunId = p.Agent.RunID.String()
		}
		if p.Agent.ParentRunID != uuid.Nil() {
			out.ParentRunId = p.Agent.ParentRunID.String()
		}
	}
	return out
}

func principalKindToProto(t limes.PrincipalType) adminv1.PrincipalKind {
	switch t {
	case limes.PrincipalTypeUser:
		return adminv1.PrincipalKind_PRINCIPAL_KIND_USER
	case limes.PrincipalTypeAgent:
		return adminv1.PrincipalKind_PRINCIPAL_KIND_AGENT
	case limes.PrincipalTypeService:
		return adminv1.PrincipalKind_PRINCIPAL_KIND_SERVICE
	default:
		return adminv1.PrincipalKind_PRINCIPAL_KIND_UNSPECIFIED
	}
}

func caveatsToProto(c limes.Caveats) *adminv1.CapabilityCaveats {
	out := &adminv1.CapabilityCaveats{
		ResourcePrefixes:       c.ResourcePrefixes,
		ResourceUris:           c.ResourceURIs,
		AllowTaintedRead:       c.AllowTaintedRead,
		IdempotencyKeyRequired: c.IdempotencyKeyRequired,
		SourceIpCidr:           c.SourceIPCIDR,
	}
	setRequestCeiling(out, c.Requests)
	setBudgetCeiling(out, c.Budget, c.Budget.UnitCode)
	setCopyQuota(out, c.Copies)
	for _, op := range c.Ops {
		out.Ops = append(out.Ops, string(op))
	}
	return out
}

// recordToProto is a record's capability, with what the record alone holds.
func recordToProto(rec *limes.Record) *adminv1.Capability {
	out := capabilityToProto(&rec.Capability)
	out.Session = rec.Session
	return out
}

func capabilityToProto(c *limes.Capability) *adminv1.Capability {
	out := &adminv1.Capability{
		Id:              c.ID.String(),
		Issuer:          c.Issuer,
		Subject:         principalToProto(c.Subject),
		Audience:        c.Audience,
		Caveats:         caveatsToProto(c.Caveats),
		IssuedAt:        timestamppb.New(c.IssuedAt),
		ExpiresAt:       timestamppb.New(c.ExpiresAt),
		ConfirmationJkt: c.ConfirmationJKT,
		ClientId:        c.ClientID,
	}
	if c.OnBehalfOf != nil {
		out.OnBehalfOf = principalToProto(*c.OnBehalfOf)
	}
	if !c.NotBefore.IsZero() {
		out.NotBefore = timestamppb.New(c.NotBefore)
	}
	if c.ParentID != uuid.Nil() {
		out.ParentId = c.ParentID.String()
	}
	return out
}

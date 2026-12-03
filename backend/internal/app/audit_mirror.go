package app

import (
	"context"
	"strings"
	"uuid"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// auditMirror adapts *worker.EventRecorder to middleware.AuditMirrorEmitter.
//
// Same shape as chargeEmitter — wiring layer bridges concerns the
// auth / middleware packages can't import directly without cycles.
//
// Cardinality warning lives at the wiring site (only constructed
// when cfg.Dispatcher.AuditMirrorEnabled is true): every audited
// admin-plane call with a tenant fires through here, failed ones
// included. Only a subscription whose filter matches paladin.audit.*
// receives them; an empty filter does not (eventtype.OptIn). Only the admin plane mirrors:
// the data plane's writes emit their own paladin.object.* events, and the
// IAM plane mirrors nothing.
type auditMirror struct {
	dispatcher eventDispatcher
	log        *zap.Logger
}

// NewAuditMirror wires the mirror onto d, or returns nil when d is nil.
// Exported so the integration suite drives the adapter the app wires.
func NewAuditMirror(d *worker.EventRecorder, l *zap.Logger) middleware.AuditMirrorEmitter {
	if d == nil {
		return nil
	}
	return &auditMirror{dispatcher: d, log: l}
}

// optionalAuditMirror returns a wired emitter when the toggle is on
// AND the dispatcher is non-nil, else nil: pass cfg + dispatcher, get
// either an emitter or nil. AuditWithMirror handles nil natively.
func optionalAuditMirror(enabled bool, d *worker.EventRecorder, l *zap.Logger) middleware.AuditMirrorEmitter {
	if !enabled {
		return nil
	}
	return NewAuditMirror(d, l)
}

// EmitAuditedTx fans out one paladin.audit.<action> event per AuditEntry
// row, enqueued on the audit row's own transaction `tx` so the event is
// atomic with the row (ADR-0003 — no dual-write window). An error rolls
// the audit row back with the fan-out; the interceptor keeps the RPC
// best-effort by swallowing that error at its boundary.
//
// The event type is derived from the entry's Action field by
// trimming the leading service path and lower-casing the method
// (`/paladin.admin.v1.TenantService/CreateTenant` →
// `paladin.audit.create_tenant`). Subscribers route on this; handlers
// that share an Action prefix become a subject family.
func (m *auditMirror) EmitAuditedTx(ctx context.Context, tx pgx.Tx, entry admindomain.AuditEntry) error {
	if entry.ActorTenantID == uuid.Nil() {
		// No tenant on the entry → no fan-out target. Most often a
		// pre-auth or platform-level call (Login, refresh, federated
		// IdP callback). Subscribers haven't asked for these in v1.
		// Nothing to enqueue; the audit row commits on its own.
		return nil
	}
	// severity is the one signal a per-type map can't derive for audit events:
	// significance depends on whether the audited call failed, not on the
	// action. Stamp it so the dispatcher's classifyEvent (payload override)
	// elevates failed operations. A denial/failure is notable but not data
	// loss → warning; a success → info.
	severity := "info"
	if entry.ErrorMessage != "" {
		severity = "warning"
	}
	err := m.dispatcher.RecordTx(ctx, tx, entry.ActorTenantID.String(), worker.Event{
		Type:         auditEventType(entry.Action),
		At:           entry.At,
		TenantID:     entry.ActorTenantID.String(),
		ResourceName: entry.ResourceName,
		ActorSubject: entry.ActorSubject,
		Payload: map[string]any{
			"audit_entry_id": entry.EntryID.String(),
			"action":         entry.Action,
			"audience":       entry.ActorAudience,
			"resource":       entry.ResourceName,
			"request_id":     entry.RequestID,
			"source_ip":      entry.SourceIP,
			"capability_id":  entry.CapabilityID.String(),
			"relayed_by":     entry.RelayedBy,
			"user_agent":     entry.UserAgent,
			"error_message":  entry.ErrorMessage,
			"severity":       severity,
		},
	})
	if err != nil {
		if m.log != nil {
			m.log.Warn("audit mirror event not recorded",
				zap.String("audit_entry_id", entry.EntryID.String()),
				zap.String("action", entry.Action),
				zap.String("tenant_id", entry.ActorTenantID.String()),
				zap.Error(err),
			)
		}
		return err
	}
	if m.log != nil {
		m.log.Debug("audit mirror event recorded",
			zap.String("action", entry.Action),
		)
	}
	return nil
}

// auditEventType derives an event class string from the audit
// entry's Action field. Inputs are connect-rpc procedure paths like:
//
//	"/paladin.admin.v1.TenantService/CreateTenant"
//
// We strip the leading "/paladin.<plane>.v1.<Service>/" prefix and
// snake_case the method, prepending `paladin.audit.`. Falls back to a
// hashed-but-still-meaningful representation when the input doesn't
// match the expected shape.
func auditEventType(action string) string {
	method := action
	if i := strings.LastIndexByte(action, '/'); i >= 0 {
		method = action[i+1:]
	}
	return eventtype.AuditPrefix + snakeCase(method)
}

// snakeCase lowers + inserts underscores at uppercase boundaries.
// "CreateTenant" → "create_tenant". Cheap, no regex.
func snakeCase(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, r := range s {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		if r >= 'A' && r <= 'Z' {
			r = r + 32
		}
		b.WriteRune(r)
	}
	return b.String()
}

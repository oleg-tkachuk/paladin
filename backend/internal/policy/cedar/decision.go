package cedar

import (
	"context"
	"crypto/sha256"

	cedar "github.com/cedar-policy/cedar-go"
	cedartypes "github.com/cedar-policy/cedar-go/types"
)

// DecisionRequest is everything a decision is made on besides the policies:
// what IsAuthorized was asked, with what the engine filled in itself.
type DecisionRequest struct {
	Principal Principal
	Action    Action
	Resource  Resource
	Context   RequestContext
	// CapabilityOp is the operation the request's capability caveats
	// admitted, "" without one (capop.Admitted).
	CapabilityOp string
}

// evaluate answers req under set. tenantSlug is the DB-authoritative slug of
// the resource's tenant (ADR-0016).
func (e *Engine) evaluate(set *cedar.PolicySet, tenantSlug string, req *DecisionRequest) (cedartypes.Decision, cedartypes.Diagnostic) {
	return cedar.Authorize(set, e.buildEntities(&req.Principal, &req.Resource, tenantSlug), cedartypes.Request{
		Principal: userUID(&req.Principal),
		Action:    actionUID(req.Action.String()),
		Resource:  e.resourceUID(&req.Resource, tenantSlug),
		Context:   buildContext(req.Context, req.CapabilityOp),
	})
}

// RecordedDecision is one decision as the engine made it.
type RecordedDecision struct {
	Request DecisionRequest
	Allowed bool
	// Errored: a policy failed to evaluate, which the engine answers with a
	// deny.
	Errored bool
	// PolicyHash is over every layer that decided, the built-in one included.
	PolicyHash [sha256.Size]byte
}

// DecisionRecorder is told of the decisions a tenant's policies can change.
// It is called on the request path: it must not block, and must copy what it
// keeps of the decision, whose slices and maps are the caller's.
type DecisionRecorder interface {
	RecordDecision(d *RecordedDecision)
}

// SetRecorder has r told of every decision from now on. Call it before the
// engine serves requests.
func (e *Engine) SetRecorder(r DecisionRecorder) { e.recorder = r }

type unrecordedKey struct{}

// WithoutRecording marks the checks made on ctx as ones no caller asked for
// by themselves — a listing's per-row checks, an enrichment, a simulation —
// so the decision recorder is not told of them.
func WithoutRecording(ctx context.Context) context.Context {
	return context.WithValue(ctx, unrecordedKey{}, true)
}

func unrecorded(ctx context.Context) bool {
	marked, _ := ctx.Value(unrecordedKey{}).(bool)
	return marked
}

// recordedPolicyHash extends the store's hash of the tenant-authored layers
// with the built-in one, which changes with the binary.
func recordedPolicyHash(layersHash []byte) [sha256.Size]byte {
	return sha256.Sum256(append([]byte(builtinPolicy+"\x00"), layersHash...))
}

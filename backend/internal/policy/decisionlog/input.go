package decisionlog

import (
	"encoding/json"
	"fmt"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// InputVersion is the shape EncodeInput writes. Raise it when the engine
// decides on something the shape did not hold before, so that a replay can
// tell an input that lacks it from one where it was empty.
const InputVersion = 1

// The stored shapes mirror the engine's own types field by field and are
// converted, not copied: a field added to one of those does not compile here
// until it has a name in the stored shape.
type (
	principalInput struct {
		Subject       string    `json:"subject"`
		TenantID      uuid.UUID `json:"tenant_id"`
		TenantSlug    string    `json:"tenant_slug,omitempty"`
		Kind          string    `json:"kind,omitempty"`
		Roles         []string  `json:"roles,omitempty"`
		Scopes        []string  `json:"scopes,omitempty"`
		OAuthClientID string    `json:"oauth_client_id,omitempty"`
		OAuthScopes   []string  `json:"oauth_scopes,omitempty"`
	}
	resourceInput struct {
		TenantID      uuid.UUID         `json:"tenant_id"`
		TenantSlug    string            `json:"tenant_slug,omitempty"`
		Collection    string            `json:"collection,omitempty"`
		Key           string            `json:"key,omitempty"`
		ObjectID      uuid.UUID         `json:"object_id"`
		State         string            `json:"state,omitempty"`
		SizeBytes     int64             `json:"size_bytes,omitempty"`
		ContentType   string            `json:"content_type,omitempty"`
		Tags          map[string]string `json:"tags,omitempty"`
		BackendID     string            `json:"backend_id,omitempty"`
		BucketName    string            `json:"bucket_name,omitempty"`
		OwnerTenantID uuid.UUID         `json:"owner_tenant_id"`
		TargetUserID  uuid.UUID         `json:"target_user_id"`
		TargetSubject string            `json:"target_subject,omitempty"`
	}
	contextInput struct {
		SizeBytes         int64     `json:"size_bytes,omitempty"`
		ContentType       string    `json:"content_type,omitempty"`
		Now               time.Time `json:"now"`
		IP                string    `json:"ip,omitempty"`
		OAuthClientID     string    `json:"oauth_client_id,omitempty"`
		OAuthScopes       []string  `json:"oauth_scopes,omitempty"`
		ShareTTLSeconds   int64     `json:"share_ttl_seconds,omitempty"`
		ShareMaxDownloads int64     `json:"share_max_downloads,omitempty"`
		ShareUnlimited    bool      `json:"share_unlimited,omitempty"`
	}
	input struct {
		Principal    principalInput `json:"principal"`
		Action       string         `json:"action"`
		Resource     resourceInput  `json:"resource"`
		Context      contextInput   `json:"context"`
		CapabilityOp string         `json:"capability_op,omitempty"`
	}
)

// EncodeInput is req as an input row stores it.
func EncodeInput(req *cedar.DecisionRequest) ([]byte, error) {
	return json.Marshal(input{
		Principal:    principalInput(req.Principal),
		Action:       req.Action.String(),
		Resource:     resourceInput(req.Resource),
		Context:      contextInput(req.Context),
		CapabilityOp: req.CapabilityOp,
	})
}

// DecodeInput reads what EncodeInput wrote.
func DecodeInput(b []byte) (cedar.DecisionRequest, error) {
	var in input
	if err := json.Unmarshal(b, &in); err != nil {
		return cedar.DecisionRequest{}, fmt.Errorf("decision input: %w", err)
	}
	action, ok := cedar.LookupAction(in.Action)
	if !ok {
		return cedar.DecisionRequest{}, fmt.Errorf("decision input: %w: %q", cedar.ErrUndeclaredAction, in.Action)
	}
	return cedar.DecisionRequest{
		Principal:    cedar.Principal(in.Principal),
		Action:       action,
		Resource:     cedar.Resource(in.Resource),
		Context:      cedar.RequestContext(in.Context),
		CapabilityOp: in.CapabilityOp,
	}, nil
}

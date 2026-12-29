package config

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"go.uber.org/zap"
)

// RuntimeSecretResolver reads the Secrets a running process names from data
// rather than from its config — a registered storage backend's credentials,
// an event sink's — and only from runtime_secrets.namespace when that is set
// (ADR-0047): the one namespace where the chart lets the admin plane and the
// dispatcher read Secrets, so a ref cannot reach the release's own, such as
// the session key.
type RuntimeSecretResolver struct {
	k8s       *K8sSecretResolver
	namespace string
}

// NewRuntimeSecretResolver reads Secrets from namespace; empty keeps a ref
// where it names, else in the pod's namespace.
func NewRuntimeSecretResolver(log *zap.Logger, namespace string) *RuntimeSecretResolver {
	return &RuntimeSecretResolver{k8s: NewK8sSecretResolver(log), namespace: namespace}
}

// ResolveSecret reads ref, in the runtime namespace when one is set: a ref
// naming no namespace is read there, one naming another is refused.
func (r *RuntimeSecretResolver) ResolveSecret(ctx context.Context, ref *SecretRef) (string, error) {
	confined, err := r.confine(ref)
	if err != nil {
		return "", err
	}
	return r.k8s.ResolveSecret(ctx, confined)
}

// SinkTenantsAnnotation, on a Secret, names the tenants whose event sinks may
// use it: tenant ids, separated by commas. A tenant writes its own sink
// config, so a Secret without it serves none.
const SinkTenantsAnnotation = "paladin.io/sink-tenants"

// errSecretNotAssigned answers a tenant for a Secret that is missing and for
// one that is not theirs alike, so a ref cannot probe which Secrets exist.
var errSecretNotAssigned = errors.New("no such secret is assigned to this tenant (" + SinkTenantsAnnotation + ")")

// ResolveTenantSecret reads ref as ResolveSecret does, for an event sink of
// tenantID, and refuses a Secret not assigned to that tenant.
func (r *RuntimeSecretResolver) ResolveTenantSecret(ctx context.Context, tenantID uuid.UUID, ref *SecretRef) (string, error) {
	confined, err := r.confine(ref)
	if err != nil {
		return "", errSecretNotAssigned
	}
	secret, err := r.k8s.readSecret(ctx, confined)
	if err != nil {
		// A fixed reason, not err, which names the Secret: the name comes from
		// a credential field.
		for _, reason := range []error{errSecretMissing, errSecretForbidden} {
			if errors.Is(err, reason) {
				r.k8s.log.Warn("an event sink names a secret that cannot be read",
					zap.Stringer("tenant_id", tenantID), zap.NamedError("reason", reason))
				return "", errSecretNotAssigned
			}
		}
		return "", err
	}
	if !assignedTo(secret.Annotations[SinkTenantsAnnotation], tenantID) {
		r.k8s.log.Warn("refused an event sink a secret not assigned to its tenant",
			zap.Stringer("tenant_id", tenantID))
		return "", errSecretNotAssigned
	}
	return secretValue(secret, confined.Key)
}

func assignedTo(tenants string, tenantID uuid.UUID) bool {
	for t := range strings.SplitSeq(tenants, ",") {
		if id, err := uuid.Parse(strings.TrimSpace(t)); err == nil && id == tenantID {
			return true
		}
	}
	return false
}

// confine places ref in the runtime namespace, or refuses it.
func (r *RuntimeSecretResolver) confine(ref *SecretRef) (*SecretRef, error) {
	resolved := *ref
	if r.namespace != "" {
		switch resolved.Namespace {
		case "":
			resolved.Namespace = r.namespace
		case r.namespace:
		default:
			// The ref's own namespace and name stay out of the line: a ref is
			// read from a credential field, and its caller logs the error
			// below, which names them.
			r.k8s.log.Warn("refused a runtime secret outside the runtime namespace",
				zap.String("runtime_namespace", r.namespace))
			return nil, fmt.Errorf("secret %s/%s: runtime secrets are read from namespace %q only (runtime_secrets.namespace)",
				resolved.Namespace, resolved.Name, r.namespace)
		}
	}
	return &resolved, nil
}

package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"uuid"
)

// Sink-credential secret resolution.
//
// Sink configs carry credential-shaped strings — the HTTP HMAC signing
// secret, Kafka SASL password / mTLS PEM, the NATS credentials_ref, the
// AMQP URL (user:pass embedded). Inline values are lab-grade; production
// wants the material in a Kubernetes Secret. Any of those fields may
// instead use the reference form
//
//	k8s:<name>/<key>          — Secret in the pod's own namespace
//	k8s:<namespace>/<name>/<key>
//
// which the dispatcher resolves at delivery time through the injected
// SinkSecretResolver (the same in-cluster Secret-GET the config resolver
// uses at boot; the pod's RBAC allowlist must include the Secret name).
// Values without the "k8s:" prefix pass through untouched, so existing
// inline configs keep working.

// SinkSecretResolver fetches one key of one Kubernetes Secret for a tenant,
// and refuses a Secret the operator did not assign to it. Implemented
// in the composition root by wrapping config.K8sSecretResolver — declared
// here on primitives so the worker package stays config-free.
type SinkSecretResolver interface {
	// ResolveSinkSecret returns the plaintext value. namespace == "" means
	// the pod's own namespace.
	ResolveSinkSecret(ctx context.Context, tenantID uuid.UUID, namespace, name, key string) (string, error)
}

// sinkSecretPrefix marks a sink-config value as a Secret reference.
const sinkSecretPrefix = "k8s:"

// sinkSecretTTL bounds how long a resolved value is served from the
// in-process cache. Short on purpose: a rotated Secret takes effect within
// this window without a pod restart, while the steady-state delivery path
// stays free of per-event API-server round-trips.
const sinkSecretTTL = time.Minute

type cachedSinkSecret struct {
	value string
	at    time.Time
}

// sinkSecretKey is a ref as one tenant uses it: a value resolved for one
// tenant is never served to another.
type sinkSecretKey struct {
	tenantID uuid.UUID
	ref      string
}

// sinkSecretCache is the per-Dispatcher TTL cache. Not size-bounded: it holds
// only refs that resolved, and a tenant resolves only the Secrets assigned to
// it.
type sinkSecretCache struct {
	mu sync.Mutex
	m  map[sinkSecretKey]cachedSinkSecret
}

// resolveSinkValue passes non-ref values through, and resolves "k8s:" refs
// for tenantID via d.Secrets with the TTL cache. A ref with no resolver wired is a hard
// error — silently using the literal "k8s:…" string as a credential would
// be a confusing auth failure at best and a secret-shaped log leak at worst.
func (d *Dispatcher) resolveSinkValue(ctx context.Context, tenantID uuid.UUID, v string) (string, error) {
	if !strings.HasPrefix(v, sinkSecretPrefix) {
		return v, nil
	}
	if d.Secrets == nil {
		return "", errors.New("sink config uses a k8s: secret ref but the dispatcher has no secret resolver wired")
	}
	namespace, name, key, err := parseSinkSecretRef(v)
	if err != nil {
		return "", err
	}

	// Lazily initialised (the Dispatcher is built as a struct literal in
	// several places, so there's no constructor to seed it). sync.Once makes
	// the init race-free — the admin pod shares one Dispatcher across
	// concurrent TestSubscription RPCs, so two callers can reach here at once.
	d.secretCacheOnce.Do(func() {
		d.secretCache = &sinkSecretCache{m: map[sinkSecretKey]cachedSinkSecret{}}
	})
	c := d.secretCache
	cacheKey := sinkSecretKey{tenantID: tenantID, ref: v}
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.m[cacheKey]; ok && now.Sub(e.at) < sinkSecretTTL {
		c.mu.Unlock()
		return e.value, nil
	}
	c.mu.Unlock()

	val, err := d.Secrets.ResolveSinkSecret(ctx, tenantID, namespace, name, key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errSinkSecretUnresolved, err)
	}
	c.mu.Lock()
	c.m[cacheKey] = cachedSinkSecret{value: val, at: now}
	c.mu.Unlock()
	return val, nil
}

// refTenant is the tenant a delivery batch belongs to: tenantID when any of
// fields is a Secret ref, since a batch resolves its refs once, for one
// tenant; nil when all are inline, where equal configs may share a batch.
func refTenant(tenantID uuid.UUID, fields ...string) uuid.UUID {
	for _, f := range fields {
		if strings.HasPrefix(f, sinkSecretPrefix) {
			return tenantID
		}
	}
	return uuid.Nil()
}

// errSinkSecretRefMalformed is a "k8s:" field that is not k8s:[ns/]name/key.
// errSinkSecretUnresolved is a well-formed one the resolver could not read.
// Neither quotes the field: it sits where a credential goes.
var (
	errSinkSecretRefMalformed = errors.New("malformed sink secret ref: want k8s:<name>/<key> or k8s:<ns>/<name>/<key>, with neither empty")
	errSinkSecretUnresolved   = errors.New("sink secret ref could not be resolved")
)

// parseSinkSecretRef splits "k8s:[ns/]name/key". The name/key form uses the
// pod namespace (namespace returned empty).
func parseSinkSecretRef(ref string) (namespace, name, key string, err error) {
	parts := strings.Split(strings.TrimPrefix(ref, sinkSecretPrefix), "/")
	switch len(parts) {
	case 2:
		namespace, name, key = "", parts[0], parts[1]
	case 3:
		namespace, name, key = parts[0], parts[1], parts[2]
	default:
		return "", "", "", errSinkSecretRefMalformed
	}
	if name == "" || key == "" {
		return "", "", "", errSinkSecretRefMalformed
	}
	return namespace, name, key, nil
}

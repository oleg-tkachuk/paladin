package apiutil

import (
	"fmt"
	"strings"
	"uuid"
)

// ParseCollectionName parses "collections/{collection}".
func ParseCollectionName(name string) (string, error) {
	const prefix = "collections/"
	if !strings.HasPrefix(name, prefix) || len(name) <= len(prefix) {
		return "", fmt.Errorf("invalid collection name %q", name)
	}
	return name[len(prefix):], nil
}

// TenantRef is the parsed form of a tenant resource name. Exactly one of
// {ID, Slug} is set:
//
//   - ID:   the caller passed `tenants/{uuid}` or a bare UUID.
//   - Slug: the caller passed `tenants/{slug}` where {slug} matches the
//     kebab-case slug format. Handlers that accept slugs must resolve
//     Slug → uuid via the tenant repository before issuing further queries.
type TenantRef struct {
	ID   uuid.UUID
	Slug string
}

// HasID reports whether the ref carries a UUID directly (no slug lookup needed).
func (r TenantRef) HasID() bool { return r.ID != uuid.Nil() }

// TenantNamePrefix starts every tenant resource name: "tenants/{tenant_id_or_slug}".
const TenantNamePrefix = "tenants/"

// ParseTenantName parses "tenants/{tenant_id}". Bare UUIDs are accepted as a
// permissive fallback — matches the pre-existing behavior callers rely on.
//
// This UUID-only form is preserved for backwards compatibility with the many
// handlers that still hard-require a UUID. New handlers that want to accept
// slugs should use ParseTenantNameRef instead.
func ParseTenantName(name string) (uuid.UUID, error) {
	const prefix = TenantNamePrefix
	if strings.HasPrefix(name, prefix) {
		return uuid.Parse(name[len(prefix):])
	}
	return uuid.Parse(name)
}

// TenantInResourceName returns the tenant a resource name sits under: the
// UUID that follows the first `tenants` segment, wherever that segment is.
// A collection's name nests it under its bucket
// (`storageBackends/b/buckets/k/tenants/{id}/collections/c`), so the tenant
// is not always the name's root. A name with no such segment, or one whose
// tenant is a slug, reports false: a slug resolves only through the tenant
// repository.
func TenantInResourceName(name string) (uuid.UUID, bool) {
	tenantsSegment := strings.TrimSuffix(TenantNamePrefix, "/")
	parts := strings.Split(name, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] != tenantsSegment {
			continue
		}
		id, err := uuid.Parse(parts[i+1])
		return id, err == nil
	}
	return uuid.Nil(), false
}

// ParseTenantNameRef parses "tenants/{tenant_id_or_slug}" and returns a
// TenantRef carrying either the UUID or the slug. Handlers that wish to
// accept the human-readable slug form call this and resolve the slug via
// the tenant repository.
func ParseTenantNameRef(name string) (TenantRef, error) {
	const prefix = TenantNamePrefix
	body := name
	if strings.HasPrefix(name, prefix) {
		body = name[len(prefix):]
	}
	if body == "" {
		return TenantRef{}, fmt.Errorf("invalid tenant name %q", name)
	}
	if id, err := uuid.Parse(body); err == nil {
		return TenantRef{ID: id}, nil
	}
	if IsTenantSlug(body) {
		return TenantRef{Slug: body}, nil
	}
	return TenantRef{}, fmt.Errorf("invalid tenant name %q (want UUID or kebab-case slug)", name)
}

// ParseOperationName parses "operations/{operation_id}".
func ParseOperationName(name string) (uuid.UUID, error) {
	const prefix = "operations/"
	if strings.HasPrefix(name, prefix) {
		return uuid.Parse(name[len(prefix):])
	}
	return uuid.Parse(name)
}

// operationsSegment names the operation collection, under a tenant or not.
const operationsSegment = "operations/"

// ParseOperationResource parses an operation's resource name in either form:
// "operations/{id}", an operation of the caller's own tenant, or
// "tenants/{tenant_id}/operations/{id}", one of the tenant it names. tenant is
// uuid.Nil for the bare form. The tenant is a UUID: an operation's name is a
// handle a submitter is given back, never typed, so no slug is accepted.
func ParseOperationResource(name string) (tenant, id uuid.UUID, err error) {
	rest := name
	if after, ok := strings.CutPrefix(name, TenantNamePrefix); ok {
		t, op, found := strings.Cut(after, "/")
		if !found {
			return uuid.Nil(), uuid.Nil(), fmt.Errorf("invalid operation name %q", name)
		}
		if tenant, err = uuid.Parse(t); err != nil {
			return uuid.Nil(), uuid.Nil(), fmt.Errorf("invalid operation name %q: tenant: %w", name, err)
		}
		rest = op
	}
	body, ok := strings.CutPrefix(rest, operationsSegment)
	if !ok || body == "" {
		return uuid.Nil(), uuid.Nil(), fmt.Errorf("invalid operation name %q", name)
	}
	if id, err = uuid.Parse(body); err != nil {
		return uuid.Nil(), uuid.Nil(), fmt.Errorf("invalid operation name %q: %w", name, err)
	}
	return tenant, id, nil
}

// OperationName is the resource name of operation id, which belongs to
// tenant, as a caller of tenant own is given it: "operations/{id}" in its own
// tenant, "tenants/{tenant}/operations/{id}" in another. The qualified form is
// what lets a platform admin read and cancel a batch it ran on another
// tenant's collection: the bare name resolves in the caller's own tenant.
func OperationName(own, tenant, id uuid.UUID) string {
	if tenant == uuid.Nil() || tenant == own {
		return operationsSegment + id.String()
	}
	return TenantNamePrefix + tenant.String() + "/" + operationsSegment + id.String()
}

// Package eventtype names the CloudEvents types that more than one component
// must spell the same: the producer that emits one and the code that treats
// it apart. A leaf with no imports, so either side can take it.
package eventtype

// TenantCreated is emitted on the transaction that creates a tenant.
const TenantCreated = "paladin.tenant.created"

// TenantUpdated is emitted on the transaction that changes a tenant.
const TenantUpdated = "paladin.tenant.updated"

// TenantRestored is emitted on the transaction that takes a tenant out of the
// trash.
const TenantRestored = "paladin.tenant.restored"

// SubscriptionTest is the synthetic event TestSubscription delivers to check
// a sink is reachable and verifies signatures.
const SubscriptionTest = "paladin.test"

// TenantTrashed is emitted when a tenant moves to the trash. The outbox
// delivers it although the tenant is frozen: it is the event that says so.
const TenantTrashed = "paladin.tenant.trashed"

// ObjectUploaded is emitted on the transaction that makes an object
// AVAILABLE: a completed upload, a copy, or the storage event that saw it.
const ObjectUploaded = "paladin.object.uploaded"

// ObjectUpdated is emitted on the transaction that changes an object's
// metadata.
const ObjectUpdated = "paladin.object.updated"

// ObjectDeleted is emitted when an object moves to the trash or is deleted
// permanently.
const ObjectDeleted = "paladin.object.deleted"

// ObjectRestored is emitted when an object comes back from the trash.
const ObjectRestored = "paladin.object.restored"

// ObjectVersionRestored is emitted on the transaction that makes an older
// version of an object its current one again (ADR-0054).
const ObjectVersionRestored = "paladin.object.version_restored"

// ObjectVersionDeleted is emitted on the transaction that deletes one
// version of an object; when it was the current one, the payload names the
// version the object reads as now (ADR-0054).
const ObjectVersionDeleted = "paladin.object.version_deleted"

// ObjectPurged is emitted once a deleted object's bytes are confirmed gone.
const ObjectPurged = "paladin.object.purged"

// CapabilityCharged is emitted on a charge's transaction for every charge a
// capability takes, when charge events are on.
const CapabilityCharged = "paladin.capability.charged"

// CapabilityRefunded is emitted on a refund's transaction for every refund
// that returns spend, naming the charge it returns from, so a subscriber
// summing CapabilityCharged events can take it back out.
const CapabilityRefunded = "paladin.capability.refunded"

// AuditPrefix begins the type of every event the audit mirror emits:
// "paladin.audit." followed by the audited action, snake_cased.
const AuditPrefix = "paladin.audit."

// OptIn reports whether typ is of a class a subscription receives only by
// naming it in its filter: charges, refunds and the audit mirror, each one
// event per call. A subscription with an empty filter takes every other
// event, so turning these classes on never floods a sink that did not ask.
func OptIn(typ string) bool {
	return typ == CapabilityCharged || typ == CapabilityRefunded ||
		(len(typ) > len(AuditPrefix) && typ[:len(AuditPrefix)] == AuditPrefix)
}

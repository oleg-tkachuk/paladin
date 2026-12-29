import datetime

from buf.validate import validate_pb2 as _validate_pb2
from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.type import money_pb2 as _money_pb2
from paladin.admin.v1 import types_pb2 as _types_pb2
from paladin.common.v1 import pagination_pb2 as _pagination_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PrincipalKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    PRINCIPAL_KIND_UNSPECIFIED: _ClassVar[PrincipalKind]
    PRINCIPAL_KIND_USER: _ClassVar[PrincipalKind]
    PRINCIPAL_KIND_AGENT: _ClassVar[PrincipalKind]
    PRINCIPAL_KIND_SERVICE: _ClassVar[PrincipalKind]

class CapabilityDisposition(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CAPABILITY_DISPOSITION_UNSPECIFIED: _ClassVar[CapabilityDisposition]
    CAPABILITY_DISPOSITION_ACTIVE: _ClassVar[CapabilityDisposition]
    CAPABILITY_DISPOSITION_EXPIRED: _ClassVar[CapabilityDisposition]
    CAPABILITY_DISPOSITION_REVOKED: _ClassVar[CapabilityDisposition]

class BiscuitStatus(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    BISCUIT_STATUS_UNSPECIFIED: _ClassVar[BiscuitStatus]
    BISCUIT_STATUS_ISSUED: _ClassVar[BiscuitStatus]
    BISCUIT_STATUS_NOT_SHAREABLE: _ClassVar[BiscuitStatus]
    BISCUIT_STATUS_KEY_BOUND: _ClassVar[BiscuitStatus]
    BISCUIT_STATUS_NOT_YET_VALID: _ClassVar[BiscuitStatus]

class CapabilityGrantBasis(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    CAPABILITY_GRANT_BASIS_UNSPECIFIED: _ClassVar[CapabilityGrantBasis]
    CAPABILITY_GRANT_BASIS_BUILTIN: _ClassVar[CapabilityGrantBasis]
    CAPABILITY_GRANT_BASIS_TENANT_POLICY: _ClassVar[CapabilityGrantBasis]
    CAPABILITY_GRANT_BASIS_PAIRED: _ClassVar[CapabilityGrantBasis]
    CAPABILITY_GRANT_BASIS_CAVEATS_ONLY: _ClassVar[CapabilityGrantBasis]
PRINCIPAL_KIND_UNSPECIFIED: PrincipalKind
PRINCIPAL_KIND_USER: PrincipalKind
PRINCIPAL_KIND_AGENT: PrincipalKind
PRINCIPAL_KIND_SERVICE: PrincipalKind
CAPABILITY_DISPOSITION_UNSPECIFIED: CapabilityDisposition
CAPABILITY_DISPOSITION_ACTIVE: CapabilityDisposition
CAPABILITY_DISPOSITION_EXPIRED: CapabilityDisposition
CAPABILITY_DISPOSITION_REVOKED: CapabilityDisposition
BISCUIT_STATUS_UNSPECIFIED: BiscuitStatus
BISCUIT_STATUS_ISSUED: BiscuitStatus
BISCUIT_STATUS_NOT_SHAREABLE: BiscuitStatus
BISCUIT_STATUS_KEY_BOUND: BiscuitStatus
BISCUIT_STATUS_NOT_YET_VALID: BiscuitStatus
CAPABILITY_GRANT_BASIS_UNSPECIFIED: CapabilityGrantBasis
CAPABILITY_GRANT_BASIS_BUILTIN: CapabilityGrantBasis
CAPABILITY_GRANT_BASIS_TENANT_POLICY: CapabilityGrantBasis
CAPABILITY_GRANT_BASIS_PAIRED: CapabilityGrantBasis
CAPABILITY_GRANT_BASIS_CAVEATS_ONLY: CapabilityGrantBasis

class CapabilityPrincipal(_message.Message):
    __slots__ = ("kind", "tenant_id", "subject", "agent_type", "agent_version", "run_id", "parent_run_id", "model", "mcp_client")
    KIND_FIELD_NUMBER: _ClassVar[int]
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    AGENT_TYPE_FIELD_NUMBER: _ClassVar[int]
    AGENT_VERSION_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    PARENT_RUN_ID_FIELD_NUMBER: _ClassVar[int]
    MODEL_FIELD_NUMBER: _ClassVar[int]
    MCP_CLIENT_FIELD_NUMBER: _ClassVar[int]
    kind: PrincipalKind
    tenant_id: str
    subject: str
    agent_type: str
    agent_version: str
    run_id: str
    parent_run_id: str
    model: str
    mcp_client: str
    def __init__(self, kind: _Optional[_Union[PrincipalKind, str]] = ..., tenant_id: _Optional[str] = ..., subject: _Optional[str] = ..., agent_type: _Optional[str] = ..., agent_version: _Optional[str] = ..., run_id: _Optional[str] = ..., parent_run_id: _Optional[str] = ..., model: _Optional[str] = ..., mcp_client: _Optional[str] = ...) -> None: ...

class CapabilityCaveats(_message.Message):
    __slots__ = ("ops", "resource_prefixes", "resource_uris", "allow_tainted_read", "idempotency_key_required", "source_ip_cidr", "max_requests", "unlimited_requests", "max_budget", "unlimited_budget", "max_copies", "unlimited_copies")
    OPS_FIELD_NUMBER: _ClassVar[int]
    RESOURCE_PREFIXES_FIELD_NUMBER: _ClassVar[int]
    RESOURCE_URIS_FIELD_NUMBER: _ClassVar[int]
    ALLOW_TAINTED_READ_FIELD_NUMBER: _ClassVar[int]
    IDEMPOTENCY_KEY_REQUIRED_FIELD_NUMBER: _ClassVar[int]
    SOURCE_IP_CIDR_FIELD_NUMBER: _ClassVar[int]
    MAX_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    UNLIMITED_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    MAX_BUDGET_FIELD_NUMBER: _ClassVar[int]
    UNLIMITED_BUDGET_FIELD_NUMBER: _ClassVar[int]
    MAX_COPIES_FIELD_NUMBER: _ClassVar[int]
    UNLIMITED_COPIES_FIELD_NUMBER: _ClassVar[int]
    ops: _containers.RepeatedScalarFieldContainer[str]
    resource_prefixes: _containers.RepeatedScalarFieldContainer[str]
    resource_uris: _containers.RepeatedScalarFieldContainer[str]
    allow_tainted_read: bool
    idempotency_key_required: bool
    source_ip_cidr: _containers.RepeatedScalarFieldContainer[str]
    max_requests: int
    unlimited_requests: bool
    max_budget: _money_pb2.Money
    unlimited_budget: _types_pb2.UnlimitedBudget
    max_copies: int
    unlimited_copies: bool
    def __init__(self, ops: _Optional[_Iterable[str]] = ..., resource_prefixes: _Optional[_Iterable[str]] = ..., resource_uris: _Optional[_Iterable[str]] = ..., allow_tainted_read: _Optional[bool] = ..., idempotency_key_required: _Optional[bool] = ..., source_ip_cidr: _Optional[_Iterable[str]] = ..., max_requests: _Optional[int] = ..., unlimited_requests: _Optional[bool] = ..., max_budget: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., unlimited_budget: _Optional[_Union[_types_pb2.UnlimitedBudget, _Mapping]] = ..., max_copies: _Optional[int] = ..., unlimited_copies: _Optional[bool] = ...) -> None: ...

class Capability(_message.Message):
    __slots__ = ("id", "issuer", "subject", "audience", "caveats", "issued_at", "not_before", "expires_at", "parent_id", "confirmation_jkt", "disposition", "session", "on_behalf_of", "client_id")
    ID_FIELD_NUMBER: _ClassVar[int]
    ISSUER_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    AUDIENCE_FIELD_NUMBER: _ClassVar[int]
    CAVEATS_FIELD_NUMBER: _ClassVar[int]
    ISSUED_AT_FIELD_NUMBER: _ClassVar[int]
    NOT_BEFORE_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    CONFIRMATION_JKT_FIELD_NUMBER: _ClassVar[int]
    DISPOSITION_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    ON_BEHALF_OF_FIELD_NUMBER: _ClassVar[int]
    CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    issuer: str
    subject: CapabilityPrincipal
    audience: _containers.RepeatedScalarFieldContainer[str]
    caveats: CapabilityCaveats
    issued_at: _timestamp_pb2.Timestamp
    not_before: _timestamp_pb2.Timestamp
    expires_at: _timestamp_pb2.Timestamp
    parent_id: str
    confirmation_jkt: str
    disposition: CapabilityDisposition
    session: str
    on_behalf_of: CapabilityPrincipal
    client_id: str
    def __init__(self, id: _Optional[str] = ..., issuer: _Optional[str] = ..., subject: _Optional[_Union[CapabilityPrincipal, _Mapping]] = ..., audience: _Optional[_Iterable[str]] = ..., caveats: _Optional[_Union[CapabilityCaveats, _Mapping]] = ..., issued_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., not_before: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., parent_id: _Optional[str] = ..., confirmation_jkt: _Optional[str] = ..., disposition: _Optional[_Union[CapabilityDisposition, str]] = ..., session: _Optional[str] = ..., on_behalf_of: _Optional[_Union[CapabilityPrincipal, _Mapping]] = ..., client_id: _Optional[str] = ...) -> None: ...

class CapabilityServiceIssueRequest(_message.Message):
    __slots__ = ("subject", "audience", "caveats", "ttl_seconds", "not_before", "confirmation_jkt", "require_biscuit")
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    AUDIENCE_FIELD_NUMBER: _ClassVar[int]
    CAVEATS_FIELD_NUMBER: _ClassVar[int]
    TTL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    NOT_BEFORE_FIELD_NUMBER: _ClassVar[int]
    CONFIRMATION_JKT_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_BISCUIT_FIELD_NUMBER: _ClassVar[int]
    subject: CapabilityPrincipal
    audience: _containers.RepeatedScalarFieldContainer[str]
    caveats: CapabilityCaveats
    ttl_seconds: int
    not_before: _timestamp_pb2.Timestamp
    confirmation_jkt: str
    require_biscuit: bool
    def __init__(self, subject: _Optional[_Union[CapabilityPrincipal, _Mapping]] = ..., audience: _Optional[_Iterable[str]] = ..., caveats: _Optional[_Union[CapabilityCaveats, _Mapping]] = ..., ttl_seconds: _Optional[int] = ..., not_before: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., confirmation_jkt: _Optional[str] = ..., require_biscuit: _Optional[bool] = ...) -> None: ...

class CapabilityServiceIssueResponse(_message.Message):
    __slots__ = ("capability", "token", "biscuit", "biscuit_status")
    CAPABILITY_FIELD_NUMBER: _ClassVar[int]
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    BISCUIT_FIELD_NUMBER: _ClassVar[int]
    BISCUIT_STATUS_FIELD_NUMBER: _ClassVar[int]
    capability: Capability
    token: str
    biscuit: str
    biscuit_status: BiscuitStatus
    def __init__(self, capability: _Optional[_Union[Capability, _Mapping]] = ..., token: _Optional[str] = ..., biscuit: _Optional[str] = ..., biscuit_status: _Optional[_Union[BiscuitStatus, str]] = ...) -> None: ...

class CapabilityServiceDelegateRequest(_message.Message):
    __slots__ = ("parent_id", "subject", "audience", "caveats", "ttl_seconds", "not_before", "confirmation_jkt", "require_biscuit")
    PARENT_ID_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    AUDIENCE_FIELD_NUMBER: _ClassVar[int]
    CAVEATS_FIELD_NUMBER: _ClassVar[int]
    TTL_SECONDS_FIELD_NUMBER: _ClassVar[int]
    NOT_BEFORE_FIELD_NUMBER: _ClassVar[int]
    CONFIRMATION_JKT_FIELD_NUMBER: _ClassVar[int]
    REQUIRE_BISCUIT_FIELD_NUMBER: _ClassVar[int]
    parent_id: str
    subject: CapabilityPrincipal
    audience: _containers.RepeatedScalarFieldContainer[str]
    caveats: CapabilityCaveats
    ttl_seconds: int
    not_before: _timestamp_pb2.Timestamp
    confirmation_jkt: str
    require_biscuit: bool
    def __init__(self, parent_id: _Optional[str] = ..., subject: _Optional[_Union[CapabilityPrincipal, _Mapping]] = ..., audience: _Optional[_Iterable[str]] = ..., caveats: _Optional[_Union[CapabilityCaveats, _Mapping]] = ..., ttl_seconds: _Optional[int] = ..., not_before: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., confirmation_jkt: _Optional[str] = ..., require_biscuit: _Optional[bool] = ...) -> None: ...

class CapabilityServiceRevokeRequest(_message.Message):
    __slots__ = ("id", "reason", "cascade_children")
    ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    CASCADE_CHILDREN_FIELD_NUMBER: _ClassVar[int]
    id: str
    reason: str
    cascade_children: bool
    def __init__(self, id: _Optional[str] = ..., reason: _Optional[str] = ..., cascade_children: _Optional[bool] = ...) -> None: ...

class CapabilityServiceRevokeRunRequest(_message.Message):
    __slots__ = ("tenant_id", "run_id", "reason")
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    tenant_id: str
    run_id: str
    reason: str
    def __init__(self, tenant_id: _Optional[str] = ..., run_id: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class CapabilityServiceRevokeRunResponse(_message.Message):
    __slots__ = ("revoked",)
    REVOKED_FIELD_NUMBER: _ClassVar[int]
    revoked: int
    def __init__(self, revoked: _Optional[int] = ...) -> None: ...

class CapabilityServiceRevokeResponse(_message.Message):
    __slots__ = ("already_revoked", "revocation", "before")
    ALREADY_REVOKED_FIELD_NUMBER: _ClassVar[int]
    REVOCATION_FIELD_NUMBER: _ClassVar[int]
    BEFORE_FIELD_NUMBER: _ClassVar[int]
    already_revoked: bool
    revocation: CapabilityRevocation
    before: CapabilityDisposition
    def __init__(self, already_revoked: _Optional[bool] = ..., revocation: _Optional[_Union[CapabilityRevocation, _Mapping]] = ..., before: _Optional[_Union[CapabilityDisposition, str]] = ...) -> None: ...

class CapabilityServiceRevokeBiscuitRequest(_message.Message):
    __slots__ = ("token", "reason")
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    token: str
    reason: str
    def __init__(self, token: _Optional[str] = ..., reason: _Optional[str] = ...) -> None: ...

class CapabilityServiceRevokeBiscuitResponse(_message.Message):
    __slots__ = ("capability_id", "already_revoked", "revocation")
    CAPABILITY_ID_FIELD_NUMBER: _ClassVar[int]
    ALREADY_REVOKED_FIELD_NUMBER: _ClassVar[int]
    REVOCATION_FIELD_NUMBER: _ClassVar[int]
    capability_id: str
    already_revoked: bool
    revocation: CapabilityRevocation
    def __init__(self, capability_id: _Optional[str] = ..., already_revoked: _Optional[bool] = ..., revocation: _Optional[_Union[CapabilityRevocation, _Mapping]] = ...) -> None: ...

class CapabilityServiceGetBiscuitUsageRequest(_message.Message):
    __slots__ = ("token",)
    TOKEN_FIELD_NUMBER: _ClassVar[int]
    token: str
    def __init__(self, token: _Optional[str] = ...) -> None: ...

class CapabilityBiscuitCopyUsage(_message.Message):
    __slots__ = ("revocation_id", "max_requests", "max_budget", "request_count", "spent", "reserved")
    REVOCATION_ID_FIELD_NUMBER: _ClassVar[int]
    MAX_REQUESTS_FIELD_NUMBER: _ClassVar[int]
    MAX_BUDGET_FIELD_NUMBER: _ClassVar[int]
    REQUEST_COUNT_FIELD_NUMBER: _ClassVar[int]
    SPENT_FIELD_NUMBER: _ClassVar[int]
    RESERVED_FIELD_NUMBER: _ClassVar[int]
    revocation_id: bytes
    max_requests: int
    max_budget: _money_pb2.Money
    request_count: int
    spent: _money_pb2.Money
    reserved: _money_pb2.Money
    def __init__(self, revocation_id: _Optional[bytes] = ..., max_requests: _Optional[int] = ..., max_budget: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., request_count: _Optional[int] = ..., spent: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., reserved: _Optional[_Union[_money_pb2.Money, _Mapping]] = ...) -> None: ...

class CapabilityServiceGetBiscuitUsageResponse(_message.Message):
    __slots__ = ("capability_id", "copies")
    CAPABILITY_ID_FIELD_NUMBER: _ClassVar[int]
    COPIES_FIELD_NUMBER: _ClassVar[int]
    capability_id: str
    copies: _containers.RepeatedCompositeFieldContainer[CapabilityBiscuitCopyUsage]
    def __init__(self, capability_id: _Optional[str] = ..., copies: _Optional[_Iterable[_Union[CapabilityBiscuitCopyUsage, _Mapping]]] = ...) -> None: ...

class CapabilityServiceListRequest(_message.Message):
    __slots__ = ("tenant_id", "principal_kind", "subject", "include_expired", "include_revoked", "page_size", "page_token", "dispositions", "sort_order", "session", "run_id", "include_usage", "include_leases")
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_KIND_FIELD_NUMBER: _ClassVar[int]
    SUBJECT_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_EXPIRED_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_REVOKED_FIELD_NUMBER: _ClassVar[int]
    PAGE_SIZE_FIELD_NUMBER: _ClassVar[int]
    PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    DISPOSITIONS_FIELD_NUMBER: _ClassVar[int]
    SORT_ORDER_FIELD_NUMBER: _ClassVar[int]
    SESSION_FIELD_NUMBER: _ClassVar[int]
    RUN_ID_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_USAGE_FIELD_NUMBER: _ClassVar[int]
    INCLUDE_LEASES_FIELD_NUMBER: _ClassVar[int]
    tenant_id: str
    principal_kind: PrincipalKind
    subject: str
    include_expired: bool
    include_revoked: bool
    page_size: int
    page_token: str
    dispositions: _containers.RepeatedScalarFieldContainer[CapabilityDisposition]
    sort_order: _pagination_pb2.SortOrder
    session: str
    run_id: str
    include_usage: bool
    include_leases: bool
    def __init__(self, tenant_id: _Optional[str] = ..., principal_kind: _Optional[_Union[PrincipalKind, str]] = ..., subject: _Optional[str] = ..., include_expired: _Optional[bool] = ..., include_revoked: _Optional[bool] = ..., page_size: _Optional[int] = ..., page_token: _Optional[str] = ..., dispositions: _Optional[_Iterable[_Union[CapabilityDisposition, str]]] = ..., sort_order: _Optional[_Union[_pagination_pb2.SortOrder, str]] = ..., session: _Optional[str] = ..., run_id: _Optional[str] = ..., include_usage: _Optional[bool] = ..., include_leases: _Optional[bool] = ...) -> None: ...

class CapabilityServiceListResponse(_message.Message):
    __slots__ = ("capabilities", "next_page_token", "usage", "leases")
    CAPABILITIES_FIELD_NUMBER: _ClassVar[int]
    NEXT_PAGE_TOKEN_FIELD_NUMBER: _ClassVar[int]
    USAGE_FIELD_NUMBER: _ClassVar[int]
    LEASES_FIELD_NUMBER: _ClassVar[int]
    capabilities: _containers.RepeatedCompositeFieldContainer[Capability]
    next_page_token: str
    usage: _containers.RepeatedCompositeFieldContainer[CapabilityServiceGetUsageResponse]
    leases: _containers.RepeatedCompositeFieldContainer[CapabilityLease]
    def __init__(self, capabilities: _Optional[_Iterable[_Union[Capability, _Mapping]]] = ..., next_page_token: _Optional[str] = ..., usage: _Optional[_Iterable[_Union[CapabilityServiceGetUsageResponse, _Mapping]]] = ..., leases: _Optional[_Iterable[_Union[CapabilityLease, _Mapping]]] = ...) -> None: ...

class CapabilityServiceGetRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CapabilityRevocation(_message.Message):
    __slots__ = ("revoked_at", "reason", "actor", "cascade")
    REVOKED_AT_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    ACTOR_FIELD_NUMBER: _ClassVar[int]
    CASCADE_FIELD_NUMBER: _ClassVar[int]
    revoked_at: _timestamp_pb2.Timestamp
    reason: str
    actor: str
    cascade: bool
    def __init__(self, revoked_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., reason: _Optional[str] = ..., actor: _Optional[str] = ..., cascade: _Optional[bool] = ...) -> None: ...

class CapabilityServiceGetResponse(_message.Message):
    __slots__ = ("capability", "issued_by", "revocation", "stopped_by")
    CAPABILITY_FIELD_NUMBER: _ClassVar[int]
    ISSUED_BY_FIELD_NUMBER: _ClassVar[int]
    REVOCATION_FIELD_NUMBER: _ClassVar[int]
    STOPPED_BY_FIELD_NUMBER: _ClassVar[int]
    capability: Capability
    issued_by: CapabilityPrincipal
    revocation: CapabilityRevocation
    stopped_by: CapabilityStoppedBy
    def __init__(self, capability: _Optional[_Union[Capability, _Mapping]] = ..., issued_by: _Optional[_Union[CapabilityPrincipal, _Mapping]] = ..., revocation: _Optional[_Union[CapabilityRevocation, _Mapping]] = ..., stopped_by: _Optional[_Union[CapabilityStoppedBy, _Mapping]] = ...) -> None: ...

class CapabilityStoppedBy(_message.Message):
    __slots__ = ("capability_id", "revocation")
    CAPABILITY_ID_FIELD_NUMBER: _ClassVar[int]
    REVOCATION_FIELD_NUMBER: _ClassVar[int]
    capability_id: str
    revocation: CapabilityRevocation
    def __init__(self, capability_id: _Optional[str] = ..., revocation: _Optional[_Union[CapabilityRevocation, _Mapping]] = ...) -> None: ...

class CapabilityServiceGetUsageRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CapabilityServiceGetUsageResponse(_message.Message):
    __slots__ = ("capability_id", "request_count", "updated_at", "spent")
    CAPABILITY_ID_FIELD_NUMBER: _ClassVar[int]
    REQUEST_COUNT_FIELD_NUMBER: _ClassVar[int]
    UPDATED_AT_FIELD_NUMBER: _ClassVar[int]
    SPENT_FIELD_NUMBER: _ClassVar[int]
    capability_id: str
    request_count: int
    updated_at: _timestamp_pb2.Timestamp
    spent: _money_pb2.Money
    def __init__(self, capability_id: _Optional[str] = ..., request_count: _Optional[int] = ..., updated_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., spent: _Optional[_Union[_money_pb2.Money, _Mapping]] = ...) -> None: ...

class CapabilityServiceLeaseRequest(_message.Message):
    __slots__ = ("id", "amount", "requests", "ttl")
    ID_FIELD_NUMBER: _ClassVar[int]
    AMOUNT_FIELD_NUMBER: _ClassVar[int]
    REQUESTS_FIELD_NUMBER: _ClassVar[int]
    TTL_FIELD_NUMBER: _ClassVar[int]
    id: str
    amount: _money_pb2.Money
    requests: int
    ttl: _duration_pb2.Duration
    def __init__(self, id: _Optional[str] = ..., amount: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., requests: _Optional[int] = ..., ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

class CapabilityServiceLeaseResponse(_message.Message):
    __slots__ = ("lease",)
    LEASE_FIELD_NUMBER: _ClassVar[int]
    lease: CapabilityLease
    def __init__(self, lease: _Optional[_Union[CapabilityLease, _Mapping]] = ...) -> None: ...

class CapabilityServiceGetLeaseRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CapabilityServiceGetLeaseResponse(_message.Message):
    __slots__ = ("lease",)
    LEASE_FIELD_NUMBER: _ClassVar[int]
    lease: CapabilityLease
    def __init__(self, lease: _Optional[_Union[CapabilityLease, _Mapping]] = ...) -> None: ...

class CapabilityServiceSettleLeaseRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class CapabilityServiceSettleLeaseResponse(_message.Message):
    __slots__ = ("lease",)
    LEASE_FIELD_NUMBER: _ClassVar[int]
    lease: CapabilityLease
    def __init__(self, lease: _Optional[_Union[CapabilityLease, _Mapping]] = ...) -> None: ...

class CapabilityLease(_message.Message):
    __slots__ = ("id", "capability_id", "tenant_id", "amount", "spent", "requests", "requests_spent", "expires_at")
    ID_FIELD_NUMBER: _ClassVar[int]
    CAPABILITY_ID_FIELD_NUMBER: _ClassVar[int]
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    AMOUNT_FIELD_NUMBER: _ClassVar[int]
    SPENT_FIELD_NUMBER: _ClassVar[int]
    REQUESTS_FIELD_NUMBER: _ClassVar[int]
    REQUESTS_SPENT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    id: str
    capability_id: str
    tenant_id: str
    amount: _money_pb2.Money
    spent: _money_pb2.Money
    requests: int
    requests_spent: int
    expires_at: _timestamp_pb2.Timestamp
    def __init__(self, id: _Optional[str] = ..., capability_id: _Optional[str] = ..., tenant_id: _Optional[str] = ..., amount: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., spent: _Optional[_Union[_money_pb2.Money, _Mapping]] = ..., requests: _Optional[int] = ..., requests_spent: _Optional[int] = ..., expires_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class CapabilityServiceListOperationGrantsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CapabilityServiceListOperationGrantsResponse(_message.Message):
    __slots__ = ("grants",)
    GRANTS_FIELD_NUMBER: _ClassVar[int]
    grants: _containers.RepeatedCompositeFieldContainer[CapabilityOperationGrant]
    def __init__(self, grants: _Optional[_Iterable[_Union[CapabilityOperationGrant, _Mapping]]] = ...) -> None: ...

class CapabilityOperationGrant(_message.Message):
    __slots__ = ("op", "actions", "basis", "paired_ops", "procedures")
    OP_FIELD_NUMBER: _ClassVar[int]
    ACTIONS_FIELD_NUMBER: _ClassVar[int]
    BASIS_FIELD_NUMBER: _ClassVar[int]
    PAIRED_OPS_FIELD_NUMBER: _ClassVar[int]
    PROCEDURES_FIELD_NUMBER: _ClassVar[int]
    op: str
    actions: _containers.RepeatedScalarFieldContainer[str]
    basis: CapabilityGrantBasis
    paired_ops: _containers.RepeatedScalarFieldContainer[str]
    procedures: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, op: _Optional[str] = ..., actions: _Optional[_Iterable[str]] = ..., basis: _Optional[_Union[CapabilityGrantBasis, str]] = ..., paired_ops: _Optional[_Iterable[str]] = ..., procedures: _Optional[_Iterable[str]] = ...) -> None: ...

class CapabilityServiceGetDefaultsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class CapabilityServiceGetDefaultsResponse(_message.Message):
    __slots__ = ("default_ttl",)
    DEFAULT_TTL_FIELD_NUMBER: _ClassVar[int]
    default_ttl: _duration_pb2.Duration
    def __init__(self, default_ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ...) -> None: ...

import datetime

from buf.validate import validate_pb2 as _validate_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from paladin.common.v1 import pagination_pb2 as _pagination_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class PolicyChangeKind(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    POLICY_CHANGE_KIND_UNSPECIFIED: _ClassVar[PolicyChangeKind]
    POLICY_CHANGE_KIND_NEWLY_DENIED: _ClassVar[PolicyChangeKind]
    POLICY_CHANGE_KIND_NEWLY_ALLOWED: _ClassVar[PolicyChangeKind]
POLICY_CHANGE_KIND_UNSPECIFIED: PolicyChangeKind
POLICY_CHANGE_KIND_NEWLY_DENIED: PolicyChangeKind
POLICY_CHANGE_KIND_NEWLY_ALLOWED: PolicyChangeKind

class ValidateRequest(_message.Message):
    __slots__ = ("cedar_policy",)
    CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    cedar_policy: str
    def __init__(self, cedar_policy: _Optional[str] = ...) -> None: ...

class ValidateResponse(_message.Message):
    __slots__ = ("ok", "diagnostics")
    OK_FIELD_NUMBER: _ClassVar[int]
    DIAGNOSTICS_FIELD_NUMBER: _ClassVar[int]
    ok: bool
    diagnostics: _containers.RepeatedCompositeFieldContainer[PolicyDiagnostic]
    def __init__(self, ok: _Optional[bool] = ..., diagnostics: _Optional[_Iterable[_Union[PolicyDiagnostic, _Mapping]]] = ...) -> None: ...

class PolicyDiagnostic(_message.Message):
    __slots__ = ("severity", "message", "line", "column")
    SEVERITY_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    COLUMN_FIELD_NUMBER: _ClassVar[int]
    severity: str
    message: str
    line: int
    column: int
    def __init__(self, severity: _Optional[str] = ..., message: _Optional[str] = ..., line: _Optional[int] = ..., column: _Optional[int] = ...) -> None: ...

class SimulateAuthzRequest(_message.Message):
    __slots__ = ("principal_subject", "principal_tenant_id", "principal_roles", "action", "resource_name", "principal_kind")
    PRINCIPAL_SUBJECT_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_ROLES_FIELD_NUMBER: _ClassVar[int]
    ACTION_FIELD_NUMBER: _ClassVar[int]
    RESOURCE_NAME_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_KIND_FIELD_NUMBER: _ClassVar[int]
    principal_subject: str
    principal_tenant_id: str
    principal_roles: _containers.RepeatedScalarFieldContainer[str]
    action: str
    resource_name: str
    principal_kind: str
    def __init__(self, principal_subject: _Optional[str] = ..., principal_tenant_id: _Optional[str] = ..., principal_roles: _Optional[_Iterable[str]] = ..., action: _Optional[str] = ..., resource_name: _Optional[str] = ..., principal_kind: _Optional[str] = ...) -> None: ...

class SimulateAuthzResponse(_message.Message):
    __slots__ = ("allowed", "matched_policies", "explanation")
    ALLOWED_FIELD_NUMBER: _ClassVar[int]
    MATCHED_POLICIES_FIELD_NUMBER: _ClassVar[int]
    EXPLANATION_FIELD_NUMBER: _ClassVar[int]
    allowed: bool
    matched_policies: _containers.RepeatedScalarFieldContainer[str]
    explanation: str
    def __init__(self, allowed: _Optional[bool] = ..., matched_policies: _Optional[_Iterable[str]] = ..., explanation: _Optional[str] = ...) -> None: ...

class GetEffectivePolicyRequest(_message.Message):
    __slots__ = ("resource_name",)
    RESOURCE_NAME_FIELD_NUMBER: _ClassVar[int]
    resource_name: str
    def __init__(self, resource_name: _Optional[str] = ...) -> None: ...

class GetEffectivePolicyResponse(_message.Message):
    __slots__ = ("merged_cedar_policy", "layers")
    MERGED_CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    LAYERS_FIELD_NUMBER: _ClassVar[int]
    merged_cedar_policy: str
    layers: _containers.RepeatedCompositeFieldContainer[PolicyLayer]
    def __init__(self, merged_cedar_policy: _Optional[str] = ..., layers: _Optional[_Iterable[_Union[PolicyLayer, _Mapping]]] = ...) -> None: ...

class PolicyLayer(_message.Message):
    __slots__ = ("source", "cedar_policy", "frozen", "evaluated_cedar_policy")
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    FROZEN_FIELD_NUMBER: _ClassVar[int]
    EVALUATED_CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    source: str
    cedar_policy: str
    frozen: bool
    evaluated_cedar_policy: str
    def __init__(self, source: _Optional[str] = ..., cedar_policy: _Optional[str] = ..., frozen: _Optional[bool] = ..., evaluated_cedar_policy: _Optional[str] = ...) -> None: ...

class ListPolicyVersionsRequest(_message.Message):
    __slots__ = ("resource_name", "page")
    RESOURCE_NAME_FIELD_NUMBER: _ClassVar[int]
    PAGE_FIELD_NUMBER: _ClassVar[int]
    resource_name: str
    page: _pagination_pb2.PageRequest
    def __init__(self, resource_name: _Optional[str] = ..., page: _Optional[_Union[_pagination_pb2.PageRequest, _Mapping]] = ...) -> None: ...

class ListPolicyVersionsResponse(_message.Message):
    __slots__ = ("versions", "page")
    VERSIONS_FIELD_NUMBER: _ClassVar[int]
    PAGE_FIELD_NUMBER: _ClassVar[int]
    versions: _containers.RepeatedCompositeFieldContainer[PolicyVersion]
    page: _pagination_pb2.PageResponse
    def __init__(self, versions: _Optional[_Iterable[_Union[PolicyVersion, _Mapping]]] = ..., page: _Optional[_Union[_pagination_pb2.PageResponse, _Mapping]] = ...) -> None: ...

class PolicyVersion(_message.Message):
    __slots__ = ("version", "cedar_policy", "written_by", "written_at", "written_by_tenant_id")
    VERSION_FIELD_NUMBER: _ClassVar[int]
    CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    WRITTEN_BY_FIELD_NUMBER: _ClassVar[int]
    WRITTEN_AT_FIELD_NUMBER: _ClassVar[int]
    WRITTEN_BY_TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    version: int
    cedar_policy: str
    written_by: str
    written_at: _timestamp_pb2.Timestamp
    written_by_tenant_id: str
    def __init__(self, version: _Optional[int] = ..., cedar_policy: _Optional[str] = ..., written_by: _Optional[str] = ..., written_at: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., written_by_tenant_id: _Optional[str] = ...) -> None: ...

class ReplayPolicyRequest(_message.Message):
    __slots__ = ("resource_name", "cedar_policy", "start_time", "end_time")
    RESOURCE_NAME_FIELD_NUMBER: _ClassVar[int]
    CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    START_TIME_FIELD_NUMBER: _ClassVar[int]
    END_TIME_FIELD_NUMBER: _ClassVar[int]
    resource_name: str
    cedar_policy: str
    start_time: _timestamp_pb2.Timestamp
    end_time: _timestamp_pb2.Timestamp
    def __init__(self, resource_name: _Optional[str] = ..., cedar_policy: _Optional[str] = ..., start_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., end_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ReplayPolicyResponse(_message.Message):
    __slots__ = ("changes", "coverage", "diagnostics", "truncated_changes")
    CHANGES_FIELD_NUMBER: _ClassVar[int]
    COVERAGE_FIELD_NUMBER: _ClassVar[int]
    DIAGNOSTICS_FIELD_NUMBER: _ClassVar[int]
    TRUNCATED_CHANGES_FIELD_NUMBER: _ClassVar[int]
    changes: _containers.RepeatedCompositeFieldContainer[PolicyChange]
    coverage: ReplayCoverage
    diagnostics: _containers.RepeatedCompositeFieldContainer[PolicyDiagnostic]
    truncated_changes: int
    def __init__(self, changes: _Optional[_Iterable[_Union[PolicyChange, _Mapping]]] = ..., coverage: _Optional[_Union[ReplayCoverage, _Mapping]] = ..., diagnostics: _Optional[_Iterable[_Union[PolicyDiagnostic, _Mapping]]] = ..., truncated_changes: _Optional[int] = ...) -> None: ...

class PolicyChange(_message.Message):
    __slots__ = ("kind", "tenant_id", "principal_subject", "principal_kind", "action", "collection", "calls", "inputs_replayed", "inputs_changed", "last_seen", "decided_by", "examples")
    KIND_FIELD_NUMBER: _ClassVar[int]
    TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_SUBJECT_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_KIND_FIELD_NUMBER: _ClassVar[int]
    ACTION_FIELD_NUMBER: _ClassVar[int]
    COLLECTION_FIELD_NUMBER: _ClassVar[int]
    CALLS_FIELD_NUMBER: _ClassVar[int]
    INPUTS_REPLAYED_FIELD_NUMBER: _ClassVar[int]
    INPUTS_CHANGED_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    DECIDED_BY_FIELD_NUMBER: _ClassVar[int]
    EXAMPLES_FIELD_NUMBER: _ClassVar[int]
    kind: PolicyChangeKind
    tenant_id: str
    principal_subject: str
    principal_kind: str
    action: str
    collection: str
    calls: int
    inputs_replayed: int
    inputs_changed: int
    last_seen: _timestamp_pb2.Timestamp
    decided_by: _containers.RepeatedCompositeFieldContainer[PolicyStatementRef]
    examples: _containers.RepeatedCompositeFieldContainer[ReplayExample]
    def __init__(self, kind: _Optional[_Union[PolicyChangeKind, str]] = ..., tenant_id: _Optional[str] = ..., principal_subject: _Optional[str] = ..., principal_kind: _Optional[str] = ..., action: _Optional[str] = ..., collection: _Optional[str] = ..., calls: _Optional[int] = ..., inputs_replayed: _Optional[int] = ..., inputs_changed: _Optional[int] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., decided_by: _Optional[_Iterable[_Union[PolicyStatementRef, _Mapping]]] = ..., examples: _Optional[_Iterable[_Union[ReplayExample, _Mapping]]] = ...) -> None: ...

class PolicyStatementRef(_message.Message):
    __slots__ = ("source", "line", "cedar_policy", "error", "stored")
    SOURCE_FIELD_NUMBER: _ClassVar[int]
    LINE_FIELD_NUMBER: _ClassVar[int]
    CEDAR_POLICY_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    STORED_FIELD_NUMBER: _ClassVar[int]
    source: str
    line: int
    cedar_policy: str
    error: str
    stored: bool
    def __init__(self, source: _Optional[str] = ..., line: _Optional[int] = ..., cedar_policy: _Optional[str] = ..., error: _Optional[str] = ..., stored: _Optional[bool] = ...) -> None: ...

class ReplayExample(_message.Message):
    __slots__ = ("key", "object_id", "client_ip", "principal_tenant_id", "principal_roles", "last_seen")
    KEY_FIELD_NUMBER: _ClassVar[int]
    OBJECT_ID_FIELD_NUMBER: _ClassVar[int]
    CLIENT_IP_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_TENANT_ID_FIELD_NUMBER: _ClassVar[int]
    PRINCIPAL_ROLES_FIELD_NUMBER: _ClassVar[int]
    LAST_SEEN_FIELD_NUMBER: _ClassVar[int]
    key: str
    object_id: str
    client_ip: str
    principal_tenant_id: str
    principal_roles: _containers.RepeatedScalarFieldContainer[str]
    last_seen: _timestamp_pb2.Timestamp
    def __init__(self, key: _Optional[str] = ..., object_id: _Optional[str] = ..., client_ip: _Optional[str] = ..., principal_tenant_id: _Optional[str] = ..., principal_roles: _Optional[_Iterable[str]] = ..., last_seen: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ...) -> None: ...

class ReplayCoverage(_message.Message):
    __slots__ = ("recorded_from", "calls", "calls_not_recorded", "hours_without_recording", "groups", "groups_not_replayed", "inputs_replayed", "inputs_undetermined", "groups_without_collection", "inputs_unfaithful", "filters_listings")
    RECORDED_FROM_FIELD_NUMBER: _ClassVar[int]
    CALLS_FIELD_NUMBER: _ClassVar[int]
    CALLS_NOT_RECORDED_FIELD_NUMBER: _ClassVar[int]
    HOURS_WITHOUT_RECORDING_FIELD_NUMBER: _ClassVar[int]
    GROUPS_FIELD_NUMBER: _ClassVar[int]
    GROUPS_NOT_REPLAYED_FIELD_NUMBER: _ClassVar[int]
    INPUTS_REPLAYED_FIELD_NUMBER: _ClassVar[int]
    INPUTS_UNDETERMINED_FIELD_NUMBER: _ClassVar[int]
    GROUPS_WITHOUT_COLLECTION_FIELD_NUMBER: _ClassVar[int]
    INPUTS_UNFAITHFUL_FIELD_NUMBER: _ClassVar[int]
    FILTERS_LISTINGS_FIELD_NUMBER: _ClassVar[int]
    recorded_from: _timestamp_pb2.Timestamp
    calls: int
    calls_not_recorded: int
    hours_without_recording: int
    groups: int
    groups_not_replayed: int
    inputs_replayed: int
    inputs_undetermined: int
    groups_without_collection: int
    inputs_unfaithful: int
    filters_listings: bool
    def __init__(self, recorded_from: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., calls: _Optional[int] = ..., calls_not_recorded: _Optional[int] = ..., hours_without_recording: _Optional[int] = ..., groups: _Optional[int] = ..., groups_not_replayed: _Optional[int] = ..., inputs_replayed: _Optional[int] = ..., inputs_undetermined: _Optional[int] = ..., groups_without_collection: _Optional[int] = ..., inputs_unfaithful: _Optional[int] = ..., filters_listings: _Optional[bool] = ...) -> None: ...

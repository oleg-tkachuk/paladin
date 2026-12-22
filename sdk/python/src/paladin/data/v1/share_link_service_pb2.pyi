import datetime

from buf.validate import validate_pb2 as _validate_pb2
from google.api import field_behavior_pb2 as _field_behavior_pb2
from google.protobuf import duration_pb2 as _duration_pb2
from google.protobuf import timestamp_pb2 as _timestamp_pb2
from paladin.common.v1 import pagination_pb2 as _pagination_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf.internal import enum_type_wrapper as _enum_type_wrapper
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class ShareLinkState(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SHARE_LINK_STATE_UNSPECIFIED: _ClassVar[ShareLinkState]
    SHARE_LINK_STATE_ACTIVE: _ClassVar[ShareLinkState]
    SHARE_LINK_STATE_EXPIRED: _ClassVar[ShareLinkState]
    SHARE_LINK_STATE_EXHAUSTED: _ClassVar[ShareLinkState]
    SHARE_LINK_STATE_REVOKED: _ClassVar[ShareLinkState]
    SHARE_LINK_STATE_ORPHANED: _ClassVar[ShareLinkState]

class ShareLinkContentDisposition(int, metaclass=_enum_type_wrapper.EnumTypeWrapper):
    __slots__ = ()
    SHARE_LINK_CONTENT_DISPOSITION_UNSPECIFIED: _ClassVar[ShareLinkContentDisposition]
    SHARE_LINK_CONTENT_DISPOSITION_ATTACHMENT: _ClassVar[ShareLinkContentDisposition]
    SHARE_LINK_CONTENT_DISPOSITION_INLINE: _ClassVar[ShareLinkContentDisposition]
SHARE_LINK_STATE_UNSPECIFIED: ShareLinkState
SHARE_LINK_STATE_ACTIVE: ShareLinkState
SHARE_LINK_STATE_EXPIRED: ShareLinkState
SHARE_LINK_STATE_EXHAUSTED: ShareLinkState
SHARE_LINK_STATE_REVOKED: ShareLinkState
SHARE_LINK_STATE_ORPHANED: ShareLinkState
SHARE_LINK_CONTENT_DISPOSITION_UNSPECIFIED: ShareLinkContentDisposition
SHARE_LINK_CONTENT_DISPOSITION_ATTACHMENT: ShareLinkContentDisposition
SHARE_LINK_CONTENT_DISPOSITION_INLINE: ShareLinkContentDisposition

class ShareLink(_message.Message):
    __slots__ = ("name", "object", "version_id", "created_by", "create_time", "expire_time", "max_downloads", "downloads", "state", "revoke_time", "revoke_reason", "note", "content_disposition", "source_ip_cidr", "version_current")
    NAME_FIELD_NUMBER: _ClassVar[int]
    OBJECT_FIELD_NUMBER: _ClassVar[int]
    VERSION_ID_FIELD_NUMBER: _ClassVar[int]
    CREATED_BY_FIELD_NUMBER: _ClassVar[int]
    CREATE_TIME_FIELD_NUMBER: _ClassVar[int]
    EXPIRE_TIME_FIELD_NUMBER: _ClassVar[int]
    MAX_DOWNLOADS_FIELD_NUMBER: _ClassVar[int]
    DOWNLOADS_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    REVOKE_TIME_FIELD_NUMBER: _ClassVar[int]
    REVOKE_REASON_FIELD_NUMBER: _ClassVar[int]
    NOTE_FIELD_NUMBER: _ClassVar[int]
    CONTENT_DISPOSITION_FIELD_NUMBER: _ClassVar[int]
    SOURCE_IP_CIDR_FIELD_NUMBER: _ClassVar[int]
    VERSION_CURRENT_FIELD_NUMBER: _ClassVar[int]
    name: str
    object: str
    version_id: str
    created_by: str
    create_time: _timestamp_pb2.Timestamp
    expire_time: _timestamp_pb2.Timestamp
    max_downloads: int
    downloads: int
    state: ShareLinkState
    revoke_time: _timestamp_pb2.Timestamp
    revoke_reason: str
    note: str
    content_disposition: ShareLinkContentDisposition
    source_ip_cidr: _containers.RepeatedScalarFieldContainer[str]
    version_current: bool
    def __init__(self, name: _Optional[str] = ..., object: _Optional[str] = ..., version_id: _Optional[str] = ..., created_by: _Optional[str] = ..., create_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., expire_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., max_downloads: _Optional[int] = ..., downloads: _Optional[int] = ..., state: _Optional[_Union[ShareLinkState, str]] = ..., revoke_time: _Optional[_Union[datetime.datetime, _timestamp_pb2.Timestamp, _Mapping]] = ..., revoke_reason: _Optional[str] = ..., note: _Optional[str] = ..., content_disposition: _Optional[_Union[ShareLinkContentDisposition, str]] = ..., source_ip_cidr: _Optional[_Iterable[str]] = ..., version_current: _Optional[bool] = ...) -> None: ...

class CreateShareLinkRequest(_message.Message):
    __slots__ = ("object", "ttl", "max_downloads", "unlimited_downloads", "source_ip_cidr", "content_disposition", "note")
    OBJECT_FIELD_NUMBER: _ClassVar[int]
    TTL_FIELD_NUMBER: _ClassVar[int]
    MAX_DOWNLOADS_FIELD_NUMBER: _ClassVar[int]
    UNLIMITED_DOWNLOADS_FIELD_NUMBER: _ClassVar[int]
    SOURCE_IP_CIDR_FIELD_NUMBER: _ClassVar[int]
    CONTENT_DISPOSITION_FIELD_NUMBER: _ClassVar[int]
    NOTE_FIELD_NUMBER: _ClassVar[int]
    object: str
    ttl: _duration_pb2.Duration
    max_downloads: int
    unlimited_downloads: bool
    source_ip_cidr: _containers.RepeatedScalarFieldContainer[str]
    content_disposition: ShareLinkContentDisposition
    note: str
    def __init__(self, object: _Optional[str] = ..., ttl: _Optional[_Union[datetime.timedelta, _duration_pb2.Duration, _Mapping]] = ..., max_downloads: _Optional[int] = ..., unlimited_downloads: _Optional[bool] = ..., source_ip_cidr: _Optional[_Iterable[str]] = ..., content_disposition: _Optional[_Union[ShareLinkContentDisposition, str]] = ..., note: _Optional[str] = ...) -> None: ...

class CreateShareLinkResponse(_message.Message):
    __slots__ = ("share_link", "url")
    SHARE_LINK_FIELD_NUMBER: _ClassVar[int]
    URL_FIELD_NUMBER: _ClassVar[int]
    share_link: ShareLink
    url: str
    def __init__(self, share_link: _Optional[_Union[ShareLink, _Mapping]] = ..., url: _Optional[str] = ...) -> None: ...

class GetShareLinkRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

class ListShareLinksRequest(_message.Message):
    __slots__ = ("parent", "page", "collection", "object", "states")
    PARENT_FIELD_NUMBER: _ClassVar[int]
    PAGE_FIELD_NUMBER: _ClassVar[int]
    COLLECTION_FIELD_NUMBER: _ClassVar[int]
    OBJECT_FIELD_NUMBER: _ClassVar[int]
    STATES_FIELD_NUMBER: _ClassVar[int]
    parent: str
    page: _pagination_pb2.PageRequest
    collection: str
    object: str
    states: _containers.RepeatedScalarFieldContainer[ShareLinkState]
    def __init__(self, parent: _Optional[str] = ..., page: _Optional[_Union[_pagination_pb2.PageRequest, _Mapping]] = ..., collection: _Optional[str] = ..., object: _Optional[str] = ..., states: _Optional[_Iterable[_Union[ShareLinkState, str]]] = ...) -> None: ...

class ListShareLinksResponse(_message.Message):
    __slots__ = ("share_links", "page")
    SHARE_LINKS_FIELD_NUMBER: _ClassVar[int]
    PAGE_FIELD_NUMBER: _ClassVar[int]
    share_links: _containers.RepeatedCompositeFieldContainer[ShareLink]
    page: _pagination_pb2.PageResponse
    def __init__(self, share_links: _Optional[_Iterable[_Union[ShareLink, _Mapping]]] = ..., page: _Optional[_Union[_pagination_pb2.PageResponse, _Mapping]] = ...) -> None: ...

class RevokeShareLinkRequest(_message.Message):
    __slots__ = ("name",)
    NAME_FIELD_NUMBER: _ClassVar[int]
    name: str
    def __init__(self, name: _Optional[str] = ...) -> None: ...

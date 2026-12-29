"""An in-memory Paladin data plane for the tests of a program built on the SDK.

    with paladin.testing.FakePaladin() as fake:
        p = fake.connect()
        obj = paladin.upload(p.data, parent=str(fake.collection()), …)

It serves ObjectService (upload, complete, get, lookup, list, download,
delete), MultipartUploadService, ListParts included, PresignService
(RegenerateUploadUrl, PresignDownload) and StorageBootstrapService, with presigned URLs on its own storage, and
CapabilityService (Issue, Delegate, Revoke, Get, List) to the server's rules; every other
RPC answers Unimplemented, as a server that lacks it does. Like the server it
refuses a request any of whose strings holds a control character as INVALID_ARGUMENT
naming the field, then runs protovalidate on every request, both after
authentication, and checks
DeleteObject's ``resource_version``; ListObjects refuses a filter or an
ordering as Unimplemented rather than ignore it. It needs the ``testing``
extra, for protovalidate. Like the server it
binds every upload URL to the size and checksum the upload was registered
with — its storage refuses a PUT without exactly the signed headers, a body of
another length or SHA-256, or an overwrite — records that checksum on the
object, so a download verifies what it reads, and it answers Range and
If-Match requests. ``requests()`` lists the RPCs it
received, with their headers; ``storage_ops()`` the storage requests, and
``fail_storage`` answers them with a fault — an expired URL, a busy store;
``fail_rpc`` makes a procedure's next calls fail with a code as the server
sends it, and ``fail_rpc_if`` only the calls a test picks out by their
message, which ``requests()`` and ``calls()`` carry. With
``strict_auth=True`` it checks credentials as the server's data plane does,
accepting only those it issued that were not revoked, for the tenant the call
names, and holding a capability it issued to its planes, request ceiling and
caveats. It runs on the standard library's WSGI server on loopback, each
connection on its own thread.
"""

from __future__ import annotations

import base64
import hashlib
import io
import json
import secrets
import threading
import unicodedata
import uuid
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from functools import partial
from http import HTTPStatus
from socketserver import ThreadingMixIn
from types import TracebackType
from typing import TYPE_CHECKING, Any, TypeVar, cast
from urllib.parse import parse_qs, urlencode
from wsgiref.simple_server import WSGIRequestHandler, WSGIServer, make_server
from wsgiref.types import StartResponse, WSGIEnvironment

from connectrpc.code import Code
from connectrpc.errors import ConnectError
from connectrpc.method import IdempotencyLevel
from connectrpc.request import RequestContext
from google.protobuf import descriptor_pool, timestamp_pb2
from google.protobuf.message import Message

# googleapis-common-protos ships its messages without stubs.
from google.rpc import error_details_pb2  # pyright: ignore[reportMissingTypeStubs]
from google.type import money_pb2  # pyright: ignore[reportMissingTypeStubs]

from paladin import _control_text, _fake_biscuit
from paladin._connect_types import Context
from paladin.admin.v1 import capability_service_pb2
from paladin.admin.v1.capability_service_connect import (
    CapabilityServiceSync,
    CapabilityServiceWSGIApplication,
)
from paladin.auth import Op, Plane
from paladin.caveats import NO_BUDGET_CEILING, NO_REQUEST_CEILING, op_refusal
from paladin.client import (
    HEADER_API_TOKEN,
    HEADER_AUTHORIZATION,
    HEADER_CAPABILITY,
    HEADER_IDEMPOTENCY_KEY,
)
from paladin.common.v1 import error_reason_pb2, pagination_pb2, resource_pb2
from paladin.connect import Endpoints, Paladin, connect
from paladin.data.v1 import (
    multipart_service_pb2,
    object_service_pb2,
    presign_service_pb2,
    storage_bootstrap_service_pb2,
    types_pb2,
)
from paladin.data.v1.multipart_service_connect import (
    MultipartUploadServiceSync,
    MultipartUploadServiceWSGIApplication,
)
from paladin.data.v1.object_service_connect import ObjectServiceSync, ObjectServiceWSGIApplication
from paladin.data.v1.presign_service_connect import (
    PresignServiceSync,
    PresignServiceWSGIApplication,
)
from paladin.data.v1.storage_bootstrap_service_connect import (
    StorageBootstrapServiceSync,
    StorageBootstrapServiceWSGIApplication,
)
from paladin.errors import ERROR_DOMAIN, HEADER_SERVER_VERSION, LIMES_CODE_KEY, error_details
from paladin.names import (
    API_TOKEN_PREFIX,
    CollectionName,
    InvalidNameError,
    ObjectName,
    ObjectVersionName,
    object_resource,
)
from paladin.transfer import CHECKSUM_SHA256

if TYPE_CHECKING:  # annotations only: typing.Self is 3.11+
    from typing import Self

    from protovalidate import ValidationError, Validator, ViolationPb

REQ = TypeVar("REQ")
RES = TypeVar("RES")

DEFAULT_COLLECTION = "default"
DEFAULT_PUBLIC_COLLECTION = "public"
"""The collection ``public_collection`` names when given none."""
PUBLIC_CACHE_CONTROL = "public, max-age=31536000, immutable"
"""What the fake stores every public object with: the server's default for a
public collection."""
"""The collection ``collection()`` names."""
PART_SIZE = 5 << 20
"""The part size multipart uploads are told to use."""
DEFAULT_PAGE_SIZE = 100
"""The page ``list_objects`` answers when asked for none."""
SERVER_VERSION = "paladintest"
"""The release the fake names on every response, in ``HEADER_SERVER_VERSION``,
as the server names its own."""
TESTING_EXTRA_HINT = "paladin.testing needs the 'testing' extra: uv add 'paladin-sdk[testing]'"
"""What ``FakePaladin`` raises, as an ``ImportError``, without the extra."""
_VALIDATION_FAILED = "validation error"
"""How the server's answer to a request its contract's rules refuse begins."""
EXPIRED_BODY = "<Error><Code>AccessDenied</Code><Message>Request has expired</Message></Error>"
"""What S3 answers, with 403, for a presigned URL past its expiry."""
DEFAULT_DOWNLOAD_TTL = timedelta(minutes=15)
"""How long a ``presign_download`` URL lives when the request names no TTL:
the server's ``limits.presign.get_ttl``."""
MAX_PRESIGN_TTL = timedelta(hours=168)
"""The longest TTL a request may name: the server's ``limits.presign.max_ttl``.
A longer one is refused, not shortened."""

_LOOPBACK = "127.0.0.1"
_EPHEMERAL_PORT = 0
_STORAGE = "/storage/"
_PUBLIC = "/public/"
"""Where the fake serves public objects, as a store under a public bucket
policy does."""
_PUBLIC_KEY_BYTES = 16
"""The randomness in a public object's key, as the server draws it."""
_CACHE_CONTROL = "Cache-Control"
_PART = "part"
# Carries a download's Content-Disposition, as S3's presigned GET does.
_DISPOSITION_QUERY = "response-content-disposition"
_CONTENT_DISPOSITION = "Content-Disposition"
# expires_at as the server formats it: RFC 3339, UTC, whole seconds.
_RFC3339_UTC = "%Y-%m-%dT%H:%M:%SZ"
_OBJECTS_SEP = "/objects/"
_PUT = "PUT"
_GET = "GET"
_AVAILABLE = types_pb2.OBJECT_STATE_AVAILABLE
_PENDING = types_pb2.OBJECT_STATE_PENDING
_DELETED = types_pb2.OBJECT_STATE_DELETED
# The WSGI environ names a request header HTTP_<NAME>, with _ for -.
_HEADER_PREFIX = "HTTP_"
# Bounds of a bucket name, as the contract sets them.
_MIN_BUCKET_LEN = 3
_MAX_BUCKET_LEN = 63
# Headers a bound upload URL requires, as the real presigner signs them.
_CONTENT_LENGTH = "Content-Length"
_CONTENT_TYPE = "Content-Type"
_IF_NONE_MATCH = "If-None-Match"
_IF_MATCH = "If-Match"
_IF_NONE_MATCH_ANY = "*"
_CHECKSUM_SHA256_HEADER = "X-Amz-Checksum-Sha256"
# A base64 SHA-256 digest is 44 characters.
_SHA256_B64_LEN = 44


def _sha256(body: bytes) -> str:
    return base64.b64encode(hashlib.sha256(body).digest()).decode()


@dataclass(frozen=True)
class _Binding:
    """What one URL accepts: the body's exact length and SHA-256 and, for a
    whole object, its Content-Type and no overwrite."""

    size: int
    checksum: str
    content_type: str = ""
    no_overwrite: bool = False
    cache_control: str = ""

    def headers(self) -> dict[str, str]:
        h = {_CONTENT_LENGTH: str(self.size), _CHECKSUM_SHA256_HEADER: self.checksum}
        if self.content_type:
            h[_CONTENT_TYPE] = self.content_type
        if self.no_overwrite:
            h[_IF_NONE_MATCH] = _IF_NONE_MATCH_ANY
        if self.cache_control:
            h[_CACHE_CONTROL] = self.cache_control
        return h

    def refuses(self, environ: dict[str, Any], body: bytes) -> str:
        """Why a PUT breaks the binding; "" when it keeps it."""
        for name, want in self.headers().items():
            got = environ.get(_environ_key(name), "")
            if got != want:
                return f"signed header {name} is {got!r}, want {want!r}"
        if len(body) != self.size:
            return f"body is {len(body)} bytes, signed for {self.size}"
        if _sha256(body) != self.checksum:
            return "body's SHA-256 is not the signed one"
        return ""


# The server's object key rule (sdk/testdata/object_keys.json): at most
# _MAX_KEY_BYTES bytes of UTF-8 without control characters, in segments of at
# most _MAX_SEGMENT_BYTES separated by "/", none of them empty, "." or "..".
_KEY_SEP = "/"
_CURRENT_SEGMENT = "."
_PARENT_SEGMENT = ".."
_MAX_KEY_BYTES = 731
"""The server's storagepath.MaxKeyBytes: S3's 1024-byte path less the tenant
id, the longest collection segment and two separators."""
_MAX_SEGMENT_BYTES = 255
"""The server's storagepath.MaxSegmentBytes: the longest file name a
filer-backed store takes."""
_CONTROL_CATEGORY = "Cc"
"""The Unicode category of a control character, which no key may hold."""
_SURROGATE_CATEGORY = "Cs"
"""The Unicode category of a lone surrogate, which no UTF-8 encodes."""
_KEY_RULE = (
    f"an object key is at most {_MAX_KEY_BYTES} bytes of UTF-8 without control characters, "
    f'in segments of at most {_MAX_SEGMENT_BYTES} bytes separated by "/", '
    'none of them empty, "." or ".."'
)


def _key_refusal(key: str) -> str:
    """Why the server refuses ``key`` where an object is created, or "" when
    it stores an object under it."""
    if any(unicodedata.category(c) == _SURROGATE_CATEGORY for c in key):
        return "it is not valid UTF-8"
    size = len(key.encode())
    if size > _MAX_KEY_BYTES:
        return f"it is {size} bytes, over the limit of {_MAX_KEY_BYTES}"
    if any(unicodedata.category(c) == _CONTROL_CATEGORY for c in key):
        return "it holds a control character"
    if key.startswith(_KEY_SEP):
        return 'it starts with "/"'
    if key.endswith(_KEY_SEP):
        return 'it ends with "/"'
    for segment in key.split(_KEY_SEP):
        if segment == "":
            return "it holds an empty segment"
        if segment == _CURRENT_SEGMENT:
            return 'it holds a "." segment'
        if segment == _PARENT_SEGMENT:
            return 'it holds a ".." segment'
        segment_size = len(segment.encode())
        if segment_size > _MAX_SEGMENT_BYTES:
            return f"it holds a segment of {segment_size} bytes, over the limit of {_MAX_SEGMENT_BYTES}"
    return ""


def _environ_key(header: str) -> str:
    """Where WSGI puts a request header."""
    upper = header.upper().replace("-", "_")
    return upper if upper in ("CONTENT_LENGTH", "CONTENT_TYPE") else _HEADER_PREFIX + upper


# The server's answers to the versioning calls (ADR-0054), word for word, so
# a test matching one passes against both.
_MSG_KEY_TAKEN = "an object already exists at this key in the collection"
_MSG_VERSION_NOT_IN_FLIGHT = "the version is not an upload of this object in flight"
_MSG_VERSION_NOT_OF_OBJECT = "version does not belong to the named object"
_MSG_NOT_UPLOADED = "object not uploaded yet"
_MSG_ETAG_MISMATCH = "etag mismatch"
_MSG_VERSION_CHECKSUM = "checksum_value differs from the checksum the object was registered with"
_MSG_VERSION_OBJECT_GONE = "the object is not available; its new version cannot be completed"
_MSG_NO_VERSION_BYTES = "the object has no version by that id with bytes to read"
_MSG_VERSION_NOT_FOUND = "object version not found"
_MSG_OBJECT_NOT_FOUND = "object not found"
_MSG_MALFORMED_TOKEN = "page_token: malformed page token"
_MSG_RV_REQUIRED = "resource_version is required"
_MSG_VERSION_TRASHED = "the object is in the trash; restore it with RestoreObject first"
_MSG_VERSION_IS_MARKER = "the version is a delete marker; RestoreObject drops it"
_MSG_VERSION_NO_BYTES = "the version has no bytes of its own to restore"
_MSG_LAST_VERSION = (
    "the version is the object's last one with bytes; delete the object with DeleteObject"
)

_VERSION_QUERY = "version"
"""The query parameter naming the version a storage URL reads or writes."""
_VERSIONS_SEP = "/versions/"
_DEFAULT_VERSION_PAGE_SIZE = 50
_MAX_VERSION_PAGE_SIZE = 1000
"""The server's page of versions: a size outside 1.._MAX_VERSION_PAGE_SIZE
reads as _DEFAULT_VERSION_PAGE_SIZE."""
_VERSION_CURSOR_SEP = "/"
"""Joins a page token's created_at and version id."""


def _version_id(value: str) -> str:
    """``value`` as a version id, refused as the server refuses one that is
    not a UUID."""
    try:
        return str(uuid.UUID(value))
    except ValueError as err:
        raise ConnectError(Code.INVALID_ARGUMENT, f"version_id: not a version id: {err}") from err


@dataclass
class _Version:
    """One version of an object: promoted, with the bytes it keeps (a delete
    marker keeps none), or an upload in flight."""

    msg: object_service_pb2.ObjectVersion
    seq: int
    """Orders versions made within one clock tick."""
    body: bytes | None = None
    put: bytes | None = None
    """What the version's PUT stored, before its completion."""
    bound: _Binding | None = None
    replaces: bool = False
    """An upload with replace_existing to a collection with versioning off:
    its promote deletes the version it replaces."""
    promoted: bool = False


def _require_checksum(value: str) -> None:
    if len(value) != _SHA256_B64_LEN:
        raise ConnectError(Code.INVALID_ARGUMENT, "checksum_value must be a base64 SHA-256")


def _etag(body: bytes) -> str:
    return hashlib.md5(body, usedforsecurity=False).hexdigest()


@dataclass
class _Object:
    msg: types_pb2.Object
    body: bytes | None = None
    put: bytes | None = None
    bound: _Binding | None = None
    cache_control: str = ""
    """What a public object is stored with; "" elsewhere."""
    committed_at: datetime | None = None
    """When the bytes the object reads as were committed."""
    versions: list[_Version] = field(default_factory=list[_Version])
    """Its promoted versions, oldest first."""
    current: str = ""
    """The id of the version it reads as; "" while it has none."""
    pending: dict[str, _Version] = field(default_factory=dict[str, _Version])
    """The uploads of new versions in flight, by id."""


@dataclass(frozen=True)
class Request:
    """One RPC the fake received."""

    procedure: str
    """The RPC, ``/paladin.data.v1.ObjectService/GetObject``."""
    headers: dict[str, str]
    """What the client sent, by lower-case name: credentials, the idempotency
    key, the User-Agent."""
    message: Message | None = None
    """The request message, e.g. a ``GetObjectRequest``: a copy, so changing
    it changes nothing in the fake."""

    def _copy(self) -> Request:
        message = _copy_message(self.message) if self.message is not None else None
        return Request(self.procedure, dict(self.headers), message)


def _copy_message[M: Message](message: M) -> M:
    out = type(message)()
    out.CopyFrom(message)
    return out


@dataclass(frozen=True)
class StorageOp:
    """One request the fake's storage received."""

    method: str
    path: str
    """The presigned URL's path and query, ``/storage/{id}?part=2``."""


StorageFault = Callable[[StorageOp], "tuple[int, str] | None"]
"""Decides a storage request's answer before the fake does: None lets the fake
answer it, a ``(status, body)`` is answered instead — an expired URL, a busy
store, a refused part."""


@dataclass
class _Multipart:
    name: str
    size: int
    parts: dict[int, bytes] = field(default_factory=dict[int, bytes])
    bindings: dict[int, _Binding] = field(default_factory=dict[int, _Binding])
    version: str = ""
    """The id of the new version the session uploads; "" when it uploads the
    object itself."""


_CAPABILITY_SERVICE = capability_service_pb2.DESCRIPTOR.services_by_name[
    "CapabilityService"
].full_name
"""CapabilityService's full name, as the server's generated code names it."""


_SERVED_SERVICES = (
    "paladin.data.v1.ObjectService",
    "paladin.data.v1.MultipartUploadService",
    "paladin.data.v1.PresignService",
    "paladin.data.v1.StorageBootstrapService",
    _CAPABILITY_SERVICE,
)
"""The services the fake mounts; ``fail_rpc`` takes a procedure of any of them,
one the fake answers UNIMPLEMENTED included."""

_SERVER_REASON: dict[Code, int] = {
    Code.NOT_FOUND: error_reason_pb2.ERROR_REASON_NOT_FOUND,
    Code.ABORTED: error_reason_pb2.ERROR_REASON_VERSION_CONFLICT,
    Code.ALREADY_EXISTS: error_reason_pb2.ERROR_REASON_ALREADY_EXISTS,
    Code.INVALID_ARGUMENT: error_reason_pb2.ERROR_REASON_INVALID_ARGUMENT,
    Code.PERMISSION_DENIED: error_reason_pb2.ERROR_REASON_PERMISSION_DENIED,
    Code.FAILED_PRECONDITION: error_reason_pb2.ERROR_REASON_FAILED_PRECONDITION,
    Code.UNAUTHENTICATED: error_reason_pb2.ERROR_REASON_UNAUTHENTICATED,
}
"""The ``ErrorInfo`` reason the server attaches to a code, from the canonical
table in backend/internal/api/apiutil/errmap.go; a code missing here —
UNAVAILABLE, DATA_LOSS, INTERNAL — carries none."""


def _served(procedure: str) -> bool:
    """Whether ``procedure`` is an RPC of a service the fake mounts."""
    service, sep, method = procedure.removeprefix("/").partition("/")
    if not sep or service not in _SERVED_SERVICES:
        return False
    found = descriptor_pool.Default().FindServiceByName(service)
    return method in found.methods_by_name


RequestMatch = Callable[[Message], bool]
"""Picks the calls ``fail_rpc_if`` fails and ``calls`` returns, by their request
message: an object's name, a collection."""


@dataclass(eq=False)
class _RPCFault:
    """One failure ``fail_rpc`` or ``fail_rpc_if`` set: the code, which calls
    it takes — every one when ``match`` is None — and how many more it
    answers."""

    code: Code
    match: RequestMatch | None
    remaining: int


class _Calls:
    """The interceptor every served RPC passes: it records the call, checks
    its credentials under ``strict_auth``, then raises what ``fail_rpc`` set
    for it."""

    def __init__(self, fake: FakePaladin) -> None:
        self._fake = fake

    def intercept_unary_sync(
        self,
        call_next: Callable[[REQ, RequestContext[REQ, RES]], RES],
        request: REQ,
        ctx: RequestContext[REQ, RES],
    ) -> RES:
        # Every request the fake serves is a contract message.
        message = cast(Message, request)
        method = ctx.method
        procedure = f"/{method.service_name}/{method.name}"
        headers = dict(ctx.request_headers.items())
        self._fake._record(Request(procedure, headers, _copy_message(message)))
        if self._fake.strict_auth:
            self._fake._authenticate(procedure, headers, message)
        # After authentication and before validation, as the server's
        # interceptor chain runs them.
        _refuse_control_text(message)
        self._fake._validate(message)
        err = self._fake._take_rpc_fault(procedure, message)
        if err is not None:
            raise err
        return self._fake._memoise(procedure, request, ctx, call_next)


# ─── Strict auth ──────────────────────────────────────────────────────────────

_API_TOKEN_PREFIX = API_TOKEN_PREFIX
"""An API token carries the server's prefix, so a client tells it from a
bearer token as it does against the server."""
_BEARER_TOKEN_PREFIX = "paladintest_jwt_"
_CAPABILITY_PREFIX = "paladintest_cap_"
_BEARER_SCHEME = "Bearer "
_CAPABILITY_SCHEME = "capability "
# Fields of a request message that name a resource, whose tenant a credential
# must hold; and the one that names a multipart upload.
_NAMING_FIELDS = ("name", "parent")
_UPLOAD_ID_FIELD = "upload_id"

# The server's answers to a credential it refuses, word for word.
_MISSING_AUTHORIZATION = "missing Authorization header"
_EXPECTED_BEARER = "expected Bearer token"
_EMPTY_TOKEN = "empty token"
_JWT_MALFORMED = "malformed bearer token"
_JWT_EXPIRED = "bearer token expired"
_API_TOKEN_NOT_FOUND = "API token not found"
_API_TOKEN_REVOKED = "API token revoked"
_CAPABILITY_UNKNOWN = "The access token is invalid"
"""The server's words for a capability it did not issue: the title of its
library's problem, as for every refusal of the library's
(sdk/testdata/unknown_capabilities.json)."""
_TENANT_MISMATCH = "URL tenant does not match token tenant"
_NAMES_SPAN_TENANTS = "resource names in one request must name the same tenant"
_UPLOAD_TENANT_MISMATCH = "tenant mismatch"
_KEY_REUSED = (
    "idempotency: this Idempotency-Key was already used for a different request to this method; "
    "use a new key for a new request"
)


@dataclass
class _Credential:
    """One the fake issued: its kind (its prefix), its tenant, and whether it
    was revoked; for one CapabilityService issued, the capability it presents
    and whether it is that capability's Biscuit."""

    prefix: str
    tenant: str
    revoked: bool = False
    capability: str = ""
    biscuit: bool = False


def _api_token(x_header: str, authz: str) -> str:
    """The API token a call carries: the X-header, else a bearer
    Authorization with the API token prefix; "" when it carries none."""
    if x_header.startswith(_API_TOKEN_PREFIX):
        return x_header
    token = authz.removeprefix(_BEARER_SCHEME)
    return token if token != authz and token.startswith(_API_TOKEN_PREFIX) else ""


def _capability_token(x_header: str, authz: str) -> str:
    """The capability a call carries: the X-header, else an Authorization
    with the capability scheme; "" when it carries none."""
    if x_header:
        return x_header
    token = authz.removeprefix(_CAPABILITY_SCHEME)
    return token.strip() if token != authz else ""


def _tenant_of(name: str) -> str | None:
    """The tenant a resource name or a collection names."""
    for parse in (ObjectName.parse, CollectionName.parse):
        try:
            parsed = parse(name)
        except InvalidNameError:
            continue
        collection = parsed.collection if isinstance(parsed, ObjectName) else parsed
        return collection.tenant
    return None


# ─── A capability's caveats ──────────────────────────────────────────────────
#
# What ``strict_auth`` checks of a capability that CapabilityService issued or
# delegated, as the server does (its Go fake holds the same rules through limes
# itself): the plane its audience names, before its revocation; its request
# ceiling and its ancestors', once it is verified; and each call's operation and
# resource, in the RPC, after what it looks up. Every refusal is the server's
# code, ErrorInfo reason and message; sdk/testdata/capability_refusals.json
# holds this fake, the Go one and the server to the same answers. The budget is
# not counted: the server charges a request only when the deployment sets a
# price per request, which it does not by default. A capability from
# ``issue_capability`` carries no caveats and is checked as before.

_DATA_PROCEDURES = "/paladin.data.v1."

#: The calls that sign a new URL whatever key they carry, as on the server.
_PRESIGNS = frozenset(
    {
        "/paladin.data.v1.ObjectService/DownloadObject",
        "/paladin.data.v1.PresignService/PresignDownload",
        "/paladin.data.v1.MultipartUploadService/PresignPart",
    }
)
_ADMIN_PROCEDURES = "/paladin.admin.v1."

_READ_OPS = frozenset({str(Op.GET), str(Op.LIST), str(Op.OBJECT_PRESIGN)})
"""The operations that only read: limes's own get and list, and the server's
object:presign, whose URL's own operation is asserted beside it. Any other
writes, and only a write needs an idempotency key."""

_NO_RESOURCE = ""
"""The resource of an operation bound to none, which a resource-restricted
capability refuses."""

# What the server tells a caller of a limes refusal: the fixed title of the
# library's problem, never the library's own words, which name resources and
# ids and are for the server's log (limes docs/errors.md).
_TITLE_TOKEN_INVALID = "The access token is invalid"
_TITLE_NOT_ALLOWED = "The token does not allow this request"
_TITLE_LIMIT_EXHAUSTED = "The token's request or budget limit is exhausted"
_TITLE_DELEGATION_TOO_WIDE = "The delegation asks for more than its parent holds"
_TITLE_NOT_FOUND = "Not found"
_TITLE_INVALID_REQUEST = "The request is invalid"
_TITLE_LEASE_NOT_FOUND = "The capability holds no lease"
_TITLE_LEASE_NESTED = "An ancestor of the capability holds a lease"

# limes's detail of a lease of nothing, which the server tells after its title.
_DETAIL_LEASE_OF_NOTHING = "lease of no amount and no requests"

# What joins a limes problem's title to its detail, as the server joins them
# (backend/internal/auth capabilityMessage).
_PROBLEM_DETAIL_SEPARATOR = ": "

# limes's detail of a delegation wider than its parent, by the rule it broke
# (limes delegate.go): which part of the request was refused, no value of it.
# sdk/testdata/delegation_details.json holds them to the library.
_DELEGATION_DETAILS = {
    "audience": "the audience is wider than the parent's",
    "starts_before": "it starts before the parent",
    "tenant": "it names another tenant than the parent",
    "key_bound": "the parent is bound to a key and it is not",
    "op": "an op is not among the parent's",
    "resources_unrestricted": "the parent restricts resources and it does not",
    "resource_prefix": "a resource prefix is not under the parent's",
    "resource_uri": "a resource URI is not among the parent's",
    "tainted_read": "it allows tainted reads and the parent does not",
    "idempotency_key": "it drops the parent's idempotency key requirement",
}

# The limes code of a delegation wider than its parent.
_LIMES_DELEGATION_TOO_WIDE = "delegation_too_wide"

# limes's reading of a resource's segments (resource.go hasDotSegment).
_DOT_SEGMENTS = frozenset({".", ".."})
_DOT_ENCODED = "%2e"
_PATH_PARAMETERS = ";"
_PATH_PARAMETERS_ENCODED = "%3b"
_SEGMENT_SEPARATORS = (("%2f", "/"), ("\\", "/"), ("%5c", "/"))
_CONSUMER_DECODES = 2
_PERCENT = "%"
_HEX_DIGITS = 2


def _object_resource(tenant: str, collection: str, key: str) -> str:
    """The resource an object is to a capability: the server's
    object://<tenant>/<collection segment>/<key>, its collection's prefix for
    an empty key."""
    return object_resource(tenant, collection, key)


def _plane_of(procedure: str) -> str | None:
    """The plane whose verifier checks a capability presented to
    ``procedure``; None for one no capability verifier stands in front of."""
    if procedure.startswith(_DATA_PROCEDURES):
        return str(Plane.DATA)
    if procedure.startswith(_ADMIN_PROCEDURES):
        return str(Plane.ADMIN)
    return None


def _counts_request(procedure: str) -> bool:
    """Whether a call of ``procedure`` spends the presented capability's
    request limit, as the server counts it: every call but one of
    CapabilityService, which manages capabilities rather than working under
    them."""
    service, _, _ = procedure.removeprefix("/").partition("/")
    return service != _CAPABILITY_SERVICE


def _percent_decode(s: str) -> str:
    """Every well-formed %XX in ``s`` decoded, any other % kept, as limes
    decodes it — a %XX ending the string included only with a byte after it."""
    out = bytearray()
    raw = s.encode()
    i = 0
    while i < len(raw):
        if raw[i : i + 1] == _PERCENT.encode() and i + _HEX_DIGITS < len(raw):
            try:
                out.append(int(raw[i + 1 : i + 1 + _HEX_DIGITS].decode(), 16))
                i += 1 + _HEX_DIGITS
                continue
            except ValueError:
                pass
        out.append(raw[i])
        i += 1
    return out.decode(errors="surrogateescape")


def _has_dot_segment(s: str) -> bool:
    """Whether ``s`` has a "." or ".." segment as limes reads it: %2e as a dot,
    every separator spelling as a "/", a segment up to its path parameters, in
    ``s`` and after each of up to two percent-decodings."""
    for decoding in range(_CONSUMER_DECODES + 1):
        lowered = s.lower()
        for spelled, slash in _SEGMENT_SEPARATORS:
            lowered = lowered.replace(spelled, slash)
        for seg in lowered.split("/"):
            seg = seg.replace(_PATH_PARAMETERS_ENCODED, _PATH_PARAMETERS)
            seg = seg.split(_PATH_PARAMETERS, 1)[0]
            if seg.replace(_DOT_ENCODED, ".") in _DOT_SEGMENTS:
                return True
        if decoding < _CONSUMER_DECODES:
            s = _percent_decode(s)
    return False


def _match_resource(prefix: str, uri: str) -> bool:
    """Whether ``prefix`` reaches ``uri``, at a "/" segment boundary."""
    if not prefix or not uri.startswith(prefix) or _has_dot_segment(uri):
        return False
    if len(uri) == len(prefix) or prefix.endswith("/"):
        return True
    return uri[len(prefix)] == "/"


def _allows_resource(caveats: capability_service_pb2.CapabilityCaveats, uri: str) -> bool:
    """Whether ``uri`` is within the caveats' resources: any when they name
    none, otherwise an exact URI or a covering prefix, never an empty one or
    one with a dot segment."""
    if not caveats.resource_prefixes and not caveats.resource_uris:
        return True
    if not uri or _has_dot_segment(uri):
        return False
    return uri in caveats.resource_uris or any(
        _match_resource(p, uri) for p in caveats.resource_prefixes
    )


_CAPABILITY_REASON_PREFIX = "ERROR_REASON_CAPABILITY_"
"""Starts every capability refusal's ErrorReason; the rest, in lower case, is
its limes code, as the server derives one from the other."""


def _capability_refusal(
    code: Code,
    reason: error_reason_pb2.ErrorReason.ValueType,
    message: str,
    limes: str | None = None,
) -> ConnectError:
    """The server's refusal of a capability: ``code``, ``message``, and an
    ErrorInfo naming ``reason`` and, for a refusal of the capability library's,
    its limes code: ``limes`` when the reason names another, else the
    reason's own."""
    name = error_reason_pb2.ErrorReason.Name(reason)
    info = error_details_pb2.ErrorInfo(reason=name, domain=ERROR_DOMAIN)
    if limes is not None:
        info.metadata[LIMES_CODE_KEY] = limes
    elif name.startswith(_CAPABILITY_REASON_PREFIX):
        info.metadata[LIMES_CODE_KEY] = name.removeprefix(_CAPABILITY_REASON_PREFIX).lower()
    return ConnectError(code, message, error_details([info]))


# The server's refusals of a presented capability's lease call, word for word.
_LEASE_BY_COPY = (
    "the presented capability is a Biscuit copy, which cannot lease;"
    " present the capability it was attenuated from"
)
_LEASE_WITHOUT_SHARE = (
    "the presented capability does not allow share, which leasing for a capability requires"
)
_LEASE_NOT_BELOW = (
    "the presented capability leases only for itself or a capability delegated from it"
)

# The limes codes the lease calls answer with: limes's own, as the server
# names them in its ErrorInfo.
_LIMES_NOT_FOUND = "not_found"
_LIMES_INVALID_REQUEST = "invalid_request"
_LIMES_LEASE_NESTED = "lease_nested"
_LIMES_LEASE_NOT_FOUND = "lease_not_found"
_LIMES_LEASE_REQUESTS_EXHAUSTED = "lease_requests_exhausted"


def _limes_refusal(code: Code, limes: str, message: str) -> ConnectError:
    """The server's answer to a limes error that names no capability reason:
    ``code``, ``message``, and an ErrorInfo naming the limes code alone."""
    info = error_details_pb2.ErrorInfo(domain=ERROR_DOMAIN)
    info.metadata[LIMES_CODE_KEY] = limes
    return ConnectError(code, message, error_details([info]))


def _nanos(m: money_pb2.Money) -> int:
    """``m`` in nanos, exactly."""
    return m.units * _NANOS_PER_UNIT + m.nanos


def _unknown_capability() -> ConnectError:
    """The server's refusal of a capability it did not issue: its verifier's
    code and reason."""
    return _capability_refusal(
        Code.UNAUTHENTICATED,
        error_reason_pb2.ERROR_REASON_CAPABILITY_INVALID_TOKEN,
        _CAPABILITY_UNKNOWN,
    )


def _revoked_capability() -> ConnectError:
    """The server's refusal of a capability revoked since it was issued: its
    verifier's title, reason and code."""
    return _capability_refusal(
        Code.UNAUTHENTICATED,
        error_reason_pb2.ERROR_REASON_CAPABILITY_REVOKED,
        _TITLE_TOKEN_INVALID,
    )


def _audience_refusal(audience: Iterable[str], plane: str) -> ConnectError | None:
    """The verifier's refusal of a capability whose audience does not name
    ``plane``; None when it does."""
    names = list(audience)
    if plane in names:
        return None
    return _capability_refusal(
        Code.UNAUTHENTICATED,
        error_reason_pb2.ERROR_REASON_CAPABILITY_AUDIENCE_MISMATCH,
        _TITLE_TOKEN_INVALID,
    )


def _caveat_refusal(
    caveats: capability_service_pb2.CapabilityCaveats,
    op: str,
    resource: str,
    has_idempotency_key: bool,
) -> ConnectError | None:
    """limes's check of ``op`` on ``resource`` against the caveats, in its
    order — the operation, the resource, the idempotency key a write needs;
    None when it passes."""
    if op not in caveats.ops:
        return _capability_refusal(
            Code.PERMISSION_DENIED,
            error_reason_pb2.ERROR_REASON_CAPABILITY_OP_NOT_ALLOWED,
            _TITLE_NOT_ALLOWED,
        )
    if not _allows_resource(caveats, resource):
        return _capability_refusal(
            Code.PERMISSION_DENIED,
            error_reason_pb2.ERROR_REASON_CAPABILITY_RESOURCE_NOT_ALLOWED,
            _TITLE_NOT_ALLOWED,
        )
    if caveats.idempotency_key_required and op not in _READ_OPS and not has_idempotency_key:
        return _capability_refusal(
            Code.PERMISSION_DENIED,
            error_reason_pb2.ERROR_REASON_CAPABILITY_IDEMPOTENCY_KEY_REQUIRED,
            _TITLE_NOT_ALLOWED,
        )
    return None


def _admits_request(caveats: capability_service_pb2.CapabilityCaveats, count: int) -> bool:
    """Whether a capability with ``caveats`` admits its ``count``-th request."""
    if caveats.WhichOneof("request_ceiling") != "max_requests":
        return True
    return count <= caveats.max_requests


_CONNECTION_BACKLOG = 128
"""Connections the fake queues before it accepts them: room for every test of
a suite sharing one fake to call at once. The standard library's default, 5,
resets the rest."""


class _ThreadingServer(ThreadingMixIn, WSGIServer):
    """Serves each connection on its own thread, so callers sharing the fake
    are not queued behind one another; the fake's state is behind its lock."""

    daemon_threads = True
    request_queue_size = _CONNECTION_BACKLOG


class _Quiet(WSGIRequestHandler):
    def log_message(self, format: str, *args: object) -> None:
        return None


# ─── CapabilityService ────────────────────────────────────────────────────────
#
# Issue, Delegate, Revoke, Get and List, to the server's rules where a consumer's
# tests meet them: an operation the server refuses — a bare "presign" — is
# INVALID_ARGUMENT; a capability is answered with a Biscuit unless it is bound
# to a key (KEY_BOUND) or valid only from a later not_before (NOT_YET_VALID),
# share or no share; require_biscuit refuses the others before anything is
# issued; Delegate narrows only the capability presented in the capability
# header, which must allow share, be the parent_id named and not be a Biscuit
# copy, and grants no operation the parent lacks. The fake checks only that:
# its token is its own credential; its Biscuit is a real one with the
# biscuit extra (_fake_biscuit), which ``attenuate`` narrows, and a stand-in
# without it; of the lifetime it checks only that a not_before falls before
# the expiry, and that a narrowed copy has not outlived its own. Under strict_auth a call is held to the capability's
# planes, request ceiling and caveats (above); its copy quota is not counted.

DEFAULT_CAPABILITY_TTL = timedelta(minutes=15)
"""How long a capability lives when Issue names no TTL: the server's
``capability.default_ttl``."""
DEFAULT_LEASE_TTL = timedelta(minutes=5)
"""How long a lease lasts when Lease names no TTL: limes's
``meter.DefaultLeaseTTL``."""
_NANOS_PER_UNIT = 1_000_000_000
"""Nanos in one unit of a ``google.type.Money``."""
_BISCUIT_PREFIX = "paladintest_biscuit_"
"""Marks the fake's stand-in for a capability's Biscuit, without the biscuit
extra."""
_CAPABILITY_ISSUER = "paladintest"

# The server's answers, word for word, where the fake gives them.
_NO_REQUEST_CEILING = NO_REQUEST_CEILING
_NO_BUDGET_CEILING = NO_BUDGET_CEILING
_ISSUE_ELSEWHERE = (
    "issuing a capability for another tenant requires platform.admin or platform.capability-issuer"
)
_NOT_PRESENTED = (
    f"delegation narrows a presented capability; send it in the {HEADER_CAPABILITY} header"
)
_NOT_OWN_PARENT = "parent_id must be the id of the presented capability"
_BISCUIT_DELEGATES = (
    "the presented capability is a Biscuit copy, which cannot delegate; attenuate it instead"
)
_BISCUIT_REFUSALS = {
    capability_service_pb2.BISCUIT_STATUS_KEY_BOUND: "it is bound to a key, and only its holder can prove it; present the token",
    capability_service_pb2.BISCUIT_STATUS_NOT_YET_VALID: "it is valid only from a later not_before",
}
"""Why, for ``require_biscuit``, each status leaves a capability without its
Biscuit, as the server says it."""
_LIST_ELSEWHERE = (
    "listing another tenant's capabilities requires platform.admin or platform.capability-issuer"
)
_ASCENDING_CURSOR = "paladintest_asc_"
_DESCENDING_CURSOR = "paladintest_desc_"
"""Prefixes of List's page tokens, by the order each was handed out for: a
token of the other order is refused, as the server refuses one."""
_CURSOR_SEPARATOR = "_"
"""Ends a page token's filters, before the id it resumes after."""
DEFAULT_LIST_LIMIT = 50
"""List's page size when the request names none: limes's ``DefaultListLimit``."""
MAX_LIST_LIMIT = 500
"""The largest page List serves: limes's ``MaxListLimit``."""
_ACTIVE = capability_service_pb2.CAPABILITY_DISPOSITION_ACTIVE
_EXPIRED = capability_service_pb2.CAPABILITY_DISPOSITION_EXPIRED
_REVOKED = capability_service_pb2.CAPABILITY_DISPOSITION_REVOKED


@dataclass
class _CapabilityRecord:
    """One capability the fake issued: its message, its token and Biscuit, and
    the capabilities delegated from it."""

    msg: capability_service_pb2.Capability
    credentials: list[str]
    children: list[str] = field(default_factory=list[str])
    revocation: capability_service_pb2.CapabilityRevocation | None = None
    """Its own revocation entry, the first one written; None while it has none."""
    requests: int = 0
    """How many requests it was presented to, an ancestor counting its
    descendants', as the server counts them against a ceiling."""
    reserved_requests: int = 0
    """How many requests the open lease on it, or below it, holds and has not
    yet counted on it: its ceiling admits a request only with room for
    these too."""

    @property
    def requests_used(self) -> int:
        """The requests its ceiling is held to: those made and those a lease
        holds."""
        return self.requests + self.reserved_requests


@dataclass(frozen=True)
class _Presented:
    """The capability a call carries, as CapabilityService issued it, and a
    copy's narrowing of it; None for the capability's own token or Biscuit."""

    rec: _CapabilityRecord
    narrowed: _fake_biscuit.Grant | None = None

    @property
    def audience(self) -> Sequence[str]:
        return self.narrowed.audience if self.narrowed is not None else self.rec.msg.audience

    @property
    def caveats(self) -> capability_service_pb2.CapabilityCaveats:
        """What a call is checked against: a copy's, narrowed, or the
        capability's own."""
        if self.narrowed is None:
            return self.rec.msg.caveats
        c = capability_service_pb2.CapabilityCaveats()
        c.CopyFrom(self.rec.msg.caveats)
        del c.ops[:], c.resource_prefixes[:], c.resource_uris[:]
        c.ops.extend(self.narrowed.ops)
        c.resource_prefixes.extend(self.narrowed.resource_prefixes)
        c.resource_uris.extend(self.narrowed.resource_uris)
        return c


def _grant_of(c: capability_service_pb2.Capability) -> _fake_biscuit.Grant:
    """What capability ``c`` allows, for a copy of its Biscuit to narrow."""
    return _fake_biscuit.Grant(
        ops=list(c.caveats.ops),
        resource_prefixes=list(c.caveats.resource_prefixes),
        resource_uris=list(c.caveats.resource_uris),
        audience=list(c.audience),
        expires_at=c.expires_at.ToDatetime(tzinfo=UTC),
    )


def _check_ops(ops: Iterable[str]) -> None:
    """Raise the server's refusal of an operation in ``ops``. Caveats that
    name none are refused before, by the contract's own rule."""
    for op in ops:
        refusal = op_refusal(op)
        if refusal is not None:
            raise _with_reason(Code.INVALID_ARGUMENT, refusal)


def _biscuit_status(
    jkt: str, nbf: datetime | None, now: datetime
) -> capability_service_pb2.BiscuitStatus:
    """The server's: a key-bound capability and one valid only later go
    without a Biscuit; its ops play no part."""
    if jkt:
        return capability_service_pb2.BISCUIT_STATUS_KEY_BOUND
    if nbf is not None and nbf > now:
        return capability_service_pb2.BISCUIT_STATUS_NOT_YET_VALID
    return capability_service_pb2.BISCUIT_STATUS_ISSUED


def _require_biscuit(status: capability_service_pb2.BiscuitStatus) -> None:
    """``require_biscuit``'s refusal of a capability ``status`` leaves without
    its Biscuit."""
    if status != capability_service_pb2.BISCUIT_STATUS_ISSUED:
        name = capability_service_pb2.BiscuitStatus.Name(status)
        raise _refusal(
            Code.FAILED_PRECONDITION,
            f"require_biscuit: the capability cannot be sealed as a Biscuit ({name}): {_BISCUIT_REFUSALS[status]}",
            error_reason_pb2.ERROR_REASON_BISCUIT_UNAVAILABLE,
        )


def _not_before(
    request: capability_service_pb2.CapabilityServiceIssueRequest
    | capability_service_pb2.CapabilityServiceDelegateRequest,
) -> datetime | None:
    """The request's ``not_before``, None when it names none."""
    if not request.HasField("not_before"):
        return None
    return request.not_before.ToDatetime(tzinfo=UTC)


def _wider_than(
    parent: capability_service_pb2.Capability,
    child: capability_service_pb2.Capability,
    child_from: datetime,
) -> str | None:
    """limes's detail of how ``child``, valid from ``child_from``, is wider
    than ``parent``, by limes.Narrows' rule — None when it is not: a plane, an earlier start,
    another tenant, an op, a resource, tainted reads or an idempotency key
    the parent does not allow. The ceilings the fake counts itself are left
    to it; the expiry is cut to the parent's before this is asked."""
    return _DELEGATION_DETAILS[rule] if (rule := _wider_rule(parent, child, child_from)) else None


def _wider_rule(
    parent: capability_service_pb2.Capability,
    child: capability_service_pb2.Capability,
    child_from: datetime,
) -> str | None:
    """The rule of ``_DELEGATION_DETAILS`` ``child`` breaks, in limes's order."""
    if set(child.audience) - set(parent.audience):
        return "audience"
    parent_from = (
        parent.not_before if parent.HasField("not_before") else parent.issued_at
    ).ToDatetime(tzinfo=UTC)
    if child_from < parent_from:
        return "starts_before"
    if child.subject.tenant_id != parent.subject.tenant_id:
        return "tenant"
    if parent.confirmation_jkt and not child.confirmation_jkt:
        return "key_bound"
    p, c = parent.caveats, child.caveats
    if any(op not in p.ops for op in c.ops):
        return "op"
    if p.resource_prefixes or p.resource_uris:
        if not c.resource_prefixes and not c.resource_uris:
            return "resources_unrestricted"
        if any(
            not any(_match_resource(q, x) for q in p.resource_prefixes) for x in c.resource_prefixes
        ):
            return "resource_prefix"
        if any(not _allows_resource(p, uri) for uri in c.resource_uris):
            return "resource_uri"
    if c.allow_tainted_read and not p.allow_tainted_read:
        return "tainted_read"
    if p.idempotency_key_required and not c.idempotency_key_required:
        return "idempotency_key"
    return None


def _lifetime(now: datetime, nbf: datetime | None, ttl_seconds: int) -> datetime:
    """When a capability issued at ``now`` for ``ttl_seconds`` — the default
    when 0 — expires, as the server reckons it: ttl after it is issued. A
    not-before ``nbf`` that is not before then is INVALID_ARGUMENT."""
    until = now + (timedelta(seconds=ttl_seconds) if ttl_seconds > 0 else DEFAULT_CAPABILITY_TTL)
    if nbf is not None and nbf >= until:
        raise _with_reason(
            Code.INVALID_ARGUMENT,
            f"invalid request: NotBefore {nbf} is not before ExpiresAt {until}",
        )
    return until


def _timestamp(t: datetime) -> timestamp_pb2.Timestamp:
    ts = timestamp_pb2.Timestamp()
    ts.FromDatetime(t)
    return ts


class _CapabilityService(CapabilityServiceSync):
    """CapabilityService on the fake: a class of its own, since
    ``FakePaladin.revoke`` revokes a credential by its token."""

    def __init__(self, fake: FakePaladin) -> None:
        self._fake = fake

    def issue(
        self, request: capability_service_pb2.CapabilityServiceIssueRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceIssueResponse:
        fake = self._fake
        tenant = request.subject.tenant_id
        if fake.strict_auth:
            caller = fake._principal_tenant(dict(ctx.request_headers.items()))
            if caller != tenant:
                raise _with_reason(Code.PERMISSION_DENIED, _ISSUE_ELSEWHERE)
        caveats = request.caveats
        if not caveats.HasField("request_ceiling"):
            raise _with_reason(Code.INVALID_ARGUMENT, _NO_REQUEST_CEILING)
        if not caveats.HasField("budget_ceiling"):
            raise _with_reason(Code.INVALID_ARGUMENT, _NO_BUDGET_CEILING)
        # require_biscuit first, then what limes refuses as it mints: the
        # server's order.
        now, nbf = datetime.now(UTC), _not_before(request)
        status = _biscuit_status(request.confirmation_jkt, nbf, now)
        if request.require_biscuit:
            _require_biscuit(status)
        _check_ops(caveats.ops)
        expires = _lifetime(now, nbf, request.ttl_seconds)
        c = capability_service_pb2.Capability(
            subject=request.subject,
            audience=list(request.audience),
            caveats=caveats,
            confirmation_jkt=request.confirmation_jkt,
        )
        return fake._mint_capability(c, now, nbf, expires, status, "")

    def delegate(
        self, request: capability_service_pb2.CapabilityServiceDelegateRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceIssueResponse:
        fake = self._fake
        headers = dict(ctx.request_headers.items())
        presented = _capability_token(
            headers.get(HEADER_CAPABILITY.lower(), ""),
            headers.get(HEADER_AUTHORIZATION.lower(), ""),
        )
        if not presented:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _NOT_PRESENTED,
                error_reason_pb2.ERROR_REASON_CAPABILITY_NO_CREDENTIALS,
            )
        with fake._lock:
            credential = fake._credentials.get(presented)
            copy = None
            if credential is None:
                # A copy of a Biscuit delegates nothing, but is checked as
                # the server checks it first: as the capability it narrows.
                copy = fake._presented_locked({HEADER_CAPABILITY.lower(): presented})
                credential = fake._biscuit_of_copy_locked(presented)
            parent = fake._capabilities.get(credential.capability) if credential else None
        if credential is None or parent is None:
            raise _unknown_capability()
        if credential.revoked:
            raise _revoked_capability()
        parent_ops = list(copy.caveats.ops if copy is not None else parent.msg.caveats.ops)
        # The server's order: the request names the capability presented,
        # which is no Biscuit, and limes then refuses a parent without share.
        if parent.msg.id != request.parent_id:
            raise _with_reason(Code.PERMISSION_DENIED, _NOT_OWN_PARENT)
        if credential.biscuit:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _BISCUIT_DELEGATES,
                error_reason_pb2.ERROR_REASON_BISCUIT_COPY_NOT_ALLOWED,
            )
        if Op.SHARE not in parent_ops:
            raise _capability_refusal(
                Code.PERMISSION_DENIED,
                error_reason_pb2.ERROR_REASON_CAPABILITY_OP_NOT_ALLOWED,
                _TITLE_NOT_ALLOWED,
            )
        jkt = request.confirmation_jkt or parent.msg.confirmation_jkt
        # require_biscuit first, then what limes refuses as it mints: the
        # server's order.
        now, nbf = datetime.now(UTC), _not_before(request)
        status = _biscuit_status(jkt, nbf, now)
        if request.require_biscuit:
            _require_biscuit(status)
        caveats = parent.msg.caveats
        if request.HasField("caveats"):
            _check_ops(request.caveats.ops)
            caveats = request.caveats
        expires = _lifetime(now, nbf, request.ttl_seconds)
        # A child outliving its parent is cut to the parent's end, as limes does.
        parent_expires = parent.msg.expires_at.ToDatetime(tzinfo=UTC)
        expires = min(expires, parent_expires)
        c = capability_service_pb2.Capability(
            subject=request.subject if request.HasField("subject") else parent.msg.subject,
            audience=list(request.audience) or list(parent.msg.audience),
            caveats=caveats,
            confirmation_jkt=jkt,
        )
        wider = _wider_than(parent.msg, c, nbf or now)
        if wider is not None:
            raise _limes_refusal(
                Code.PERMISSION_DENIED,
                _LIMES_DELEGATION_TOO_WIDE,
                _TITLE_DELEGATION_TOO_WIDE + _PROBLEM_DETAIL_SEPARATOR + wider,
            )
        return fake._mint_capability(c, now, nbf, expires, status, parent.msg.id)

    def lease(
        self, request: capability_service_pb2.CapabilityServiceLeaseRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceLeaseResponse:
        """Open a lease on the capability named; on one it holds already,
        settle that and open a new one, under a new id, with what was left
        plus the request. The requests a lease holds are reserved against the
        capability's request ceiling and each ancestor's, and refused past
        them, as limes's store holds them; a request under the lease is spent
        from it. The fake charges no budget: a lease's spent amount stays
        zero, and no budget ceiling refuses it."""
        fake = self._fake
        with fake._lock:
            record = fake._lease_target_locked(request.id, ctx)
            ceiling = record.msg.caveats
            unit = (
                ceiling.max_budget.currency_code
                if ceiling.HasField("max_budget")
                else ceiling.unlimited_budget.currency_code
            )
            if request.HasField("amount") and request.amount.currency_code != unit:
                raise _with_reason(
                    Code.INVALID_ARGUMENT,
                    f'amount: unit "{request.amount.currency_code}", the capability\'s is "{unit}"',
                )
            if not request.HasField("amount") and request.requests == 0:
                raise _limes_refusal(
                    Code.INVALID_ARGUMENT,
                    _LIMES_INVALID_REQUEST,
                    _TITLE_INVALID_REQUEST + _PROBLEM_DETAIL_SEPARATOR + _DETAIL_LEASE_OF_NOTHING,
                )
            ancestor = fake._capabilities.get(record.msg.parent_id)
            while ancestor is not None:
                if ancestor.msg.id in fake._leases:
                    raise _limes_refusal(
                        Code.FAILED_PRECONDITION,
                        _LIMES_LEASE_NESTED,
                        _TITLE_LEASE_NESTED,
                    )
                ancestor = fake._capabilities.get(ancestor.msg.parent_id)
            now = datetime.now(UTC)
            ttl = (
                request.ttl.ToTimedelta()
                if request.HasField("ttl") and request.ttl.ToTimedelta()
                else DEFAULT_LEASE_TTL
            )
            end = min(now + ttl, record.msg.expires_at.ToDatetime(tzinfo=UTC))
            chain = fake._chain_locked(record)
            # An expired lease is settled first, and leaves nothing to the new
            # one; the ceilings are checked with an open lease still held,
            # which equals checking the new one once the old is settled.
            stale = fake._leases.get(request.id)
            if stale is not None and stale.expires_at.ToDatetime(tzinfo=UTC) <= now:
                fake._settle_lease_locked(request.id)
            if not all(
                _admits_request(r.msg.caveats, r.requests_used + request.requests) for r in chain
            ):
                raise _capability_refusal(
                    Code.RESOURCE_EXHAUSTED,
                    error_reason_pb2.ERROR_REASON_CAPABILITY_REQUEST_LIMIT_EXCEEDED,
                    _TITLE_LIMIT_EXHAUSTED,
                )
            # A top-up holds what the open lease had left: the fake charges no
            # budget, so all of its amount, and the requests not yet made.
            open_lease = fake._settle_lease_locked(request.id)
            held = capability_service_pb2.CapabilityLease(
                id=str(uuid.uuid4()),
                capability_id=request.id,
                tenant_id=record.msg.subject.tenant_id,
                amount=money_pb2.Money(currency_code=unit),
                spent=money_pb2.Money(currency_code=unit),
                expires_at=_timestamp(end),
            )
            if open_lease is not None:
                held.amount.CopyFrom(open_lease.amount)
                held.requests = open_lease.requests - open_lease.requests_spent
            nanos = _nanos(held.amount) + (
                _nanos(request.amount) if request.HasField("amount") else 0
            )
            held.amount.CopyFrom(
                money_pb2.Money(
                    currency_code=unit,
                    units=nanos // _NANOS_PER_UNIT,
                    nanos=nanos % _NANOS_PER_UNIT,
                )
            )
            held.requests += request.requests
            for r in chain:
                r.reserved_requests += held.requests
            fake._leases[request.id] = held
            out = capability_service_pb2.CapabilityLease()
            out.CopyFrom(held)
        return capability_service_pb2.CapabilityServiceLeaseResponse(lease=out)

    def get_lease(
        self, request: capability_service_pb2.CapabilityServiceGetLeaseRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceGetLeaseResponse:
        """The lease a capability holds."""
        fake = self._fake
        with fake._lock:
            fake._lease_target_locked(request.id, ctx)
            held = fake._leases.get(request.id)
            if held is None:
                raise _limes_refusal(Code.NOT_FOUND, _LIMES_LEASE_NOT_FOUND, _TITLE_LEASE_NOT_FOUND)
            out = capability_service_pb2.CapabilityLease()
            out.CopyFrom(held)
        return capability_service_pb2.CapabilityServiceGetLeaseResponse(lease=out)

    def settle_lease(
        self, request: capability_service_pb2.CapabilityServiceSettleLeaseRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceSettleLeaseResponse:
        """End a capability's lease, and answer it as it ended."""
        fake = self._fake
        with fake._lock:
            fake._lease_target_locked(request.id, ctx)
            held = fake._settle_lease_locked(request.id)
        if held is None:
            raise _limes_refusal(
                Code.NOT_FOUND,
                _LIMES_LEASE_NOT_FOUND,
                _TITLE_LEASE_NOT_FOUND,
            )
        return capability_service_pb2.CapabilityServiceSettleLeaseResponse(lease=held)

    def revoke(
        self, request: capability_service_pb2.CapabilityServiceRevokeRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceRevokeResponse:
        fake = self._fake
        with fake._lock:
            record = fake._capabilities.get(request.id)
            if record is None:
                raise _with_reason(Code.NOT_FOUND, f"capability {request.id}: not found")
            already = record.revocation is not None
            before = fake._disposition(record, datetime.now(UTC))
            entry = capability_service_pb2.CapabilityRevocation(
                revoked_at=_timestamp(datetime.now(UTC)),
                reason=request.reason,
                cascade=request.cascade_children,
            )
            fake._revoke_capability(request.id, cascade=request.cascade_children, entry=entry)
            # The first entry stands, as the server keeps it.
            # _revoke_capability has just recorded it, or kept an earlier one.
            assert record.revocation is not None
            out = capability_service_pb2.CapabilityRevocation()
            out.CopyFrom(record.revocation)
        return capability_service_pb2.CapabilityServiceRevokeResponse(
            already_revoked=already, revocation=out, before=before
        )

    def get(
        self, request: capability_service_pb2.CapabilityServiceGetRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceGetResponse:
        """A capability the fake issued, with its disposition as ``list``
        gives it; any other id is NOT_FOUND."""
        with self._fake._lock:
            record = self._fake._capabilities.get(request.id)
            if record is None:
                raise _with_reason(Code.NOT_FOUND, f"capability {request.id}: not found")
            out = capability_service_pb2.Capability()
            out.CopyFrom(record.msg)
            out.disposition = self._fake._disposition(record, datetime.now(UTC))
            response = capability_service_pb2.CapabilityServiceGetResponse(capability=out)
            if record.revocation is not None:
                response.revocation.CopyFrom(record.revocation)
            if out.disposition == _REVOKED:
                stopped = self._fake._stopped_by(record)
                if stopped is not None:
                    response.stopped_by.CopyFrom(stopped)
        return response

    def list(
        self, request: capability_service_pb2.CapabilityServiceListRequest, ctx: Any, /
    ) -> capability_service_pb2.CapabilityServiceListResponse:
        """A tenant's capabilities as the server lists them: of a principal
        kind and a subject when the request names them, of the dispositions
        it names — the active ones and those the deprecated include flags add
        when it names none — in issue order, each with its disposition.
        Revoked is a capability revoked itself or through an ancestor, over
        expired, over active."""
        fake = self._fake
        if fake.strict_auth:
            caller = fake._principal_tenant(dict(ctx.request_headers.items()))
            if caller != request.tenant_id:
                raise _with_reason(Code.PERMISSION_DENIED, _LIST_ELSEWHERE)
        if request.include_usage:
            raise ConnectError(
                Code.UNIMPLEMENTED, "the fake answers no usage, as it serves no GetUsage"
            )
        descending = request.sort_order == pagination_pb2.SORT_ORDER_DESC
        wanted = _list_dispositions(request)
        # The filters follow the order, so a token handed back with others
        # is refused, as the server refuses it.
        prefix = (
            (_DESCENDING_CURSOR if descending else _ASCENDING_CURSOR)
            + _list_filters(request, wanted)
            + _CURSOR_SEPARATOR
        )
        now = datetime.now(UTC)
        with fake._lock:
            # The records are kept in the order they were issued.
            ids = [*fake._capabilities]
            if descending:
                ids.reverse()
            if request.page_token:
                after = request.page_token.removeprefix(prefix)
                if after == request.page_token or after not in fake._capabilities:
                    raise _with_reason(
                        Code.INVALID_ARGUMENT,
                        f"invalid request: record list cursor {json.dumps(request.page_token)}",
                    )
                ids = ids[ids.index(after) + 1 :]
            listed: list[capability_service_pb2.Capability] = []
            for capability in ids:
                record = fake._capabilities[capability]
                subject = record.msg.subject
                if (
                    subject.tenant_id != request.tenant_id
                    or (request.principal_kind and subject.kind != request.principal_kind)
                    or (request.subject and subject.subject != request.subject)
                    or (request.session and record.msg.session != request.session)
                ):
                    continue
                disposition = fake._disposition(record, now)
                if disposition not in wanted:
                    continue
                out = capability_service_pb2.Capability()
                out.CopyFrom(record.msg)
                out.disposition = disposition
                listed.append(out)
        limit = min(request.page_size or DEFAULT_LIST_LIMIT, MAX_LIST_LIMIT)
        response = capability_service_pb2.CapabilityServiceListResponse(capabilities=listed[:limit])
        if len(listed) > limit:
            response.next_page_token = prefix + listed[limit - 1].id
        if request.include_leases:
            with fake._lock:
                response.leases.extend(
                    fake._leases[c.id]
                    for c in listed[:limit]
                    if c.disposition == _ACTIVE and c.id in fake._leases
                )
        return response


def _list_filters(
    request: capability_service_pb2.CapabilityServiceListRequest,
    wanted: set[capability_service_pb2.CapabilityDisposition],
) -> str:
    """What ``request`` lists, as the server's cursor holds it: the tenant
    (limes binds a cursor to it), the principal kind, the subject, the session
    and the set of dispositions."""
    key = (
        f"{request.tenant_id}\x00{request.principal_kind}\x00{request.subject}"
        f"\x00{request.session}\x00{sorted(wanted)}"
    )
    return hashlib.sha256(key.encode()).hexdigest()


def _list_dispositions(
    request: capability_service_pb2.CapabilityServiceListRequest,
) -> set[capability_service_pb2.CapabilityDisposition]:
    """What ``request`` lists: its dispositions, or, when it names none, the
    active capabilities and those its deprecated include flags add."""
    if request.dispositions:
        return set(request.dispositions)
    wanted = {_ACTIVE}
    if request.include_expired:
        wanted.add(_EXPIRED)
    if request.include_revoked:
        wanted.add(_REVOKED)
    return wanted


class FakePaladin(
    ObjectServiceSync, MultipartUploadServiceSync, PresignServiceSync, StorageBootstrapServiceSync
):
    """The fake; a context manager that starts and stops it. Thread-safe."""

    def __init__(self, *, strict_auth: bool = False) -> None:
        """``strict_auth`` checks credentials as the server's data plane does,
        instead of serving every call; see ``issue_bearer_token``."""
        protovalidate = _protovalidate()
        self._validator: Validator = protovalidate.Validator()
        self._validation_error: type[ValidationError] = protovalidate.ValidationError
        self.strict_auth = strict_auth
        """Whether the fake checks credentials."""
        self.tenant = str(uuid.uuid4())
        """The id of the fake's one tenant."""
        self.url = ""
        """The base URL, for every plane; set once started."""
        self._lock = threading.Lock()
        self._objects: dict[str, _Object] = {}
        self._uploads: dict[str, _Multipart] = {}
        self._buckets: set[tuple[str, str]] = set()
        self._bound: set[str] = set()
        # The collections a test named through collection(), by name. With
        # those bootstrapped and those holding an object, they are the
        # collections that exist; listing another is not_found, as on the server.
        self._named: set[str] = set()
        self._public: set[str] = set()
        # The collections set_versioning turned versioning on for.
        self._versioned: set[str] = set()
        self._seq = 0
        self._requests: list[Request] = []
        self._fault: StorageFault | None = None
        self._after_store: StorageFault | None = None
        self._storage_ops: list[StorageOp] = []
        self._rpc_faults: dict[str, list[_RPCFault]] = {}
        self._credentials: dict[str, _Credential] = {}
        self._capabilities: dict[str, _CapabilityRecord] = {}
        # The leases CapabilityService opened, by capability id.
        self._leases: dict[str, capability_service_pb2.CapabilityLease] = {}
        self._sealer = _fake_biscuit.Sealer() if _fake_biscuit.AVAILABLE else None
        # Responses memoised per (procedure, idempotency key), with the
        # fingerprint of the request each answered — as the server keeps.
        self._replays: dict[tuple[str, str], tuple[bytes, Any]] = {}
        self._httpd: WSGIServer | None = None

    # ─── Lifecycle ──────────────────────────────────────────────────────────

    def __enter__(self) -> Self:
        faults = (_Calls(self),)
        apps = [
            ObjectServiceWSGIApplication(self, interceptors=faults),
            MultipartUploadServiceWSGIApplication(self, interceptors=faults),
            PresignServiceWSGIApplication(self, interceptors=faults),
            StorageBootstrapServiceWSGIApplication(self, interceptors=faults),
            CapabilityServiceWSGIApplication(_CapabilityService(self), interceptors=faults),
        ]

        def route(environ: WSGIEnvironment, respond: StartResponse) -> Iterable[bytes]:
            def start_response(
                status: str, headers: list[tuple[str, str]], exc_info: Any = None
            ) -> Callable[[bytes], object]:
                return respond(
                    status, [*headers, (HEADER_SERVER_VERSION, SERVER_VERSION)], exc_info
                )

            if environ["PATH_INFO"].startswith(_STORAGE):
                return self._storage(environ, start_response)
            if environ["PATH_INFO"].startswith(_PUBLIC):
                return self._serve_public(environ, start_response)
            # wsgiref hands over the raw socket, which blocks past the body.
            length = int(environ.get("CONTENT_LENGTH") or 0)
            environ["wsgi.input"] = io.BytesIO(environ["wsgi.input"].read(length))
            for app in apps:
                if environ["PATH_INFO"].startswith(app.path + "/"):
                    return app(environ, start_response)
            return _unimplemented(start_response)

        self._httpd = make_server(
            _LOOPBACK, _EPHEMERAL_PORT, route, server_class=_ThreadingServer, handler_class=_Quiet
        )
        threading.Thread(target=self._httpd.serve_forever, daemon=True).start()
        self.url = f"http://{_LOOPBACK}:{self._httpd.server_port}"
        return self

    def __exit__(
        self,
        kind: type[BaseException] | None,
        value: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        if self._httpd is not None:
            self._httpd.shutdown()
            self._httpd.server_close()

    def connect(self, **client_options: Any) -> Paladin:
        """Clients for every plane, all served by the fake."""
        return connect(Endpoints(data=self.url, admin=self.url, iam=self.url), **client_options)

    def collection(self, name: str = DEFAULT_COLLECTION) -> CollectionName:
        """A collection in the fake's tenant, which from now on exists: listing
        it answers, empty or not. Listing a collection no test named, none
        bootstrapped and none holds an object in is not_found, as on the server."""
        with self._lock:
            self._named.add(name)
        return CollectionName(self.tenant, name)

    def public_collection(self, name: str = DEFAULT_PUBLIC_COLLECTION) -> CollectionName:
        """A public collection in the fake's tenant: the fake names the objects
        uploaded into it and serves each, unsigned, at its ``public_url``."""
        c = self.collection(name)
        with self._lock:
            self._public.add(str(c))
        return c

    # ─── Inspection ─────────────────────────────────────────────────────────

    def put(
        self, collection: CollectionName, key: str, content_type: str, body: bytes
    ) -> types_pb2.Object:
        """Store an object directly, as if uploaded and completed."""
        with self._lock:
            key = self._public_key(str(collection), key)
            o = self._new(str(collection), key, content_type)
            self._commit(o, body, "")
            self._record_first_version(o)
            return o.msg

    def requests(self) -> list[Request]:
        """The RPCs received, oldest first, each with a copy of its message;
        one the fake does not serve is not among them."""
        with self._lock:
            return [r._copy() for r in self._requests]

    def calls(self, procedure: str, match: RequestMatch | None = None) -> list[Request]:
        """The requests for ``procedure`` whose message ``match`` accepts,
        oldest first; None accepts every one. A test that shares the fake with
        others counts its own calls by what they named::

            fake.calls(GET_OBJECT, lambda m: m.name == obj.name)

        ``match`` gets a copy of each message, and runs without the fake's
        lock held."""
        return [
            r
            for r in self.requests()
            if r.procedure == procedure
            and (match is None or (r.message is not None and match(r.message)))
        ]

    def fail_storage(self, fault: StorageFault | None) -> None:
        """Answer storage requests through ``fault`` before the fake does;
        None stops it."""
        with self._lock:
            self._fault = fault

    def fail_storage_after_storing(self, fault: StorageFault | None) -> None:
        """Like ``fail_storage``, but the fake first stores what a PUT carried:
        the answer is lost, not the bytes — the case a retried PUT meets as
        412."""
        with self._lock:
            self._after_store = fault

    def fail_rpc(self, procedure: str, times: int, code: Code) -> Callable[[], None]:
        """Make the next ``times`` calls of ``procedure`` — e.g.
        ``/paladin.data.v1.ObjectService/GetObject`` — answer ``code``, as the
        server answers it: with the ``ErrorInfo`` reason the server attaches to
        that code, so the SDK's typed errors and ``reason`` read it. Calls after
        those are served as usual, and every failed one is in ``requests()``.
        A later ``fail_rpc`` on the same procedure replaces this one; the
        returned function clears this one's remaining failures, and nothing
        else.

        Raises ValueError for a procedure the fake does not serve or a
        ``times`` below 1, and TypeError for a ``code`` that is not a ``Code``:
        each is a mistake in the test, not a scenario."""
        return self._fail_rpc("fail_rpc", procedure, None, times, code)

    def fail_rpc_if(
        self, procedure: str, match: RequestMatch, times: int, code: Code
    ) -> Callable[[], None]:
        """``fail_rpc`` for the calls of ``procedure`` whose request ``match``
        accepts — an object's name, a collection — so tests sharing one fake
        fail only their own calls; every other call of the procedure is
        served. Its failures stack: each adds one, and a call is taken by the
        most recent one that matches it. ``match`` gets a copy of the request,
        runs without the fake's lock held, and must not block.

        Raises as ``fail_rpc`` does, and TypeError for a ``match`` that is not
        callable."""
        if not callable(match):
            raise TypeError("fail_rpc_if: match is not callable; fail_rpc fails every call")
        return self._fail_rpc("fail_rpc_if", procedure, match, times, code)

    def _fail_rpc(
        self,
        caller: str,
        procedure: str,
        match: RequestMatch | None,
        times: int,
        code: Code,
    ) -> Callable[[], None]:
        if not _served(procedure):
            raise ValueError(f"{caller}: {procedure!r} is not a procedure the fake serves")
        if times < 1:
            raise ValueError(f"{caller}: times is {times}, want at least 1")
        if not isinstance(code, Code):
            raise TypeError(f"{caller}: {code!r} is not a connectrpc Code")
        fault = _RPCFault(code, match, times)
        with self._lock:
            faults = self._rpc_faults.get(procedure, [])
            if match is None:
                # A later fail_rpc replaces the earlier one, as it always has.
                faults = [f for f in faults if f.match is not None]
            self._rpc_faults[procedure] = [*faults, fault]

        def reset() -> None:
            with self._lock:
                self._drop_rpc_fault(procedure, fault)

        return reset

    def _drop_rpc_fault(self, procedure: str, fault: _RPCFault) -> None:
        """Remove ``fault`` from ``procedure``'s failures; the caller holds the
        lock."""
        left = [f for f in self._rpc_faults.get(procedure, []) if f is not fault]
        if left:
            self._rpc_faults[procedure] = left
        else:
            self._rpc_faults.pop(procedure, None)

    def _take_rpc_fault(self, procedure: str, message: Message) -> ConnectError | None:
        """The error ``fail_rpc`` or ``fail_rpc_if`` set for this call of
        ``procedure``, None when none takes it, counting the call against the
        one that does. A match runs without the lock."""
        with self._lock:
            faults = list(self._rpc_faults.get(procedure, []))
        for fault in reversed(faults):
            if fault.match is not None and not fault.match(_copy_message(message)):
                continue
            with self._lock:
                live = any(f is fault for f in self._rpc_faults.get(procedure, []))
                if live:
                    fault.remaining -= 1
                    if fault.remaining == 0:
                        self._drop_rpc_fault(procedure, fault)
            if live:  # another call may have spent it meanwhile
                return _failure(procedure, fault.code)
        return None

    # ─── Credentials ────────────────────────────────────────────────────────

    def issue_bearer_token(self, tenant: str) -> str:
        """A bearer token for ``tenant`` — ``tenant`` attribute for the fake's
        own — as an OIDC JWT is, for ``connect(bearer_token=…)``.

        With ``strict_auth`` a call must carry a credential the fake issued,
        not revoked, and every resource it names must be in that credential's
        tenant. The answers are the server's, codes and messages, with no
        ``ErrorInfo`` reason, as the server's authentication sends none: no
        credential, or a bearer or API token the fake did not issue or
        revoked, is UNAUTHENTICATED; a capability it did not issue or revoked
        is PERMISSION_DENIED, as the server answers every capability it cannot
        verify; a name or parent in another tenant, or another tenant's
        multipart upload, is PERMISSION_DENIED. The fake checks only that: no
        signature, Biscuit, caveat, scope, audience or expiry, and no platform
        admin acting in another tenant. Credentials are checked before
        ``fail_rpc``'s failures."""
        return self._issue(_BEARER_TOKEN_PREFIX, tenant)

    def issue_api_token(self, tenant: str) -> str:
        """An API token for ``tenant``, for ``connect(api_token=…)`` or
        ``connect(bearer_token=…)``."""
        return self._issue(_API_TOKEN_PREFIX, tenant)

    def issue_capability(self, tenant: str) -> str:
        """A capability for ``tenant``, for ``connect(capability=…)``. It is
        the fake's own token, not a Biscuit: the fake checks only that it
        issued it, did not revoke it, and that it names the tenant."""
        return self._issue(_CAPABILITY_PREFIX, tenant)

    def _issue(self, prefix: str, tenant: str, *, token_prefix: str = "") -> str:
        """A credential of the kind ``prefix`` names for ``tenant``, its token
        starting with ``token_prefix`` when given and ``prefix`` otherwise."""
        token = (token_prefix or prefix) + uuid.uuid4().hex
        with self._lock:
            self._credentials[token] = _Credential(prefix, tenant)
        return token

    def _mint_capability(
        self,
        c: capability_service_pb2.Capability,
        now: datetime,
        nbf: datetime | None,
        expires: datetime,
        status: capability_service_pb2.BiscuitStatus,
        parent: str,
    ) -> capability_service_pb2.CapabilityServiceIssueResponse:
        """Record ``c``, issued at ``now`` and valid from ``nbf`` until
        ``expires``, and answer it with its token and, when ``status`` is
        ISSUED, its Biscuit."""
        c.id = str(uuid.uuid4())
        c.issuer = _CAPABILITY_ISSUER
        c.parent_id = parent
        c.issued_at.CopyFrom(_timestamp(now))
        c.expires_at.CopyFrom(_timestamp(expires))
        if nbf is not None:
            c.not_before.CopyFrom(_timestamp(nbf))
        tenant = c.subject.tenant_id
        res = capability_service_pb2.CapabilityServiceIssueResponse(biscuit_status=status)
        res.token = self._issue(_CAPABILITY_PREFIX, tenant)
        tokens = [res.token]
        if status == capability_service_pb2.BISCUIT_STATUS_ISSUED:
            if self._sealer is not None:
                res.biscuit = self._sealer.seal(c.id)
                with self._lock:
                    self._credentials[res.biscuit] = _Credential(_CAPABILITY_PREFIX, tenant)
            else:
                res.biscuit = self._issue(_CAPABILITY_PREFIX, tenant, token_prefix=_BISCUIT_PREFIX)
            tokens.append(res.biscuit)
        with self._lock:
            for token in tokens:
                credential = self._credentials[token]
                credential.capability, credential.biscuit = c.id, token == res.biscuit
            self._capabilities[c.id] = _CapabilityRecord(c, tokens)
            if parent in self._capabilities:
                self._capabilities[parent].children.append(c.id)
        res.capability.CopyFrom(c)
        return res

    def _disposition(
        self, record: _CapabilityRecord, now: datetime
    ) -> capability_service_pb2.CapabilityDisposition:
        """``record``'s disposition at ``now``. The caller holds the lock."""
        r: _CapabilityRecord | None = record
        while r is not None:
            if self._credentials[r.credentials[0]].revoked:
                return _REVOKED
            r = self._capabilities.get(r.msg.parent_id)
        if record.msg.expires_at.ToDatetime(tzinfo=UTC) <= now:
            return _EXPIRED
        return _ACTIVE

    def _revoke_capability(
        self,
        capability: str,
        *,
        cascade: bool,
        entry: capability_service_pb2.CapabilityRevocation | None = None,
    ) -> None:
        """Revoke ``capability``'s token and Biscuit, and its children's when
        ``cascade``, giving each without an entry of its own ``entry``; None
        revokes the credentials alone. The caller holds the lock."""
        record = self._capabilities[capability]
        for token in record.credentials:
            self._credentials[token].revoked = True
        # The server settles a revoked capability's lease with its revoke.
        self._settle_lease_locked(capability)
        if entry is not None and record.revocation is None:
            record.revocation = capability_service_pb2.CapabilityRevocation()
            record.revocation.CopyFrom(entry)
        if cascade:
            for child in record.children:
                self._revoke_capability(child, cascade=cascade, entry=entry)

    def _stopped_by(
        self, record: _CapabilityRecord
    ) -> capability_service_pb2.CapabilityStoppedBy | None:
        """The entry that revokes ``record``: its own, or its nearest revoked
        ancestor's; None for one with none. The caller holds the lock."""
        r: _CapabilityRecord | None = record
        while r is not None:
            if r.revocation is not None:
                return capability_service_pb2.CapabilityStoppedBy(
                    capability_id=r.msg.id, revocation=r.revocation
                )
            r = self._capabilities.get(r.msg.parent_id)
        return None

    def revoke(self, token: str) -> None:
        """Revoke a credential the fake issued: with ``strict_auth``, a call
        that carries it is refused from then on — UNAUTHENTICATED for a bearer
        or API token, PERMISSION_DENIED for a capability, as the server
        answers. A token the fake did not issue is ignored."""
        with self._lock:
            credential = self._credentials.get(token)
            if credential is not None:
                credential.revoked = True

    def _authenticate(self, procedure: str, headers: Mapping[str, str], message: Message) -> None:
        """Raise the server's answer to a call's credentials; return when it
        lets the call through. A capability CapabilityService issued is held to
        the plane its audience names before its revocation, and its request
        ceilings are counted once it is verified, on every call but one of
        CapabilityService (``_counts_request``)."""
        with self._lock:
            presented = self._presented_locked(headers)
        plane = _plane_of(procedure)
        if presented is not None and plane is not None:
            refusal = _audience_refusal(presented.audience, plane)
            if refusal is not None:
                raise refusal
        tenant = self._principal_tenant(headers)
        if presented is not None and _counts_request(procedure):
            with self._lock:
                self._bump_requests_locked(presented.rec)
        self._authorize_tenant(tenant, message)

    def _presented_locked(self, headers: Mapping[str, str]) -> _Presented | None:
        """The capability a call carries; None when it carries none
        CapabilityService issued. A copy of its Biscuit that the server's
        library refuses is refused, before anything else is looked at."""
        token = _capability_token(
            headers.get(HEADER_CAPABILITY.lower(), ""),
            headers.get(HEADER_AUTHORIZATION.lower(), ""),
        )
        if not token:
            return None
        credential = self._credentials.get(token)
        if credential is not None:
            rec = self._capabilities.get(credential.capability) if credential.capability else None
            return _Presented(rec) if rec is not None else None
        capability = self._sealer.capability_of(token) if self._sealer is not None else None
        rec = self._capabilities.get(capability) if capability else None
        if rec is None or self._sealer is None:
            return None
        try:
            narrowed = self._sealer.open(token, rec.msg.id, _grant_of(rec.msg), datetime.now(UTC))
        except _fake_biscuit.Refusal as err:
            reason = (
                error_reason_pb2.ERROR_REASON_CAPABILITY_BISCUIT_ATTENUATION
                if err.attenuation
                else error_reason_pb2.ERROR_REASON_CAPABILITY_EXPIRED
            )
            raise _capability_refusal(Code.UNAUTHENTICATED, reason, _TITLE_TOKEN_INVALID) from None
        return _Presented(rec, narrowed)

    def _bump_requests_locked(self, rec: _CapabilityRecord) -> None:
        """Count a request against ``rec`` and each of its ancestors, or raise
        the server's refusal, counting nothing, when one has no room for it:
        ``rec`` first, then its ancestors from the nearest. Under the nearest
        open lease on the chain, when it holds requests, the request is spent
        from the lease instead, as limes's store spends it."""
        chain = self._chain_locked(rec)
        now = datetime.now(UTC)
        for k, r in enumerate(chain):
            held = self._leases.get(r.msg.id)
            if held is None or held.expires_at.ToDatetime(tzinfo=UTC) <= now:
                continue
            if held.requests > 0:
                self._bump_leased_locked(chain[:k], r, held)
                return
            break
        for r in chain:
            if _admits_request(r.msg.caveats, r.requests_used + 1):
                continue
            raise _capability_refusal(
                Code.RESOURCE_EXHAUSTED,
                error_reason_pb2.ERROR_REASON_CAPABILITY_REQUEST_LIMIT_EXCEEDED,
                _TITLE_LIMIT_EXHAUSTED,
            )
        for r in chain:
            r.requests += 1

    def _bump_leased_locked(
        self,
        below: list[_CapabilityRecord],
        holder: _CapabilityRecord,
        held: capability_service_pb2.CapabilityLease,
    ) -> None:
        """Count a request under ``holder``'s lease ``held``: on the capabilities
        ``below`` the leaseholder, each held to its own ceiling, on the
        leaseholder, out of what the lease reserved on it, and on the lease,
        and on nothing above it until the lease settles. A lease whose
        requests are all made refuses it."""
        for r in below:
            if not _admits_request(r.msg.caveats, r.requests_used + 1):
                raise _capability_refusal(
                    Code.RESOURCE_EXHAUSTED,
                    error_reason_pb2.ERROR_REASON_CAPABILITY_REQUEST_LIMIT_EXCEEDED,
                    _TITLE_LIMIT_EXHAUSTED,
                )
        if held.requests_spent >= held.requests:
            raise _capability_refusal(
                Code.RESOURCE_EXHAUSTED,
                error_reason_pb2.ERROR_REASON_CAPABILITY_REQUEST_LIMIT_EXCEEDED,
                _TITLE_LIMIT_EXHAUSTED,
                _LIMES_LEASE_REQUESTS_EXHAUSTED,
            )
        for r in [*below, holder]:
            r.requests += 1
        holder.reserved_requests = max(holder.reserved_requests - 1, 0)
        held.requests_spent += 1

    def _chain_locked(self, rec: _CapabilityRecord) -> list[_CapabilityRecord]:
        """``rec`` and its ancestors, nearest first. The caller holds the lock."""
        chain: list[_CapabilityRecord] = []
        r: _CapabilityRecord | None = rec
        while r is not None:
            chain.append(r)
            r = self._capabilities.get(r.msg.parent_id)
        return chain

    def _settle_lease_locked(
        self, capability: str
    ) -> capability_service_pb2.CapabilityLease | None:
        """End ``capability``'s lease, if it holds one, and return it: what it
        holds is released from the leaseholder and its ancestors, and the
        requests made under it are counted on the ancestors, as limes's store
        settles one. The caller holds the lock."""
        held = self._leases.pop(capability, None)
        record = self._capabilities.get(capability)
        if held is None or record is None:
            return held
        holder, *ancestors = self._chain_locked(record)
        holder.reserved_requests = max(
            holder.reserved_requests - (held.requests - held.requests_spent), 0
        )
        for r in ancestors:
            r.reserved_requests = max(r.reserved_requests - held.requests, 0)
            r.requests += held.requests_spent
        return held

    def _allow_locked(self, ctx: Context, request: Message, resource: str, *ops: str) -> None:
        """Raise the server's refusal when the capability a call carries does
        not allow ``ops`` on ``resource``, in order; return when it carries none
        CapabilityService issued, or the fake is not strict."""
        if not self.strict_auth:
            return
        headers = dict(ctx.request_headers.items())
        presented = self._presented_locked(headers)
        if presented is None:
            return
        has_key = bool(headers.get(HEADER_IDEMPOTENCY_KEY.lower(), "")) or bool(
            getattr(request, "idempotency_key", "")
        )
        for op in ops:
            refusal = _caveat_refusal(presented.caveats, op, resource, has_key)
            if refusal is not None:
                raise refusal

    def _principal_tenant(self, headers: Mapping[str, str]) -> str:
        """The tenant of the call's credential, found as the server's
        interceptors find it: an API token first, then a capability, then a
        bearer token."""
        authz = headers.get(HEADER_AUTHORIZATION.lower(), "")
        token = _api_token(headers.get(HEADER_API_TOKEN.lower(), ""), authz)
        if token:
            return self._verify(
                token,
                _API_TOKEN_PREFIX,
                partial(ConnectError, Code.UNAUTHENTICATED, _API_TOKEN_NOT_FOUND),
                partial(ConnectError, Code.UNAUTHENTICATED, _API_TOKEN_REVOKED),
            )
        token = _capability_token(headers.get(HEADER_CAPABILITY.lower(), ""), authz)
        if token:
            with self._lock:
                known = token in self._credentials or self._biscuit_of_copy_locked(token)
            if not known:
                raise _unknown_capability()
            return self._verify(token, _CAPABILITY_PREFIX, _unknown_capability, _revoked_capability)
        if not authz:
            raise ConnectError(Code.UNAUTHENTICATED, _MISSING_AUTHORIZATION)
        if not authz.startswith(_BEARER_SCHEME):
            raise ConnectError(Code.UNAUTHENTICATED, _EXPECTED_BEARER)
        token = authz.removeprefix(_BEARER_SCHEME).strip()
        if not token:
            raise ConnectError(Code.UNAUTHENTICATED, _EMPTY_TOKEN)
        return self._verify(
            token,
            _BEARER_TOKEN_PREFIX,
            partial(ConnectError, Code.UNAUTHENTICATED, _JWT_MALFORMED),
            partial(ConnectError, Code.UNAUTHENTICATED, _JWT_EXPIRED),
        )

    def _lease_target_locked(self, capability: str, ctx: Any) -> _CapabilityRecord:
        """The capability a lease call names, once the caller may reach it: any
        caller presenting no capability, as the server's operator path admits
        one its policy allows, or a presented capability holding share, for
        itself or one delegated from it. The caller holds the lock."""
        try:
            uuid.UUID(capability)
        except ValueError as err:
            raise _with_reason(Code.INVALID_ARGUMENT, f"id: {err}") from err
        headers = dict(ctx.request_headers.items())
        presented = _capability_token(
            headers.get(HEADER_CAPABILITY.lower(), ""),
            headers.get(HEADER_AUTHORIZATION.lower(), ""),
        )
        holder = self._lease_holder_locked(presented) if presented else None
        record = self._capabilities.get(capability)
        if record is None:
            raise _limes_refusal(Code.NOT_FOUND, _LIMES_NOT_FOUND, _TITLE_NOT_FOUND)
        if holder is None or capability == holder.msg.id:
            return record
        if self._stopped_by(record) is not None:
            raise _capability_refusal(
                Code.PERMISSION_DENIED,
                error_reason_pb2.ERROR_REASON_CAPABILITY_REVOKED,
                _TITLE_TOKEN_INVALID,
            )
        ancestor = self._capabilities.get(record.msg.parent_id)
        while ancestor is not None:
            if ancestor.msg.id == holder.msg.id:
                return record
            ancestor = self._capabilities.get(ancestor.msg.parent_id)
        raise _with_reason(Code.PERMISSION_DENIED, _LEASE_NOT_BELOW)

    def _lease_holder_locked(self, presented: str) -> _CapabilityRecord:
        """The capability a caller presented to a lease call: one the fake
        issued, not revoked, holding share, and no Biscuit — its own or a copy
        narrowed from it. The caller holds the lock."""
        credential = self._credentials.get(presented)
        if credential is None:
            if self._sealer is not None and self._sealer.capability_of(presented):
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    _LEASE_BY_COPY,
                    error_reason_pb2.ERROR_REASON_BISCUIT_COPY_NOT_ALLOWED,
                )
            raise _unknown_capability()
        holder = self._capabilities.get(credential.capability)
        if holder is None:
            raise _unknown_capability()
        if credential.revoked:
            raise _revoked_capability()
        if credential.biscuit:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _LEASE_BY_COPY,
                error_reason_pb2.ERROR_REASON_BISCUIT_COPY_NOT_ALLOWED,
            )
        if Op.SHARE not in holder.msg.caveats.ops:
            raise _with_reason(Code.PERMISSION_DENIED, _LEASE_WITHOUT_SHARE)
        return holder

    def _biscuit_of_copy_locked(self, token: str) -> _Credential | None:
        """The credential of the Biscuit ``token`` is a copy of — its tenant
        and its revocation — None for a token that is no copy of one. The
        caller holds the lock."""
        capability = self._sealer.capability_of(token) if self._sealer is not None else None
        rec = self._capabilities.get(capability) if capability else None
        if rec is None:
            return None
        for t in rec.credentials:
            if self._credentials[t].biscuit:
                return self._credentials[t]
        return None

    def _verify(
        self,
        token: str,
        prefix: str,
        unknown: Callable[[], ConnectError],
        revoked: Callable[[], ConnectError],
    ) -> str:
        """The tenant of ``token``, a credential issued with ``prefix``; raise
        the refusal ``unknown`` or ``revoked`` makes otherwise."""
        with self._lock:
            credential = self._credentials.get(token)
            if credential is None and prefix == _CAPABILITY_PREFIX:
                credential = self._biscuit_of_copy_locked(token)
        if credential is None or credential.prefix != prefix:
            raise unknown()
        if credential.revoked:
            raise revoked()
        return credential.tenant

    def _authorize_tenant(self, tenant: str, message: Message) -> None:
        """Refuse a call that names a resource outside ``tenant``: its name or
        parent, or the object of the multipart upload it names."""
        fields = message.DESCRIPTOR.fields_by_name
        named: str | None = None
        for field_name in _NAMING_FIELDS:
            if field_name not in fields:
                continue
            value = getattr(message, field_name)
            found = _tenant_of(value) if isinstance(value, str) else None
            if found is None:
                continue  # not a resource name: the RPC refuses it itself
            if named is not None and found != named:
                raise ConnectError(Code.PERMISSION_DENIED, _NAMES_SPAN_TENANTS)
            named = found
        if named is not None and named != tenant:
            raise ConnectError(Code.PERMISSION_DENIED, _TENANT_MISMATCH)
        if _UPLOAD_ID_FIELD in fields:
            with self._lock:
                up = self._uploads.get(getattr(message, _UPLOAD_ID_FIELD))
                o = self._objects.get(up.name) if up is not None else None
            if o is not None and o.msg.tenant_id != tenant:
                raise ConnectError(Code.PERMISSION_DENIED, _UPLOAD_TENANT_MISMATCH)

    def fail_upload(self, name: str) -> None:
        """Remove a PENDING object, as the server does when its upload fails —
        the reconciler when the upload URL expired with no bytes stored. A
        failed object is deleted, not kept, and its key is free for a retry."""
        with self._lock:
            o = self._objects.get(name)
            if o is not None and o.msg.state == _PENDING:
                del self._objects[name]

    def storage_ops(self) -> list[StorageOp]:
        """The storage requests received, oldest first."""
        with self._lock:
            return list(self._storage_ops)

    def _memoise(
        self,
        procedure: str,
        request: REQ,
        ctx: RequestContext[REQ, RES],
        call_next: Callable[[REQ, RequestContext[REQ, RES]], RES],
    ) -> RES:
        """Answer as the server's idempotency interceptor does: a call
        declared free of side effects, or that only signs a URL, runs as it
        is; one with a key replays the response first given to the same request with that key, and is
        refused when the key last went with a different request. A test that
        shares one key across requests fails here as against Paladin."""
        if (
            ctx.method.idempotency_level == IdempotencyLevel.NO_SIDE_EFFECTS
            or procedure in _PRESIGNS
        ):
            return call_next(request, ctx)
        key = ctx.request_headers.get(HEADER_IDEMPOTENCY_KEY.lower(), "")
        if not key:
            return call_next(request, ctx)
        message = cast(Message, request)
        fingerprint = hashlib.sha256(message.SerializeToString(deterministic=True)).digest()
        slot = (procedure, key)
        with self._lock:
            prior = self._replays.get(slot)
        if prior is not None:
            if prior[0] != fingerprint:
                raise _refusal(
                    Code.INVALID_ARGUMENT,
                    _KEY_REUSED,
                    error_reason_pb2.ERROR_REASON_IDEMPOTENCY_KEY_REUSED,
                )
            return cast(RES, prior[1])
        response = call_next(request, ctx)
        with self._lock:
            self._replays[slot] = (fingerprint, response)
        return response

    def _record(self, request: Request) -> None:
        with self._lock:
            self._requests.append(request)

    def content(self, name: str) -> bytes | None:
        """What an object holds; None when there is no such object."""
        with self._lock:
            o = self._objects.get(name)
            return o.body if o is not None and o.msg.state == _AVAILABLE else None

    # ─── Helpers ────────────────────────────────────────────────────────────

    def _new(self, parent: str, key: str, content_type: str) -> _Object:
        object_id = str(uuid.uuid4())
        msg = types_pb2.Object(
            name=f"{parent}{_OBJECTS_SEP}{object_id}",
            object_id=object_id,
            tenant_id=self.tenant,
            collection=CollectionName.parse(parent).collection,
            key=key or object_id,
            content_type=content_type,
            state=_PENDING,
            resource_version="1",
        )
        o = _Object(msg)
        if parent in self._public:
            msg.public_url = f"{self.url}{_PUBLIC}{self.tenant}/{msg.collection}/{msg.key}"
            o.cache_control = PUBLIC_CACHE_CONTROL
        self._objects[msg.name] = o
        return o

    def _public_key(self, parent: str, key: str) -> str:
        """The key a public collection names an object with, refusing one the
        client chose, as the server does; ``key`` elsewhere."""
        if parent not in self._public:
            return key
        if key:
            raise _public_rule("a public collection names its objects itself; leave the key empty")
        return base64.b32encode(secrets.token_bytes(_PUBLIC_KEY_BYTES)).decode().rstrip("=").lower()

    def _claim(self, request: Any, ctx: Context) -> tuple[_Object, _Version | None]:
        """The object an upload registers. A key another object holds — in
        any state, the trash included — is taken, as the server's unique path
        has it: the upload is then a new version of that object, or refused
        (see ``_new_version_locked``)."""
        if request.key:
            reason = _key_refusal(request.key)
            if reason:
                raise ConnectError(Code.INVALID_ARGUMENT, f"key: {_KEY_RULE}: {reason}")
        key = self._public_key(request.parent, request.key)
        if key:
            prefix = request.parent + _OBJECTS_SEP
            for o in self._objects.values():
                if o.msg.name.startswith(prefix) and o.msg.key == key:
                    return o, self._new_version_locked(ctx, request, o)
        o = self._new(request.parent, key, request.content_type)
        o.msg.metadata.update(request.metadata)
        o.msg.tags.update(request.tags)
        return o, None

    @staticmethod
    def _commit(o: _Object, body: bytes, checksum: str) -> None:
        o.body = body
        o.msg.etag = _etag(body)
        o.msg.size_bytes = len(body)
        o.msg.state = _AVAILABLE
        o.committed_at = datetime.now(UTC)
        _bump(o)
        if checksum:
            o.msg.checksum.algorithm = CHECKSUM_SHA256
            o.msg.checksum.value = checksum

    def _signed(self, path: str, method: str) -> resource_pb2.PresignedUrl:
        return resource_pb2.PresignedUrl(url=f"{self.url}{_STORAGE}{path}", method=method)

    def _validate(self, request: Message) -> None:
        """Refuse a request the contract's rules refuse, as the server's
        validate interceptor does: protovalidate's message, and the
        violations as a buf.validate.Violations detail."""
        try:
            self._validator.validate(request)
        except self._validation_error as err:
            named = "; ".join(_violation_text(v.proto) for v in err.violations)
            raise ConnectError(
                Code.INVALID_ARGUMENT,
                f"{_VALIDATION_FAILED}: {named}",
                # protovalidate builds its Violations with connectrpc's own
                # Protobuf runtime, which a ConnectError detail takes as is.
                [err.to_proto()],
            ) from err

    @staticmethod
    def _object_uri(o: _Object) -> str:
        """The resource ``o`` is to a capability."""
        return _object_resource(o.msg.tenant_id, o.msg.collection, o.msg.key)

    @staticmethod
    def _child_uri(parent: str, key: str) -> str:
        """The resource a key under the collection ``parent`` names, or the
        collection's own prefix for an empty key, as a listing asks for it."""
        try:
            c = CollectionName.parse(parent)
        except InvalidNameError:
            return _NO_RESOURCE  # the RPC refuses the name itself first
        return _object_resource(c.tenant, c.collection, key)

    def _upload_uri_locked(self, up: _Multipart) -> str:
        """The resource of the object a multipart upload writes."""
        o = self._objects.get(up.name)
        return self._object_uri(o) if o is not None else _NO_RESOURCE

    def _get(self, name: str) -> _Object:
        o = self._objects.get(name)
        if o is None or o.msg.state == _DELETED:
            raise ConnectError(Code.NOT_FOUND, f"{name} not found")
        return o

    @staticmethod
    def _parent(parent: str) -> None:
        try:
            CollectionName.parse(parent)
        except InvalidNameError as err:
            raise ConnectError(Code.INVALID_ARGUMENT, str(err)) from err

    def _collection_exists_locked(self, parent: str) -> bool:
        """Whether parent was named, bootstrapped, or holds an object."""
        name = CollectionName.parse(parent).collection
        prefix = parent + _OBJECTS_SEP
        return (
            name in self._named
            or name in self._bound
            or any(o.msg.name.startswith(prefix) for o in self._objects.values())
        )

    def _by_id(self, object_id: str) -> _Object | None:
        return next((o for o in self._objects.values() if o.msg.object_id == object_id), None)

    # ─── ObjectService ──────────────────────────────────────────────────────

    def upload_object(
        self, request: object_service_pb2.UploadObjectRequest, ctx: Context
    ) -> object_service_pb2.UploadObjectResponse:
        self._parent(request.parent)
        _require_checksum(request.checksum_value)
        with self._lock:
            self._allow_locked(
                ctx, request, self._child_uri(request.parent, request.key), str(Op.PUT)
            )
            o, v = self._claim(request, ctx)
            bound = _Binding(
                request.size_hint_bytes,
                request.checksum_value,
                request.content_type,
                True,
                o.cache_control,
            )
            if v is not None:
                # A new version of o: its own URL, never presigned again.
                v.bound = bound
                url = self._signed(
                    f"{o.msg.object_id}?{urlencode({_VERSION_QUERY: v.msg.version_id})}", _PUT
                )
                url.required_headers.update(bound.headers())
                return object_service_pb2.UploadObjectResponse(
                    object=o.msg, upload_url=url, version_id=v.msg.version_id
                )
            o.bound = bound
            url = self._signed(o.msg.object_id, _PUT)
            url.required_headers.update(o.bound.headers())
            return object_service_pb2.UploadObjectResponse(object=o.msg, upload_url=url)

    def complete_object(
        self, request: object_service_pb2.CompleteObjectRequest, ctx: Context
    ) -> types_pb2.Object:
        with self._lock:
            o = self._objects.get(request.name)
            if o is None:
                raise ConnectError(Code.NOT_FOUND, f"{request.name} not found")
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.PUT))
            if request.version_id:
                return self._complete_version_locked(o, request)
            # As the server: completing a completed object returns it.
            if o.msg.state == _AVAILABLE:
                return o.msg
            if o.put is None:
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    "nothing was uploaded",
                    error_reason_pb2.ERROR_REASON_OBJECT_NOT_UPLOADED,
                )
            # The ETag is optional; one that is given must be the content's.
            if request.etag and request.etag != _etag(o.put):
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    "the ETag is not the uploaded content's",
                    error_reason_pb2.ERROR_REASON_CONTENT_MISMATCH,
                )
            registered = o.bound.checksum if o.bound else ""
            if request.checksum_value and request.checksum_value != registered:
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    "checksum_value differs from the registered one",
                    error_reason_pb2.ERROR_REASON_CONTENT_MISMATCH,
                )
            self._commit(o, o.put, registered)
            self._record_first_version(o)
            return o.msg

    def get_object(
        self, request: object_service_pb2.GetObjectRequest, ctx: Context
    ) -> types_pb2.Object:
        with self._lock:
            o = self._get(request.name)
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.GET))
            return o.msg

    def lookup_object(
        self, request: object_service_pb2.LookupObjectRequest, ctx: Context
    ) -> types_pb2.Object:
        prefix = request.parent + _OBJECTS_SEP
        with self._lock:
            for o in self._objects.values():
                if (
                    o.msg.name.startswith(prefix)
                    and o.msg.key == request.key
                    and o.msg.state != _DELETED
                ):
                    self._allow_locked(ctx, request, self._object_uri(o), str(Op.GET))
                    return o.msg
        raise ConnectError(Code.NOT_FOUND, f"{request.parent} has no key {request.key!r}")

    def list_objects(
        self, request: object_service_pb2.ListObjectsRequest, ctx: Context
    ) -> object_service_pb2.ListObjectsResponse:
        unhonoured = _unhonoured_list_field(request)
        if unhonoured:
            raise ConnectError(
                Code.UNIMPLEMENTED,
                f"paladin.testing: ListObjects does not apply {unhonoured}; the server does, "
                "so a test would pass on what it would not",
            )
        self._parent(request.parent)
        prefix = request.parent + _OBJECTS_SEP
        with self._lock:
            self._allow_locked(ctx, request, self._child_uri(request.parent, ""), str(Op.LIST))
            # After the authorization, as the server: a denied caller learns
            # nothing of which collections exist.
            if not self._collection_exists_locked(request.parent):
                raise _with_reason(Code.NOT_FOUND, f"collection {request.parent!r} not found")
            found = sorted(
                (
                    o.msg
                    for o in self._objects.values()
                    if o.msg.name.startswith(prefix) and o.msg.state == _AVAILABLE
                ),
                key=lambda m: m.key,
            )
        try:
            start = int(request.page.page_token or 0)
        except ValueError as err:
            raise ConnectError(Code.INVALID_ARGUMENT, "bad page token") from err
        end = min(start + (request.page.page_size or DEFAULT_PAGE_SIZE), len(found))
        resp = object_service_pb2.ListObjectsResponse(
            objects=found[start:end], page=pagination_pb2.PageResponse()
        )
        if end < len(found):
            resp.page.next_page_token = str(end)
        return resp

    def download_object(
        self, request: object_service_pb2.DownloadObjectRequest, ctx: Context
    ) -> object_service_pb2.DownloadObjectResponse:
        with self._lock:
            o = self._get(request.name)
            self._allow_locked(
                ctx, request, self._object_uri(o), str(Op.OBJECT_PRESIGN), str(Op.GET)
            )
            if o.msg.state != _AVAILABLE:
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    "the object is not complete",
                    error_reason_pb2.ERROR_REASON_OBJECT_STATE,
                )
            etag, query = self._read_as(o, request.version_id)
            url = self._signed(o.msg.object_id + (f"?{urlencode(query)}" if query else ""), _GET)
            if request.require_etag_match:
                url.required_headers[_IF_MATCH] = f'"{etag}"'
            return object_service_pb2.DownloadObjectResponse(object=o.msg, download_url=url)

    def delete_object(
        self, request: object_service_pb2.DeleteObjectRequest, ctx: Context
    ) -> object_service_pb2.DeleteObjectResponse:
        with self._lock:
            if request.permanent:
                # As the server: one in the trash is purged too, and the path
                # is free again.
                o = self._objects.get(request.name)
                if o is None:
                    raise ConnectError(Code.NOT_FOUND, f"{request.name} not found")
                self._allow_locked(ctx, request, self._object_uri(o), str(Op.DELETE))
                _check_version(o, request.resource_version)
                del self._objects[request.name]
                return object_service_pb2.DeleteObjectResponse()
            o = self._get(request.name)
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.DELETE))
            _check_version(o, request.resource_version)
            if o.msg.public_url:
                raise _public_rule(
                    "a public object is deleted with permanent=true; it has no trash"
                )
            o.msg.state = _DELETED  # in the trash, still holding its key
            _bump(o)
            o.body = None
            self._record_delete_marker(o)
            return object_service_pb2.DeleteObjectResponse()

    # ─── PresignService ─────────────────────────────────────────────────────

    def regenerate_upload_url(
        self, request: presign_service_pb2.RegenerateUploadUrlRequest, ctx: Context
    ) -> presign_service_pb2.RegenerateUploadUrlResponse:
        """Presigns a PENDING object's upload URL again, bound as the first
        was."""
        with self._lock:
            o = self._get(request.name)
            if o.msg.state != _PENDING or o.bound is None:
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    "the object is not pending",
                    error_reason_pb2.ERROR_REASON_OBJECT_STATE,
                )
            self._allow_locked(
                ctx, request, self._object_uri(o), str(Op.OBJECT_PRESIGN), str(Op.PUT)
            )
            url = self._signed(o.msg.object_id, _PUT)
            url.required_headers.update(o.bound.headers())
            return presign_service_pb2.RegenerateUploadUrlResponse(upload_url=url)

    def presign_download(
        self, request: presign_service_pb2.PresignDownloadRequest, ctx: Context
    ) -> presign_service_pb2.PresignDownloadResponse:
        """Presigns a GET of an AVAILABLE object on the fake's storage, as the
        server does: an absent TTL is ``DEFAULT_DOWNLOAD_TTL``, one that is
        negative or above ``MAX_PRESIGN_TTL`` is INVALID_ARGUMENT, a name that
        is not an object's INVALID_ARGUMENT, an unknown object NOT_FOUND, and
        one that is not AVAILABLE FAILED_PRECONDITION."""
        try:
            ObjectName.parse(request.name)
        except InvalidNameError as err:
            raise ConnectError(Code.INVALID_ARGUMENT, str(err)) from err
        ttl = request.ttl.ToTimedelta() if request.HasField("ttl") else timedelta(0)
        if ttl < timedelta(0) or ttl > MAX_PRESIGN_TTL:
            raise ConnectError(Code.INVALID_ARGUMENT, f"ttl {ttl} is outside 0..{MAX_PRESIGN_TTL}")
        ttl = ttl or DEFAULT_DOWNLOAD_TTL
        with self._lock:
            o = self._get(request.name)
            if o.msg.state != _AVAILABLE:
                state = types_pb2.ObjectState.Name(o.msg.state)
                raise _refusal(
                    Code.FAILED_PRECONDITION,
                    f"object state {state} does not allow GET",
                    error_reason_pb2.ERROR_REASON_OBJECT_STATE,
                )
            self._allow_locked(
                ctx, request, self._object_uri(o), str(Op.OBJECT_PRESIGN), str(Op.GET)
            )
            etag, query = self._read_as(o, request.version_id)
            if request.content_disposition:
                query[_DISPOSITION_QUERY] = request.content_disposition
            path = o.msg.object_id + (f"?{urlencode(query)}" if query else "")
            url = self._signed(path, _GET)
            url.expires_at_rfc3339 = (datetime.now(UTC) + ttl).strftime(_RFC3339_UTC)
            if request.require_etag_match:
                url.required_headers[_IF_MATCH] = f'"{etag}"'
            return presign_service_pb2.PresignDownloadResponse(download_url=url)

    # ─── MultipartUploadService ─────────────────────────────────────────────

    def initiate_multipart_upload(
        self, request: multipart_service_pb2.InitiateMultipartUploadRequest, ctx: Context
    ) -> multipart_service_pb2.InitiateMultipartUploadResponse:
        self._parent(request.parent)
        if request.size_bytes <= 0:
            raise ConnectError(Code.INVALID_ARGUMENT, "size_bytes must be positive")
        with self._lock:
            self._allow_locked(
                ctx, request, self._child_uri(request.parent, request.key), str(Op.PUT)
            )
            o, v = self._claim(request, ctx)
            upload_id = str(uuid.uuid4())
            up = _Multipart(o.msg.name, request.size_bytes)
            self._uploads[upload_id] = up
            answered = o.msg
            if v is not None:
                # A new version of o: the session completes it, and the answer
                # names only the object, as the server's does.
                up.version = v.msg.version_id
                answered = types_pb2.Object(
                    name=o.msg.name,
                    object_id=o.msg.object_id,
                    tenant_id=o.msg.tenant_id,
                    collection=o.msg.collection,
                    key=o.msg.key,
                )
            return multipart_service_pb2.InitiateMultipartUploadResponse(
                object=answered,
                upload_id=upload_id,
                recommended_part_size=PART_SIZE,
                total_parts=-(-request.size_bytes // PART_SIZE),
            )

    def presign_part(
        self, request: multipart_service_pb2.PresignPartRequest, ctx: Context
    ) -> multipart_service_pb2.PresignPartResponse:
        _require_checksum(request.checksum_value)
        with self._lock:
            up = self._uploads.get(request.upload_id)
            if up is None:
                raise ConnectError(Code.NOT_FOUND, f"upload {request.upload_id} not found")
            self._allow_locked(
                ctx, request, self._upload_uri_locked(up), str(Op.OBJECT_PRESIGN), str(Op.PUT)
            )
            total = -(-up.size // PART_SIZE)
            n = request.part_number
            if not 1 <= n <= total:
                raise ConnectError(Code.INVALID_ARGUMENT, f"part {n} out of range 1..{total}")
            length = PART_SIZE if n < total else up.size - (total - 1) * PART_SIZE
            up.bindings[n] = _Binding(length, request.checksum_value)
            url = self._signed(f"{request.upload_id}?{_PART}={n}", _PUT)
            url.required_headers.update(up.bindings[n].headers())
        return multipart_service_pb2.PresignPartResponse(upload_url=url)

    def complete_multipart_upload(
        self, request: multipart_service_pb2.CompleteMultipartUploadRequest, ctx: Context
    ) -> types_pb2.Object:
        with self._lock:
            up = self._uploads.get(request.upload_id)
            if up is None:
                raise ConnectError(Code.NOT_FOUND, f"upload {request.upload_id} not found")
            self._allow_locked(ctx, request, self._upload_uri_locked(up), str(Op.PUT))
            body = bytearray()
            for i, part in enumerate(request.parts):
                data = up.parts.get(part.part_number)
                bound = up.bindings.get(part.part_number)
                if (
                    data is None
                    or part.part_number != i + 1
                    or part.etag != _etag(data)
                    or bound is None
                    or part.checksum_value != bound.checksum
                ):
                    raise _refusal(
                        Code.FAILED_PRECONDITION,
                        f"part {part.part_number} is not the uploaded one",
                        error_reason_pb2.ERROR_REASON_PARTS_REJECTED,
                    )
                body += data
            o = self._objects[up.name]
            # As the server: the composite of the parts' checksums, over the
            # part size the upload was told to use.
            checksum = types_pb2.ChecksumDigest(
                algorithm=CHECKSUM_SHA256,
                value=_composite_sha256([p.checksum_value for p in request.parts]),
                part_size_bytes=PART_SIZE,
            )
            if up.version:
                if o.msg.state != _AVAILABLE:
                    raise _refusal(
                        Code.FAILED_PRECONDITION,
                        _MSG_VERSION_OBJECT_GONE,
                        error_reason_pb2.ERROR_REASON_OBJECT_STATE,
                    )
                v = o.pending[up.version]
                _store_version(v, bytes(body), checksum)
                self._promote_locked(o, v)
                del self._uploads[request.upload_id]
                return o.msg
            self._commit(o, bytes(body), "")
            o.msg.checksum.CopyFrom(checksum)
            self._record_first_version(o)
            del self._uploads[request.upload_id]
            return o.msg

    def list_parts(
        self, request: multipart_service_pb2.ListPartsRequest, ctx: Context
    ) -> multipart_service_pb2.ListPartsResponse:
        with self._lock:
            up = self._uploads.get(request.upload_id)
            if up is None:
                raise ConnectError(Code.NOT_FOUND, f"upload {request.upload_id} not found")
            self._allow_locked(ctx, request, self._upload_uri_locked(up), str(Op.LIST))
            return multipart_service_pb2.ListPartsResponse(
                parts=[
                    types_pb2.PartInfo(part_number=n, size_bytes=len(data), etag=_etag(data))
                    for n, data in sorted(up.parts.items())
                ],
                page=pagination_pb2.PageResponse(),
            )

    def abort_multipart_upload(
        self, request: multipart_service_pb2.AbortMultipartUploadRequest, ctx: Context
    ) -> multipart_service_pb2.AbortMultipartUploadResponse:
        with self._lock:
            up = self._uploads.get(request.upload_id)
            if up is not None:
                self._allow_locked(ctx, request, self._upload_uri_locked(up), str(Op.DELETE))
                del self._uploads[request.upload_id]
                if up.version:
                    # Only the new version goes; the object stays as it reads.
                    owner = self._objects.get(up.name)
                    if owner is not None:
                        owner.pending.pop(up.version, None)
                else:
                    self._objects.pop(up.name, None)
        return multipart_service_pb2.AbortMultipartUploadResponse()

    # ─── Versioning ─────────────────────────────────────────────────────────

    def set_versioning(self, collection: CollectionName, on: bool) -> None:
        """Turn versioning on or off for ``collection``, as
        BucketService.SetVersioning does for its bucket on the server; off
        until set. With it on, an upload to a key taken makes a new version,
        the first completion records the object's first version, and a soft
        delete records a delete marker; with it off, an upload to a key taken
        needs replace_existing. Turning it off keeps the versions there are."""
        with self._lock:
            if on:
                self._versioned.add(str(collection))
            else:
                self._versioned.discard(str(collection))

    def _versioned_locked(self, o: _Object) -> bool:
        return o.msg.name.partition(_OBJECTS_SEP)[0] in self._versioned

    def _next_seq(self) -> int:
        self._seq += 1
        return self._seq

    def _new_version_locked(self, ctx: Context, request: Any, o: _Object) -> _Version:
        """An upload to ``o``'s key: a new version with versioning on, a
        replacement with it off and replace_existing set, and ALREADY_EXISTS
        otherwise or while ``o`` is not AVAILABLE. A replacement is also a
        delete of ``o``."""
        if o.msg.state != _AVAILABLE:
            raise _refusal(
                Code.ALREADY_EXISTS, _MSG_KEY_TAKEN, error_reason_pb2.ERROR_REASON_OBJECT_EXISTS
            )
        versioned = self._versioned_locked(o)
        if not versioned and not request.replace_existing:
            raise _refusal(
                Code.ALREADY_EXISTS, _MSG_KEY_TAKEN, error_reason_pb2.ERROR_REASON_OBJECT_EXISTS
            )
        if not versioned:
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.DELETE))
        version_id = str(uuid.uuid4())
        v = _Version(
            object_service_pb2.ObjectVersion(
                name=f"{o.msg.name}{_VERSIONS_SEP}{version_id}",
                version_id=version_id,
                object_id=o.msg.object_id,
                content_type=request.content_type,
                metadata=dict(request.metadata),
                tags=dict(request.tags),
            ),
            self._next_seq(),
            replaces=not versioned,
        )
        o.pending[version_id] = v
        return v

    def _snapshot(self, o: _Object) -> _Version:
        """The bytes ``o`` reads as, as a version of their own dated when they
        were committed, as the server records bytes no version holds."""
        version_id = str(uuid.uuid4())
        msg = object_service_pb2.ObjectVersion(
            name=f"{o.msg.name}{_VERSIONS_SEP}{version_id}",
            version_id=version_id,
            object_id=o.msg.object_id,
            size_bytes=o.msg.size_bytes,
            etag=o.msg.etag,
            content_type=o.msg.content_type,
            metadata=dict(o.msg.metadata),
            tags=dict(o.msg.tags),
        )
        if o.msg.HasField("checksum"):
            msg.checksum.CopyFrom(o.msg.checksum)
        msg.created_at.FromDatetime(o.committed_at or datetime.now(UTC))
        return _Version(msg, self._next_seq(), body=o.body, promoted=True)

    def _record_first_version(self, o: _Object) -> None:
        """Make the bytes ``o`` was just committed with its first version,
        when its collection keeps versions."""
        if not self._versioned_locked(o) or o.versions:
            return
        v = self._snapshot(o)
        o.versions.append(v)
        o.current = v.msg.version_id

    def _promote_locked(self, o: _Object, v: _Version) -> None:
        """Make ``v``, stored and checked, ``o``'s current version; a
        replacement drops the version it replaced."""
        if not o.versions:
            first = self._snapshot(o)
            o.versions.append(first)
            o.current = first.msg.version_id
        if v.replaces and not self._versioned_locked(o):
            o.versions = [old for old in o.versions if old.msg.version_id != o.current]
        v.msg.created_at.GetCurrentTime()
        v.promoted = True
        del o.pending[v.msg.version_id]
        o.versions.append(v)
        _point_at(o, v)
        _bump(o)

    def _version_elsewhere_locked(self, o: _Object, version_id: str) -> bool:
        return any(
            version_id in other.pending or _promoted(other, version_id) is not None
            for other in self._objects.values()
            if other is not o
        )

    def _complete_version_locked(
        self, o: _Object, request: object_service_pb2.CompleteObjectRequest
    ) -> types_pb2.Object:
        """CompleteObject of version_id: the version's promote, or ``o`` as it
        reads when the version was promoted already."""
        version_id = _version_id(request.version_id)
        if _promoted(o, version_id) is not None:
            return o.msg
        v = o.pending.get(version_id)
        if v is None:
            if self._version_elsewhere_locked(o, version_id):
                raise ConnectError(Code.NOT_FOUND, _MSG_VERSION_NOT_OF_OBJECT)
            raise ConnectError(Code.NOT_FOUND, _MSG_VERSION_NOT_IN_FLIGHT)
        if v.put is None:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_NOT_UPLOADED,
                error_reason_pb2.ERROR_REASON_OBJECT_NOT_UPLOADED,
            )
        if request.etag and request.etag != _etag(v.put):
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_ETAG_MISMATCH,
                error_reason_pb2.ERROR_REASON_CONTENT_MISMATCH,
            )
        registered = v.bound.checksum if v.bound else ""
        if request.checksum_value and request.checksum_value != registered:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_VERSION_CHECKSUM,
                error_reason_pb2.ERROR_REASON_CONTENT_MISMATCH,
            )
        if o.msg.state != _AVAILABLE:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_VERSION_OBJECT_GONE,
                error_reason_pb2.ERROR_REASON_OBJECT_STATE,
            )
        _store_version(
            v, v.put, types_pb2.ChecksumDigest(algorithm=CHECKSUM_SHA256, value=registered)
        )
        self._promote_locked(o, v)
        return o.msg

    @staticmethod
    def _read_as(o: _Object, version_id: str) -> tuple[str, dict[str, str]]:
        """The ETag and storage query a download of ``o`` reads: those of
        ``version_id``, or ``o``'s own when it is empty."""
        if not version_id:
            return o.msg.etag, {}
        v = _promoted(o, _version_id(version_id))
        if v is None or v.msg.is_delete_marker or v.body is None:
            raise ConnectError(Code.NOT_FOUND, _MSG_NO_VERSION_BYTES)
        return v.msg.etag, {_VERSION_QUERY: v.msg.version_id}

    def _object_of_locked(self, name: str) -> _Object:
        """The object called ``name`` in any state, the trash included, as
        the versioning RPCs find it."""
        o = self._objects.get(name)
        if o is None:
            raise ConnectError(Code.NOT_FOUND, _MSG_OBJECT_NOT_FOUND)
        return o

    def list_object_versions(
        self, request: object_service_pb2.ListObjectVersionsRequest, ctx: Context
    ) -> object_service_pb2.ListObjectVersionsResponse:
        """An object's promoted versions, newest first, a delete marker among
        them; an object in the trash is listed too."""
        try:
            ObjectName.parse(request.parent)
        except InvalidNameError as err:
            raise ConnectError(Code.INVALID_ARGUMENT, str(err)) from err
        with self._lock:
            o = self._object_of_locked(request.parent)
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.GET))
            page = _after_cursor(_newest_first(o), request.page.page_token)
            size = request.page.page_size
            if not 0 < size <= _MAX_VERSION_PAGE_SIZE:
                size = _DEFAULT_VERSION_PAGE_SIZE
            resp = object_service_pb2.ListObjectVersionsResponse(
                versions=[_version_message(o, v) for v in page[:size]],
                page=pagination_pb2.PageResponse(),
            )
            # As the server: a full page has a next one, empty if none follows.
            if len(page) >= size:
                resp.page.next_page_token = _version_cursor(page[size - 1])
            return resp

    def get_object_version(
        self, request: object_service_pb2.GetObjectVersionRequest, ctx: Context
    ) -> object_service_pb2.ObjectVersion:
        """One promoted version of an object, in the trash or not."""
        name = _parse_version_name(request.name)
        with self._lock:
            o = self._object_of_locked(str(name.object))
            self._allow_locked(ctx, request, self._object_uri(o), str(Op.GET))
            v = _promoted(o, name.version)
            if v is None:
                if self._version_elsewhere_locked(o, name.version):
                    raise ConnectError(Code.NOT_FOUND, _MSG_VERSION_NOT_OF_OBJECT)
                raise ConnectError(Code.NOT_FOUND, _MSG_VERSION_NOT_FOUND)
            return _version_message(o, v)

    def _repointable_locked(self, ctx: Context, request: Any, op: Op) -> tuple[_Object, _Version]:
        """The object and version a restore or a delete of a version names,
        refused as the server refuses: the resource_version first, then
        ``op``, then a version that is not the object's, the trash, a delete
        marker, and a version without bytes; a stale resource_version last."""
        if not request.resource_version:
            raise ConnectError(Code.INVALID_ARGUMENT, _MSG_RV_REQUIRED)
        try:
            version = int(request.resource_version)
        except ValueError as err:
            raise ConnectError(Code.INVALID_ARGUMENT, f"invalid resource_version: {err}") from err
        if version < 1:
            raise ConnectError(Code.INVALID_ARGUMENT, _MSG_RV_REQUIRED)
        name = _parse_version_name(request.name)
        o = self._object_of_locked(str(name.object))
        self._allow_locked(ctx, request, self._object_uri(o), str(op))
        v = _promoted(o, name.version)
        if v is None:
            raise ConnectError(Code.NOT_FOUND, _MSG_VERSION_NOT_OF_OBJECT)
        if o.msg.state != _AVAILABLE:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_VERSION_TRASHED,
                error_reason_pb2.ERROR_REASON_OBJECT_STATE,
            )
        if v.msg.is_delete_marker:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_VERSION_IS_MARKER,
                error_reason_pb2.ERROR_REASON_OBJECT_VERSION_STATE,
            )
        if v.body is None:
            raise _refusal(
                Code.FAILED_PRECONDITION,
                _MSG_VERSION_NO_BYTES,
                error_reason_pb2.ERROR_REASON_OBJECT_VERSION_STATE,
            )
        if request.resource_version != o.msg.resource_version:
            raise _with_reason(
                Code.ABORTED,
                f"object version conflict: expected {request.resource_version}, "
                f"current {o.msg.resource_version}",
            )
        return o, v

    def restore_object_version(
        self, request: object_service_pb2.RestoreObjectVersionRequest, ctx: Context
    ) -> types_pb2.Object:
        """Make a version with bytes the object's current one again; restoring
        the current one changes nothing."""
        with self._lock:
            o, v = self._repointable_locked(ctx, request, Op.PUT)
            if v.msg.version_id != o.current:
                _point_at(o, v)
                _bump(o)
            return o.msg

    def delete_object_version(
        self, request: object_service_pb2.DeleteObjectVersionRequest, ctx: Context
    ) -> object_service_pb2.DeleteObjectVersionResponse:
        """Remove one version and its bytes. Deleting the current one makes
        the newest other version with bytes current; the last one with bytes
        is refused. The fake keeps no locks, so none refuses it."""
        with self._lock:
            o, v = self._repointable_locked(ctx, request, Op.DELETE)
            if v.msg.version_id == o.current:
                successor = next(
                    (
                        other
                        for other in _newest_first(o)
                        if other is not v
                        and not other.msg.is_delete_marker
                        and other.body is not None
                    ),
                    None,
                )
                if successor is None:
                    raise _refusal(
                        Code.FAILED_PRECONDITION,
                        _MSG_LAST_VERSION,
                        error_reason_pb2.ERROR_REASON_OBJECT_VERSION_STATE,
                    )
                _point_at(o, successor)
                _bump(o)
            o.versions = [old for old in o.versions if old is not v]
            return object_service_pb2.DeleteObjectVersionResponse(object=o.msg)

    def _record_delete_marker(self, o: _Object) -> None:
        """Make a delete marker ``o``'s current version, as a soft delete in a
        collection with versioning on does."""
        if not self._versioned_locked(o):
            return
        version_id = str(uuid.uuid4())
        marker = _Version(
            object_service_pb2.ObjectVersion(
                name=f"{o.msg.name}{_VERSIONS_SEP}{version_id}",
                version_id=version_id,
                object_id=o.msg.object_id,
                is_delete_marker=True,
                content_type=o.msg.content_type,
            ),
            self._next_seq(),
            promoted=True,
        )
        marker.msg.created_at.GetCurrentTime()
        o.versions.append(marker)
        o.current = version_id

    # ─── StorageBootstrapService ────────────────────────────────────────────

    def ensure_tenant_storage(
        self, request: storage_bootstrap_service_pb2.EnsureTenantStorageRequest, ctx: Context
    ) -> storage_bootstrap_service_pb2.EnsureTenantStorageResponse:
        """Records the bucket and the collections, and reports which this call
        created. Any backend id is taken to exist; a collection takes objects
        whether bootstrapped or not."""
        if not request.backend_id or not (
            _MIN_BUCKET_LEN <= len(request.bucket) <= _MAX_BUCKET_LEN
        ):
            raise ConnectError(
                Code.INVALID_ARGUMENT,
                "a backend id and a bucket of 3 to 63 characters are required",
            )
        resp = storage_bootstrap_service_pb2.EnsureTenantStorageResponse()
        with self._lock:
            self._allow_locked(ctx, request, _NO_RESOURCE, str(Op.MANAGE))
            bucket = (request.backend_id, request.bucket)
            if bucket not in self._buckets:
                self._buckets.add(bucket)
                resp.bucket_created = True
            for c in request.collections:
                if c in self._bound:
                    resp.collections_existing.append(c)
                else:
                    self._bound.add(c)
                    resp.collections_created.append(c)
        return resp

    # ─── Storage ────────────────────────────────────────────────────────────

    def _serve_public(self, environ: WSGIEnvironment, start_response: StartResponse) -> list[bytes]:
        """An unsigned GET of a public object, as the store answers it: the
        bytes with the collection's Cache-Control, 404 once it is gone."""
        if environ["REQUEST_METHOD"] != _GET:
            return _status(start_response, HTTPStatus.FORBIDDEN, "anonymous access is read-only")
        url = self.url + environ["PATH_INFO"]
        with self._lock:
            found = next((o for o in self._objects.values() if o.msg.public_url == url), None)
            # The store knows nothing of the object's state: it serves what a
            # PUT stored before CompleteObject as readily as the committed body.
            body = None
            if found is not None and found.msg.state == _AVAILABLE:
                body = found.body
            elif found is not None and found.msg.state == _PENDING:
                body = found.put
            content_type = found.msg.content_type if found is not None else ""
        if body is None:
            return _status(start_response, HTTPStatus.NOT_FOUND, "no such key")
        start_response(
            "200 OK",
            [
                (_CONTENT_TYPE, content_type),
                (_CACHE_CONTROL, PUBLIC_CACHE_CONTROL),
                (_CONTENT_LENGTH, str(len(body))),
            ],
        )
        return [body]

    def _storage(self, environ: WSGIEnvironment, start_response: StartResponse) -> list[bytes]:
        object_id = environ["PATH_INFO"][len(_STORAGE) :]
        raw_query = environ.get("QUERY_STRING", "")
        query = parse_qs(raw_query)
        method = environ["REQUEST_METHOD"]
        op = StorageOp(method, environ["PATH_INFO"] + (f"?{raw_query}" if raw_query else ""))
        body = (
            environ["wsgi.input"].read(int(environ.get("CONTENT_LENGTH") or 0))
            if method == _PUT
            else b""
        )
        with self._lock:
            self._storage_ops.append(op)
            fault, after_store = self._fault, self._after_store
        failed = fault(op) if fault is not None else None
        if failed is not None:
            return _status(start_response, *failed)
        if method == _PUT:
            with self._lock:
                if _PART in query:
                    up = self._uploads.get(object_id)
                    if up is None:
                        return _status(start_response, "404 Not Found")
                    n = int(query[_PART][0])
                    bound = up.bindings.get(n)
                    if bound is None:
                        return _status(start_response, "403 Forbidden")
                    if bound.refuses(environ, body):
                        return _status(start_response, "400 Bad Request")
                    up.parts[n] = body
                else:
                    o = self._by_id(object_id)
                    if o is None:
                        return _status(start_response, "404 Not Found")
                    if _VERSION_QUERY in query:
                        refused = _put_version(o, query[_VERSION_QUERY][0], environ, body)
                        if refused:
                            return _status(start_response, refused)
                        start_response(
                            "200 OK", [("ETag", f'"{_etag(body)}"'), ("Content-Length", "0")]
                        )
                        return [b""]
                    # If-None-Match: * — the key already holds a stored object.
                    if o.put is not None or o.msg.state == _AVAILABLE:
                        return _status(start_response, "412 Precondition Failed")
                    if o.bound is None or o.bound.refuses(environ, body):
                        return _status(start_response, "400 Bad Request")
                    o.put = body
            lost = after_store(op) if after_store is not None else None
            if lost is not None:
                return _status(start_response, *lost)
            start_response("200 OK", [("ETag", f'"{_etag(body)}"'), ("Content-Length", "0")])
            return [b""]
        if method != _GET:
            return _status(start_response, "405 Method Not Allowed")
        with self._lock:
            o = self._by_id(object_id)
            content, etag = None, ""
            if o is not None:
                content, etag = _body_of(o, query.get(_VERSION_QUERY, [""])[0])
        if content is None:
            return _status(start_response, "404 Not Found")
        headers = [("Content-Type", "application/octet-stream")]
        if _DISPOSITION_QUERY in query:
            headers.append((_CONTENT_DISPOSITION, query[_DISPOSITION_QUERY][0]))
        if_match = environ.get(_environ_key(_IF_MATCH), "")
        if if_match and if_match != etag:
            return _status(start_response, "412 Precondition Failed")
        ranged = environ.get("HTTP_RANGE", "")
        if ranged:
            first, _, last = ranged.removeprefix("bytes=").partition("-")
            part = content[int(first) : int(last) + 1 if last else len(content)]
            start_response("206 Partial Content", [*headers, ("Content-Length", str(len(part)))])
            return [part]
        start_response("200 OK", [*headers, ("Content-Length", str(len(content)))])
        return [content]


def _public_rule(what: str) -> ConnectError:
    """The server's answer to a request a public collection refuses."""
    return _refusal(
        Code.FAILED_PRECONDITION,
        f"public collection: {what}",
        error_reason_pb2.ERROR_REASON_PUBLIC_COLLECTION_RULE,
    )


def _failure(procedure: str, code: Code) -> ConnectError:
    """What an injected failure answers with: ``code``, and the reason the
    server attaches to it."""
    return _with_reason(code, f"{procedure} failed by fail_rpc")


def _with_reason(code: Code, message: str) -> ConnectError:
    """``code`` with the ``ErrorInfo`` reason the server attaches to it."""
    reason = _SERVER_REASON.get(code)
    if reason is None:
        return ConnectError(code, message, error_details([]))
    return _refusal(code, message, reason)


def _refusal(code: Code, message: str, reason: int) -> ConnectError:
    """``code`` with ``reason``, for a refusal the server names more exactly
    than by its code."""
    info = error_details_pb2.ErrorInfo(
        reason=error_reason_pb2.ErrorReason.Name(reason), domain=ERROR_DOMAIN
    )
    return ConnectError(code, message, error_details([info]))


def _composite_sha256(parts: list[str]) -> str:
    """The server's composite of SHA-256 part checksums: the base64 SHA-256 of
    their raw digests, in part order, then "-" and the count."""
    whole = hashlib.sha256(b"".join(base64.b64decode(p) for p in parts)).digest()
    return f"{base64.b64encode(whole).decode()}-{len(parts)}"


def _parse_version_name(value: str) -> ObjectVersionName:
    try:
        return ObjectVersionName.parse(value)
    except InvalidNameError as err:
        raise ConnectError(Code.INVALID_ARGUMENT, str(err)) from err


def _store_version(v: _Version, body: bytes, checksum: types_pb2.ChecksumDigest) -> None:
    """Fill ``v`` from the bytes stored for it."""
    v.body = body
    v.msg.size_bytes = len(body)
    v.msg.etag = _etag(body)
    v.msg.checksum.CopyFrom(checksum)


def _promoted(o: _Object, version_id: str) -> _Version | None:
    return next((v for v in o.versions if v.msg.version_id == version_id), None)


def _point_at(o: _Object, v: _Version) -> None:
    """Make ``o`` read as ``v``."""
    o.current = v.msg.version_id
    o.body = v.body
    o.msg.etag = v.msg.etag
    o.msg.size_bytes = v.msg.size_bytes
    o.msg.ClearField("checksum")
    if v.msg.HasField("checksum"):
        o.msg.checksum.CopyFrom(v.msg.checksum)
    o.msg.metadata.clear()
    o.msg.metadata.update(v.msg.metadata)
    o.msg.tags.clear()
    o.msg.tags.update(v.msg.tags)
    if v.msg.content_type:
        o.msg.content_type = v.msg.content_type


def _version_message(o: _Object, v: _Version) -> object_service_pb2.ObjectVersion:
    """``v`` as the RPCs answer it."""
    msg = object_service_pb2.ObjectVersion()
    msg.CopyFrom(v.msg)
    msg.is_current = v.msg.version_id == o.current
    msg.has_bytes = not v.msg.is_delete_marker and v.body is not None
    return msg


def _newest_first(o: _Object) -> list[_Version]:
    """``o``'s versions, newest first, as the server lists them."""
    return sorted(o.versions, key=lambda v: (v.msg.created_at.ToNanoseconds(), v.seq), reverse=True)


def _version_cursor(v: _Version) -> str:
    """The page token after ``v``."""
    return f"{v.msg.created_at.ToJsonString()}{_VERSION_CURSOR_SEP}{v.msg.version_id}"


def _after_cursor(ordered: list[_Version], token: str) -> list[_Version]:
    """The versions of ``ordered``, newest first, past ``token``."""
    if not token:
        return ordered
    at, found, version_id = token.partition(_VERSION_CURSOR_SEP)
    created = timestamp_pb2.Timestamp()
    try:
        created.FromJsonString(at)
        uuid.UUID(version_id)
    except ValueError as err:
        raise ConnectError(Code.INVALID_ARGUMENT, _MSG_MALFORMED_TOKEN) from err
    if not found:
        raise ConnectError(Code.INVALID_ARGUMENT, _MSG_MALFORMED_TOKEN)
    for i, v in enumerate(ordered):
        if v.msg.version_id == version_id:
            return ordered[i + 1 :]
    return [v for v in ordered if v.msg.created_at.ToNanoseconds() < created.ToNanoseconds()]


def _put_version(o: _Object, version_id: str, environ: WSGIEnvironment, body: bytes) -> str:
    """Store a version's PUT; the status refusing it, "" when stored: one
    that breaks its binding, or would overwrite what is stored
    (If-None-Match: *)."""
    v = o.pending.get(version_id)
    if v is None:
        return "412 Precondition Failed" if _promoted(o, version_id) else "404 Not Found"
    if v.put is not None:
        return "412 Precondition Failed"
    if v.bound is None or v.bound.refuses(environ, body):
        return "400 Bad Request"
    v.put = body
    return ""


def _body_of(o: _Object, version_id: str) -> tuple[bytes | None, str]:
    """What a GET of ``o`` reads, and its quoted ETag: the version named, or
    ``o``'s own bytes."""
    if not version_id:
        return o.body, f'"{o.msg.etag}"'
    v = _promoted(o, version_id)
    if v is None:
        return None, ""
    return v.body, f'"{v.msg.etag}"'


def _bump(o: _Object) -> None:
    """Advance the object's resource_version, as the server's trigger does on
    every change to its row."""
    o.msg.resource_version = str(int(o.msg.resource_version) + 1)


def _check_version(o: _Object, version: str) -> None:
    """Refuse a resource_version that is not the object's, as the server
    does: not a number, or one below 1, is INVALID_ARGUMENT, another one
    ABORTED."""
    try:
        number = int(version)
    except ValueError as err:
        raise _with_reason(Code.INVALID_ARGUMENT, f"invalid resource_version: {err}") from err
    if number < 1:
        raise _with_reason(Code.INVALID_ARGUMENT, _MSG_RV_REQUIRED)
    if version != o.msg.resource_version:
        raise _with_reason(Code.ABORTED, "resource_version mismatch")


def _unhonoured_list_field(request: object_service_pb2.ListObjectsRequest) -> str:
    """The ListObjects parameter the fake does not apply, or "" for none."""
    if request.filter:
        return "filter"
    if request.order_by:
        return "order_by"
    if request.sort_order != pagination_pb2.SORT_ORDER_UNSPECIFIED:
        return "sort_order"
    if request.facets.states or request.facets.content_categories:
        return "facets"
    if request.facets.tags:
        return "facets.tags"
    if request.count_facets:
        return "count_facets"
    return ""


def _refuse_control_text(request: Message) -> None:
    """Refuse a request any of whose strings holds a control character, as
    the server does: INVALID_ARGUMENT naming the field, never the value."""
    path = _control_text.find(request)
    if path is not None:
        raise ConnectError(Code.INVALID_ARGUMENT, _control_text.refusal(path))


def _protovalidate() -> Any:
    """The protovalidate module, from the ``testing`` extra."""
    try:
        import protovalidate
    except ImportError as err:
        raise ImportError(TESTING_EXTRA_HINT) from err
    return protovalidate


def _violation_text(violation: ViolationPb) -> str:
    """One violation as the server's message words it: named by its field's
    path, or bare when a rule on the whole message refused it."""
    if violation.field is None:
        return violation.message
    path = ".".join(e.field_name for e in violation.field.elements)
    return f"{path}: {violation.message}"


def _status(start_response: StartResponse, status: str | int, body: str = "") -> list[bytes]:
    if isinstance(status, int):
        status = f"{status} {HTTPStatus(status).phrase}"
    encoded = body.encode()
    start_response(status, [("Content-Length", str(len(encoded)))])
    return [encoded]


def _unimplemented(start_response: StartResponse) -> list[bytes]:
    """What a server answers for a procedure it does not serve."""
    body = json.dumps({"code": "unimplemented", "message": "not served by the fake"}).encode()
    start_response(
        "404 Not Found", [("Content-Type", "application/json"), ("Content-Length", str(len(body)))]
    )
    return [body]

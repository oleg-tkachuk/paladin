"""The fake keeps object versions as the server does (ADR-0054)."""

from __future__ import annotations

import urllib.request
from collections.abc import Iterator

import pytest
from connectrpc.code import Code
from connectrpc.errors import ConnectError

from paladin import upload
from paladin.common.v1 import pagination_pb2, resource_pb2
from paladin.data.v1 import multipart_service_pb2, object_service_pb2, types_pb2
from paladin.testing import PART_SIZE, FakePaladin

CONTENT_TYPE = "application/octet-stream"
KEY = "docs/versioned.txt"
ABSENT_VERSION = "0190b0c5-7f4e-7a2b-9c3d-4e5f60718293"
"""A version id no object has."""

# The server's answers the fake must give, word for word.
KEY_TAKEN = "an object already exists at this key in the collection"
NO_BYTES = "the object has no version by that id with bytes to read"
NOT_OF_OBJECT = "version does not belong to the named object"
NOT_FOUND = "object version not found"
RV_REQUIRED = "resource_version is required"
LAST_VERSION = (
    "the version is the object's last one with bytes; delete the object with DeleteObject"
)
TRASHED = "the object is in the trash; restore it with RestoreObject first"
MALFORMED_PAGE = "page_token: malformed page token"

ONE_PUT = 8 << 20
"""A threshold over every body here, so the upload is one PUT."""


def _fake(versioned: bool) -> Iterator[FakePaladin]:
    with FakePaladin() as f:
        f.set_versioning(f.collection(), versioned)
        yield f


@pytest.fixture
def versioned() -> Iterator[FakePaladin]:
    yield from _fake(True)


@pytest.fixture
def unversioned() -> Iterator[FakePaladin]:
    yield from _fake(False)


def _upload(
    fake: FakePaladin,
    body: bytes,
    *,
    replace: bool = False,
    threshold: int = ONE_PUT,
    key: str = KEY,
) -> types_pb2.Object:
    return upload(
        fake.connect().data,
        parent=str(fake.collection()),
        key=key,
        content_type=CONTENT_TYPE,
        body=body,
        size=len(body),
        multipart_threshold=threshold,
        replace_existing=replace,
    )


def _versions(fake: FakePaladin, name: str) -> list[object_service_pb2.ObjectVersion]:
    resp = fake.connect().data.object.list_object_versions(
        object_service_pb2.ListObjectVersionsRequest(parent=name)
    )
    return list(resp.versions)


def _read_version(fake: FakePaladin, name: str, version_id: str) -> bytes:
    resp = fake.connect().data.object.download_object(
        object_service_pb2.DownloadObjectRequest(name=name, version_id=version_id)
    )
    with urllib.request.urlopen(resp.download_url.url) as got:
        return got.read()


def _refused(err: pytest.ExceptionInfo[ConnectError], code: Code, message: str = "") -> None:
    assert err.value.code == code
    if message:
        assert err.value.message == message


def test_an_upload_to_a_taken_key_needs_versioning_or_replace(unversioned: FakePaladin) -> None:
    _upload(unversioned, b"v1")
    with pytest.raises(ConnectError) as err:
        _upload(unversioned, b"v2")
    _refused(err, Code.ALREADY_EXISTS, KEY_TAKEN)


def test_replace_existing_keeps_one_version(unversioned: FakePaladin) -> None:
    first = _upload(unversioned, b"v1")
    replaced = _upload(unversioned, b"v2", replace=True)
    assert replaced.object_id == first.object_id
    assert unversioned.content(first.name) == b"v2"
    versions = _versions(unversioned, first.name)
    assert len(versions) == 1 and versions[0].is_current


@pytest.mark.parametrize("threshold", [ONE_PUT, PART_SIZE], ids=["one PUT", "multipart"])
def test_versioning_keeps_every_version(versioned: FakePaladin, threshold: int) -> None:
    first = _upload(versioned, b"v1")
    second = b"2" * (2 * PART_SIZE + 1)
    obj = _upload(versioned, second, threshold=threshold)
    assert obj.object_id == first.object_id
    assert obj.resource_version != first.resource_version
    newest, oldest = _versions(versioned, first.name)
    assert newest.is_current and not oldest.is_current
    assert newest.has_bytes and oldest.has_bytes
    assert _read_version(versioned, first.name, oldest.version_id) == b"v1"
    assert versioned.content(first.name) == second


@pytest.mark.parametrize(
    ("version_id", "code", "message"),
    [
        ("v1", Code.INVALID_ARGUMENT, ""),
        (ABSENT_VERSION, Code.NOT_FOUND, NO_BYTES),
    ],
    ids=["not an id", "no such version"],
)
def test_a_version_read_is_refused_as_the_server_refuses_it(
    versioned: FakePaladin, version_id: str, code: Code, message: str
) -> None:
    obj = _upload(versioned, b"v1")
    with pytest.raises(ConnectError) as err:
        _read_version(versioned, obj.name, version_id)
    _refused(err, code, message)


def test_another_objects_version_is_not_this_ones(versioned: FakePaladin) -> None:
    obj = _upload(versioned, b"v1")
    other = _upload(versioned, b"o", key="docs/other.txt")
    others = _versions(versioned, other.name)[0].version_id
    with pytest.raises(ConnectError) as err:
        _read_version(versioned, obj.name, others)
    _refused(err, Code.NOT_FOUND, NO_BYTES)
    get = versioned.connect().data.object.get_object_version
    with pytest.raises(ConnectError) as err:
        get(object_service_pb2.GetObjectVersionRequest(name=f"{obj.name}/versions/{others}"))
    _refused(err, Code.NOT_FOUND, NOT_OF_OBJECT)
    with pytest.raises(ConnectError) as err:
        get(
            object_service_pb2.GetObjectVersionRequest(name=f"{obj.name}/versions/{ABSENT_VERSION}")
        )
    _refused(err, Code.NOT_FOUND, NOT_FOUND)


def test_restore_and_delete_a_version(versioned: FakePaladin) -> None:
    obj = _upload(versioned, b"v1")
    _upload(versioned, b"v2")
    newest, oldest = _versions(versioned, obj.name)
    objects = versioned.connect().data.object
    rv = objects.get_object(object_service_pb2.GetObjectRequest(name=obj.name)).resource_version

    with pytest.raises(ConnectError) as err:
        objects.restore_object_version(
            object_service_pb2.RestoreObjectVersionRequest(
                name=oldest.name, resource_version=rv + "0"
            )
        )
    _refused(err, Code.ABORTED)
    with pytest.raises(ConnectError) as err:
        objects.restore_object_version(
            object_service_pb2.RestoreObjectVersionRequest(name=oldest.name, resource_version="0")
        )
    _refused(err, Code.INVALID_ARGUMENT, RV_REQUIRED)
    with pytest.raises(ConnectError) as err:
        objects.delete_object(
            object_service_pb2.DeleteObjectRequest(name=obj.name, resource_version="0")
        )
    _refused(err, Code.INVALID_ARGUMENT, RV_REQUIRED)
    restored = objects.restore_object_version(
        object_service_pb2.RestoreObjectVersionRequest(name=oldest.name, resource_version=rv)
    )
    assert versioned.content(obj.name) == b"v1"
    assert restored.resource_version != rv

    # Deleting the current version makes the newest other one current.
    deleted = objects.delete_object_version(
        object_service_pb2.DeleteObjectVersionRequest(
            name=oldest.name, resource_version=restored.resource_version
        )
    )
    assert versioned.content(obj.name) == b"v2"
    with pytest.raises(ConnectError) as err:
        objects.delete_object_version(
            object_service_pb2.DeleteObjectVersionRequest(
                name=newest.name, resource_version=deleted.object.resource_version
            )
        )
    _refused(err, Code.FAILED_PRECONDITION, LAST_VERSION)


def test_a_soft_delete_records_a_delete_marker(versioned: FakePaladin) -> None:
    obj = _upload(versioned, b"v1")
    objects = versioned.connect().data.object
    objects.delete_object(
        object_service_pb2.DeleteObjectRequest(name=obj.name, resource_version=obj.resource_version)
    )
    marker, kept = _versions(versioned, obj.name)
    assert marker.is_delete_marker and marker.is_current and not marker.has_bytes
    assert kept.has_bytes
    for version in (kept, marker):
        with pytest.raises(ConnectError) as err:
            objects.restore_object_version(
                object_service_pb2.RestoreObjectVersionRequest(
                    name=version.name, resource_version="1"
                )
            )
        _refused(err, Code.FAILED_PRECONDITION, TRASHED)


def test_versions_page_newest_first(versioned: FakePaladin) -> None:
    obj = _upload(versioned, b"v1")
    _upload(versioned, b"v2")
    _upload(versioned, b"v3")
    page_size = 2
    objects = versioned.connect().data.object
    first = objects.list_object_versions(
        object_service_pb2.ListObjectVersionsRequest(
            parent=obj.name, page=pagination_pb2.PageRequest(page_size=page_size)
        )
    )
    assert len(first.versions) == page_size and first.page.next_page_token
    rest = objects.list_object_versions(
        object_service_pb2.ListObjectVersionsRequest(
            parent=obj.name,
            page=pagination_pb2.PageRequest(
                page_size=page_size, page_token=first.page.next_page_token
            ),
        )
    )
    assert len(rest.versions) == 1 and not rest.page.next_page_token
    assert _read_version(versioned, obj.name, rest.versions[0].version_id) == b"v1"
    with pytest.raises(ConnectError) as err:
        objects.list_object_versions(
            object_service_pb2.ListObjectVersionsRequest(
                parent=obj.name, page=pagination_pb2.PageRequest(page_token="nonsense")
            )
        )
    _refused(err, Code.INVALID_ARGUMENT, MALFORMED_PAGE)


def test_aborting_a_new_version_keeps_the_object(versioned: FakePaladin) -> None:
    obj = _upload(versioned, b"v1")
    multipart = versioned.connect().data.multipart_upload
    up = multipart.initiate_multipart_upload(
        multipart_service_pb2.InitiateMultipartUploadRequest(
            parent=str(versioned.collection()),
            key=KEY,
            content_type=CONTENT_TYPE,
            size_bytes=PART_SIZE + 1,
            checksum_algorithm=resource_pb2.CHECKSUM_ALGORITHM_SHA256,
        )
    )
    multipart.abort_multipart_upload(
        multipart_service_pb2.AbortMultipartUploadRequest(
            object_name=up.object.name, upload_id=up.upload_id
        )
    )
    assert versioned.content(obj.name) == b"v1"


def test_an_unversioned_collection_records_no_versions(unversioned: FakePaladin) -> None:
    obj = _upload(unversioned, b"v1")
    assert _versions(unversioned, obj.name) == []
    with pytest.raises(ConnectError) as err:
        _read_version(unversioned, obj.name, ABSENT_VERSION)
    _refused(err, Code.NOT_FOUND, NO_BYTES)

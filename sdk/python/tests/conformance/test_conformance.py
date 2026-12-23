"""The shared SDK scenarios (sdk/testdata/scenarios.json) against paladin.testing
on every run, and against a live server — the compose stack
backend/scripts/verify-stack.sh boots, phase sdk. The Go SDK runs the same
scenarios against its own fake and the same server.

    PALADIN_SDK_DATA_URL=… PALADIN_SDK_TOKEN=… PALADIN_SDK_COLLECTION=… \\
    PALADIN_SDK_VERSIONED_COLLECTION=… \\
    PALADIN_SDK_CONFORMANCE=1 uv run pytest tests/conformance

Without PALADIN_SDK_CONFORMANCE the live scenarios are skipped, so the
ordinary suite needs no server; with it, a missing variable is a failure.
"""

from __future__ import annotations

import json
import os
import secrets
import urllib.request
import uuid
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from pathlib import Path

import pytest

from paladin import (
    CHECKSUM_SHA256,
    AlreadyExistsError,
    CollectionName,
    Endpoints,
    NotFoundError,
    ObjectURI,
    PaladinError,
    StaticToken,
    checksum,
    connect,
    download,
    download_uri,
    idempotency_key,
    pages,
    upload,
)
from paladin.common.v1 import pagination_pb2
from paladin.data.v1 import object_service_pb2
from paladin.testing import FakePaladin

SCENARIOS = Path(__file__).resolve().parents[3] / "testdata" / "scenarios.json"
ENABLE = "PALADIN_SDK_CONFORMANCE"
ENV_URL, ENV_TOKEN, ENV_COLLECTION, ENV_VERSIONED_COLLECTION = (
    "PALADIN_SDK_DATA_URL",
    "PALADIN_SDK_TOKEN",
    "PALADIN_SDK_COLLECTION",
    "PALADIN_SDK_VERSIONED_COLLECTION",
)
VERSIONED_COLLECTION = "versioned"
"""The collection the fake keeps versions in."""
MULTIPART_THRESHOLD = 5 << 20
MULTIPART_SIZE = 2 * MULTIPART_THRESHOLD + 7
SMALL_SIZE = 4 << 10
MISSING_OBJECT = "00000000-0000-4000-8000-000000000000"


@dataclass
class Env:
    data: object
    collection: CollectionName
    versioned: CollectionName
    """A collection on a bucket with versioning on."""


@pytest.fixture(scope="module")
def env() -> Env:
    if not os.environ.get(ENABLE):
        pytest.skip(f"set {ENABLE}=1 and a server to run the conformance scenarios")
    missing = [
        v
        for v in (ENV_URL, ENV_TOKEN, ENV_COLLECTION, ENV_VERSIONED_COLLECTION)
        if not os.environ.get(v)
    ]
    if missing:
        pytest.fail(f"{ENABLE} is set but {', '.join(missing)} are not")
    p = connect(
        Endpoints(data=os.environ[ENV_URL]), token_source=StaticToken(os.environ[ENV_TOKEN])
    )
    return Env(
        p.data,
        CollectionName.parse(os.environ[ENV_COLLECTION]),
        CollectionName.parse(os.environ[ENV_VERSIONED_COLLECTION]),
    )


def _key(name: str) -> str:
    return f"sdk-conformance/python/{name}/{uuid.uuid4()}"


def _put(  # type: ignore[no-untyped-def]
    e: Env,
    key: str,
    body: bytes,
    threshold: int = 8 << 20,
    *,
    collection: CollectionName | None = None,
    replace: bool = False,
):
    return upload(
        e.data,  # type: ignore[arg-type]
        parent=str(collection or e.collection),
        key=key,
        content_type="application/octet-stream",
        body=body,
        size=len(body),
        multipart_threshold=threshold,
        replace_existing=replace,
    )


def _versions(e: Env, name: str) -> list[object_service_pb2.ObjectVersion]:
    return list(
        e.data.object.list_object_versions(  # type: ignore[attr-defined]
            object_service_pb2.ListObjectVersionsRequest(parent=name)
        ).versions
    )


def _read_version(e: Env, name: str, version_id: str) -> bytes:
    resp = e.data.object.download_object(  # type: ignore[attr-defined]
        object_service_pb2.DownloadObjectRequest(name=name, version_id=version_id)
    )
    request = urllib.request.Request(
        resp.download_url.url, headers=dict(resp.download_url.required_headers)
    )
    with urllib.request.urlopen(request) as got:
        return got.read()


def upload_small(e: Env) -> None:
    body = secrets.token_bytes(SMALL_SIZE)
    assert download(e.data, _put(e, _key("small"), body).name) == body  # type: ignore[arg-type]


def upload_multipart(e: Env) -> None:
    body = secrets.token_bytes(MULTIPART_SIZE)
    obj = _put(e, _key("multipart"), body, MULTIPART_THRESHOLD)
    # The server answered a completed multipart upload with the name alone;
    # it answers with the object as stored now.
    assert obj.size_bytes == len(body) and obj.collection  # type: ignore[attr-defined]
    assert download(e.data, obj.name) == body  # type: ignore[arg-type]


def range_read(e: Env) -> None:
    body = secrets.token_bytes(SMALL_SIZE)
    obj = _put(e, _key("range"), body)
    assert download(e.data, obj.name, offset=100, length=50) == body[100:150]  # type: ignore[arg-type]


def lookup_by_uri(e: Env) -> None:
    key, body = _key("uri"), secrets.token_bytes(SMALL_SIZE)
    _put(e, key, body)
    with download_uri(e.data, ObjectURI(e.collection, key)) as reader:  # type: ignore[arg-type]
        assert reader.read() == body


def list_pages(e: Env) -> None:
    for _ in range(3):
        _put(e, _key("list"), b"x")
    # One per page, so following the pages is what finds them all.
    request = object_service_pb2.ListObjectsRequest(
        parent=str(e.collection), page=pagination_pb2.PageRequest(page_size=1)
    )
    assert sum(1 for _ in pages(e.data.object.list_objects, request, "objects")) >= 3  # type: ignore[attr-defined]


def not_found_is_typed(e: Env) -> None:
    with pytest.raises(NotFoundError):
        e.data.object.get_object(  # type: ignore[attr-defined]
            object_service_pb2.GetObjectRequest(name=f"{e.collection}/objects/{MISSING_OBJECT}")
        )


def idempotent_replay(e: Env) -> None:
    # The upload is never sent: the request only has to be one the server
    # accepts, which means a checksum to bind its URL to.
    body = b"x"
    request = object_service_pb2.UploadObjectRequest(
        parent=str(e.collection),
        key=_key("replay"),
        content_type="text/plain",
        size_hint_bytes=len(body),
        checksum_value=checksum(CHECKSUM_SHA256, body),
    )
    with idempotency_key(secrets.token_hex(16)):
        first = e.data.object.upload_object(request)  # type: ignore[attr-defined]
        again = e.data.object.upload_object(request)  # type: ignore[attr-defined]
    assert again.object.name == first.object.name


def replace_existing(e: Env) -> None:
    key = _key("replace")
    first = _put(e, key, secrets.token_bytes(SMALL_SIZE))
    with pytest.raises(AlreadyExistsError):
        _put(e, key, secrets.token_bytes(SMALL_SIZE))
    body = secrets.token_bytes(SMALL_SIZE)
    replaced = _put(e, key, body, replace=True)
    assert replaced.object_id == first.object_id
    assert download(e.data, first.name) == body  # type: ignore[arg-type]


def versions_kept_and_restored(e: Env) -> None:
    key = _key("versions")
    v1, v2 = secrets.token_bytes(SMALL_SIZE), secrets.token_bytes(SMALL_SIZE)
    _put(e, key, v1, collection=e.versioned)
    obj = _put(e, key, v2, collection=e.versioned)
    newest, oldest = _versions(e, obj.name)
    assert newest.is_current and not oldest.is_current and oldest.has_bytes
    assert _read_version(e, obj.name, oldest.version_id) == v1
    restored = e.data.object.restore_object_version(  # type: ignore[attr-defined]
        object_service_pb2.RestoreObjectVersionRequest(
            name=oldest.name, resource_version=obj.resource_version
        )
    )
    assert download(e.data, obj.name) == v1  # type: ignore[arg-type]
    e.data.object.delete_object(  # type: ignore[attr-defined]
        object_service_pb2.DeleteObjectRequest(
            name=obj.name, resource_version=restored.resource_version
        )
    )
    marker, *_ = versions = _versions(e, obj.name)
    assert len(versions) == 3
    assert marker.is_delete_marker and marker.is_current and not marker.has_bytes


def error_names_the_release(e: Env) -> None:
    with pytest.raises(PaladinError) as err:
        e.data.object.get_object(  # type: ignore[attr-defined]
            object_service_pb2.GetObjectRequest(name=f"{e.collection}/objects/{MISSING_OBJECT}")
        )
    assert err.value.server_version


RUNNERS: dict[str, Callable[[Env], None]] = {
    f.__name__: f
    for f in (
        upload_small,
        upload_multipart,
        range_read,
        lookup_by_uri,
        list_pages,
        not_found_is_typed,
        idempotent_replay,
        replace_existing,
        versions_kept_and_restored,
        error_names_the_release,
    )
}


def test_every_scenario_is_implemented() -> None:
    assert sorted(RUNNERS) == sorted(json.loads(SCENARIOS.read_text())["scenarios"])


@pytest.mark.parametrize("name", sorted(RUNNERS))
def test_scenario(env: Env, name: str) -> None:
    RUNNERS[name](env)


@pytest.fixture(scope="module")
def fake_env() -> Iterator[Env]:
    with FakePaladin() as fake:
        versioned = fake.collection(VERSIONED_COLLECTION)
        fake.set_versioning(versioned, True)
        yield Env(fake.connect().data, fake.collection(), versioned)


@pytest.mark.parametrize("name", sorted(RUNNERS))
def test_scenario_against_the_fake(fake_env: Env, name: str) -> None:
    """The fake answers every scenario as the server does, so a consumer's
    unit tests against it hold to what the stack gate holds the server to."""
    RUNNERS[name](fake_env)

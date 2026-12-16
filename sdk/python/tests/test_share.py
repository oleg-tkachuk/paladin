"""``share`` builds the CreateShareLink request from plain arguments."""

from __future__ import annotations

import asyncio
from datetime import timedelta
from typing import Any

import pytest

import paladin
from paladin.data.v1 import share_link_service_pb2 as pb

OBJECT = "tenants/t/collections/c/objects/o"


class _Shares:
    def __init__(self) -> None:
        self.got: list[pb.CreateShareLinkRequest] = []

    def create_share_link(self, req: pb.CreateShareLinkRequest) -> pb.CreateShareLinkResponse:
        self.got.append(req)
        return pb.CreateShareLinkResponse(url="https://share.example/s/l.secret")


class _AsyncShares(_Shares):
    async def create_share_link(self, req: pb.CreateShareLinkRequest) -> pb.CreateShareLinkResponse:  # type: ignore[override]
        return _Shares.create_share_link(self, req)


class _Data:
    def __init__(self, shares: Any) -> None:
        self.share_link = shares


def test_share_sets_the_ceiling_and_disposition() -> None:
    shares = _Shares()
    data: Any = _Data(shares)
    resp = paladin.share(data, OBJECT, timedelta(hours=1), max_downloads=3, inline=True)
    assert resp.url == "https://share.example/s/l.secret"
    paladin.share(data, OBJECT, timedelta(minutes=5))

    limited, unlimited = shares.got
    assert limited.WhichOneof("download_ceiling") == "max_downloads"
    assert limited.max_downloads == 3
    assert limited.ttl.ToTimedelta() == timedelta(hours=1)
    assert limited.content_disposition == pb.SHARE_LINK_CONTENT_DISPOSITION_INLINE
    assert unlimited.WhichOneof("download_ceiling") == "unlimited_downloads"
    assert unlimited.content_disposition == pb.SHARE_LINK_CONTENT_DISPOSITION_UNSPECIFIED


def test_ashare() -> None:
    shares = _AsyncShares()
    data: Any = _Data(shares)
    asyncio.run(paladin.ashare(data, OBJECT, timedelta(hours=1), max_downloads=1))
    assert shares.got[0].max_downloads == 1


@pytest.mark.parametrize(
    ("ttl", "max_downloads"),
    [(timedelta(0), 0), (timedelta(hours=1), -1)],
)
def test_share_refuses_bad_input_before_calling(ttl: timedelta, max_downloads: int) -> None:
    shares = _Shares()
    data: Any = _Data(shares)
    with pytest.raises(ValueError):
        paladin.share(data, OBJECT, ttl, max_downloads=max_downloads)
    assert not shares.got

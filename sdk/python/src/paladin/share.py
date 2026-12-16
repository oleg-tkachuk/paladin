"""Create a share link: a URL anyone holding it downloads an object through."""

from __future__ import annotations

from collections.abc import Sequence
from datetime import timedelta

from google.protobuf import duration_pb2

from paladin.data.v1 import share_link_service_pb2
from paladin.facade import AsyncDataPlane, DataPlane


def _request(
    obj: str,
    ttl: timedelta,
    max_downloads: int,
    inline: bool,
    source_ip_cidr: Sequence[str],
    note: str,
) -> share_link_service_pb2.CreateShareLinkRequest:
    if ttl <= timedelta(0):
        raise ValueError("a share link needs a positive ttl")
    if max_downloads < 0:
        raise ValueError("max_downloads must not be negative")
    lifetime = duration_pb2.Duration()
    lifetime.FromTimedelta(ttl)
    req = share_link_service_pb2.CreateShareLinkRequest(
        object=obj, ttl=lifetime, source_ip_cidr=list(source_ip_cidr), note=note
    )
    if max_downloads:
        req.max_downloads = max_downloads
    else:
        req.unlimited_downloads = True
    if inline:
        req.content_disposition = share_link_service_pb2.SHARE_LINK_CONTENT_DISPOSITION_INLINE
    return req


def share(
    data: DataPlane,
    obj: str,
    ttl: timedelta,
    *,
    max_downloads: int = 0,
    inline: bool = False,
    source_ip_cidr: Sequence[str] = (),
    note: str = "",
) -> share_link_service_pb2.CreateShareLinkResponse:
    """Create a share link for the object called ``obj``, valid for ``ttl``.

    ``max_downloads`` caps the downloads it serves; 0 is unlimited. ``inline``
    asks the browser to show the object rather than save it, which the server
    refuses for types a browser would run. The response's ``url`` holds the
    link's secret and is returned only here."""
    req = _request(obj, ttl, max_downloads, inline, source_ip_cidr, note)
    return data.share_link.create_share_link(req)


async def ashare(
    data: AsyncDataPlane,
    obj: str,
    ttl: timedelta,
    *,
    max_downloads: int = 0,
    inline: bool = False,
    source_ip_cidr: Sequence[str] = (),
    note: str = "",
) -> share_link_service_pb2.CreateShareLinkResponse:
    """``share`` for the async clients."""
    req = _request(obj, ttl, max_downloads, inline, source_ip_cidr, note)
    return await data.share_link.create_share_link(req)

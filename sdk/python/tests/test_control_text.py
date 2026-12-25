"""The control character walker, against sdk/testdata/request_control_text.json — the cases the
server's walker and the Go SDK's are tested with too, so the three refuse the
same requests, naming the same path."""

from __future__ import annotations

import json
import unicodedata
from pathlib import Path
from typing import Any

import pytest
from google.protobuf import json_format, symbol_database, wrappers_pb2

from paladin import _control_text

# Registers the request messages the shared table names.
from paladin.data.v1 import object_service_pb2, operation_service_pb2  # noqa: F401
from paladin.iam.v1 import user_settings_service_pb2  # noqa: F401

SHARED = Path(__file__).resolve().parents[2] / "testdata" / "request_control_text.json"
WITH_CONTROL = "a\x1bb"
"""Request text holding a control character, ESC, between printable characters."""


def _table() -> dict[str, Any]:
    return json.loads(SHARED.read_text())


def test_the_refusal_suffix_is_the_shared_one() -> None:
    assert _control_text.REFUSAL_SUFFIX == _table()["refusal_suffix"]
    assert _control_text.refusal("key") == "key" + _table()["refusal_suffix"]


@pytest.mark.parametrize("case", _table()["cases"], ids=lambda c: c["name"])
def test_find_agrees_with_the_shared_table(case: dict[str, Any]) -> None:
    message = symbol_database.Default().GetSymbol(case["message"])()
    json_format.ParseDict(case["request"], message)
    assert _control_text.find(message) == (case["path"] or None)


def test_holds_every_control_character_but_white_space() -> None:
    refused = {c for c in map(chr, range(0x110000)) if unicodedata.category(c) == "Cc"} - set(
        "\t\n\r"
    )
    assert {c for c in map(chr, range(0x110000)) if _control_text.holds(c)} == refused


@pytest.mark.parametrize(
    ("message", "path"),
    [
        (wrappers_pb2.StringValue(value=WITH_CONTROL), "value"),
        (wrappers_pb2.BytesValue(value=WITH_CONTROL.encode()), None),
    ],
    ids=["a string wrapper", "bytes are skipped"],
)
def test_find_wrappers(message: Any, path: str | None) -> None:
    """What the shared table cannot carry in protobuf JSON: a wrapper at the
    top, and a bytes field, which is not text."""
    assert _control_text.find(message) == path

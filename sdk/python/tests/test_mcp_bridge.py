# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Unit tests for the stdio MCP bridge -- no live gateway needed.

Covers the two behaviors that aren't obvious from reading the handler bodies:
tools/list reflects the agent's granted scope, and a denied tools/call comes
back as an MCP error result instead of raising out of the handler (which
would crash the bridge process, not just fail one call).
"""

import asyncio

from aif_client import mcp_bridge
from aif_client.errors import PermissionDeniedError


class _FakeResp:
    def __init__(self, text):
        self.text = text


class _FakeAgent:
    def __init__(self, scopes=(), error=None):
        self.scopes = list(scopes)
        self._error = error

    def call(self, name, arguments):
        if self._error:
            raise self._error
        return _FakeResp("ok")

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


def test_list_tools_reflects_scope(monkeypatch):
    monkeypatch.setattr(mcp_bridge.AIFAgent, "from_env", lambda path: _FakeAgent(["du_get_status", "du_restart"]))
    handler = mcp_bridge._make_list_tools("unused")
    result = asyncio.run(handler(None, None))
    assert [t.name for t in result.tools] == ["du_get_status", "du_restart"]


def test_call_tool_denied_returns_error_result_not_raise(monkeypatch):
    monkeypatch.setattr(
        mcp_bridge.AIFAgent, "from_env", lambda path: _FakeAgent(error=PermissionDeniedError(403, "denied"))
    )
    handler = mcp_bridge._make_call_tool("unused")

    class _Params:
        name = "du_set_power_level"
        arguments = {"level": 20}

    result = asyncio.run(handler(None, _Params()))
    # CallToolResult(isError=...) is the constructor kwarg (verified against the
    # installed mcp package); the pydantic model's actual attribute is is_error.
    assert result.is_error is True

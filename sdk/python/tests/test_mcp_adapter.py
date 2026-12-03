# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""End-to-end check: adapter -> real (fixture) MCP server over stdio.

Spawns _fixture_mcp_server.py as an actual subprocess, not a mock -- the
risky part of mcp_adapter.py is the stdio spawn + background asyncio loop +
threadsafe handoff, which a mock would leave completely unverified.
"""

import sys
import threading
import time
import urllib.request
from http.server import ThreadingHTTPServer
from pathlib import Path

from aif_client.mcp_adapter import MCPSession, _make_handler

FIXTURE = str(Path(__file__).parent / "_fixture_mcp_server.py")


def _call(port, path, headers, body=b""):
    req = urllib.request.Request(f"http://127.0.0.1:{port}/{path}", data=body, headers=headers, method="POST")
    try:
        resp = urllib.request.urlopen(req, timeout=5)
        return resp.status, resp.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def test_adapter_round_trips_to_real_mcp_server():
    mcp = MCPSession(sys.executable, [FIXTURE])
    server = ThreadingHTTPServer(("127.0.0.1", 0), _make_handler(mcp))
    port = server.server_address[1]
    threading.Thread(target=server.serve_forever, daemon=True).start()
    time.sleep(0.1)

    ok_headers = {h: "x" for h in ("X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth")}
    ok_headers["X-HLF-Verified"] = "true"

    status, body = _call(port, "echo", {}, b'{"text": "hi"}')
    assert status == 403, "missing headers must be refused"

    status, body = _call(port, "echo", ok_headers, b'{"text": "hi"}')
    assert status == 200, body
    assert "echo:hi" in body, body

    server.shutdown()

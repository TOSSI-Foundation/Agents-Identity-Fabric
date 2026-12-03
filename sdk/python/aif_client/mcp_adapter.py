# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Adapter: lets the gateway forward to a REAL MCP server, not just a plain
tool server. Sits behind the gateway exactly where mcp-demo or your tool server does
-- same REST + 5-header contract in (docs/TOOL_SERVER_SPEC.md), but instead
of executing the tool itself, it re-issues the call as a real MCP tools/call
against a downstream MCP server it spawns over stdio.

    python3 -m aif_client.mcp_adapter --port 8484 \\
        --mcp-command "npx -y @modelcontextprotocol/server-filesystem /tmp"

    # with mTLS, so only the gateway can connect:
    python3 -m aif_client.mcp_adapter --port 8484 --mcp-command "..." \\
        --tls-cert tls/server.crt --tls-key tls/server.key --client-ca fabric-ca-root.pem

One persistent MCP session for the adapter's lifetime (most MCP servers do a
stateful initialize handshake once, not per call) -- an asyncio loop runs in
a background thread; each HTTP request hands its call_tool coroutine to that
loop and blocks for the result.
"""

from __future__ import annotations

import argparse
import asyncio
import json
import shlex
import ssl
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client

REQUIRED_HEADERS = ("X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth", "X-HLF-Verified")


class MCPSession:
    """Owns the one persistent connection to the real downstream MCP server."""

    def __init__(self, command: str, args: list[str]) -> None:
        self._command, self._args = command, args
        self._loop = asyncio.new_event_loop()
        self._session: ClientSession | None = None
        self._ready = threading.Event()
        threading.Thread(target=self._run, daemon=True).start()
        if not self._ready.wait(timeout=15):
            raise RuntimeError("MCP server did not start within 15s")

    def _run(self) -> None:
        asyncio.set_event_loop(self._loop)
        self._loop.run_until_complete(self._connect())

    async def _connect(self) -> None:
        params = StdioServerParameters(command=self._command, args=self._args)
        async with stdio_client(params) as (read, write):
            async with ClientSession(read, write) as session:
                await session.initialize()
                self._session = session
                self._ready.set()
                await asyncio.Event().wait()  # keep the session open forever

    def call_tool(self, name: str, arguments: dict) -> str:
        fut = asyncio.run_coroutine_threadsafe(self._session.call_tool(name, arguments), self._loop)
        result = fut.result(timeout=30)
        # MCP content is a list of blocks (text/image/...); join the text ones --
        # good enough to proxy back as one HTTP response body.
        return "\n".join(b.text for b in result.content if hasattr(b, "text"))


ALLOWED_CLIENT_CN = None  # set at startup when mTLS flags are given, like mcp-demo's CN pin


def _make_handler(mcp: MCPSession) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            sys.stderr.write("[mcp-adapter] " + (fmt % args) + "\n")

        def _json(self, status, body):
            payload = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def _check_client_cn(self) -> bool:
            if ALLOWED_CLIENT_CN is None:
                return True
            cert = self.connection.getpeercert()
            cn = next((v for field in cert.get("subject", ()) for k, v in field if k == "commonName"), None)
            if cn != ALLOWED_CLIENT_CN:
                self._json(403, {"error": f"client certificate CN {cn!r} is not {ALLOWED_CLIENT_CN!r}"})
                return False
            return True

        def _check_headers(self) -> bool:
            if not self._check_client_cn():
                return False
            for h in REQUIRED_HEADERS:
                if not self.headers.get(h):
                    self._json(403, {"error": f"missing required gateway header: {h}"})
                    return False
            if self.headers.get("X-HLF-Verified") != "true":
                self._json(403, {"error": "X-HLF-Verified must be true"})
                return False
            return True

        def do_GET(self):
            if self.path.strip("/") == "health":
                self._json(200, {"status": "ok"})
            else:
                self._json(404, {"error": "not found"})

        def do_POST(self):
            if not self._check_headers():
                return
            tool = self.path.strip("/")
            length = int(self.headers.get("Content-Length", 0) or 0)
            body = self.rfile.read(length) if length else b"{}"
            try:
                arguments = json.loads(body) if body.strip() else {}
            except json.JSONDecodeError:
                self._json(400, {"error": "body must be JSON"})
                return
            try:
                text = mcp.call_tool(tool, arguments)
            except Exception as e:  # real MCP server errored or tool name unknown to it
                self._json(502, {"error": f"downstream MCP server error: {e}"})
                return
            self._json(200, {"tool": tool, "status": "executed", "result": text})

    return Handler


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--port", type=int, default=8484)
    ap.add_argument("--mcp-command", required=True, help='e.g. "npx -y @modelcontextprotocol/server-filesystem /tmp"')
    ap.add_argument("--tls-cert")
    ap.add_argument("--tls-key")
    ap.add_argument("--client-ca")
    ap.add_argument("--allowed-client-cn", default="system-provisioner")
    args = ap.parse_args()

    global ALLOWED_CLIENT_CN
    cmd_parts = shlex.split(args.mcp_command)
    mcp = MCPSession(cmd_parts[0], cmd_parts[1:])

    server = ThreadingHTTPServer(("0.0.0.0", args.port), _make_handler(mcp))

    if args.tls_cert and args.tls_key and args.client_ca:
        ALLOWED_CLIENT_CN = args.allowed_client_cn
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(certfile=args.tls_cert, keyfile=args.tls_key)
        ctx.load_verify_locations(cafile=args.client_ca)
        ctx.verify_mode = ssl.CERT_REQUIRED
        server.socket = ctx.wrap_socket(server.socket, server_side=True)
        print(f"[mcp-adapter] starting WITH mTLS on 0.0.0.0:{args.port} -> {args.mcp_command!r}, "
              f"CN must be {ALLOWED_CLIENT_CN!r}.")
    else:
        print(f"[mcp-adapter] starting WITHOUT mTLS on 0.0.0.0:{args.port} -> {args.mcp_command!r}. "
              f"Pass --tls-cert/--tls-key/--client-ca to harden.")

    server.serve_forever()


if __name__ == "__main__":
    main()

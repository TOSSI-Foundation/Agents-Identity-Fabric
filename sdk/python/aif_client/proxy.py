# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Local sidecar: plain HTTP in -> mTLS + DPoP + token out.

This is the cross-language bridge. Agents in *any* language (Node, Go, Rust,
curl, a Claude Code MCP server) cannot easily present a TLS client cert or mint
DPoP proofs. They don't have to: run this sidecar and send ordinary HTTP to
``127.0.0.1:<port>``. The sidecar attaches mTLS, the DPoP-bound token, and a
fresh DPoP proof, and forwards to the gateway's full 5-check pipeline.

    python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001

    # then, from anything:
    curl -X POST http://127.0.0.1:4001/example_tool -d '{"note":"hello"}'

Security boundary: binds to 127.0.0.1 only. Any local process can use the
proxy while it runs -- that is the same trust boundary as an ssh-agent socket.
Pass ``--token <secret>`` to require an ``X-AIF-Proxy-Token`` header.
"""

from __future__ import annotations

import argparse
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from .client import AIFAgent
from .errors import GatewayError


def _make_handler(agent: AIFAgent, shared_token: str | None):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt: str, *args: object) -> None:  # quieter default
            sys.stderr.write("[aif-proxy] " + (fmt % args) + "\n")

        def _authorized(self) -> bool:
            if shared_token is None:
                return True
            return self.headers.get("X-AIF-Proxy-Token") == shared_token

        def _handle(self, method: str) -> None:
            if not self._authorized():
                self._reply(403, b"proxy token missing or wrong")
                return

            length = int(self.headers.get("Content-Length", 0) or 0)
            body = self.rfile.read(length) if length else None
            path = self.path

            try:
                resp = agent.request(method, path, body=body)
                data = resp.text.encode("utf-8")
                self._reply(resp.status_code, data, content_type=_ct(resp))
            except GatewayError as exc:
                # Surface the gateway's own status so the caller sees allow/deny.
                self._reply(exc.status_code, (exc.body or "").encode("utf-8"))
            except Exception as exc:  # noqa: BLE001 -- sidecar must not crash on one bad call
                self._reply(502, f"proxy error: {exc}".encode("utf-8"))

        def _reply(self, status: int, body: bytes, content_type: str = "text/plain") -> None:
            self.send_response(status)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:
            self._handle("GET")

        def do_POST(self) -> None:
            self._handle("POST")

        def do_PUT(self) -> None:
            self._handle("PUT")

        def do_DELETE(self) -> None:
            self._handle("DELETE")

    return Handler


def _ct(resp) -> str:
    return resp.headers.get("Content-Type", "text/plain")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="aif-proxy", description="Local mTLS+DPoP bridge for the Agent Identity Fabric gateway.")
    parser.add_argument("--env", required=True, help="path to the agent's agent.env")
    parser.add_argument("--port", type=int, default=4001, help="localhost port to listen on (default 4001)")
    parser.add_argument("--token", default=None, help="optional shared secret; require it in X-AIF-Proxy-Token")
    args = parser.parse_args(argv)

    agent = AIFAgent.from_env(args.env)
    handler = _make_handler(agent, args.token)
    server = ThreadingHTTPServer(("127.0.0.1", args.port), handler)

    print(f"[aif-proxy] agent {agent.did}", file=sys.stderr)
    print(f"[aif-proxy] scopes: {' '.join(agent.scopes) or '(none)'}", file=sys.stderr)
    print(f"[aif-proxy] listening on http://127.0.0.1:{args.port}  ->  gateway (5-check pipeline)", file=sys.stderr)
    if args.token:
        print("[aif-proxy] requiring X-AIF-Proxy-Token header", file=sys.stderr)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        print("\n[aif-proxy] shutting down", file=sys.stderr)
    finally:
        server.server_close()
        agent.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

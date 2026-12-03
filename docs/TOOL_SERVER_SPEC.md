<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Tool Server Spec

What your server must do to sit behind the gateway. Any language, any
transport: this is the contract, not an implementation.

## Headers the gateway injects on every request it forwards

`X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`,
`X-HLF-Verified`. Refuse (403) unless all five are present and
`X-HLF-Verified` is exactly `"true"`. This is defense in depth, in case something
ever bypasses the gateway (`docs/THREAT_MODEL.md` §3).

| Header | Value |
|---|---|
| `X-Human-Sub` | the token's `human_sub` claim if present, otherwise the token subject |
| `X-Agent-DID` | the DID from the agent's client certificate |
| `X-Agent-Scope` | the token's scope string, space separated (not the ledger's effective scope) |
| `X-Delegation-Depth` | the delegation depth from the ledger check, as a decimal integer |
| `X-HLF-Verified` | always `true` on a forwarded request |

## Headers you will never see from the client

The gateway removes `Authorization`, `DPoP`, `Connection`, `X-Delegated-By`, every
client-supplied `X-Forwarded-*` header, and any inbound copy of the five headers above.

Some headers still arrive:

- `X-Forwarded-For` is set by the gateway's reverse proxy to the client address the
  gateway saw. It is not a client value.
- `Forwarded` and `X-Real-IP` pass through from the client unchanged, as do other headers
  such as `Cookie`. Do not trust them.
- `Host` is the host the client sent to the gateway.

## Routes

The gateway derives an action name from the method and path, authorizes that action, and
forwards the original method and path to you.

- The path must be one segment of letters, digits, `_` and `.` (for example `/example_tool`
  or `/k8s.get_pod_logs`). A path with `/` inside it, `-`, or any other character is refused
  with 403 before it reaches you. A trailing `/` is allowed and forwarded as sent.
- `POST`, `PUT` and `PATCH /x` authorize action `x`; `GET` and `HEAD /x` authorize
  `read_x`; `DELETE /x` authorizes `delete_x`. An agent granted `example_tool` can reach
  `POST /example_tool` and gets 403 for `GET /example_tool`.
- **No query strings.** Any request with a query string is refused with 400. Take parameters
  from the JSON body.

The action name rules are described in full in
[`gateway/README.md`](../gateway/README.md#action-names).

## Body

The body must be empty or a single JSON object, at most 1 MiB. Anything else (an array, a
scalar, invalid JSON, or a larger body) is refused with 400 and never truncated. The body you
receive is the body the client sent.

## Response

Whatever you return is proxied back unchanged. Status code and body
shape are entirely yours. If the gateway cannot reach you, the client gets 502.

## Routing

Your server's URL goes in `cmd/provision-agents/tool-endpoints.yaml` under
the matching action name, once `TOOL_ROUTES_PATH` points the gateway at it. One
backend per deployment (`DOWNSTREAM_URL`) still works if you never touch that
file. See [`cmd/provision-agents/README.md`](../cmd/provision-agents/README.md#tool-endpointsyaml).

## mTLS (on in the shipped stack)

In the shipped stack the gateway connects to the bundled tool server over mutual TLS, and
the tool server accepts only a client certificate with a pinned Common Name
(`system-provisioner`). `make up` generates the material, so "only the gateway can reach
me" is enforced at the TLS handshake rather than assumed from network topology. Both sides
are configured: the gateway presents `DOWNSTREAM_CLIENT_CERT`/`KEY` and verifies your server
certificate with `DOWNSTREAM_CA`; your server terminates TLS itself, requires and verifies
the client certificate, and checks its Common Name. `mcp-demo/main.go` is the reference
implementation, and [`MTLS_SETUP.md`](MTLS_SETUP.md) is the full configuration reference.

## Minimal example (Python, stdlib only)

This example shows the header contract only. It serves plain HTTP, so run it only where
nothing but the gateway can reach it, or put TLS with a client certificate check in front of
it as described above.

```python
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json

REQUIRED = ("X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth", "X-HLF-Verified")

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if not all(self.headers.get(h) for h in REQUIRED) or self.headers.get("X-HLF-Verified") != "true":
            self.send_response(403); self.end_headers(); return
        length = int(self.headers.get("Content-Length", 0) or 0)
        self.rfile.read(length)  # your tool logic goes here
        body = json.dumps({"status": "executed"}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

ThreadingHTTPServer(("0.0.0.0", 8282), Handler).serve_forever()
```

Full working reference in this repository (with `/health`, mTLS and structured
responses): `mcp-demo/main.go`, described in [`mcp-demo/README.md`](../mcp-demo/README.md).
To put a *real* MCP server behind the gateway instead of writing a tool endpoint by hand,
see `sdk/python/aif_client/mcp_adapter.py`, which speaks this same contract on its
front side and MCP `tools/call` on its back side
([`sdk/python/README.md`](../sdk/python/README.md#mcp-adapter-tool-side)).

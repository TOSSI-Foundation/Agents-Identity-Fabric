# Tool Server Spec

What your server must do to sit behind the gateway. Any language, any
transport -- this is the contract, not an implementation.

## Headers the gateway injects on every request it forwards

`X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`,
`X-HLF-Verified`. Refuse (403) unless all five are present and
`X-HLF-Verified` is exactly `"true"` -- defense-in-depth, in case something
ever bypasses the gateway (`docs/THREAT_MODEL.md` §3).

## Headers you will never see

`Authorization`, `DPoP`, any `X-Forwarded-*` -- stripped before forwarding.

## Body limit

1 MiB, rejected outright over the cap, never truncated.

## Response

Whatever you return is proxied back byte-for-byte. Status code and body
shape are entirely yours.

## Routing

Your server's URL goes in `cmd/provision-agents/tool-endpoints.yaml` under
the matching tool name, once `TOOL_ROUTES_PATH` points the gateway at it. One
backend per deployment (`DOWNSTREAM_URL`) still works if you never touch that
file.

## mTLS (optional, recommended for production)

Gateway-side config only (`DOWNSTREAM_CLIENT_CERT`/`KEY`/`CA`) -- if you want
"only the gateway can reach me" enforced at the TLS handshake rather than
assumed by network topology, terminate TLS yourself and require+verify a
client cert. `mcp-demo/main.go` is the reference implementation.

## Minimal example (Python, stdlib only)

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

Full working reference (with `/health`, multiple actions, structured
responses): `~/du-mcp-server/du_server.py`, built and tested this session.

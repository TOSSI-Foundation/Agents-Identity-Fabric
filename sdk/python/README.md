# aif-client — Python SDK for the Agent Identity Fabric

The gateway in front of your tools runs five security checks on every request
(mTLS → DPoP → token introspection → Fabric ledger → OPA policy). To pass them,
a caller must present a client certificate over mTLS, obtain a **DPoP-bound**
OAuth token from Keycloak, and attach a fresh **DPoP proof** to every request —
roughly 200 lines of fiddly, easy-to-get-wrong crypto per agent.

This SDK collapses all of that to:

```python
from aif_client import AIFAgent

agent = AIFAgent.from_env("agents/provisioned/web-searcher/agent.env")
resp = agent.call("search_web", {"query": "fabric ca"})
print(resp.json())
```

Everything underneath — the mTLS transport, the DPoP-bound token, per-request
DPoP proofs, token caching and refresh, and retry-on-401 — is handled for you.
The gateway still enforces all five checks; the SDK's only job is to produce a
request that can pass them.

---

## Already have agents that call a gateway/auth layer directly?

One call site changes — the SDK doesn't insert itself into your code from
outside. Wherever you currently build the request and send it yourself,
that becomes:

```python
agent = AIFAgent.from_env(f"agents/provisioned/{name}/agent.env")
response = agent.request(method, path, body=params)   # your tool's real method + path
```

That's the whole edit — no rewrite of your agent logic, no new process to
run alongside it (this is an in-process library call, not a sidecar; the
sidecar below is only for callers that can't easily do mTLS/DPoP at all,
e.g. non-Python). One `AIFAgent` per agent identity, constructed once and
reused, is enough even if several agents run in the same process — each
carries its own cert/token/gateway URL from its own `agent.env`, independent
of the others. See `docs/DEPLOYMENT.md`'s "Already have agents, a tool
server, or a policy file? Start here." section for the rest of the migration (copying in
agent manifests, converting parameter rules, tool routing).

---

## Install

```bash
cd sdk/python
python3 -m venv .venv && source .venv/bin/activate
pip install -e .            # installs httpx + cryptography
```

Requires Python 3.9+. Two runtime dependencies: `httpx` (HTTP/mTLS) and
`cryptography` (EC keys + ES256 signing). No other services need to run to
*import* the SDK; you need the stack up only to make real calls.

---

## What it does for you

| Concern | Handled by the SDK |
|---|---|
| Load credentials | `AIFAgent.from_env("…/agent.env")` reads the whole bundle |
| mTLS | presents `agent.crt` + `agent.key`; verifies the gateway's TLS server cert |
| OAuth token | `client_credentials` grant against Keycloak, cached, requests `AGENT_SCOPE` explicitly |
| DPoP binding | one P-256 key per agent; Keycloak binds `cnf.jkt` to it |
| DPoP proof | a fresh ES256 proof (new `jti`) per request, correct `htm`/`htu`, and `ath` binding it to the access token it accompanies |
| Token refresh | proactive, at 80% of the token lifetime |
| 401 handling | one forced token refresh + retry, then a typed error |
| Errors | `AuthenticationError` (401), `PermissionDeniedError` (403), … |

You never touch mTLS config, tokens, DPoP, Keycloak, Fabric, or OPA.

---

## Quick start

1. **Provision an agent** (see the repo QUICKSTART) so you have
   `agents/provisioned/<name>/agent.env`.
2. **Bring up the stack** (`make up`) so the gateway is listening on `:9090`.
3. **Call a tool:**

```python
from aif_client import AIFAgent

with AIFAgent.from_env("agents/provisioned/web-searcher/agent.env") as agent:
    # POST /search_web  (call == POST to /<tool>)
    r = agent.call("search_web", {"query": "hyperledger fabric ca"})
    print(r.status_code, r.json())

    # GET /example_tool
    r = agent.get("/example_tool")
    print(r.text)
```

---

## API

### `AIFAgent.from_env(env_path) -> AIFAgent`
Load an agent from its `agent.env`. Validates the required fields and that the
cert/key files exist.

### `agent.call(tool, body=None) -> AIFResponse`
Invoke a tool by name. `call("search_web", {...})` is `POST /search_web`.

### `agent.get(path, **kw)` / `agent.post(path, body=None, **kw)`
Lower-level verbs. `body` may be a dict/list (sent as JSON), `str`, or `bytes`.

### `agent.request(method, path, *, body=None, headers=None) -> AIFResponse`
The general form. On a `401` it force-refreshes the token once and retries; a
second `401` raises `AuthenticationError`.

### `agent.did` / `agent.scopes`
Read-only identity, handy for logging/attribution.

### `AIFResponse`
`.status_code`, `.headers`, `.text`, `.json()`.

### Exceptions
- `ConfigError` — bad/missing `agent.env`.
- `TokenError` — Keycloak token acquisition failed.
- `AuthenticationError` (401) — mTLS / DPoP / token / Fabric denied. Opaque by
  design; `.hint` lists the likely causes.
- `PermissionDeniedError` (403) — OPA policy denied (scope / depth / TTL).
- `GatewayError` — any other non-2xx; carries `.status_code` and `.body`.

---

## `agent.env` fields

Written by the provisioner. The SDK reads:

| Field | Required | Meaning |
|---|---|---|
| `AGENT_CLIENT_ID` | yes | Keycloak client id |
| `AGENT_CLIENT_SECRET` | yes | client secret (`client_credentials`) |
| `KEYCLOAK_TOKEN_URL` | yes | DPoP-bound token endpoint |
| `AGENT_DID` | yes | `did:fabric:agent:<uuid>` |
| `AGENT_SCOPE` | — | space-separated granted scopes; sent as `scope=` in the token request — **required** if `cmd/provision-agents` assigned these as *optional* Keycloak client scopes (its default), since Keycloak only includes optional scopes in a `client_credentials` token when explicitly requested. Without it the token's `scope` claim is empty and every gateway call is denied at Check 5 (OPA), even in-scope ones. |
| `AGENT_CERT_PATH` | yes | PEM X.509 client cert |
| `AGENT_KEY_PATH` | yes | PEM PKCS#8 EC private key |
| `GATEWAY_URL` | — | default `https://localhost:9090` |
| `GATEWAY_CA_PATH` | — | cert to trust for the gateway's TLS **server** cert |

**On `GATEWAY_CA_PATH`:** the gateway serves a *self-signed* dev TLS cert
(`gateway/tls/server.crt`) — a different trust anchor from the Fabric CA that
signs client certs. If unset, the SDK auto-discovers `gateway/tls/server.crt`
by walking up from `agent.env`, then falls back to system roots. Override with
the env var `AIF_GATEWAY_CA` or `AIF_GATEWAY_URL` when running outside the repo.

---

## Cross-language use: the sidecar proxy

Agents in other languages (Node, Go, Rust, curl, a Claude Code MCP server)
can't easily present a TLS client cert or mint DPoP proofs. They don't have to.
Run the bundled sidecar and speak ordinary HTTP to `127.0.0.1`:

```bash
python -m aif_client.proxy --env agents/provisioned/web-searcher/agent.env --port 4001
```

```bash
# from anything, in any language:
curl -X POST http://127.0.0.1:4001/search_web -d '{"query":"fabric ca"}'
```

The proxy attaches mTLS + the DPoP-bound token + a fresh DPoP proof and forwards
to the gateway's full 5-check pipeline. It binds to `127.0.0.1` only; pass
`--token <secret>` to require an `X-AIF-Proxy-Token` header.

### Claude Code / MCP

Point an MCP `http` server at the proxy — Claude speaks plain HTTP while the
proxy provides the identity:

```json
{
  "mcpServers": {
    "aif-tools": { "type": "http", "url": "http://127.0.0.1:4001" }
  }
}
```

---

## Using it inside an LLM agent

The SDK is invisible to your agent logic — tool functions just call it:

```python
from aif_client import AIFAgent
from anthropic import Anthropic

aif = AIFAgent.from_env("agents/provisioned/web-searcher/agent.env")
claude = Anthropic()

def search_web(query: str) -> dict:
    return aif.call("search_web", {"query": query}).json()   # full 5-check gateway

tools = [{"name": "search_web", "description": "Search the web",
          "input_schema": {"type": "object", "properties": {"query": {"type": "string"}}}}]

msg = claude.messages.create(model="claude-opus-4-8", max_tokens=1024, tools=tools,
                             messages=[{"role": "user", "content": "research fabric CA"}])
for block in msg.content:
    if getattr(block, "type", None) == "tool_use" and block.name == "search_web":
        result = search_web(block.input["query"])
```

The same works with OpenAI, Gemini, LangChain, or a homegrown loop — only the
tool-wiring differs; the `aif.call(...)` line is identical.

---

## Tests

```bash
cd sdk/python && pip install -e '.[dev]'
pytest -q                       # 31 offline unit tests (crypto, config, token, client, MCP adapter + bridge)
```

The offline tests reproduce, client-side, exactly what `gateway/dpop.go`
verifies (header shape, claim set, ES256 raw `r||s` signature, RFC 7638
thumbprint) plus token caching/refresh and retry-on-401.

A live test against a running Keycloak (proves the real DPoP `cnf.jkt` binding):

```bash
export AIF_KC_CLIENT=my-agent AIF_KC_SECRET=<secret>
export AIF_KC_INTROSPECT_CLIENT=gateway-introspect AIF_KC_INTROSPECT_SECRET=<secret>
pytest tests/test_integration_keycloak.py -v
```

---

## How the auth actually works (one paragraph)

At startup the SDK generates one ECDSA P-256 key. It POSTs
`grant_type=client_credentials` to Keycloak with an HTTP-Basic client secret and
a DPoP proof signed by that key; Keycloak returns an access token whose
`cnf.jkt` equals the key's JWK thumbprint. For every gateway call, the SDK
sends the agent's client cert (mTLS), `Authorization: Bearer <token>`, and a
fresh DPoP proof for that exact method+URL. The gateway recomputes the proof's
thumbprint and checks it equals the token's `cnf.jkt` — so a stolen token is
useless without the key. Because the *same* key is reused across token
refreshes, the binding stays stable for the agent's lifetime.

> Note: the token is DPoP-bound, but the gateway extracts it with a literal
> `Bearer ` prefix (`gateway/checker.go`), so the SDK sends `Authorization:
> Bearer …`, not `DPoP …`. Getting this wrong 401s every request — the SDK
> gets it right.

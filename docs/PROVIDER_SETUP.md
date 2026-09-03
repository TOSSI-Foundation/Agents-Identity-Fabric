# Provider Setup — Connecting Agents to the Gateway

After `make provision`, each agent's credentials are in
`agents/provisioned/<name>/`:

| File | Purpose |
|------|---------|
| `agent.crt` | X.509 client certificate for mTLS |
| `agent.key` | EC private key for mTLS (issued once — keep safe) |
| `agent.env` | Credential bundle read by the SDK (client id/secret, token URL, DID, scope, cert/key paths, gateway URL) |
| `agent.json` | Full provisioning record for audit |

The gateway listens on `https://localhost:9090` and requires **mTLS** — plain
HTTP is refused. Every request must also carry a DPoP-bound OAuth token and a
per-request DPoP proof. **Do not hand-roll this** — use the SDK.

> **Use the SDK.** The gateway requires mTLS + a DPoP-bound `client_credentials`
> token + a fresh ES256 DPoP proof per request, with the token's `cnf.jkt`
> matching the proof's key thumbprint, and the token sent as
> `Authorization: Bearer …` (not `DPoP …`). This is ~200 lines of crypto that
> is easy to get subtly wrong. `sdk/python/` does it correctly; everything below
> is built on it.

---

## The one-liner (Python)

```bash
pip install -e sdk/python
```

```python
from aif_client import AIFAgent

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
resp = agent.call("example_tool", {"query": "architecture overview"})
print(resp.status_code, resp.json())
```

Full SDK reference: [`sdk/python/README.md`](../sdk/python/README.md).

---

## Any language: the sidecar proxy {#sidecar}

For agents not written in Python — Node, Go, Rust, curl, or a Claude Code MCP
server — run the local sidecar. It presents mTLS + DPoP + token on your behalf
and exposes plain HTTP on `127.0.0.1`:

```bash
python -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
```

```bash
# then, from anything:
curl -X POST http://127.0.0.1:4001/example_tool -d '{"query":"authentication"}'
```

The sidecar binds to loopback only. Pass `--token <secret>` to require an
`X-AIF-Proxy-Token` header.

---

## Claude (MCP client) {#claude}

Claude Code / Claude Desktop / Cursor speak MCP over JSON-RPC, not plain REST
-- the sidecar proxy above can't be pointed at directly as an MCP server
(there's no JSON-RPC framing on that side, just plain HTTP in / mTLS+DPoP
out). Use the stdio bridge instead: no port, no sidecar process.

```bash
pip install -e sdk/python
```

```json
{
  "mcpServers": {
    "aif": {
      "command": "python3",
      "args": ["-m", "aif_client.mcp_bridge", "--env", "agents/provisioned/my-agent/agent.env"]
    }
  }
}
```

`tools/list` reflects the agent's currently granted scope, re-read fresh on
every call -- growing an agent's access is `make provision --reprovision` on
its manifest, no bridge restart needed. See `sdk/python/aif_client/mcp_bridge.py`.

### Homegrown Claude agent (tool-use loop)

```python
from aif_client import AIFAgent
from anthropic import Anthropic

aif = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
claude = Anthropic()

def example_tool(query: str) -> dict:
    return aif.call("example_tool", {"query": query}).json()   # full 5-check gateway

tools = [{"name": "example_tool", "description": "Example tool exposed through the gateway",
          "input_schema": {"type": "object",
                           "properties": {"query": {"type": "string"}},
                           "required": ["query"]}}]

msg = claude.messages.create(model="claude-opus-4-8", max_tokens=1024, tools=tools,
                             messages=[{"role": "user", "content": "Look something up."}])
for block in msg.content:
    if getattr(block, "type", None) == "tool_use" and block.name == "example_tool":
        result = example_tool(block.input["query"])
        # feed result back to Claude ...
```

---

## OpenAI (function calling) {#openai}

```python
import json
from aif_client import AIFAgent
import openai

aif = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")

def call_tool(tool_name: str, args: dict) -> dict:
    return aif.call(tool_name, args).json()      # mTLS + DPoP + token handled by SDK

tools = [{"type": "function", "function": {
    "name": "example_tool", "description": "Example tool exposed through the gateway",
    "parameters": {"type": "object",
                   "properties": {"query": {"type": "string"}}, "required": ["query"]}}}]

client = openai.OpenAI()
response = client.chat.completions.create(
    model="gpt-4o",
    messages=[{"role": "user", "content": "Look something up."}],
    tools=tools,
)
for choice in response.choices:
    if choice.finish_reason == "tool_calls":
        for tc in choice.message.tool_calls:
            result = call_tool(tc.function.name, json.loads(tc.function.arguments))
            # feed result back to OpenAI ...
```

---

## Gemini (tool use) {#gemini}

```python
from aif_client import AIFAgent
import google.generativeai as genai

aif = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")

def example_tool(query: str) -> str:
    return str(aif.call("example_tool", {"query": query}).json())

genai.configure(api_key="<your-api-key>")
model = genai.GenerativeModel("gemini-2.5-flash", tools=[example_tool])
chat = model.start_chat(enable_automatic_function_calling=True)
print(chat.send_message("Look something up.").text)
```

---

## Custom / homegrown agent {#custom}

- **Python** → use `AIFAgent` directly (above).
- **Any other language** → run the [sidecar proxy](#sidecar) and make plain HTTP
  calls to `127.0.0.1:<port>`.

Rolling your own client is discouraged, but if you must, the gateway requires on
each request: (1) the agent's client cert over mTLS; (2) a DPoP-bound token from
Keycloak (`client_credentials` + a DPoP proof at the token endpoint); (3) a
fresh per-request DPoP proof whose key thumbprint matches the token's `cnf.jkt`;
and (4) the token sent as `Authorization: Bearer <token>`. Read the SDK's
`dpop.py`, `token.py`, and `client.py` — they are the reference implementation
(~400 lines) and are verified against a live Keycloak.

---

## Token refresh

Keycloak tokens expire (default 5 minutes). The SDK refreshes automatically at
80% of the token lifetime and retries once on a 401, so your code never manages
token lifecycle. A DPoP proof is per-request and per-URL — the SDK generates a
fresh one (new `jti`) for every call.

---

## What the gateway forwards downstream

On a full pass, the gateway strips `Authorization`/`DPoP` and injects verified
identity headers for the tool server (the MCP demo echoes them):

| Header | Contents |
|--------|---------|
| `X-Human-Sub` | the `owner` from the agent manifest |
| `X-Agent-DID` | the agent's Fabric DID |
| `X-Agent-Scope` | space-separated granted scopes |
| `X-Delegation-Depth` | current delegation depth (1 = directly delegated) |
| `X-HLF-Verified` | `true` if the Fabric ledger confirmed the agent |

---

## Troubleshooting

The SDK maps gateway responses to typed exceptions; the gateway body is opaque
by design (it never says which check failed), so use the check meanings below.

**`AuthenticationError` (401)** — one of checks 1–4:
- **mTLS**: wrong/expired client cert, or the gateway doesn't trust its CA.
- **DPoP**: clock skew > 60s (the proof's `iat` window), a reused `jti`, or an `ath` that does not match the presented token — typically a hand-rolled client that minted the proof before refreshing its token. Both SDKs mint a fresh proof per request, so they never hit this.
- **JWT**: token expired, wrong client secret, or missing `cnf.jkt` binding.
- **Fabric**: the agent DID is unregistered or revoked.

**`PermissionDeniedError` (403)** — check 5 (OPA): the requested action isn't in
the agent's scope, or delegation depth / chain TTL was exceeded.

**`TokenError`** — Keycloak unreachable or the client secret is wrong. Verify
the stack is up (`make status`) and `AGENT_CLIENT_SECRET` in `agent.env`.

**TLS verify failure connecting to the gateway** — the SDK verifies the
gateway's self-signed server cert via `gateway/tls/server.crt`. Running outside
the repo? Set `GATEWAY_CA_PATH` in `agent.env` or `AIF_GATEWAY_CA` to that file.

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Provider Setup: Connecting Agents to the Gateway

After `make provision`, each agent's credentials are in
`agents/provisioned/<name>/`:

| File | Purpose |
|------|---------|
| `agent.crt` | X.509 client certificate for mTLS |
| `agent.key` | Private key for mTLS (issued once, keep safe) |
| `agent.env` | Credential bundle read by the SDK (client id/secret, token URL, DID, scope, cert/key paths, gateway URL) |
| `agent.json` | Non-secret provisioning metadata (name, agent id, DID, provider, scope, owner, delegation settings, timestamp) |

The gateway listens on `https://localhost:9090` and requires **mTLS**; plain
HTTP is refused. Every request must also carry a DPoP-bound OAuth token and a
per-request DPoP proof. **Do not hand-roll this.** Use an SDK, or the local proxy for other
languages.

> **Use the SDK.** The gateway requires mTLS, a DPoP-bound `client_credentials`
> token, and a fresh DPoP proof per request whose key thumbprint matches the token's
> `cnf.jkt` and whose `ath` matches the token. The token goes in `Authorization` under
> either the `DPoP` or the `Bearer` scheme. The gateway accepts proofs signed with ES256,
> ES384, ES512, RS256, RS384, RS512, PS256, PS384 or PS512; both SDKs sign ES256. This is
> easy to get subtly wrong. `sdk/python/` does it correctly, and everything below is built
> on it. [`sdk/README.md`](../sdk/README.md) compares the SDKs, the proxy and the MCP bridge.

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

`call` sends `POST /example_tool`, so the agent's scope must contain `example_tool`.
Full SDK reference, including requirements and a virtual environment setup:
[`sdk/python/README.md`](../sdk/python/README.md).

---

## Any language: the sidecar proxy

For agents not written in Python (Node, Go, Rust, curl), run the local sidecar. It
presents mTLS, the DPoP proof and the token on your behalf and exposes plain HTTP on
`127.0.0.1`:

```bash
aif connect curl my-agent
```

`aif connect curl` starts the proxy in the background on a free port and prints the URL.
To run it yourself on a fixed port:

```bash
python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
```

```bash
# then, from anything:
curl -X POST http://127.0.0.1:4001/example_tool -d '{"query":"authentication"}'
```

The sidecar binds to loopback only, and any local process can use it while it runs. Pass
`--token <secret>` to require an `X-AIF-Proxy-Token` header. The proxy forwards the method,
path and body but none of your headers. Details:
[`sdk/python/README.md`](../sdk/python/README.md#local-proxy-any-language).

---

## Claude (MCP client)

Claude Code, Claude Desktop and Cursor speak MCP over JSON-RPC, not plain REST.
The sidecar proxy above can't be pointed at directly as an MCP server
(there's no JSON-RPC framing on that side, just plain HTTP in and mTLS plus DPoP
out). Use the stdio bridge instead: no port, no sidecar process.

```bash
pip install -e sdk/python
```

```json
{
  "mcpServers": {
    "aif": {
      "command": "python3",
      "args": ["-m", "aif_client.mcp_bridge", "--env", "/absolute/path/to/agents/provisioned/my-agent/agent.env"]
    }
  }
}
```

Use an absolute path for `--env`: the MCP host starts the bridge from its own working
directory. The `python3` here must be an interpreter that has `aif_client` installed (use the
virtual environment's `python3` path if needed). `aif connect claude my-agent` and
`aif connect cursor my-agent` generate this block.

`tools/list` lists one tool per entry in the agent's `AGENT_SCOPE`, re-read from `agent.env`
on every request, so growing an agent's access is `make provision-reprovision` on
its manifest, with no bridge restart needed. Every `tools/call` is sent as `POST /<tool>`.
See [`sdk/python/README.md`](../sdk/python/README.md#mcp-bridge-desktop-mcp-hosts).

### Homegrown Claude agent (tool-use loop)

```python
from aif_client import AIFAgent
from anthropic import Anthropic

aif = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
claude = Anthropic()

def example_tool(query: str) -> dict:
    return aif.call("example_tool", {"query": query}).json()   # full gateway pipeline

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

## OpenAI (function calling)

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

## Gemini (tool use)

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

## Custom / homegrown agent

- **Python**: use `AIFAgent` directly (above).
- **Node or TypeScript**: use the TypeScript SDK ([`sdk/typescript/README.md`](../sdk/typescript/README.md)).
- **Any other language**: run the [sidecar proxy](#any-language-the-sidecar-proxy) and make
  plain HTTP calls to `127.0.0.1:<port>`.

Rolling your own client is discouraged. If you must, the gateway requires on each request:

1. the agent's client certificate over mTLS;
2. a DPoP-bound token from Keycloak (`client_credentials` with a DPoP proof at the token
   endpoint), sent as `Authorization: DPoP <token>` or `Authorization: Bearer <token>`;
3. exactly one `DPoP` header holding a fresh proof: `typ` `dpop+jwt`, a public-only `jwk`, one
   of the nine algorithms above, `htm` equal to the method, `htu` equal to the scheme, the
   exact `host:port` you send and the path (no query string), a recent `iat`, a unique
   `jti`, and `ath` equal to the base64url SHA-256 of the token;
4. a proof key whose thumbprint matches the token's `cnf.jkt`;
5. a path that is one valid action name, no query string, and a body that is empty or a JSON
   object of at most 1 MiB.

The full rules are in [`gateway/README.md`](../gateway/README.md#dpop-rules). The SDKs'
`dpop.py`, `token.py` and `client.py` (Python) are the reference implementation.

---

## Token refresh

Keycloak tokens expire (5 minutes in the shipped realm). The SDK refreshes the token
5 seconds before it expires (at 80% of the lifetime only for lifetimes under 25 seconds) and
retries once on a 401, so your code never manages token lifecycle. A DPoP proof is
per-request and per-URL: the SDK generates a fresh one (new `jti`) for every call.

---

## What the gateway forwards downstream

On a full pass, the gateway removes `Authorization`, `DPoP` and other client headers that
could be spoofed, and sets verified identity headers for the tool server:

| Header | Contents |
|--------|---------|
| `X-Human-Sub` | the token's `human_sub` claim if present, otherwise the token subject |
| `X-Agent-DID` | the agent's Fabric DID, from its client certificate |
| `X-Agent-Scope` | the token's scope string, space separated |
| `X-Delegation-Depth` | current delegation depth (1 = directly delegated by a human) |
| `X-HLF-Verified` | `true`, set on every allowed request, including with the polled trust anchor |

Provisioned agents have no `human_sub` mapper, so `X-Human-Sub` is normally the token
subject (the Keycloak service account), not the manifest `owner`. The complete forwarding
contract, including which headers are removed and which pass through, is in
[`TOOL_SERVER_SPEC.md`](TOOL_SERVER_SPEC.md).

---

## Troubleshooting

The SDK maps gateway responses to typed exceptions. The gateway body is opaque
by design (it never says which check failed), so use the meanings below. Every outcome, with
its log event, is in [`gateway/README.md`](../gateway/README.md#outcomes).

**`AuthenticationError` (401)**: one of checks 1 to 4:
- **mTLS**: wrong or expired client cert, or the gateway doesn't trust its CA.
- **DPoP**: clock skew over 60 s (the proof's `iat` window), a reused `jti`, an `htu` that
  does not match the host and port you sent, or an `ath` that does not match the presented
  token (typically a hand-rolled client that minted the proof before refreshing its token).
  Both SDKs mint a fresh proof per request.
- **Token introspection**: token expired, or not bound to the proof key (`cnf.jkt`).
- **Ledger**: the agent DID is unregistered or revoked, or its delegation chain is invalid,
  expired, or deeper than the gateway's ceiling of 3.

**`PermissionDeniedError` (403)**: the token's `client_id` does not match the agent's
ledger role (token issued to another agent), the path is not a valid action name, or the
policy denied the request (action not in the token scope or ledger scope, a bounded
parameter missing or out of range, or an `X-Delegated-By` claim that is not allowed).

**`GatewayError`**: 400 for an unreadable, non-object or oversized body, or any query
string; 502 when per-tool routing has no route for the action or the tool server cannot be
reached; 503 when the gateway cannot sign the allow record.

**`TokenError`**: Keycloak unreachable or the client secret is wrong. Verify
the stack is up (`make status`) and `AGENT_CLIENT_SECRET` in `agent.env`.

**TLS verify failure connecting to the gateway**: the SDK verifies the
gateway's self-signed development server cert via `gateway/tls/server.crt`. Running outside
the repo? Set `GATEWAY_CA_PATH` in `agent.env` or `AIF_GATEWAY_CA` to that file.

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../../README.md) / [sdk](../README.md) / python

# Python SDK (`aif-client`)

`aif-client` is the Python client for the trust gateway. `AIFAgent` reads an agent's `agent.env`, presents the agent's client certificate over mTLS, gets a DPoP-bound access token from Keycloak, and signs a fresh DPoP proof for every request. The same package ships three command-line tools: a local proxy for callers in other languages, a stdio MCP bridge for desktop MCP hosts, and an MCP adapter that lets the gateway forward to a real MCP server. Read this if you write a Python agent or use any of those tools.

The SDK does not decide anything. The gateway still runs every check; the SDK builds a request that can pass them.

```mermaid
sequenceDiagram
    participant App as Your code
    participant SDK as AIFAgent
    participant KC as Keycloak token endpoint
    participant GW as Trust gateway
    participant Tool as Tool server
    App->>SDK: call("example_tool", {...})
    opt no token yet, or refresh time reached
        SDK->>KC: client_credentials grant, HTTP Basic auth,<br/>DPoP proof without ath
        KC-->>SDK: access token bound to the DPoP key (cnf.jkt)
    end
    SDK->>GW: POST /example_tool over mTLS<br/>Authorization: Bearer token, DPoP proof with ath
    GW->>Tool: request with identity headers, after all checks pass
    Tool-->>GW: response
    GW-->>SDK: status and body
    opt status 401
        SDK->>KC: new grant (forced refresh)
        SDK->>GW: same request with a new proof
    end
    SDK-->>App: AIFResponse, or an exception for 400 and above
```

## At a glance

| Item | Value |
|---|---|
| Language | Python 3.10 or newer (see [Requirements](#requirements)) |
| Package | distribution `aif-client` 0.1.0, import `aif_client`, license MIT |
| Main class | `AIFAgent` in [`aif_client/client.py`](aif_client/client.py) |
| Console scripts | `aif-proxy`, `aif-mcp-bridge`, `aif-mcp-adapter` |
| Install | `pip install -e sdk/python` (inside a virtual environment) |
| Tests | `cd sdk/python && python3 -m pytest -q` (34 tests: 32 offline, 2 need a live Keycloak) |
| Runtime dependencies | `httpx`, `cryptography`, `mcp` |
| Needs at call time | the Keycloak token endpoint and the gateway (`make up`) |

## Requirements

- Python 3.10 or newer, as [`pyproject.toml`](pyproject.toml) declares (`requires-python = ">=3.10"`), because the `mcp` dependency requires it. The MCP bridge and adapter were tested with `mcp` 2.1.1. `import aif_client` alone does not import `mcp`, but `pip install` always installs it.
- An agent credential bundle, `agents/provisioned/<name>/agent.env`, with the `agent.crt` and `agent.key` it points to. Provisioning writes them; see [agents/README.md](../../agents/README.md).
- For real calls: the running stack (`make up` or `aif up`), which provides Keycloak on `localhost:8080` and the gateway on `localhost:9090`.

## Install

Use a virtual environment so the SDK's dependencies do not touch the system Python.

```bash
cd sdk/python
python3 -m venv .venv
source .venv/bin/activate
pip install -e .
```

| Command | Installs |
|---|---|
| `pip install -e .` (in `sdk/python`) or `pip install -e sdk/python` (repo root) | the package, `httpx>=0.24`, `cryptography>=41.0`, `mcp>=1.0`, and the three console scripts |
| `pip install -e '.[dev]'` | the above plus `pytest>=7.0` (the only extra) |

`aif connect` and `aif tool add --mcp-command` run `python3` from your `PATH`. Activate the virtual environment before you run `aif`, or those commands cannot import the dependencies.

## Quick start

This works against the shipped stack, whose tool server `mcp-demo` serves `POST /example_tool`.

1. Start the stack from the repository root:

   ```bash
   make up
   ```

2. Provision an agent whose scope contains `example_tool` (this uses the `aif` CLI, built with `make aif-build`; see [cmd/aif/README.md](../../cmd/aif/README.md)):

   ```bash
   aif agent add my-agent --tools example_tool --owner you@example.com --yes
   ```

   This writes `agents/my-agent.yaml` and runs `make provision`, which creates `agents/provisioned/my-agent/agent.env`.

3. Call the tool from the repository root, with the virtual environment active:

   ```python
   from aif_client import AIFAgent

   with AIFAgent.from_env("agents/provisioned/my-agent/agent.env") as agent:
       print(agent.did, agent.scopes)
       resp = agent.call("example_tool", {"note": "hello"})
       print(resp.status_code, resp.json())
   ```

   `call("example_tool", body)` sends `POST /example_tool`. A success prints `200` and the JSON body from `mcp-demo`, which contains `tool`, `status` (`executed`), `attributed_to`, `agent_did`, `delegation_depth` and `hlf_verified`.

To run the bundled example script instead:

```bash
python3 sdk/python/examples/python_agent.py agents/provisioned/my-agent/agent.env example_tool '{"note": "hello"}'
```

It prints the DID, the scopes, the call, then the status and the JSON body. It exits `2` on missing arguments and `1` after a `ConfigError`, `TokenError`, `PermissionDeniedError` or `AuthenticationError`. Its docstring shows the same `my-agent` / `example_tool` command. The gateway sets the identity headers (`X-Agent-DID`, `X-Human-Sub`, `X-Agent-Scope`, `X-HLF-Verified`) on the request it forwards to the tool server, not on the response; `mcp-demo` echoes the verified identity in the JSON body instead.

## API

Everything below is exported from `aif_client` (`TokenManager` lives in `aif_client.token` and is not re-exported).

| Name | Signature | Notes |
|---|---|---|
| `AIFAgent.from_env` | `from_env(env_path, *, dpop_key=None)` | Loads and validates `agent.env`, then builds the agent. No network I/O. |
| `AIFAgent` | `AIFAgent(config: AgentConfig, *, dpop_key: DPoPKey \| None = None)` | Raises `ssl.SSLError` here if the certificate or key PEM is bad. |
| `agent.call` | `call(tool, body=None, **kwargs)` | `POST /<tool>`; a leading `/` in `tool` is kept. |
| `agent.post` | `post(path, body=None, **kwargs)` | `POST <path>` |
| `agent.get` | `get(path, **kwargs)` | `GET <path>`; the gateway authorizes action `read_<path>`. |
| `agent.request` | `request(method, path, *, body=None, headers=None)` | The general form; the others call it and pass `**kwargs` through, so `headers=` works on all of them. |
| `agent.did`, `agent.scopes` | properties | `AGENT_DID`, and `AGENT_SCOPE` split on spaces. |
| `agent.close()` | also `with AIFAgent.from_env(...) as agent:` | Closes the token client and the gateway client. |
| `AIFResponse` | `.status_code`, `.headers`, `.text`, `.json()` | Wraps the `httpx` response. |
| `AgentConfig` | frozen dataclass; `AgentConfig.from_env(path)`, `.scopes()` | The parsed `agent.env`. |
| `DPoPKey` | `DPoPKey(private_key=None)`; `.public_jwk`, `.thumbprint()`, `.proof(htm, htu, *, iat=None, access_token=None)` | ES256 on P-256. |
| Errors | `AIFError`, `ConfigError`, `TokenError`, `GatewayError`, `AuthenticationError`, `PermissionDeniedError` | See [Errors](#errors). |

Body encoding in `request`: `None` sends no body; `bytes` and `str` are sent as they are; anything else is JSON-encoded and gets `Content-Type: application/json`, which replaces a `Content-Type` you passed in `headers`. The SDK always sets `Authorization` and `DPoP` itself.

One `AIFAgent` per agent identity, created once and reused, is enough. Several agents in one process are independent: each has its own certificate, token and DPoP key.

## Configuration (`agent.env`)

The provisioner writes `agent.env` with mode 0600. After provisioning `my-agent` it looks like this (the path lines are absolute):

```text
AGENT_CLIENT_ID=my-agent
AGENT_CLIENT_SECRET=<secret>
KEYCLOAK_TOKEN_URL=http://localhost:8080/realms/agent-identity/protocol/openid-connect/token
IDENTITY_SERVICE_URL=https://localhost:8082
AGENT_DID=did:fabric:agent:<uuid>
AGENT_SCOPE="example_tool"
AGENT_CERT_PATH="<repo>/agents/provisioned/my-agent/agent.crt"
AGENT_KEY_PATH="<repo>/agents/provisioned/my-agent/agent.key"
GATEWAY_URL=https://localhost:9090
```

`AGENT_SCOPE` and the two paths are quoted so `set -a; source agent.env` works in bash. `IDENTITY_SERVICE_URL` is the identity-service URL the provisioner used (`https://localhost:8082` when run through `make provision` with the control-plane client certificate present); the SDK does not read it.

| Key | Required | Default when absent | Used for |
|---|---|---|---|
| `AGENT_CLIENT_ID` | yes | none | Keycloak client id (form field and HTTP Basic user) |
| `AGENT_CLIENT_SECRET` | yes | none | HTTP Basic password; never sent in the form body |
| `KEYCLOAK_TOKEN_URL` | yes | none | token endpoint |
| `AGENT_DID` | yes | none | `agent.did` only; not sent to the gateway |
| `AGENT_CERT_PATH` | yes, file must exist | none | mTLS client certificate |
| `AGENT_KEY_PATH` | yes, file must exist | none | mTLS client key |
| `AGENT_SCOPE` | no | empty | sent as `scope=` in the token request when not empty |
| `GATEWAY_URL` | no | environment variable `AIF_GATEWAY_URL`, else `https://localhost:9090`; a trailing `/` is removed | gateway base URL |
| `GATEWAY_CA_PATH` | no, file must exist if set | environment variable `AIF_GATEWAY_CA`, else the first `gateway/tls/server.crt` found walking up from the `agent.env` directory, else the system trust store | trust for the gateway's TLS server certificate |

Parsing rules: blank lines and `#` lines are skipped, a leading `export ` is dropped, the line is split at the first `=`, one layer of matching `"` or `'` is removed, and a later duplicate wins. There is no inline comment stripping. A missing or empty required key raises `ConfigError` naming every missing key. Relative certificate and key paths resolve against the current directory, not the `agent.env` directory.

`AGENT_SCOPE` matters: the provisioner assigns an agent's scopes to its Keycloak client as optional client scopes, and Keycloak leaves optional scopes out of a `client_credentials` token unless they are requested. Without `AGENT_SCOPE` the token has no scope and every call is denied by policy.

The two environment variables are fallbacks. The provisioner always writes `GATEWAY_URL`, so `AIF_GATEWAY_URL` has no effect on a provisioned bundle; `AIF_GATEWAY_CA` does apply, because the provisioner does not write `GATEWAY_CA_PATH`.

## What the SDK does per request

| Step | Behavior |
|---|---|
| mTLS | One `ssl` context: trust `GATEWAY_CA_PATH` (resolved as above) and present `agent.crt` and `agent.key`. Hostname checking is on. The gateway requires TLS 1.3. |
| DPoP key | One new ECDSA P-256 key per `AIFAgent`, kept in memory and never written to disk. Pass `dpop_key=DPoPKey(private_key)` to reuse a key. |
| Token | `POST KEYCLOAK_TOKEN_URL` with `grant_type=client_credentials`, `client_id`, and `scope` (when set); HTTP Basic client authentication; a DPoP proof for `POST` and the token URL, without `ath`. Keycloak binds the token to the key (`cnf.jkt`). No refresh token is used. |
| Token cache | One token per agent, guarded by a lock. It is reused until `max(0.8 x lifetime, lifetime - 5 s)` after it was received. For the realm's 300 s tokens that is 295 s, 5 s before expiry. A missing `expires_in` is treated as 300. A refresh is a new grant with the same DPoP key, so the binding stays stable. |
| Proof | A new ES256 proof for every request: `typ` `dpop+jwt`, the public JWK, a random `jti`, `htm` (method), `htu` (scheme, host and path, no query), `iat`, and `ath` (SHA-256 of the access token). `htu` is built from the URL as `httpx` sends it (lowercase host, default port dropped), which is what the gateway rebuilds. |
| Headers | `Authorization: Bearer <token>` and `DPoP: <proof>`. The gateway accepts the `Bearer` and the `DPoP` scheme. |
| Retry | If the response is `401`, the SDK gets a new token and sends the request once more with a new proof. It never retries other statuses or transport errors. |
| Timeouts | 30 s for gateway requests, 10 s for token requests. Neither is a public parameter. |

The gateway accepts a proof whose `iat` is within `DPOP_MAX_AGE` (60 s by default) of its own clock, so keep the client clock synchronized.

## Errors

| Outcome | Raised | Meaning |
|---|---|---|
| Status below 400 | none; returns `AIFResponse` | Allowed and answered by the tool server. |
| `401` (after the retry) | `AuthenticationError` | One of checks 1 to 4 failed: mTLS certificate, DPoP proof, token introspection, or the ledger (agent not active, revoked, or no valid delegation chain). The body is `Unauthorized` and does not say which. A tool server's own `401` also lands here. |
| `403` | `PermissionDeniedError` | The token's `client_id` does not match the agent's ledger role (binding), the path is not a valid action name, or the OPA policy denied the action (scope, parameter limits, delegation depth, chain expiry, delegator). A tool server's own `403` also lands here. The `.hint` text lists these causes. |
| `400` | `GatewayError` | The body is not a JSON object, is larger than 1 MiB, or could not be read, or the URL has a query string. |
| `502` | `GatewayError` | Per-tool routing is on and the action has no route, or the gateway could not reach the tool server (empty body). |
| `503` | `GatewayError` | The gateway could not sign the allow decision record, so it refused the request. |
| Any other status of 400 or more | `GatewayError` | Usually the tool server's own error. |
| Bad or missing `agent.env` | `ConfigError` | Message names the file or the missing keys. |
| Token endpoint failure | `TokenError` | Connection error, non-200 status, non-JSON body, an `error` field, or no `access_token`. |
| Bad certificate or key PEM | `ssl.SSLError` | Raised by the constructor. |
| Gateway unreachable, TLS failure, timeout | `httpx` exceptions (for example `httpx.ConnectError`) | Not wrapped: catching `AIFError` does not catch them. |

`GatewayError` and its subclasses carry `.status_code`, `.body` and `.hint`. Their message is `gateway returned <status>: <body>` (`<empty>` when the body is blank), followed by a `hint:` line for the 401 and 403 subclasses.

```python
import httpx
from aif_client import AIFAgent, AIFError, AuthenticationError, PermissionDeniedError

try:
    resp = agent.call("example_tool", {})
except PermissionDeniedError as e:
    print("denied", e.status_code)
except AuthenticationError as e:
    print("not authenticated", e.hint)
except AIFError as e:
    print("other AIF error", e)
except httpx.HTTPError as e:
    print("transport error", e)
```

## Local proxy (any language)

The proxy accepts plain HTTP on `127.0.0.1` and sends each request to the gateway through an `AIFAgent`.

The usual way to start it is the `aif` CLI, which picks a free port, runs it in the background, and prints the port and a `curl` line:

```bash
aif connect curl my-agent
curl -X POST http://127.0.0.1:<port>/example_tool -d '{}'
aif connect stop my-agent
```

`aif connect node <agent>` does the same thing. To run it yourself:

```bash
python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
```

| Flag | Default | Meaning |
|---|---|---|
| `--env PATH` | required | the agent's `agent.env` |
| `--port INT` | `4001` | port on `127.0.0.1` |
| `--token SECRET` | none | require header `X-AIF-Proxy-Token: SECRET`; otherwise `403` `proxy token missing or wrong` |

`aif-proxy` is the same program as a console script. Behavior:

- Accepts `GET`, `POST`, `PUT` and `DELETE`. It forwards the method, the path (including any query string, which the gateway refuses) and the body. It forwards none of the client's headers, so `Content-Type` and `X-Delegated-By` do not reach the gateway.
- Returns the gateway's status and body. A non-gateway failure (for example the gateway is down) returns `502` with `proxy error: <message>`.
- Uses one `AIFAgent` for its whole life, so restart it after you reprovision the agent.
- Logs to stderr with the prefix `[aif-proxy]`.
- It is not an MCP server. An MCP client that posts JSON-RPC to `/` gets `403` from the gateway, because `/` is not an action. Use the MCP bridge.

> [!WARNING]
> Without `--token`, any process on the machine can call tools as the agent while the proxy runs. `aif connect` starts it without a token.

## MCP bridge (desktop MCP hosts)

`aif_client.mcp_bridge` is a stdio MCP server named `aif-tools`. It lets Claude Desktop, Cursor or another MCP host call the agent's tools through the gateway.

```bash
python3 -m aif_client.mcp_bridge --env agents/provisioned/my-agent/agent.env
```

`--env` is its only flag and is required. `aif-mcp-bridge --env <path>` is the same program. Host configuration:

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

`aif connect claude <agent>` and `aif connect cursor <agent>` print the bridge command and, on macOS only, merge this block into `~/Library/Application Support/Claude/claude_desktop_config.json` or `~/.cursor/mcp.json`. Elsewhere they print the block. They write the relative path `agents/provisioned/<agent>/agent.env`; change it to an absolute path, because the host starts the bridge from its own working directory. The `python3` in the block must be one that has the SDK installed (use the virtual environment's `python3` path if needed).

Behavior:

- `tools/list` returns one tool per entry in `AGENT_SCOPE`, each with the input schema `{"type": "object"}`. It makes no network call.
- `tools/call` sends `POST /<tool name>` with the arguments as the JSON body. A gateway error (`401`, `403` or any other status of 400 or more) comes back as an MCP error result whose text is the error message. `ConfigError`, `TokenError` and transport errors are not converted.
- Every request builds a new `AIFAgent` from `agent.env`, so reprovisioning needs no restart, and every `tools/call` makes a new Keycloak grant with a new DPoP key.
- Because every call is a `POST`, a scope entry such as `read_x` is listed as a tool but called as action `read_x`, not `GET /x`.

## MCP adapter (tool side)

`aif_client.mcp_adapter` runs behind the gateway, where `mcp-demo` normally sits. It accepts the gateway's forwarded request and re-issues it as an MCP `tools/call` to an MCP server it starts over stdio.

```bash
python3 -m aif_client.mcp_adapter --port 8484 \
    --mcp-command "npx -y @modelcontextprotocol/server-filesystem /tmp"
```

| Flag | Default | Meaning |
|---|---|---|
| `--mcp-command` | required | command line of the MCP server, split with shell rules |
| `--port` | `8484` | listen port on `0.0.0.0` |
| `--tls-cert`, `--tls-key`, `--client-ca` | none | when all three are given, serve HTTPS and require a client certificate signed by `--client-ca` |
| `--allowed-client-cn` | `system-provisioner` | with TLS on, the only client certificate Common Name accepted (the gateway presents the provisioner certificate, enrolled as `system-provisioner`) |

`aif-mcp-adapter` is the same program. `aif tool add <name> --mcp-command "<cmd>"` starts it in the background on a free port with no TLS flags and routes the tool to it; see [cmd/aif/README.md](../../cmd/aif/README.md).

| Request | Response |
|---|---|
| `GET /health` | `200 {"status": "ok"}` (no checks) |
| Other `GET` | `404 {"error": "not found"}` |
| `POST /<tool>` without all of `X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`, `X-HLF-Verified` | `403 {"error": "missing required gateway header: <name>"}` |
| `POST /<tool>` with `X-HLF-Verified` other than `true` | `403 {"error": "X-HLF-Verified must be true"}` |
| `POST /<tool>` over TLS with a client certificate CN other than `--allowed-client-cn` | `403 {"error": "client certificate CN ... is not ..."}` |
| `POST /<tool>` with a body that is not JSON | `400 {"error": "body must be JSON"}` |
| MCP call raised or took longer than 30 s | `502 {"error": "downstream MCP server error: <message>"}` |
| MCP call returned | `200 {"tool": "<tool>", "status": "executed", "result": "<text blocks joined by newlines>"}` |

Limits: the MCP server must start within 15 s. Non-text content blocks are dropped, and an MCP result marked as an error still returns `200`. With the installed `mcp` 2.x the MCP server receives only a small set of environment variables (`HOME`, `LOGNAME`, `PATH`, `SHELL`, `TERM`, `USER`), so API keys in the adapter's environment do not reach it.

> [!CAUTION]
> Without the three TLS flags the adapter serves plain HTTP on all interfaces and only checks that the identity headers are present. Anyone who can reach the port can forge them and call the MCP server. Use the TLS flags, or a firewall, outside a trusted development network.

## Limits and pitfalls

- Bodies must be empty, `null`, or a JSON object. The SDK will send a list, a string or bytes, and the gateway answers `400`.
- No query strings. Put parameters in the body.
- `agent.get("/x")` authorizes `read_x`, not `x`. The shipped `mcp-demo` has no `GET /example_tool`; use `call("example_tool", ...)`.
- The action must be one path segment of letters, digits, `_` or `.`.
- Every `401` is retried once, including a `401` from the tool server, so such a `POST` reaches the tool server twice, and a revoked agent costs two gateway calls and an extra token grant per request.
- Transport errors are raw `httpx` exceptions, not `AIFError`.
- Timeouts are fixed at 30 s (gateway) and 10 s (token endpoint). The gateway's own server `WriteTimeout` is 60 s, so a slower tool response is cut off there.
- `GATEWAY_URL` must use a name in the gateway certificate. The development certificate covers `localhost`, `127.0.0.1` and the host IP found when it was generated.
- `X-Delegated-By` can be passed in `headers`. With the shipped policy, whose delegator allowlist is empty, any request that carries it is denied.

## Tests

```bash
cd sdk/python
python3 -m pytest -q
```

34 tests are collected. 32 run offline (DPoP proofs, `agent.env` parsing, token caching and refresh, the client with a mocked transport, the MCP bridge, and the MCP adapter, which starts a small local MCP server process). The other 2, in `tests/test_integration_keycloak.py`, skip unless a live Keycloak and client credentials are available. Use `python3 -m pytest` from `sdk/python`; a bare `pytest` needs the package installed.

Live Keycloak tests (after `make up`; `e2e-allow` and its secret come from `oauth/scripts/bootstrap-keycloak.sh`):

```bash
cd sdk/python
export AIF_KC_CLIENT=e2e-allow AIF_KC_SECRET=<secret>
export AIF_KC_INTROSPECT_CLIENT=gateway-introspect AIF_KC_INTROSPECT_SECRET=<KEYCLOAK_GATEWAY_SECRET from gateway/.env>
python3 -m pytest tests/test_integration_keycloak.py -v
```

`AIF_KC_URL` (default `http://localhost:8080`) and `AIF_KC_REALM` (default `agent-identity`) are optional. The first test checks that the token's `cnf.jkt` equals the DPoP key thumbprint; the second, which also needs the two introspection variables, checks introspection. For every test command in the repository, see [tests/README.md](../../tests/README.md).

## Change it for your deployment

| Knob | Where | How | What else must change | If you forget |
|---|---|---|---|---|
| Gateway address | `GATEWAY_URL` in `agent.env` | Edit the file (or a copy for a container) | The gateway server certificate must cover the new host name | TLS hostname verification fails |
| Gateway trust | `GATEWAY_CA_PATH` in `agent.env`, or `AIF_GATEWAY_CA` | Point at the CA or certificate that signed the gateway's server certificate | Nothing | TLS verification fails with a certificate error |
| Keycloak over HTTPS | `KEYCLOAK_TOKEN_URL` in `agent.env` | Use the `https://` URL | Trust for Keycloak's certificate comes from `httpx` defaults (with `httpx` 0.28: `SSL_CERT_FILE`, else `SSL_CERT_DIR`, else `certifi`) | `TokenError` with a certificate error |
| Requested scopes | `AGENT_SCOPE` in `agent.env` | Reprovision the agent after changing its manifest | The ledger delegation and the Keycloak client scopes change only on reprovisioning | Calls for the new action are `403` |
| Refresh timing | `_REFRESH_AT` and `_MIN_SKEW_SECONDS` in [`aif_client/token.py`](aif_client/token.py) | Edit the constants | Keep in step with `REFRESH_AT` and `MIN_SKEW_SECONDS` in the TypeScript SDK | Only the two SDKs drift apart |
| Timeouts | `timeout=30.0` in [`aif_client/client.py`](aif_client/client.py), `timeout=10.0` in `aif_client/token.py` | Edit the code | Nothing | Slow tools fail with `httpx.ReadTimeout` |

The shipped values are development defaults: Keycloak is plain HTTP on `localhost:8080`, and the gateway certificate is self-signed by `scripts/gen-secrets.sh`. In production, serve Keycloak over HTTPS, give the gateway a certificate from your own CA, and set `GATEWAY_CA_PATH` to that CA.

## Troubleshooting

<details><summary>Every call raises <code>AuthenticationError</code></summary>

Check, in order: the stack is up (`aif doctor`); the client clock is within 60 s of the gateway's; the agent is not revoked; `GATEWAY_URL` is the address the gateway certificate covers. The body never says which check failed, so read the gateway log: `docker compose logs gateway` shows events such as `check2_dpop_fail` or `check4_fabric_fail`.

</details>

<details><summary><code>PermissionDeniedError</code> for a tool the agent should have</summary>

Confirm the action name: `get("/x")` is `read_x`, `call("x")` is `x`. Confirm `AGENT_SCOPE` in `agent.env` contains it. If you added the tool to the manifest after provisioning, reprovision (`make provision-reprovision`, or `aif agent agents/<name>.yaml --reprovision`, which runs the same target). Both revoke and reissue every active agent in `agents/` (new DID, certificate and key), so restart any running proxy afterwards. The gateway log shows `check5_opa_deny`, `check4_binding_fail` or `check5_action_invalid`.

</details>

<details><summary><code>TokenError: token request to ... failed</code></summary>

Keycloak is not reachable at `KEYCLOAK_TOKEN_URL`. Start the stack, or check the port. A `token endpoint returned 401` message means the client id or secret in `agent.env` is wrong, for example after the Keycloak client was recreated.

</details>

<details><summary><code>ssl.SSLError</code> when constructing the agent, or a certificate verify error on the first call</summary>

At construction: `AGENT_CERT_PATH` or `AGENT_KEY_PATH` points at a file that is not a matching PEM certificate and key. On the first call: the gateway certificate is not trusted; set `GATEWAY_CA_PATH` or `AIF_GATEWAY_CA` to `gateway/tls/server.crt`, or run from inside the repository so auto-discovery finds it.

</details>

<details><summary><code>ModuleNotFoundError: No module named 'mcp'</code> or an <code>mcp</code> API error</summary>

Install the SDK into the Python you run (`pip install -e sdk/python`), using Python 3.10 or newer so `pip` can install `mcp` 2.x.

</details>

## Related

- [sdk/README.md](../README.md): choosing between the SDKs, the proxy and the bridge
- [sdk/typescript/README.md](../typescript/README.md): the TypeScript SDK
- [cmd/aif/README.md](../../cmd/aif/README.md): `aif connect` and `aif tool add --mcp-command`
- [gateway/README.md](../../gateway/README.md): the checks, statuses and DPoP rules
- [agents/README.md](../../agents/README.md) and [cmd/provision-agents/README.md](../../cmd/provision-agents/README.md): manifests and `agent.env`
- [docs/PROVIDER_SETUP.md](../../docs/PROVIDER_SETUP.md): using the SDK from LLM agents
- [docs/TOOL_SERVER_SPEC.md](../../docs/TOOL_SERVER_SPEC.md): what a tool server receives
- [tests/README.md](../../tests/README.md): every test command

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / sdk

# sdk

Client-side ways to call the trust gateway. Every request to the gateway needs a client certificate over mTLS, a DPoP-bound access token from Keycloak, and a fresh DPoP proof. The code in this folder produces those for you. Read this page to pick a path, then follow the README for that path.

```mermaid
flowchart LR
    PY["Python code<br/>AIFAgent"] --> GW
    TS["Node or TypeScript code<br/>AIFAgent"] --> GW
    ANY["Any language<br/>plain HTTP"] --> PX["Local proxy on 127.0.0.1<br/>aif connect curl"]
    PX --> GW
    HOST["MCP host<br/>Claude Desktop, Cursor"] -->|stdio| BR["MCP bridge<br/>aif_client.mcp_bridge"]
    BR --> GW
    GW["Trust gateway :9090<br/>mTLS, token, DPoP proof"] --> TOOL["Tool server<br/>mcp-demo or your own"]
```

## At a glance

| Item | Value |
|---|---|
| Python SDK | [`python/`](python/README.md): distribution `aif-client`, import `aif_client`; also ships the proxy, the MCP bridge and the MCP adapter |
| TypeScript SDK | [`typescript/`](typescript/README.md): npm package `aif-client`, no runtime dependencies, SDK core only |
| Input for every path | `agents/provisioned/<name>/agent.env`, written when an agent is provisioned |
| Gateway address | `GATEWAY_URL` in `agent.env`; the provisioner writes `https://localhost:9090` |
| Unit tests | `cd sdk/python && python3 -m pytest -q`; `cd sdk/typescript && npm test` |

## Choose a path

| Path | Use it when | How to start | What it forwards | Main limits |
|---|---|---|---|---|
| Python SDK | Your agent is Python | `pip install -e sdk/python`, then `AIFAgent.from_env(...)` | Method, path, body and your headers | Python 3.10 or newer |
| TypeScript SDK | Your agent is Node or TypeScript | Build and pack `sdk/typescript`, install the tarball | Method, path, body and your headers | Node 18 or newer; no timeouts |
| Local proxy | Your agent is in another language, or is a shell script | `aif connect curl <agent>` or `python3 -m aif_client.proxy --env <agent.env>` | Method, path and body only | `GET`, `POST`, `PUT`, `DELETE`; listens on `127.0.0.1`; not an MCP server |
| MCP bridge | A desktop MCP host should call the agent's tools | `aif connect claude <agent>` or `aif connect cursor <agent>` | Tool name and arguments, sent as `POST /<tool>` | Lists one tool per entry in `AGENT_SCOPE`; fresh token on every call |

All four paths end at the same gateway, which runs the same checks whatever the caller. The proxy and the bridge are built on the Python SDK, so they need it installed in the `python3` on your `PATH`.

The MCP adapter (`aif_client.mcp_adapter`) is not a caller. It sits behind the gateway, in the tool server position, and turns gateway requests into MCP `tools/call` requests for an MCP server it starts. See [python/README.md](python/README.md#mcp-adapter-tool-side).

## Rules that apply to every path

These come from the gateway, so no client can change them.

- The action is derived from the method and path: `POST /x` is `x`, `GET /x` is `read_x`, `DELETE /x` is `delete_x`. The agent's scope must contain that action.
- The path must be one segment of letters, digits, `_` or `.`. Anything else is `403`.
- Parameters go in a JSON object body (at most 1 MiB). Any query string is `400`.
- `401` means one of checks 1 to 4 failed (mTLS, DPoP proof, token introspection, ledger). The body does not say which.

## Related

- [python/README.md](python/README.md): Python SDK, proxy, MCP bridge, MCP adapter
- [typescript/README.md](typescript/README.md): TypeScript SDK
- [cmd/aif/README.md](../cmd/aif/README.md): `aif connect` and `aif tool add --mcp-command`
- [gateway/README.md](../gateway/README.md): the checks and every status code
- [agents/README.md](../agents/README.md): agent manifests and provisioning
- [docs/PROVIDER_SETUP.md](../docs/PROVIDER_SETUP.md): wiring LLM providers to the SDK

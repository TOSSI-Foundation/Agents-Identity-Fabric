<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../../README.md) / [sdk](../README.md) / typescript

# TypeScript SDK (`aif-client`)

`aif-client` for Node is the TypeScript port of the Python SDK's core. `AIFAgent` reads an agent's `agent.env`, presents the agent's client certificate over mTLS, gets a DPoP-bound access token from Keycloak, and signs a fresh DPoP proof for every request, with the same wire format as the Python SDK. It has no runtime dependencies: TLS, signing and base64url come from Node itself. It has no proxy, MCP bridge or MCP adapter; those exist only in [the Python SDK](../python/README.md). Read this if you write a Node or TypeScript agent.

The request flow is the same as in the Python SDK; see the sequence diagram in [sdk/python/README.md](../python/README.md).

## At a glance

| Item | Value |
|---|---|
| Language | TypeScript, compiled with `tsc` to an ES module (`"type": "module"`) |
| Package | npm name `aif-client` 0.1.0, license MIT |
| Node | 18 or newer (`engines` in [`package.json`](package.json)) |
| Entry point | `dist/src/index.js` and `dist/src/index.d.ts`, built from [`src/index.ts`](src/index.ts) |
| Build | `npm install && npm run build` in `sdk/typescript` |
| Tests | `npm test` (14 offline tests) |
| Runtime dependencies | none (dev: `typescript`, `@types/node`) |
| Needs at call time | the Keycloak token endpoint and the gateway (`make up`) |

## Build and test

```bash
cd sdk/typescript
npm install
npm run build
npm test
```

`npm run build` runs `tsc`, which writes `dist/src/` (the library) and `dist/test/` (the compiled tests). `npm test` builds, then runs `node --test dist/test/*.test.js`. No service needs to run for either.

## Use it from another project

The package is not published to a registry. Build it, pack it, and install the tarball:

1. Build and pack:

   ```bash
   cd sdk/typescript
   npm install
   npm run build
   npm pack
   ```

   `npm pack` writes `aif-client-0.1.0.tgz` in `sdk/typescript`. It contains `dist/`, so build first.

2. In your project, install the tarball, and `@types/node` if you type-check:

   ```bash
   npm install /path/to/AIF_final/sdk/typescript/aif-client-0.1.0.tgz
   npm install --save-dev @types/node
   ```

3. Import it by package name:

   ```typescript
   import { AIFAgent } from "aif-client";
   ```

The package is an ES module, so import it from ES module code (`"type": "module"` in your `package.json`, or `.mjs` files). Repack and reinstall after every change to the SDK.

## Quick start

This works against the shipped stack, whose tool server `mcp-demo` serves `POST /example_tool`.

1. Start the stack and provision an agent whose scope contains `example_tool`, from the repository root (`aif` is built with `make aif-build`; see [cmd/aif/README.md](../../cmd/aif/README.md)):

   ```bash
   make up
   aif agent add my-agent --tools example_tool --owner you@example.com --yes
   ```

   This creates `agents/provisioned/my-agent/agent.env`.

2. Call the tool:

   ```typescript
   import { AIFAgent, AIFError } from "aif-client";

   const agent = AIFAgent.fromEnv("agents/provisioned/my-agent/agent.env");
   try {
     console.log(agent.did, agent.scopes);
     const resp = await agent.call("example_tool", { note: "hello" });
     console.log(resp.statusCode, resp.json());
   } catch (err) {
     if (err instanceof AIFError) console.error("AIF error:", err.message);
     else throw err;
   } finally {
     agent.close();
   }
   ```

   A relative `agent.env` path resolves against the current directory. A success prints `200` and the JSON body from `mcp-demo` (`tool`, `status`, `attributed_to`, `agent_did`, `delegation_depth`, `hlf_verified`).

## API

| Export | Signature | Notes |
|---|---|---|
| `AIFAgent.fromEnv` | `fromEnv(envPath: string, dpopKey?: DPoPKey): AIFAgent` | Loads and validates `agent.env`, reads the certificate, key and CA files. |
| `AIFAgent` | `new AIFAgent(config: AgentConfig, dpopKey?: DPoPKey)` | PEM contents are not checked until the first request. |
| `agent.call` | `call(tool, body?, opts?)` | `POST /<tool>`; `opts` is `{ headers? }`. |
| `agent.post` | `post(path, body?, opts?)` | `POST <path>` |
| `agent.get` | `get(path, opts?)` | `GET <path>`; the gateway authorizes action `read_<path>`. |
| `agent.request` | `request(method, path, opts?: RequestOpts)` | `RequestOpts` is `{ body?, headers? }`. |
| `agent.did`, `agent.scopes` | getters | `AGENT_DID`, and `AGENT_SCOPE` split on whitespace. |
| `agent.close()` | `close(): void` | Does nothing; present for parity with Python. |
| `AIFResponse` (type) | `statusCode`, `headers`, `text`, `json()` | `headers` is Node's object with lowercase names. |
| `loadAgentConfig` | `loadAgentConfig(envPath): AgentConfig` | The parsed `agent.env`. |
| `DPoPKey` | `new DPoPKey(privateKey?: KeyObject)`; `publicJwk`, `thumbprint()`, `proof(htm, htu, iat?, accessToken?)` | Throws if a supplied key is not P-256. |
| Errors | `AIFError`, `ConfigError`, `TokenError`, `GatewayError`, `AuthenticationError`, `PermissionDeniedError` | See [Errors](#errors). |
| `VERSION` | `"0.1.0"` | |

Body encoding: `null` or `undefined` sends no body; a `Buffer` or a `string` is sent as it is; anything else is JSON-encoded with `Content-Type: application/json`. A `Content-Type` you pass in `opts.headers` wins. The SDK always sets `Authorization`, `DPoP` and, when there is a body, `Content-Length`.

## Configuration

The SDK reads the same `agent.env` as the Python SDK, with the same required keys, defaults and error messages: `AGENT_CLIENT_ID`, `AGENT_CLIENT_SECRET`, `KEYCLOAK_TOKEN_URL`, `AGENT_DID`, `AGENT_CERT_PATH` and `AGENT_KEY_PATH` are required; `AGENT_SCOPE` defaults to empty; `GATEWAY_URL` falls back to the environment variable `AIF_GATEWAY_URL`, then `https://localhost:9090`; `GATEWAY_CA_PATH` falls back to `AIF_GATEWAY_CA`, then the first `gateway/tls/server.crt` found walking up from the `agent.env` directory, then Node's default trust store. It strips one layer of surrounding quotes and a leading `export `. The full table is in [sdk/python/README.md](../python/README.md#configuration-agentenv).

## Behavior and parity with the Python SDK

The per-request behavior matches the Python SDK: mTLS with the agent certificate, a `client_credentials` grant with HTTP Basic client authentication and `scope=` from `AGENT_SCOPE`, a DPoP proof without `ath` at the token endpoint, a fresh ES256 proof with `ath` on every gateway request, `Authorization: Bearer <token>`, token reuse until `max(0.8 x lifetime, lifetime - 5 s)` (295 s for a 300 s token), and one retry with a new token on `401`. The proof header and payload have the same members in the same order as the Python SDK's.

Differences:

| Behavior | Python | TypeScript |
|---|---|---|
| Timeouts | 30 s gateway, 10 s token endpoint | none on either request |
| Refresh clock | monotonic clock | wall clock (`Date.now()`) |
| `expires_in` that is not a JSON number | converted with `float()` | ignored; 300 s assumed |
| Transport to the gateway | follows the `GATEWAY_URL` scheme | always HTTPS via `node:https`, TLS 1.3 minimum |
| Trust when no CA is found | OpenSSL system store | Node's bundled CA store |
| Bad certificate or key PEM | error when the agent is constructed | error on the first request |
| Caller `Content-Type` with a JSON body | replaced by the SDK | kept |
| Supplied DPoP key | no curve check (use P-256) | must be P-256, otherwise it throws |
| `proof()` optional arguments | keyword `iat=`, `access_token=` | positional `iat`, `accessToken` |
| `~` in paths | `~` and `~user` | `~` and `~/` only |
| Response headers | case-insensitive `httpx.Headers` | plain object, lowercase keys |
| `close()` | closes HTTP clients | does nothing |
| Error `.name` | class name | `"Error"` for `AIFError`, `ConfigError`, `TokenError`; class name for the three gateway errors |
| Proxy, MCP bridge, MCP adapter | included | not included |

## Errors

| Outcome | Thrown | Meaning |
|---|---|---|
| Status below 400 | nothing; resolves to `AIFResponse` | Allowed and answered by the tool server. |
| `401` (after the retry) | `AuthenticationError` | One of checks 1 to 4 failed: mTLS certificate, DPoP proof, token introspection, or the ledger. The body does not say which. |
| `403` | `PermissionDeniedError` | Token and certificate binding mismatch, an invalid action name, or an OPA policy denial. The `.hint` text lists these causes. |
| `400` | `GatewayError` | Body is not a JSON object, is over 1 MiB, or the URL has a query string. |
| `502` | `GatewayError` | No route for the action, or the tool server was unreachable. |
| `503` | `GatewayError` | The allow decision record could not be signed. |
| Any other status of 400 or more | `GatewayError` | Usually the tool server's own error. |
| Bad or missing `agent.env` | `ConfigError` | |
| Token endpoint failure | `TokenError` | A network failure reads `token request to <url> failed: fetch failed`. |
| Gateway unreachable, TLS failure | Node `Error` (for example `code: "ECONNREFUSED"`) | Not wrapped: `instanceof AIFError` is false. |

`GatewayError` and its subclasses have `statusCode`, `body` and `hint`; the message is `gateway returned <status>: <body>` (`<empty>` when the body is blank), followed by a `hint:` line for the 401 and 403 subclasses. All SDK errors extend `AIFError`. A tool server's own `401` or `403` is reported the same way as the gateway's, and a `401` is retried once.

## Limits and pitfalls

- No timeouts. Wrap calls yourself if a stalled gateway or Keycloak must not hang your agent.
- Bodies must be empty or a JSON object; no query strings; `get("/x")` authorizes `read_x`. Use `call("example_tool", ...)` against `mcp-demo`.
- `GATEWAY_URL` must use a name in the gateway certificate (`localhost`, `127.0.0.1` or the host IP for the development certificate).
- If `KEYCLOAK_TOKEN_URL` is HTTPS with a private CA, the token request uses Node's global `fetch` and its default trust; Node's `NODE_EXTRA_CA_CERTS` environment variable adds a CA.

## Tests

```bash
cd sdk/typescript
npm test
```

14 tests, all offline: 8 in `test/dpop.test.ts` (proof header and claims, `jti` uniqueness, raw `r||s` signature verified against the embedded JWK, RFC 7638 thumbprint, `ath`) and 6 in `test/config.test.ts` (`agent.env` parsing and validation). They mirror `sdk/python/tests/test_dpop.py` and `test_config.py`, and the `ath` test uses the same fixed vector. There are no TypeScript tests for the token manager or the client; those behaviors are tested in the Python SDK.

## Change it for your deployment

| Knob | Where | How | What else must change | If you forget |
|---|---|---|---|---|
| Gateway address | `GATEWAY_URL` in `agent.env` | Edit the file | The gateway certificate must cover the new host name | TLS hostname error on the first request |
| Gateway trust | `GATEWAY_CA_PATH` in `agent.env`, or `AIF_GATEWAY_CA` | Point at the CA that signed the gateway certificate | Nothing | Certificate verification error |
| Refresh timing | `REFRESH_AT` and `MIN_SKEW_SECONDS` in [`src/token.ts`](src/token.ts) | Edit, rebuild, repack | Keep in step with `_REFRESH_AT` and `_MIN_SKEW_SECONDS` in the Python SDK | The two SDKs refresh at different times |

The shipped values are development defaults: Keycloak is plain HTTP on `localhost:8080`, and the gateway certificate is self-signed. In production, serve Keycloak over HTTPS and give the gateway a certificate from your own CA.

## Troubleshooting

<details><summary><code>ERR_MODULE_NOT_FOUND</code> for <code>aif-client</code></summary>

The package was not built before it was packed, or it was installed from an older tarball. Run `npm run build` and `npm pack` in `sdk/typescript`, then reinstall the tarball.

</details>

<details><summary>A call hangs</summary>

The SDK sets no timeouts. Check that the gateway (`localhost:9090`) and Keycloak (`localhost:8080`) are reachable, for example with `aif doctor`.

</details>

<details><summary>Every call throws <code>AuthenticationError</code></summary>

Check that the stack is up, the client clock is within 60 s of the gateway's, the agent is not revoked, and `GATEWAY_URL` matches the gateway certificate. The gateway log (`docker compose logs gateway`) names the failed check, for example `check2_dpop_fail`.

</details>

## Related

- [sdk/README.md](../README.md): choosing between the SDKs, the proxy and the bridge
- [sdk/python/README.md](../python/README.md): the Python SDK, `agent.env` reference, proxy and MCP tools
- [gateway/README.md](../../gateway/README.md): the checks and every status code
- [cmd/aif/README.md](../../cmd/aif/README.md): `aif agent add`, `aif connect node`
- [tests/README.md](../../tests/README.md): every test command

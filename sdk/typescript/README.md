# aif-client — TypeScript/Node SDK for the Agent Identity Fabric

The gateway in front of your tools runs five security checks on every request
(mTLS → DPoP → token introspection → Fabric ledger → OPA policy). To pass
them, a caller must present a client certificate over mTLS, obtain a
**DPoP-bound** OAuth token from Keycloak, and attach a fresh **DPoP proof**
to every request. This SDK collapses all of that to:

```typescript
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv("agents/provisioned/web-searcher/agent.env");
const resp = await agent.call("search_web", { query: "fabric ca" });
console.log(resp.statusCode, resp.json());
```

Same job as [`sdk/python/`](../python/README.md), same wire format, same
gateway — this is the native path for Node/TypeScript agents that want
in-process crypto instead of the [proxy sidecar](../python/README.md#cross-language-use-the-sidecar-proxy)
(which still works fine for Node too, if you'd rather not embed this
package — the proxy is language-agnostic by design). Read that doc first if
you want the one-paragraph explanation of *how* the auth actually works
(DPoP key binding, token refresh); it's identical here, just implemented in
Node's own `crypto`/`https` instead of `cryptography`/`httpx`.

**Zero runtime dependencies.** Everything — mTLS (`node:https`), ECDSA P-256
signing (`node:crypto`), base64url (`Buffer`) — is Node's own standard
library. Nothing to audit beyond this package's own ~640 lines of `src/`.

---

## Install

```bash
cd sdk/typescript
npm install
npm run build
```

Requires Node 18+ (uses the global `fetch` for the (non-mTLS) Keycloak token
call, and `Buffer`'s native `base64url` encoding). No services need to be
running to build; you need the stack up only to make real calls.

---

## Quick start

1. **Provision an agent** (see the repo `QUICKSTART.md`/`DEPLOYMENT.md`) so
   you have `agents/provisioned/<name>/agent.env`.
2. **Bring up the stack** (`aif up`) so the gateway is listening on `:9090`.
3. **Call a tool:**

```typescript
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv("agents/provisioned/web-searcher/agent.env");
try {
  const r = await agent.call("search_web", { query: "hyperledger fabric ca" });
  console.log(r.statusCode, r.json());

  const status = await agent.get("/example_tool");
  console.log(status.text);
} finally {
  agent.close();
}
```

---

## API

### `AIFAgent.fromEnv(envPath, dpopKey?) => AIFAgent`
Load an agent from its `agent.env`. Validates required fields and that the
cert/key files exist. Throws `ConfigError` otherwise.

### `agent.call(tool, body?, opts?) => Promise<AIFResponse>`
Invoke a tool by name. `call("search_web", {...})` is `POST /search_web`.

### `agent.get(path, opts?)` / `agent.post(path, body?, opts?)`
Lower-level verbs. `body` may be a plain object/array (sent as JSON), a
`string`, or a `Buffer`.

### `agent.request(method, path, { body?, headers? }) => Promise<AIFResponse>`
The general form. On a `401` it force-refreshes the token once and retries;
a second `401` raises `AuthenticationError`.

### `agent.did` / `agent.scopes`
Read-only identity, handy for logging/attribution.

### `AIFResponse`
`.statusCode`, `.headers`, `.text`, `.json()`.

### Errors
- `ConfigError` — bad/missing `agent.env`.
- `TokenError` — Keycloak token acquisition/refresh failed.
- `AuthenticationError` (401) — mTLS / DPoP / token / Fabric denied. `.hint`
  lists the likely causes (same taxonomy as the Python SDK — the gateway's
  401 body never says which of checks 1–4 failed, by design).
- `PermissionDeniedError` (403) — OPA policy denied (scope / depth / TTL).
- `GatewayError` — any other non-2xx; carries `.statusCode` and `.body`.

All extend `AIFError extends Error`, so a bare `catch (e) { if (e instanceof AIFError) ... }` works.

---

## `agent.env` fields

Same file the Python SDK reads — written once by the provisioner, consumed
by either SDK interchangeably. See
[`sdk/python/README.md`](../python/README.md#agentenv-fields) for the full
field table; nothing here is TypeScript-specific.

---

## Tests

```bash
npm test    # builds, then runs node's own test runner -- no test framework dependency
```

Offline only (no live stack needed): DPoP proof header/claim shape, a
from-scratch reconstruction of the signature verified against the embedded
JWK (proves the signature is genuinely raw r||s and validates — not just the
right byte length), RFC 7638 thumbprint, and `agent.env` parsing/validation.
Mirrors `sdk/python/tests/test_dpop.py` and `test_config.py` test-for-test,
since both SDKs have to agree on the exact same wire format.

---

## Why this exists alongside the Python SDK, and why nothing else does yet

The proxy sidecar (`aif connect curl|node <agent>`, built on the Python SDK)
already gives *every* language a working path to the gateway — plain HTTP
in, mTLS+DPoP out. This package exists for the narrower case: a Node/
TypeScript agent that wants the crypto in-process, one identity per agent
object, no extra local process to manage — the same tradeoff the Python SDK
makes for Python callers. A Go SDK was considered and deliberately not
built: a second independent crypto implementation is real ongoing drift risk
against the gateway's own verifier, for a need nobody had. That's the same
standard this package had to clear — Node/TypeScript agent frameworks are
common enough, and the proxy's extra hop is real enough friction, that the
tradeoff came out the other way here.

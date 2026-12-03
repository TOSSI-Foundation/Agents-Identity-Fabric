<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Deployment Guide: Putting Your Own Agents and Tools Behind the Trust Gateway

This walkthrough puts your own AI agents and your own tool servers behind the Agent Identity Fabric gateway, whether you start from nothing or already have a multi-agent system. The commands use the `aif` CLI, which wraps `make` targets and a few file edits; [cmd/aif/README.md](../cmd/aif/README.md) lists what each command runs.

For a first run of the bundled stack, use [QUICKSTART.md](QUICKSTART.md). For the manifest and policy reference, see [agents/README.md](../agents/README.md), [policy/README.md](../policy/README.md) and [AGENT_MANIFEST.md](AGENT_MANIFEST.md). For the enforced limits on manifests and policy (required fields, defaults, maximums), see [AUTHORING_RULES.md](AUTHORING_RULES.md).

---

## 0. One-time setup

Install the prerequisites that `aif setup` does not handle first: `make`, Go 1.26 or newer on `PATH`, `sudo`, `openssl`, Docker with your user in the `docker` group (`sudo usermod -aG docker $USER`, then a new login session), Python 3.10 or newer with `venv`, and PyYAML for `aif validate`. The full list and the reasons are in [QUICKSTART.md](QUICKSTART.md#prerequisites). On macOS you also need bash 4 or newer and GNU coreutils first on `PATH`.

Then build the CLI and run the setup:

```bash
make aif-build   # builds cmd/aif and links it to /usr/local/bin/aif (uses sudo)
aif setup
```

`make aif-build` is the one raw `make` step: it compiles `cmd/aif` and puts it on your `PATH`. `aif setup` runs `make setup`, which installs or checks Docker, Docker Compose, Go, git, curl, jq, OPA and the Fabric binaries, then walks through the stack's secrets. Run both once per machine.

What you will see: `~/fabric-tools/bin` holds the Fabric binaries, and two new gitignored files exist, `oauth/.env` (Keycloak admin credentials, plus four client secret placeholders that nothing reads) and `identity-service/.env` (wallet passphrase). A third, `gateway/.env`, is written by `aif up` once Keycloak is running.

---

## Already have agents, a tool server, or a policy file? Start here.

If you integrate an existing system, the steps below are the same, but you translate your files instead of writing new ones:

| You already have | Becomes |
|---|---|
| Agent definitions (name, permissions, owner) | One `agents/<name>.yaml` each; if your fields are already named `name`, `scope`, `tools`, `owner`, `max_delegation_depth`, no translation is needed |
| Numeric parameter rules (a min and/or max per parameter) | `python3 scripts/policy_rules_to_rego.py <your-file>.yaml` prints the matching `_param_limits` block; see [step 4](#4-writing-policy-constraints-optional) |
| All your tools behind one backend | One line in the root `.env`: `DOWNSTREAM_URL=<scheme>://<host>:<port>` |
| Different tools on different backends or ports | `aif tool <routes-file>.yaml` registers a file shaped like `cmd/provision-agents/tool-endpoints.yaml` (`tools: {<name>: {url: ...}}`), plus `TOOL_ROUTES_PATH` in the root `.env`; see [step 2](#2-route-tools-to-their-backends) |
| A real MCP server instead of an HTTP tool | `aif tool add <name> --mcp-command "<the command that starts it>"`, or `mcp_command:` in the same routes file |
| A supervisor agent that may only act for specific delegators | `_delegate_allowlist` in `policy/gateway.rego`; see step 4 |
| Agent code that calls your own gateway or auth layer | One call site switches to the AIF SDK (Python or TypeScript); see [step 7](#7-connect-an-agent) |
| An agent holding many scopes | Usually nothing, but see the scope-length note under [Known gotchas](#known-gotchas) |

"Policy files" usually means no new file. The two things an existing system's rules become, `_param_limits` (numeric bounds) and `_delegate_allowlist` (which callers a delegator may act through), are entries in two maps that already exist in `policy/gateway.rego`. `_delegate_allowlist` ships empty and `_param_limits` ships with two example entries. A rule neither map can express (a non-numeric check, a comparison between two parameters) needs a new rule in the same file; see [Anything beyond a numeric range or a delegator](#anything-beyond-a-numeric-range-or-a-delegator).

Read [Why the order matters](#why-the-order-matters) next, then go to whichever step applies.

---

## Why the order matters

Every step that is a file write or an independent process can happen before `aif up` runs: writing a manifest, registering tool routes, editing the root `.env`, pasting a policy block, starting your own tool server. None of that talks to Keycloak, Fabric or the gateway. Two things need the stack running: provisioning (it issues a Fabric CA certificate and creates a Keycloak client) and anything that needs the Fabric CA certificate, which exists only after the network is up (for example a tool server that verifies the gateway's client certificate against it).

The gateway reads `policy/gateway.rego`, the routes file and its TLS files once, at process start, and its environment when the container is created. A change made after `aif up` has no effect until you apply it:

| You changed | Apply with |
|---|---|
| `policy/gateway.rego`, the content of `tool-endpoints.yaml`, certificates or keys | `docker compose restart gateway` |
| A value in the root `.env` (`DOWNSTREAM_URL`, `TOOL_ROUTES_PATH`, `HLF_CACHE_TTL` and the others in [The root `.env` file](#the-root-env-file)) | `docker compose up -d gateway` (a restart keeps the old value) |

So do every file-only step first, bring the stack up once, and provision afterwards:

```bash
# 1. file-only: none of this needs aif up to have run
cp <your-agent-files>*.yaml agents/
echo "DOWNSTREAM_URL=http://host.docker.internal:<port>" >> .env
# paste _param_limits / _delegate_allowlist entries into policy/gateway.rego, if you need them

# 2. bring the stack up once, against config that is already correct
aif up

# 3. only now: provisioning needs identity-service and Keycloak running
aif agent <your-agent-files>*.yaml --yes
```

`aif up` is not re-runnable on a running stack: it recreates the Fabric network material under the running CAs and fails. If you need to start over, run `aif down && aif up`. That discards the ledger, so provision your agents again.

---

## 1. Write your tool server

Any HTTP server, in any language, that:

- Exposes one route per tool, one path segment each, for example `POST /my_tool`. The gateway derives the action name from the method and the path (see [step 3](#3-write-your-agent-manifests)) and refuses a path with `-` or a second `/`.
- Reads the five headers the gateway sets on every request it forwards (`X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`, `X-HLF-Verified`) and refuses with 403 if one is missing or `X-HLF-Verified` is not exactly `true`. This is defense in depth in case something reaches the server without passing the gateway.
- Does not need to enforce scope or parameter limits itself; the gateway and its OPA policy do that before the server is reached.

Full contract: [TOOL_SERVER_SPEC.md](TOOL_SERVER_SPEC.md). `checkGatewayHeaders` in `mcp-demo/main.go` is the reference implementation of the header check; see [mcp-demo/README.md](../mcp-demo/README.md).

A plain-HTTP tool server works, but it gives up the gateway-to-tool mutual TLS that stops other hosts from calling it directly. To add TLS, `scripts/gen-server-cert.sh` generates a self-signed certificate for your server:

```bash
bash scripts/gen-server-cert.sh my-server /path/to/tls-out <your-reachable-ip-or-host>
```

The extra argument matters: the certificate's SAN must contain the host the gateway uses in `DOWNSTREAM_URL` (or in the route URL). A mismatch fails the TLS handshake, and every allowed call returns 502 with an empty body. To also require the gateway's client certificate on your server (as `mcp-demo` does), follow [MTLS_SETUP.md](MTLS_SETUP.md#using-your-own-mcp-server).

### Already have a real MCP server instead of writing a tool endpoint?

A real MCP server (built with the official `mcp` SDK, speaking JSON-RPC over stdio) does not read this gateway's headers. Put the MCP adapter in front of it:

```bash
aif tool add <tool_name> --mcp-command "<the command that starts your MCP server>"
```

This starts `aif_client.mcp_adapter` in the background (`aif tool stop <tool_name>` stops it) and routes the tool to it. The adapter checks the same five headers and forwards the call to your MCP server over stdio. It needs `python3` with the Python SDK installed on `PATH` (activate the SDK's virtual environment first).

> [!WARNING]
> `aif tool add --mcp-command` starts the adapter on `0.0.0.0` over plain HTTP with no authentication, and registers the route with the host's LAN address. Anyone who can reach that port can call your MCP server. Use it only on a trusted network, or run the adapter yourself with TLS; see [cmd/aif/README.md](../cmd/aif/README.md#security-notes) and [sdk/python/README.md](../sdk/python/README.md#mcp-adapter-tool-side).

Everything from step 2 onward is the same: the adapter is one more backend behind a route.

---

## 2. Route tools to their backend(s)

**All your tools behind one backend?** One line in the root `.env`:

```bash
echo "DOWNSTREAM_URL=http://host.docker.internal:<port>" >> .env
```

Not `localhost`. The gateway runs in its own container, so `localhost` there is the container's own loopback. Pick by where your tool server runs:

| Your tool server runs | `DOWNSTREAM_URL` |
|---|---|
| directly on the Docker host | `http://host.docker.internal:<port>` |
| in a container on the `app_net` network | `http://<service-name>:<port>` |
| on another machine | `http://<that-host>:<port>` |

Use `https://` instead of `http://` when the server has TLS. `host.docker.internal` resolves to the Docker host from inside the gateway because the gateway service has `extra_hosts: "host.docker.internal:host-gateway"` in `docker-compose.yml`. Prefer it over the host's LAN IP, which changes with DHCP or a network move.

If this is wrong, every allowed call returns 502 with an empty body, and `docker compose logs gateway` shows `http: proxy error` (for example `connect: connection refused`). Check the gateway log first when every call fails the same way regardless of tool or agent.

**Different tools on different backends?**

```bash
aif tool add <tool_name> --url <backend-base-url>
```

or, for several at once, a file shaped like `cmd/provision-agents/tool-endpoints.yaml`:

```yaml
tools:
  <tool_name>: { url: "http://<host>:<port>" }
  <other_tool>: { mcp_command: "<command that starts an MCP server>" }
```

```bash
aif tool <routes-file>.yaml
```

These commands only write `cmd/provision-agents/tool-endpoints.yaml` (mounted in the gateway as `/app/tool-routes.yaml`). Routing is active only when `TOOL_ROUTES_PATH` is set as well, so turn it on once:

```bash
echo "TOOL_ROUTES_PATH=/app/tool-routes.yaml" >> .env
docker compose up -d gateway
```

Before `aif up`, the `.env` line is enough. Later edits to the routes file need only `docker compose restart gateway`.

Once routing is active, it is fail-closed and global: every action any agent is granted needs a route, not only the ones you just added. A granted action without a route gets a 502 and is never sent to `DOWNSTREAM_URL`. Route keys are derived action names, so `GET /tool_a` needs a route named `read_tool_a`. With `TOOL_ROUTES_PATH` unset (the default), the file is ignored and everything goes to `DOWNSTREAM_URL`. Details: [gateway/README.md](../gateway/README.md#forwarding).

With TLS to your server, `DOWNSTREAM_CA` must be a path the gateway container can read. Nothing outside the repository is mounted by default, so copy the CA file into an already mounted directory, for example `mcp-demo/tls/` (seen as `/app/mcp-ca/` in the gateway), and set `DOWNSTREAM_CA=/app/mcp-ca/<file>`. See [gateway/README.md](../gateway/README.md#downstream-url-and-tls-material).

---

## 3. Write your agent manifest(s)

```bash
cp agents/_template.yaml agents/my-agent.yaml
```

```yaml
name: my-agent
scope: [my_tool, other_tool]
tools: [my_tool, other_tool]
owner: you@example.com
max_delegation_depth: 1
delegation_expires_hours: 720
```

`scope` decides access. Each entry is a gateway action name, derived from the request your agent sends:

| Request | Action name |
|---|---|
| `POST`, `PUT` or `PATCH /my_tool` | `my_tool` |
| `GET` or `HEAD /my_tool` | `read_my_tool` |
| `DELETE /my_tool` | `delete_my_tool` |
| any other method, for example `OPTIONS /my_tool` | `options_my_tool` |

The path must be one segment of letters, digits, `_` and `.`. Scope entries must match these derived names, and so must route keys (step 2) and `_param_limits` keys (step 4). `tools` does not grant anything; `aif validate` uses it to check that each tool has a route. When omitted, `max_delegation_depth` defaults to 1 and `delegation_expires_hours` to 24. Field reference: [agents/README.md](../agents/README.md).

**One scope per real capability, not one scope per backend.** If one scope stands for "everything this backend can do", granting it grants all of it, and there is no way to allow reads without also allowing writes. Reasoning: "Choosing scope granularity" in [AGENT_MANIFEST.md](AGENT_MANIFEST.md).

Or let the CLI write the file:

```bash
aif agent add my-agent --tools my_tool,other_tool --owner you@example.com
```

`aif agent add` sets both `scope` and `tools` to the tool list, writes `delegation_expires_hours: 720`, and then runs provisioning, so run it after `aif up`.

---

## 4. Writing policy constraints (optional)

If a scope grant alone is enough ("may this agent call `my_tool`"), skip this step. The policy denies by default and allows an action only when both the token scope and the ledger scope contain it.

### Constraining a parameter's value: `_param_limits`

"May set a value, but not above 10" needs one entry in the existing `_param_limits` map in `policy/gateway.rego`. It ships with two example entries, `k8s.get_pod_logs` (`tailLines` 1 to 2000) and `scale_service` (`replicas` 1 to 8); an action absent from the map has no parameter constraint, so they do not affect your own actions.

```rego
_param_limits := {
    "my_tool": {"my_param": {"min": 0, "max": 10}},
}
```

Either `min` or `max` alone is enough when only one side needs a bound. For a listed action, a listed parameter that is missing, not a JSON number, or outside its bound is denied. That is intended fail-closed behavior. Parameters are top-level keys of the JSON body. Keep the map in `policy/gateway.rego` and define it only once: a second definition with a different value in another `.rego` file makes every request fail. Semantics and recipes: [policy/README.md](../policy/README.md#_param_limits).

**Converting an existing numeric-rules file.** If you already have a YAML file with a top-level `rules:` list, don't translate it by hand:

```yaml
rules:
  - permission: my_tool
    params:
      my_param: {type: int, min: 0, max: 10, required: true}
```

```bash
python3 scripts/policy_rules_to_rego.py <your-file>.yaml
```

It prints a complete `_param_limits` block and does not write to `policy/gateway.rego`; review it and paste it in yourself. The printed block replaces the whole map, so copy over any existing entries you want to keep. A parameter marked `required: false` is left out, with a warning on standard error, because a bounded parameter must always be present; your backend stays the enforcement point for that parameter. Behavior details: [scripts/README.md](../scripts/README.md#policy_rules_to_regopy).

### Restricting which agents a supervisor may delegate to: `_delegate_allowlist`

A caller can state that it acts on behalf of another agent with the `X-Delegated-By` header. Neither SDK adds it, so pass it explicitly, for example `agent.call(tool, body, headers={"X-Delegated-By": "<parent>"})`. `_delegate_allowlist` maps a delegator's name to the agent names allowed to act for it. It ships empty:

```rego
_delegate_allowlist := {
    "supervisor-agent": ["specialist-a", "specialist-b"],
}
```

A request without `X-Delegated-By` is not affected. A request with it is allowed only if the calling agent is listed under the named delegator, so with the shipped empty map every request carrying the header is refused with 403. The check compares names only; it does not consult the ledger delegation edges. It is independent of `max_delegation_depth`, which limits how deep a chain may go. Details: [policy/README.md](../policy/README.md#_delegate_allowlist).

### Anything beyond a numeric range or a delegator

A non-numeric check, a comparison between two parameters, or a condition spanning several fields does not fit `_param_limits`. Write it as a new rule in `policy/gateway.rego` and add the rule's name as one more line in the existing `allow` body. A rule that `allow` does not name is never consulted. The gateway would also load a rule from a separate `.rego` file, but the gateway unit tests load only `gateway.rego`, where an `allow` body that names a rule defined elsewhere fails to compile, so keep new rules in `gateway.rego`.

**Default your rule to `false`, never `true`.** `default my_rule := true` is fail-open: every input that matches none of your `if` bodies, including the one that should be denied, is allowed. Write `if` bodies only for the cases that should be allowed, the same shape as every other rule in `gateway.rego`. Worked example: [policy/README.md](../policy/README.md#add-a-new-rule).

### The restart requirement

The gateway loads and compiles the policy once at process start; there is no file watch and no reload endpoint. If you edit policy after `aif up`:

```bash
docker compose restart gateway
```

If the policy no longer compiles, the gateway exits at startup; read `docker compose logs gateway`. If you pasted your policy before the first `aif up`, you don't need a restart.

---

## 5. `aif up`

```bash
aif up
aif doctor    # check the main components before provisioning
```

`aif up` runs `make up`: the Fabric network, chaincode and provisioner identity, then Keycloak, identity-service, the gateway and `mcp-demo`, configured by whatever you set in steps 1 to 4. The first run takes several minutes.

What you will see: `docker compose ps` lists `keycloak`, `identity-service`, `gateway` and `mcp-demo`, and `docker ps` also shows the Fabric CAs, orderer and peers. `gateway/.env` and `gateway/tls/server.crt` now exist. `aif doctor` prints one line per check: Keycloak (`http://localhost:9000/health/ready`), identity-service (`/health`), the gateway metrics endpoint (`http://localhost:9091/metrics`), the number of provisioned agents, and each routed backend. It exits 0 even when a check fails, so read the output. It does not check the Fabric containers; `aif status` does.

---

## 6. Provision your agents

```bash
aif validate    # cross-checks manifests, tool routes and policy (needs PyYAML)
aif agent agents/my-agent.yaml [agents/other-agent.yaml ...]
```

`aif agent` checks that each named file exists under `agents/`, then runs `make provision`, which provisions every manifest in `agents/`, not only the files you name. An agent that is already active with an `agent.env` is skipped. Add `--reprovision` to revoke and re-issue active agents after a manifest change (for example a new scope); this re-issues every active agent in `agents/`, each with a new DID, certificate and key.

Provisioning asks for confirmation before it runs. Add `--yes` to skip the prompt where no one can answer it (CI, a deploy script). Without a terminal and without `--yes`, the prompt reads no answer and provisioning aborts without changing anything.

What you will see: one directory per manifest, `agents/provisioned/<name>/`, with `agent.crt` (certificate), `agent.key` (private key, mode 0600), `agent.env` (the settings `AIFAgent.from_env(...)` reads, including the Keycloak client secret) and `agent.json` (non-secret metadata such as `agent_id`, `did`, `scope`, `owner` and `provisioned_at`). `agents/provisioned/` is gitignored. The provisioner output includes a "Connect:" snippet per agent with the `AIFAgent.from_env(...)`, local proxy and MCP bridge commands for that agent. Bundle reference: [agents/README.md](../agents/README.md#the-output-bundle).

`aif validate` reports, before a live run:

- a manifest `tools` entry without a route, when the routes file is not empty (failure),
- a routed backend that does not accept a TCP connection from the host (warning; container-only host names always warn),
- a `_param_limits` key that no manifest's `tools` grants (warning).

It does not apply the `read_` and `delete_` method prefixes. Details: [scripts/README.md](../scripts/README.md#validate-agentspy).

---

## 7. Connect an agent

**Your own agent code (the common case).** Wherever your agent builds a request to your own gateway or auth layer, switch that call site to the SDK for its language. The SDK presents the certificate, gets and refreshes the DPoP-bound token, and signs a DPoP proof for every request.

```python
# Python: sdk/python (install it into a virtual environment first)
from aif_client import AIFAgent

agent = AIFAgent.from_env(f"agents/provisioned/{name}/agent.env")
response = agent.request(method, path, body=params)   # your tool's real method and path
```

```typescript
// TypeScript: sdk/typescript (build it, npm pack, then npm install the tarball in your project)
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv(`agents/provisioned/${name}/agent.env`);
const response = await agent.request(method, path, { body: params });  // your tool's real method and path
```

Use `request(method, path, ...)` unless your tool names and HTTP paths are identical: `call(tool, body)` always sends `POST /<tool>`. If your routing config already tracks a method and path per tool, pass those through, and remember the gateway derives the action from both (step 3). Install and build steps: [sdk/python/README.md](../sdk/python/README.md) and [sdk/typescript/README.md](../sdk/typescript/README.md).

One `AIFAgent` per agent identity is enough even when several agents run in one process; each reads its own certificate, token and gateway URL from its own `agent.env`.

If your existing system already derives a permission name from the method and path, compare it with `deriveAction` in `gateway/checker.go` before you write a translation layer; the conventions may already agree.

**Pick one of the SDK and the proxy, not both.** If you wired `AIFAgent` into your code, you are done. The local proxy is the alternative for callers you cannot change (a compiled binary, a language without an SDK, `curl`):

```bash
aif connect curl my-agent
curl -X POST http://127.0.0.1:<port>/my_tool -d '{"my_param": 5}'
```

`aif connect node my-agent` does the same. `aif connect stop my-agent` stops it. The proxy runs `python3 -m aif_client.proxy`, so the `python3` on `PATH` must have the Python SDK installed. It listens on `127.0.0.1` without a proxy token, so any local process can call tools as that agent while it runs.

What you will see: a background process and two gitignored files, `.aif/my-agent.proxy.json` (pid and port, so a second `aif connect curl my-agent` reuses the running proxy) and `.aif/my-agent.proxy.log`. `aif tool add <name> --mcp-command "..."` records its adapter the same way, in `.aif/<tool-name>.mcp-adapter.{json,log}`.

**Claude Desktop or Cursor?** `aif connect claude my-agent` (or `cursor`) prints the MCP bridge command. On macOS it also writes the host app's MCP config; elsewhere it prints the JSON to add yourself. The config uses a relative `agent.env` path and `python3`, so you may need an absolute path and an interpreter that has the SDK installed. See [cmd/aif/README.md](../cmd/aif/README.md#aif-connect) and [PROVIDER_SETUP.md](PROVIDER_SETUP.md).

Watch decisions live in another terminal:

```bash
docker compose logs -f gateway   # one decision_record line per request, with failed_check on a deny
```

---

## Known gotchas

- **`localhost` inside a container is that container's loopback**, not your host's. This affects `DOWNSTREAM_URL` (step 2) and, separately, a consumer of `agent.env` that runs in a container: `GATEWAY_URL` and `KEYCLOAK_TOKEN_URL` point at `localhost`. Give that container its own copy of `agent.env` with reachable URLs. Consumers on the host (the local proxy, direct SDK use, the MCP bridge) work with the defaults.
- **Root `.env` values are applied when the container is created.** Change one and run `docker compose up -d gateway`; `docker compose restart gateway` keeps the old value. Mounted files (policy, certificates, the routes file content) are re-read on a restart.
- **The gateway's TLS certificate names only this host.** `scripts/gen-secrets.sh` creates it with SAN `localhost`, `127.0.0.1` and the first address from `hostname -I`, and never overwrites it. A client that reaches the gateway under another name or address fails certificate verification; regenerate the certificate (see [scripts/README.md](../scripts/README.md#rotate-secrets)).
- **Scope has a length ceiling.** identity-service rejects a manifest whose `scope` entries, joined with spaces, exceed 4096 characters (`scope must be ≤4096 chars`); `name` and `owner` are limited to 256. The ledger has no such limit. 4096 characters fits roughly 150 scopes. If you need more, raise the check in `CreateAgent` in `identity-service/service.go` rather than collapsing scopes, which is the anti-pattern step 3 warns against.
- **Per-tool routing is fail-closed and global once active.** Register every action your agents hold, not only the one you are adding, or an existing tool starts returning 502.
- **The gateway refuses query strings.** Any request with `?...` gets 400, even a GET. Send parameters in a JSON object body.

---

## Verify it's actually working

| Call | Expect | Gateway log |
|---|---|---|
| An in-scope tool, no parameter bound | Your server's response, usually 200 | `pipeline_allow` |
| An in-scope tool, parameter outside its `_param_limits` bound | 403, your server is not reached | `check5_opa_deny` |
| A tool not in the agent's `scope` | 403, not proxied | `check5_opa_deny`, with `scope` and `ledger_scope` fields |
| A request with `X-Delegated-By` naming a delegator whose `_delegate_allowlist` entry does not list the caller | 403 | `check5_opa_deny` |
| A path with `-` or a second `/` | 403 | `check5_action_invalid` |
| A request with a query string | 400 | `check5_params_fail` |

`docker compose logs -f gateway` shows the signed decision record for every call while you drive these by hand. All outcomes: [gateway/README.md](../gateway/README.md#outcomes).

**What authorization does not guarantee.** The gateway answers "is this agent allowed to do this", never "was this a good idea". An LLM choosing an in-scope but pointless tool call is a model-quality problem, not an identity or authorization one. Full boundary: [THREAT_MODEL.md](THREAT_MODEL.md) section 5.

---

## The root `.env` file

The file you edit to point AIF at your infrastructure. It does not exist until you create it. `docker compose` reads it from the repository root for variable substitution, and every value below has a working default without it, so an absent `.env` is valid (the bundled demo path).

```bash
# <repo-root>/.env: create it yourself; it is gitignored
DOWNSTREAM_URL=http://host.docker.internal:8000
```

| Variable | Default | Set it when |
|---|---|---|
| `DOWNSTREAM_URL` | `https://mcp-demo:8181` | Your tools live on one backend. See step 2 for the host form. |
| `TOOL_ROUTES_PATH` | empty (routing off) | Your tools are split across backends. Set to `/app/tool-routes.yaml` to use `cmd/provision-agents/tool-endpoints.yaml`. |
| `DOWNSTREAM_CLIENT_CERT` | `/app/keystore/provisioner-cert.pem` | Your tool server expects a different client certificate. Set it to empty to turn off the gateway's client certificate and TLS settings for backends. |
| `DOWNSTREAM_CLIENT_KEY` | `/app/keystore/provisioner-key.pem` | As above. |
| `DOWNSTREAM_CA` | `/app/mcp-ca/server.crt` (the `mcp-demo` certificate) | Your backend's certificate is signed by another CA. Ignored when `DOWNSTREAM_CLIENT_CERT` is empty. |
| `HLF_CACHE_TTL` | `25s` | You want a different ledger cache lifetime. A revoked agent is refused after the ledger commit plus up to this long; `0s` disables the cache. |

Three rules that will save you a debugging session:

1. **It is gitignored.** `.env` is per deployment. Nothing in it is needed for the gateway to start; the stack's secrets live in `oauth/.env`, `identity-service/.env` and `gateway/.env`, which setup and `aif up` generate. Do not put settings in `gateway/.env`: it is rewritten on every `aif up`.
2. **Changes need `docker compose up -d gateway`, not `restart`.** Values are substituted when the container is created. Mounted files (certificates, `policy/gateway.rego`, the routes file content) are re-read on a restart; environment values are not.
3. **`DOWNSTREAM_URL` is global.** Without routing, every action goes there, so one wrong value breaks every agent at once with a uniform 502. For per-tool backends, use `TOOL_ROUTES_PATH` (step 2).

The full gateway configuration, including variables compose does not pass through: [gateway/README.md](../gateway/README.md#configuration-reference).

---

## `aif` command reference

The commands used in this guide:

| Step | Commands |
|---|---|
| Setup and lifecycle | `aif setup`, `aif up`, `aif down`, `aif status`, `aif doctor` |
| Agents | `aif agent add`, `aif agent <file.yaml>... [--reprovision] [--yes]`, `aif agent revoke`, `aif agent remove`, `aif validate` |
| Tools | `aif tool add <name> --url`, `aif tool add <name> --mcp-command`, `aif tool <routes-file.yaml>...`, `aif tool stop` |
| Connecting | `aif connect python`, `aif connect curl` or `node`, `aif connect claude` or `cursor`, `aif connect stop` |

`aif` with no arguments prints the full usage. `aif agent add --help` and `aif tool add --help` print flag help. `aif down` removes containers and volumes but leaves host files such as `agents/provisioned/`, the `.env` files and the keystore. `aif agent revoke` is not instant at the gateway: a revoked agent can pass until its cached ledger answer expires (`HLF_CACHE_TTL`, 25 seconds by default), and the Keycloak client stays in place.

Full reference, including what each command runs and the files it writes: [cmd/aif/README.md](../cmd/aif/README.md).

---

## Known limitations

- **One backend at a time, unless you turn on per-tool routing.** `DOWNSTREAM_URL` alone is one address for everything; `tool-endpoints.yaml` ships empty and `TOOL_ROUTES_PATH` unset.
- **A numeric range or a delegator entry needs no new rule; anything else needs a rule in `policy/gateway.rego` plus one line in `allow`.** A separate file cannot add a restriction on its own, because the gateway evaluates only `allow`.
- **The local proxy, MCP bridge and MCP adapter must keep running** while the agent or tool that uses them is active. `aif` starts them as background processes, with no service manager.
- **Revocation is not instant at the gateway.** It takes effect after the ledger commit plus up to `HLF_CACHE_TTL`.
- **Plain HTTP to your tool server gives up the gateway-to-tool mutual TLS.** Adding TLS starts with `scripts/gen-server-cert.sh` (step 1).

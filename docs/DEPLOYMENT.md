# Deployment Guide — Putting Your Own Agents and Tools Behind the Trust Gateway

This is the one walkthrough for getting your own AI agents and your own tool
server(s) behind the Agent Identity Fabric gateway — whether you're starting
from nothing, or you already have a multi-agent system and just want this
gateway in front of it. Every command below is the `aif` CLI, not raw `make`
or `docker compose` — those still exist underneath (see `Makefile` if you
ever need to see exactly what a command wraps), but nothing here requires
knowing that.

Confirmed end to end, twice, against two independent real systems outside
this repo: a plain HTTP tool server with parameter-ceiling and revocation
tests, and a full 8-agent multi-agent system (delegation chains, an LLM
picking tools, mutating calls gated on human approval) — every gotcha
documented below was hit for real, not anticipated.

For what the project *is*, see `README.md`. For the full field-by-field
manifest and policy reference, see `docs/AGENT_MANIFEST.md` — this doc
sequences the steps and flags the sharp edges; that one is the depth
reference this one keeps pointing at. For the enforced limits on those two
files — what's required, what defaults to what, and what you cannot
exceed — see [`docs/AUTHORING_RULES.md`](AUTHORING_RULES.md).

---

## 0. One-time setup

```bash
make aif-build   # builds cmd/aif and symlinks it onto PATH (uses sudo)
aif setup
```

`make aif-build` is the one raw `make` step there is no way around: `aif` is a
Go program in `cmd/aif`, and this is what compiles it and puts it on your
PATH. `aif setup` then installs the Fabric tooling and generates the stack's
own secrets. Run both once per machine. Everything below assumes it has already succeeded.

**What you'll see:** `~/fabric-tools/bin` populated with the Fabric CLI
tools, and two new gitignored files — `oauth/.env` (Keycloak admin + demo
client secrets) and `identity-service/.env` (wallet passphrase). A third,
`gateway/.env`, doesn't exist yet — `aif up` populates that one itself,
later, once Keycloak is actually running.

---

## Already have agents, a tool server, or a policy file? Start here.

If you're integrating an *existing* system rather than writing one from
scratch, the six steps below are the same ideas, translating your files
instead of writing new ones:

| You already have | Becomes |
|---|---|
| Agent definitions (name, permissions, who owns each) | Copy into `agents/*.yaml` — if your fields are already named `name`/`scope`/`tools`/`owner`/`max_delegation_depth`, no translation needed |
| Numeric parameter rules (a min and/or max per parameter) | `python3 scripts/policy_rules_to_rego.py <your-file>.yaml` prints the matching `_param_limits` block — see "Writing policy constraints" below |
| All your tools behind one backend | One `.env` line: `DOWNSTREAM_URL=http://<host>:<port>` |
| Different tools on different backends/ports | `aif tool <routes-file>.yaml` — bulk-registers a file shaped like `cmd/provision-agents/tool-endpoints.yaml` (`tools: {<name>: {url: ...}}`) |
| A real MCP server instead of a plain HTTP tool | `aif tool add <name> --mcp-command "<the command that starts it>"`, or `mcp_command:` in the same bulk file |
| A supervisor agent that should only delegate to specific specialists | `_delegate_allowlist` in `policy/gateway.rego` — see "Writing policy constraints" below |
| Agent code that calls your own gateway/auth layer directly | One call site swaps to the AIF SDK (Python or TypeScript) — see "Connect an agent" below |
| A broad, many-permission agent (a supervisor holding 15+ scopes is a realistic case) | Usually nothing — but see the scope-length note under "Known gotchas" before you provision it |

**What "policy files" actually means here, concretely: usually no new
file at all.** The two things an existing system's rules become —
`_param_limits` (numeric bounds) and `_delegate_allowlist` (who may
delegate to whom) — are entries you add to two maps that already exist
in `policy/gateway.rego` — `_delegate_allowlist` empty, `_param_limits`
carrying two worked entries as examples of the shape. You are not authoring Rego from scratch
for the common case; you're pasting a block into a map. A genuinely new
`.rego` file is only needed for a constraint neither map can express (a
non-numeric check, a comparison between two parameters) — rare, and
covered on its own under "Writing policy constraints" below.

Read "Why the order matters" next, then jump straight to whichever step
applies; everything from step 1 onward still describes the mechanism, not a
second pass to redo.

---

## Why the order matters

Every step that's a plain file write, or an independent process, can happen
**before** `aif up` ever runs — writing a manifest, registering tool
routes, editing `.env`, pasting a policy block, starting your own tool
server or MCP container. None of that talks to Keycloak, Fabric, or the
gateway. Only two things genuinely need the stack already live:
**provisioning** (issues a real Fabric CA cert + Keycloak client) and
**anything that needs the Fabric CA's own certificate** (a tool server
verifying client certs against it).

Getting this backwards is the single most common source of friction, and
it's silent: `docker compose up -d` does **not** reload a bind-mounted
file's content on its own — the gateway reads `policy/gateway.rego`,
`tool-endpoints.yaml`, and its own TLS cert exactly once, at process start.
Edit any of those after `aif up` has already run, and the gateway keeps
using what it read the first time until it's told to re-read:

```bash
docker compose restart gateway
```

So: do every file-only step first, bring the stack up **once**, and
provision after.

```bash
# 1. file-only -- none of this needs aif up to have run
cp <your-agent-files>*.yaml agents/
echo "DOWNSTREAM_URL=http://host.docker.internal:<port>" >> .env
# paste _param_limits / _delegate_allowlist into policy/gateway.rego, if you need them

# 2. bring the stack up -- exactly once, against config that's already correct
aif up

# 3. only now -- provisioning needs identity-service/Keycloak live
aif agent <your-agent-files>*.yaml --yes
```

One exception worth knowing about, separate from this ordering issue:
values sourced from `.env` (like `DOWNSTREAM_URL`) are baked into a
container **at creation**, not re-read on a plain `restart` either. If you
change one after `aif up` has already run, `docker compose up -d <service>`
(not `restart`) is what forces it to recreate the container with the new
value.

If containers are running from a previous session with drifted state and a
plain `aif up` doesn't get you to a clean stack, `aif down && aif up`
resolves it — that's container drift, unrelated to this ordering issue, and
can happen independently of doing everything else right.

---

## 1. Write your tool server

Any HTTP server, in any language, that:

- Exposes one route per tool/action (e.g. `POST /my_tool`).
- Reads five headers the gateway injects on every request it approves —
  `X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`,
  `X-HLF-Verified` — and refuses (403) if any are missing or
  `X-HLF-Verified` isn't exactly `"true"`. This is defense-in-depth: even if
  something bypassed the gateway, your server still refuses it.
- Does **not** need to enforce scope or parameter limits itself — that's
  the gateway/OPA's job, done before your server is ever reached.

Full contract, any language: `docs/TOOL_SERVER_SPEC.md`. `mcp-demo/main.go`'s
`checkGatewayHeaders` is the reference implementation of the check itself.

**Plain HTTP by default; mTLS is one command away, not a rewrite.**
`scripts/gen-server-cert.sh` generates a self-signed cert for your server:

```bash
bash scripts/gen-server-cert.sh my-server /path/to/tls-out <your-reachable-ip>
```

`<your-reachable-ip>` matters: the gateway's TLS client checks that address
against the cert, so omitting it (or using the wrong one) fails the
handshake with a 502 at the gateway — the one step people get wrong on the
first try.

### Already have a real MCP server instead of writing a tool endpoint?

A real MCP server (built with the official `mcp` SDK, speaking
JSON-RPC/stdio) doesn't understand this gateway's header contract. Put
`aif_client.mcp_adapter` in front of it instead of writing a translation
layer yourself — it satisfies the same header contract as any other tool
server, and internally spawns and talks to your real MCP server over stdio:

```bash
aif tool add <tool_name> --mcp-command "<the command that starts your MCP server>"
```

This runs the adapter in the background for you (see `aif tool stop <name>`
to stop it). Everything from step 2 onward is identical — the adapter is
just another thing behind a registered route; the gateway never knows the
difference between it and a plain HTTP tool server.

---

## 2. Route tools to their backend(s)

**All your tools behind one backend?** One `.env` line, nothing else:

```bash
echo "DOWNSTREAM_URL=http://host.docker.internal:<port>" >> .env
```

**Not `localhost`.** The gateway runs inside its own Docker container; your
tool server almost certainly does not (or runs in a *different* container).
`localhost` inside the gateway's container is that container's own
loopback — nothing you're running is reachable there. Pick by where your
tool server actually runs:

| Your tool server runs… | `DOWNSTREAM_URL` |
|---|---|
| directly on the docker host | `http://host.docker.internal:<port>` |
| in a container on `app_net` | `http://<service-name>:<port>` |
| on another machine | `http://<that-host>:<port>` |

`host.docker.internal` resolves to the docker host from inside the gateway
(the gateway service carries `extra_hosts: "host.docker.internal:host-gateway"`
in `docker-compose.yml`, which is what makes this work on Linux). Prefer it
over your host's LAN IP — an IP hardcoded into `.env` goes stale on a DHCP
renewal, a wifi change, or moving the stack to another box, and the failure
looks identical to the tool server being down.

Symptom if this is wrong: every call 502s with an **empty** body, and
`docker logs <gateway-container>` shows something like `dial tcp
[::1]:<port>: connect: connection refused`. This is the single most common
setup mistake — check the gateway's own logs first if every call fails
identically regardless of which tool or agent it's for.

**Different tools need different backends?**

```bash
aif tool add <tool_name> --url <backend-base-url>
```

or, for several at once, a file shaped like `cmd/provision-agents/
tool-endpoints.yaml` itself:

```yaml
tools:
  <tool_name>: { url: "http://<host>:<port>" }
  <other_tool>: { mcp_command: "<command that starts an MCP server>" }
```

```bash
aif tool <routes-file>.yaml
```

Turning per-tool routing on is **fail-closed and global** the moment it's
used: every action any agent might request needs an entry once
`tool-endpoints.yaml` is non-empty, not just the ones you just added — a
granted tool with no route gets a 502, never a silent fall-through to
`DOWNSTREAM_URL`. Leave the file empty (the default) and this doesn't apply
at all — a fresh checkout always starts single-backend.

With mTLS between the gateway and your server, `DOWNSTREAM_CA` must be a
path the gateway *container* can read, not your host — nothing outside
this repo is mounted in by default. Copy the cert into an already-mounted
dir instead of adding a new bind mount, e.g. `gateway/tls/downstream-ca.crt`.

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

Scope/tool names here must exactly match your tool server's route names
(step 1) and your policy (step 4 below) — that's the only place names have
to line up; nothing else in the framework needs to know a tool exists.

**One scope per real capability, not one scope per backend.** If a single
scope stands in for "everything this backend can do," granting it grants
all of it at once — there's no way to authorize read without also
authorizing write. Full reasoning: `docs/AGENT_MANIFEST.md`'s "Choosing
scope granularity."

Or skip the file entirely and let the CLI write it:

```bash
aif agent add my-agent --tools my_tool,other_tool --owner you@example.com
```

---

## 4. Writing policy constraints (optional)

If a scope grant alone is enough ("may this agent call `my_tool`"), skip
this step entirely — default-deny plus the manifest's scope list already
covers it, zero Rego required.

### Constraining a parameter's value — `_param_limits`

"May set a value, but not above 10" needs one entry in an existing map,
`policy/gateway.rego`'s `_param_limits` (ships with two worked entries,
`k8s.get_pod_logs.tailLines` 1–2000 and `scale_service.replicas` 1–8 — an
action absent from the map has no parameter constraint, so neither affects
your own actions):

```rego
_param_limits := {
    "my_tool": {"my_param": {"min": 0, "max": 10}},
}
```

Either `min` or `max` alone is enough when only one side needs
constraining. An action absent from the map has no parameter constraint. A
parameter that's absent, non-numeric, or outside its bound **denies** —
fail-closed by design, not a bug to work around by making the bound looser.

**Converting an existing numeric-rules file:** if you already have
something shaped like `{permission, params: {name: {type, min, max,
required}}}` (a common shape for systems that had their own policy layer
before this gateway), don't hand-translate it:

```bash
python3 scripts/policy_rules_to_rego.py <your-file>.yaml
```

Prints the matching `_param_limits` block — it does **not** write to
`policy/gateway.rego` directly, that file is security-critical and
hand-reviewed the same as any other change. Paste the printed block in
yourself. One real gotcha the script handles for you: a param marked
`required: false` in your source is automatically **excluded** from the
printed block, not included — `_param_limits` has no concept of "bounded
but optional," so bounding an optional parameter would incorrectly deny
every legitimate call that omits it. Your backend stays the enforcement
point for that one parameter, same as it already is for everything as
defense-in-depth. The script prints a warning explaining exactly which
parameters it dropped and why.

### Restricting which agents a supervisor may delegate to — `_delegate_allowlist`

A supervisor-style agent can claim it's acting on behalf of another named
agent (`X-Delegated-By`, set by the caller — neither SDK adds it
automatically, so pass it explicitly, e.g.
`agent.call(tool, body, headers={"X-Delegated-By": "<parent>"})`). `_delegate_allowlist` maps a
delegating agent's name to the names it may delegate to (ships empty — same
framework-file reasoning as `_param_limits`):

```rego
_delegate_allowlist := {
    "supervisor-agent": ["specialist-a", "specialist-b"],
}
```

A request that never sends `X-Delegated-By` is completely unaffected,
regardless of what's in this map — it only ever adds a restriction, never a
grant. This is independent of `max_delegation_depth` (how deep a chain may
go); this governs *to whom*, not how many hops.

### Anything beyond a numeric range or a delegation target

A non-numeric check, a comparison between two parameters, a condition
spanning more than one field — none of that fits `_param_limits`. It needs
its own Rego file (any filename, `package gateway`, same as
`gateway.rego`), plus **one line** added to `gateway.rego`'s existing
`allow if {...}` block referencing your rule by name. This one line is
unavoidable: OPA only lets a second file in the same package add
*alternative* ways to satisfy an existing rule (an OR across `if` bodies),
never a restriction a rule doesn't already reference.

**Default your rule to `false`, never `true`.** `default my_rule := true`
("no opinion means allow") is a silent fail-open — every input that
doesn't match one of your `if` branches, including the one that's supposed
to be denied, falls through to `true` and is allowed anyway. Write `if`
bodies only for the cases that should be *allowed*, same shape every other
rule in `gateway.rego` already uses. Full worked example and the live bug
this exact mistake caused: `docs/AGENT_MANIFEST.md`'s "Writing a policy for
a new scope."

### The restart requirement

The gateway compiles `policy/gateway.rego` once at process start and reuses
that compiled query for every request after — no file watch, no reload
endpoint. If you're editing policy *after* `aif up` has already run:

```bash
docker compose restart gateway
```

If you got the ordering right (see "Why the order matters" above) and
pasted your policy in before `aif up`'s first run, you don't need this at
all.

---

## 5. `aif up`

```bash
aif up
aif doctor    # confirm every component is healthy before provisioning
```

Brings up the Fabric network, Keycloak, identity-service, and the gateway —
pointed at whatever you configured in steps 1–4. Nothing here is specific
to your tools or agents; this is the same command regardless of what's
behind the gateway.

**What you'll see:** `docker ps` lists the Fabric peers/orderer/CAs plus
`keycloak`, `agent-identity-fabric-identity-service-1`,
`agent-identity-fabric-gateway-1`, `agent-identity-fabric-mcp-demo-1`.
`gateway/.env` and `gateway/tls/server.crt` now exist (generated on this
run, if they didn't already). `aif doctor` prints one line per component —
all green means it's safe to provision next; anything red names exactly
which piece isn't up yet instead of failing opaquely later.

---

## 6. Provision your agents

```bash
aif agent agents/my-agent.yaml [agents/other-agent.yaml ...]
aif validate    # cross-checks manifests <-> tool routing <-> policy
```

Name every manifest you expect to exist — this both provisions everything
present under `agents/*.yaml` and, by naming files explicitly, confirms
each one you expect is actually there before the run starts. Add
`--reprovision` to revoke and re-issue an agent whose manifest changed
after its first provision (e.g. a new scope) — a plain re-run skips any
agent already active.

Provisioning asks for confirmation before it runs (it issues real
credentials, and `--reprovision` revokes live ones first). Add `--yes` to
skip that prompt when there's no one to answer it — CI, a deploy script, a
hook. Without a TTY and without `--yes` it fails closed rather than
proceeding unasked.

**What you'll see:** one new directory per manifest,
`agents/provisioned/<name>/`, each containing `agent.crt` (public cert),
`agent.key` (private key, 0600 — never logged, returned exactly once),
`agent.env` (the credential bundle `AIFAgent.from_env(...)` reads), and
`agent.json` (non-secret metadata: agent id, DID, scope, provisioned-at).
The whole `agents/provisioned/` tree is gitignored. The terminal output
itself ends with a printed "Connect:" snippet per agent — the exact
`AIFAgent.from_env(...)` line for that specific agent, ready to paste.

`aif validate` catches a missing route, a policy rule referencing an action
no manifest grants, or an unreachable backend now, as a clear message —
instead of as an unexplained 403/502 during a real run.

---

## 7. Connect an agent

**Your own agent code (the common case) — one call site changes, in-process,
no sidecar.** Wherever your agent currently builds a request and sends it
to your own gateway/auth layer, that becomes, in whichever of the two
native SDKs matches your agent's language:

```python
# Python -- sdk/python/
from aif_client import AIFAgent

agent = AIFAgent.from_env(f"agents/provisioned/{name}/agent.env")
response = agent.request(method, path, body=params)   # your tool's real method + path
```

```typescript
// TypeScript/Node -- sdk/typescript/
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv(`agents/provisioned/${name}/agent.env`);
const response = await agent.request(method, path, { body: params });  // your tool's real method + path
```

Both are the same shape on purpose: `request(method, path, body)`, not
`call(tool, body)`, unless your tool names and their actual HTTP paths are
identical — `call()`/`.call()` always sends `POST /<tool_name>` literally.
If your own routing config already tracks a method and path per tool (most
do), read those two fields straight through rather than reconstructing them
from the tool's name. Neither SDK needs the other installed; pick the one
matching your runtime.

One `AIFAgent` object per agent identity is enough even when several agents
run inside the same process (a shared orchestrator, for instance) — each
carries its own cert/token/gateway URL from its own `agent.env`, entirely
independent of the others; there's no shared, process-wide state to worry
about.

**One thing that looks like it needs fixing and usually doesn't:** if your
existing system derives an internal permission name from the HTTP method
and path (`GET` → `read_<path>`, `DELETE` → `delete_<path>`, or similar),
check whether it already matches `gateway/checker.go`'s `deriveAction`
before writing a translation layer — the two conventions may already agree.

**Pick one of these two, not both.** If you just wired `AIFAgent` directly
into your code above, you're done — your app's own process presents mTLS
and DPoP itself, there's nothing else to start, and nothing below applies
to you. The proxy sidecar below is the *alternative* to that, for the one
case where editing the calling code isn't an option at all.

**Can't touch the calling code at all** (a compiled binary, a language with
no easy TLS/DPoP story, curl, a quick manual test)? Run the local proxy
sidecar instead — plain HTTP in, fully authenticated request out:

```bash
aif connect curl my-agent
curl -X POST http://127.0.0.1:<port>/my_tool -d '{...}'
```

`aif connect node my-agent` is the same sidecar; `curl`/`node` are just the
label for which snippet gets printed alongside it. `aif connect stop
my-agent` stops it.

**What you'll see:** a background process (survives the terminal that
started it) and two small gitignored files recording it —
`.aif/my-agent.proxy.json` (pid + port, so a second `aif connect curl
my-agent` reuses it instead of spawning a duplicate) and
`.aif/my-agent.proxy.log`. Same shape for `aif tool add <name>
--mcp-command "..."` — that one's state files are named
`.aif/<tool-name>.mcp-adapter.{json,log}` instead.

**Claude Desktop / Cursor?** `aif connect claude my-agent` (or `cursor`)
writes the MCP host config for you — restart the host app to pick it up.

Watch it happen live in another terminal:

```bash
docker logs -f agent-identity-fabric-gateway-1   # which check allowed/denied, and why
```

### What's actually in the SDKs

`sdk/python/aif_client/` and `sdk/typescript/src/` mirror each other
file-for-file, same wire format, same gateway — useful to know if something
behaves unexpectedly and you need to know which file to actually look at:

| Python | TypeScript | What it does | Reached via |
|---|---|---|---|
| `client.py` | `client.ts` | `AIFAgent` itself — mTLS session, `.request()`/`.get()`/`.post()`/`.call()` | `import`/`from ... import AIFAgent`, directly |
| `config.py` | `config.ts` | Parses and validates `agent.env` | same |
| `token.py` | `token.ts` | The DPoP-bound OAuth2 token lifecycle against Keycloak — fetch, cache, refresh | same |
| `dpop.py` | `dpop.ts` | Generates DPoP proof JWTs (RFC 9449), byte-for-byte matched to the gateway's Go verifier | same |
| `errors.py` | `errors.ts` | The exception hierarchy (`AuthenticationError`, `PermissionDeniedError`, `GatewayError`) — gateway status codes mapped to typed errors with hints | same |
| `proxy.py` | — | The local sidecar — plain HTTP in, authenticated request out | `aif connect curl \| node <agent>` |
| `mcp_bridge.py` | — | The stdio bridge for an MCP host | `aif connect claude \| cursor <agent>` |
| `mcp_adapter.py` | — | Fronts a real MCP server that doesn't speak this gateway's header contract | `aif tool add <name> --mcp-command "..."` |

The `client`/`config`/`token`/`dpop`/`errors` pair is the actual
crypto/protocol core, duplicated deliberately in exactly two languages (see
`sdk/typescript/README.md`'s closing section for why a third wasn't built
reflexively). `proxy.py`, `mcp_bridge.py`, and `mcp_adapter.py` exist only
in Python — they're cross-language bridges built on top of the Python core,
so a Node caller that wants the sidecar or the MCP bridge still reaches
them via `aif connect`/`aif tool add`, same as any other language; only a
Node caller that wants the crypto **in-process** needs `sdk/typescript/` at
all.

---

## Known gotchas (all hit for real, not anticipated)

- **`localhost` inside a container is that container's own loopback**, not
  your host's. Hits `DOWNSTREAM_URL` (gateway → your tool server, see step
  2) and, separately, a containerized *consumer* of `agent.env`
  (`GATEWAY_URL`/`KEYCLOAK_TOKEN_URL`) the same way — if the thing calling
  the gateway is itself in a container, patch a copy of `agent.env` for
  that container specifically rather than changing the default: most
  consumers (the proxy sidecar, direct SDK use, the MCP bridge) run
  directly on the host, where `localhost` is exactly correct and one
  network hop shorter. This is a per-consumer decision, not a project-wide
  default.
- **`.env`-sourced values are baked into a container at creation, not
  re-read on `restart`.** A bind-mounted *file* (policy, certs,
  `tool-endpoints.yaml`) is re-read on `docker compose restart <service>`.
  An *environment variable* sourced from `.env` needs `docker compose up -d
  <service>` instead — that's what actually forces recreation with the new
  value. Restarting when you needed to recreate looks like nothing
  happened, because nothing did.
- **The gateway's own TLS cert only covers `localhost`/`127.0.0.1` unless
  something else needs to verify its identity** — a container, or another
  machine. `scripts/gen-secrets.sh` auto-detects the host's real IP and
  adds it to the cert's SAN alongside `localhost` now; this is additive,
  not a replacement, so it doesn't change anything that already worked.
- **A scope string has a length ceiling.** `identity-service` caps a
  manifest's *entire* `scope:` list, space-joined, at 4096 characters
  (`Role`/`Owner` stay at 256 — single short values, never realistically an
  issue). This exists purely as input-sanity validation, not because
  anything downstream needs it — the Fabric ledger state that actually
  stores these values has no comparable limit. 4096 comfortably fits
  roughly 150 scopes, which covers a broad, many-tool supervisor agent; if
  you have more than that, raise the check in
  `identity-service/service.go` (`len(req.Scope) > 4096`) rather than
  trimming your scope list to fit — collapsing scopes to dodge this limit
  is the exact anti-pattern "Choosing scope granularity" (step 3 above)
  warns against, not a reasonable workaround.
- **Per-tool routing is fail-closed globally the moment it's turned on.**
  Register every tool your agents hold, not just the one you're adding
  right now, or an old tool with no route starts 502ing.

---

## Verify it's actually working

| Call | Expect | Why |
|---|---|---|
| An in-scope tool, no param constraint | 200, reaches your real server | passes all 5 checks |
| An in-scope tool, parameter over its `_param_limits` bound | 403, gateway log shows `check5_opa_deny` | denied before your server is ever reached |
| A tool not in the agent's `scope:` | 403, gateway log shows a scope-level denial | never proxied at all |
| A delegated call from an agent not on the parent's `_delegate_allowlist` | 403 | denied regardless of the child's own valid scope |

`docker logs -f agent-identity-fabric-gateway-1` shows the decision on
every call, signed, while you drive these by hand.

**What authorization does not guarantee.** The gateway only ever answers
"is this agent allowed to do this," never "was this a good idea." An LLM
picking an in-scope but pointless tool call is not something any layer here
catches — that's a model-quality problem, not an identity/authorization
one. Full boundary: `docs/THREAT_MODEL.md` section 5.

---

## The root `.env` file

The one file you edit to point AIF at *your* infrastructure. It doesn't
exist until you create it — `docker compose` auto-loads it from the repo
root if it's there, and every value below has a working default without it,
so an empty or absent `.env` is a valid state (that's the zero-config demo
path).

```bash
# <repo-root>/.env  -- create it yourself, it is gitignored
DOWNSTREAM_URL=http://host.docker.internal:8000
```

| Variable | Default | Set it when |
|---|---|---|
| `DOWNSTREAM_URL` | `https://mcp-demo:8181` | Your tools live on one backend — this is the only line most deployments need. See step 2 for choosing the right host form. |
| `TOOL_ROUTES_PATH` | *(empty = single backend)* | Your tools are split across several backends. Set to `/app/tool-routes.yaml` to enable per-tool routing from `cmd/provision-agents/tool-endpoints.yaml`. |
| `DOWNSTREAM_CLIENT_CERT` | provisioner cert | Your tool server wants a *different* client cert for gateway→backend mTLS. Set to empty to drop mTLS to your backend entirely. |
| `DOWNSTREAM_CLIENT_KEY` | provisioner key | As above. |
| `DOWNSTREAM_CA` | `mcp-demo`'s cert | Your backend's TLS is signed by something else. |

Three rules that will save you a debugging session:

1. **It's gitignored, deliberately.** `.env` is per-deployment, not
   per-repo. Nothing here should ever be committed, and nothing here is a
   secret the gateway needs to *start* — the real secrets live in
   `oauth/.env` and `identity-service/.env`, which `aif setup` generates.

2. **Changes need `docker compose up -d gateway`, not `restart`.** `.env`
   values are baked into a container **at creation**. A plain restart keeps
   the old value and you'll chase a config change that never took effect.
   (Bind-mounted *files* — certs, `policy/gateway.rego`, the routing
   file — *are* re-read on a plain restart. Only env differs.)

3. **`DOWNSTREAM_URL` is global.** In single-backend mode every action goes
   there, so one stale value misroutes your entire fleet at once — and the
   failure is a uniform 502, not something that points at the cause. If you
   need per-tool backends, that's `TOOL_ROUTES_PATH` (step 2).

---

## `aif` command reference

Every command used above, in one place. `aif <command>` with no further
args (or an unrecognized one) prints this same list from the binary
itself, so it never goes stale relative to what's actually installed.

| Command | What it does |
|---|---|
| `aif setup` | One-time: install Fabric tooling, generate `oauth/.env` and `identity-service/.env`. |
| `aif up` | Bring up Fabric, Keycloak, identity-service, gateway. Idempotent — safe to re-run. |
| `aif down` | Stop and remove all containers and volumes. |
| `aif status` | Show what's currently running. |
| `aif doctor` | Health-check every component individually — which one isn't up, not just "something's wrong." |
| `aif agent add <name> --tools a,b --owner x [--provider p] [--model m] [--max-depth n] [--yes]` | Write `agents/<name>.yaml` from a one-line description, then provision it. Refuses to overwrite an existing file. |
| `aif agent <file.yaml>... [--reprovision] [--yes]` | Provision the named manifest(s) — see step 6. `--reprovision` revokes and re-issues. `--yes` skips the confirmation prompt (required in CI, hooks, or anywhere without a TTY — without it, provisioning fails closed rather than proceeding unasked). |
| `aif agent revoke <file.yaml>...` | Revoke an agent's credentials on the ledger. It stops working immediately; the manifest and local files stay. |
| `aif agent remove <file.yaml>...` | Revoke, then also delete the manifest and `agents/provisioned/<name>/` — full teardown. |
| `aif tool add <name> --url <backend>` | Register one tool's route — see step 2. |
| `aif tool add <name> --mcp-command "..."` | Front a real MCP server with `aif_client.mcp_adapter`, backgrounded automatically. |
| `aif tool <routes-file.yaml>...` | Bulk-register every route in one or more files shaped like `tool-endpoints.yaml`. |
| `aif tool stop <name>` | Stop a backgrounded `mcp_adapter` started by `--mcp-command`. |
| `aif connect python <agent>` | Print the `AIFAgent.from_env(...)` snippet for that agent — a reminder, not a process; nothing to start or stop. |
| `aif connect curl \| node <agent>` | Start the local proxy sidecar for an agent that can't do mTLS/DPoP itself — see step 7. |
| `aif connect claude \| cursor <agent>` | Write the MCP host config for Claude Desktop/Cursor. |
| `aif connect stop <agent>` | Stop a backgrounded proxy sidecar started by `curl`/`node`. |
| `aif validate` | Cross-check manifests, tool routing, and policy against each other before a live run. |

`aif <command> --help`-style output doesn't exist per-subcommand yet — the
one usage block above is deliberately the whole reference; there's no
deeper flag documentation to go look for beyond what's shown when you
mistype a command.

---

## Known limitations (current, not aspirational)

- **One backend at a time, unless you opt into per-tool routing.**
  `DOWNSTREAM_URL` alone is a single address for everything;
  `tool-endpoints.yaml` ships empty, so a fresh checkout always starts
  single-backend.
- **A numeric range needs zero new files; anything else needs one dedicated
  file plus a one-line hook** — there's no way to add a *restrictive* Rego
  rule from a fully separate file with the current single-`allow`-rule
  design.
- **The proxy sidecar (or MCP bridge) has to keep running** for as long as
  the agent using it is active — no managed process/service wrapper yet.
- **Plain HTTP is the quick-start path for your tool server, not the only
  one.** mTLS is one `gen-server-cert.sh` call away (step 1).

None of these are architectural dead ends — they're the current shape of
the system, tracked as concrete next steps in the project roadmap.

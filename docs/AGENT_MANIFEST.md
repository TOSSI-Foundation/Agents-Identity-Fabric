<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Agent Manifest Format

The **Agent Identity Fabric** provisions AI agents through a single YAML manifest
file. One manifest gives one agent identity: an X.509 certificate issued by the Fabric
CA, a DPoP-bound Keycloak OAuth2 client, and entries in the Fabric ledger (the agent
record and its root delegation edge).

The output is written to `agents/provisioned/<name>/` after a successful run.

The field table with every default and limit is in
[`agents/README.md`](../agents/README.md#manifest-fields), and the constraints reference is
[`AUTHORING_RULES.md`](AUTHORING_RULES.md). This page walks through the manifest and the
decisions around it.

---

## Manifest fields

```yaml
# Required fields
name: my-agent                # Unique name. Becomes the Keycloak clientId, the
                              # agent's role on the ledger and the output directory
                              # name. At most 256 characters; characters are not
                              # checked, so use lowercase letters, digits and
                              # hyphens. The DID and the Fabric CA enrollment ID
                              # come from a generated UUID, not from this name.

scope:                        # Action names this agent may call.
  - example_tool              # Underscore format (example_tool, NOT example:tool).
                              # Each entry is an action name as the gateway derives
                              # it from the request (see "Scope naming rules").

owner: you@example.com        # Human identity. Stored on the ledger as the agent's
                              # owner and as the root delegation edge's
                              # fromIdentity. A value starting with
                              # did:fabric:agent: makes this agent a sub-delegate
                              # of that agent.

# Optional fields
display_name: My Agent        # Human-readable label. Defaults to `name`.

provider: claude              # Informational (identity is in the harness process,
                              # not the model). Stored in agent.json; the gateway
                              # never reads it.

model: claude-sonnet-4-6      # Informational: parsed, but not stored anywhere.

tools:                        # Informational. Used for the provisioning summary
  - example_tool              # and by `make validate-agents` (route validation).
                              # Access is decided by `scope`, not by this list.

max_delegation_depth: 1       # Ceiling of this agent's root delegation edge,
                              # enforced by the chaincode when a delegation is
                              # created. Default when omitted: 1.

delegation_expires_hours: 24  # Lifetime of the root delegation edge in hours.
                              # Default when omitted: 24.

tags:                         # Informational: parsed, but not stored anywhere.
  - department: engineering
  - environment: staging

source: my-agents/my-agent.md             # Optional: path, relative to the repository
                                           # root, of a file with YAML frontmatter. Its
                                           # `name` fills an empty `name` and its
                                           # `description` fills an empty
                                           # `display_name`.
```

`max_delegation_depth` in more detail: the provisioner stores the manifest value as the
ceiling (`MaxDepth`) of the agent's root delegation edge. The chaincode refuses to create a
delegation deeper than that ceiling. An agent whose `owner` is another agent's DID is
sub-delegated: its own `max_delegation_depth` is ignored and it inherits its parent's
ceiling. Separately, on every request the gateway compares the depth stored on the ledger
with its compiled-in ceiling of 3 (`MaxDelegationDepth` in `gateway/config.go`). The OPA
policy sees only that gateway constant, never the manifest value.

---

## Scope naming rules

Scopes **must** use underscore notation, not colon notation:

| Correct            | Wrong              |
|--------------------|-------------------|
| `example_tool`     | `example:tool`     |
| `read_documents`   | `read:documents`   |
| `restart_worker`   | `restart:worker`   |

The provisioner rejects an entry that contains `:` and prints the underscore form. A colon
could never match anyway: the gateway derives the action name from the request path, and a
path with a colon is not a valid action name.

The action name depends on the HTTP method. A path must be one segment of letters, digits,
`_` and `.`:

| Request | Action (scope entry) |
|---|---|
| `POST`, `PUT` or `PATCH /x` | `x` |
| `GET` or `HEAD /x` | `read_x` |
| `DELETE /x` | `delete_x` |

So a manifest granting `example_tool` works with `POST /example_tool` and gets 403 for
`GET /example_tool`. The SDKs' `call()` sends `POST`. There is otherwise no fixed catalogue of
scope names; see "Writing a policy for a new scope" below for how a scope name takes effect.

---

## Choosing scope granularity

Getting the *name* right (above) is a formatting problem. Getting the
*number* of scopes right is a design problem, and it's easy to get wrong in
the direction that quietly gives away more access than intended.

**One scope per real capability, not one scope per backend.** A backend
server (especially a real MCP server, which usually exposes several
distinct functions such as read, write, list and delete) is not itself
a scope. If you register a single scope that stands in for "everything this
backend can do," granting that one scope grants all of it at once: there is
no way to authorize an agent to read without also authorizing it to write
or delete, because the gateway and OPA only ever see the one name you
chose. Give each distinct capability its own scope name instead, even when
several are served by the same backend process. The cost is a few more lines
in the manifest; the benefit is that a scope actually means what a human
reviewing an agent's permissions would assume it means.

**A rule of thumb:** if you would ever plausibly want to grant one part of
a backend's functionality without the rest, or deny one part while
allowing the rest, that's two scopes, not one, even if today's agent
happens to need both.

**This is independent of how many backend processes exist.** Multiple
scopes can point at the same backend (see "Routing a tool to its backend"
below); one backend process is never itself a reason to collapse its
capabilities into a single scope name.

---

## Provider field

The `provider` field is **informational**. The identity layer (X.509 cert,
Keycloak client, OPA policy) is identical for every provider. It is stored in
`agent.json`, and `scripts/provision.sh` uses it to pick the usage snippet it prints
(`claude`, `openai`, `gemini`; anything else gets the generic snippet).

| Provider | Notes |
|----------|-------|
| `claude` | Claude Code / Anthropic API harness |
| `gemini` | Google Gemini harness |
| `openai` | OpenAI GPT / Assistants API harness |
| `codex`  | OpenAI Codex harness |
| `custom` | Any other harness or multi-provider setup |

Wiring each provider to the SDK is described in [`PROVIDER_SETUP.md`](PROVIDER_SETUP.md).

---

## Running the provisioner

```bash
# Provision all manifests in agents/
make provision

# Revoke and re-issue every active agent in agents/
make provision-reprovision
```

With `aif`, the equivalents are `aif agent agents/my-agent.yaml` and
`aif agent agents/my-agent.yaml --reprovision`. Both provision every manifest in `agents/`,
not only the file you name. `make provision --reprovision` does not work.

To drive the provisioner directly, export the control-plane client certificate first
(identity-service requires it), then run it from inside its module:

```bash
ROOT="$(pwd)"                     # run from the repository root
export AIF_IDENTITY_URL=https://localhost:8082
export AIF_IDENTITY_CLIENT_CERT="$ROOT/identity-service/tls/client.crt"
export AIF_IDENTITY_CLIENT_KEY="$ROOT/identity-service/tls/client.key"
export AIF_IDENTITY_CA="$ROOT/identity-service/tls/client-ca.crt"
cd cmd/provision-agents && go run . --agents-dir agents/ --root "$ROOT" --reprovision
```

Prerequisites: the stack must be up (`make up`), with identity-service on
`https://127.0.0.1:8082` (HTTPS with a required client certificate) and Keycloak on
`http://localhost:8080`. The provisioner reads `KEYCLOAK_ADMIN_PASSWORD` from `oauth/.env`.
Flags, inputs and every provisioning step are in
[`cmd/provision-agents/README.md`](../cmd/provision-agents/README.md).

---

## Output files

After a successful run, `agents/provisioned/<name>/` contains:

| File        | Perms | Contents |
|-------------|-------|----------|
| `agent.crt` | 0644  | PEM-encoded X.509 certificate (public), CN `agent-<uuid>` |
| `agent.key` | 0600  | PEM-encoded private key. **Store securely, never commit.** |
| `agent.env` | 0600  | Nine settings read by the SDKs, including the Keycloak client secret |
| `agent.json`| 0644  | Non-secret metadata: `name`, `display_name`, `agent_id`, `did`, `provider`, `scope`, `owner`, `max_delegation_depth`, `delegation_expires_hours`, `keycloak_client_id`, `provisioned_at` |

The **private key** is returned exactly once by identity-service and immediately
written to `agent.key`. It is never logged. If lost, use
`make provision-reprovision` to issue a new identity.

`agents/provisioned/` is gitignored. Never commit it. The `agent.env` keys are listed in
[`cmd/provision-agents/README.md`](../cmd/provision-agents/README.md#output-bundle).

---

## Using provisioned credentials

Every gateway request needs the agent's client certificate over mTLS, a DPoP-bound access
token in `Authorization` (the gateway accepts both `DPoP <token>` and `Bearer <token>`), and
a fresh `DPoP` proof header whose `ath` matches that token. A plain `curl` with only a token
is refused. Use one of these paths instead:

- **Python:** `AIFAgent.from_env("agents/provisioned/my-agent/agent.env")`, then
  `agent.call("example_tool", {...})`. See [`sdk/python/README.md`](../sdk/python/README.md).
- **TypeScript:** `AIFAgent.fromEnv(...)`. See [`sdk/typescript/README.md`](../sdk/typescript/README.md).
- **Shell or any other language:** `aif connect curl my-agent` starts a local proxy on
  `127.0.0.1` that adds mTLS, the token and the proof; send plain HTTP to it.
- **Desktop MCP hosts:** `aif connect claude my-agent` or `aif connect cursor my-agent`.

[`sdk/README.md`](../sdk/README.md) compares these paths, and
[`agents/README.md`](../agents/README.md#use-the-bundle) has short examples of each.

---

## Adding another agent

1. Copy the template manifest:
   ```bash
   cp agents/_template.yaml agents/my-new-agent.yaml
   ```

2. Edit `name`, `scope`, `owner` in `agents/my-new-agent.yaml`. Keep the file name equal to
   `name`.

3. Run the provisioner:
   ```bash
   make provision
   ```

The provisioner, through identity-service and Keycloak, will:
- Enroll the agent with the Fabric CA (X.509 cert)
- Register the DID and cert hash on the Fabric ledger
- Record the root delegation edge with its expiry
- Create a DPoP-bound Keycloak OAuth2 client
- Add the `gateway-audience` mapper
- Assign the requested scopes as optional client scopes
- Write `agents/provisioned/my-new-agent/` with all credentials

No manual Keycloak UI steps are needed: scopes are created when missing (see "Keycloak
scopes and staying in sync" below). There is no fixed number of agents you can
provision; `make provision` picks up every `agents/*.yaml` file whose name does not start
with `_`.

---

## Routing a tool to its backend

A manifest's `scope` entries only say a name is *authorized*. They
say nothing about where a request for that name actually goes. That is a
separate concern: `cmd/provision-agents/tool-endpoints.yaml`.

**Two ways an action resolves to a backend, chosen by one setting.** If
`TOOL_ROUTES_PATH` is unset in the root `.env` (the default), every action goes to a
single `DOWNSTREAM_URL`. That is correct when all tools live behind
one backend process, and it is the simplest starting point. If
`TOOL_ROUTES_PATH=/app/tool-routes.yaml` is set and the file has at least one entry, the
gateway instead routes each action to its own registered backend. Turning this on is
**fail-closed and global**: every action any agent might request needs an entry, not
just the ones being added right now. An action with no entry gets a 502, not a
fall-through to `DOWNSTREAM_URL`. Route keys are derived action names, so `GET /tool_a`
needs a route named `read_tool_a`.

`.env` never holds the routes themselves; it is a one-line switch.
`tool-endpoints.yaml` is the routing table, and unlike `.env` it's
tracked in git, since it's meant to be reviewed the same as any other
config.

**Adding one route:**
```bash
aif tool add <tool_name> --url <backend-base-url>
```
The URL is a base address only, no path. The original `/<tool_name>` path
is preserved when the gateway proxies the request.

**Adding several at once.** `aif tool <routes-file.yaml>...` reads one or
more files shaped like `tool-endpoints.yaml` itself (a `tools:` map)
and merges every entry in:
```yaml
tools:
  <tool_name>:
    url: <backend-base-url>
```

**Fronting a real MCP server instead of a plain HTTP backend.** Use
`mcp_command` instead of `url` (or `aif tool add <tool_name> --mcp-command
"..."` for one at a time). A real MCP server speaks stdio JSON-RPC, not
this gateway's header contract, so `aif_client.mcp_adapter` is started in
the background to bridge it, and the route records the adapter's own
address, not the MCP server's:
```yaml
tools:
  <tool_name>:
    mcp_command: "<the command that starts your MCP server>"
```

**Applying a change.** The gateway reads the routes file only at process start. After
editing `tool-endpoints.yaml`, run `docker compose restart gateway`. Setting or changing
`TOOL_ROUTES_PATH` in the root `.env` changes the container's environment, so run
`docker compose up -d gateway` instead.

The file format and its readers are in
[`cmd/provision-agents/README.md`](../cmd/provision-agents/README.md#tool-endpointsyaml), and
the `aif tool` commands in [`cmd/aif/README.md`](../cmd/aif/README.md#aif-tool).

---

## Writing a policy for a new scope

There is no fixed catalogue of scope names: `policy/gateway.rego` predefines no allowlist.
This section is enough orientation to decide whether you need to edit the policy. The full
reference is [`policy/README.md`](../policy/README.md).

**Where it lives.** `policy/gateway.rego`. The gateway loads every `.rego` file in
`OPA_BUNDLE_PATH` (`/app/policy` in the container, the read-only mount of `policy/`) once at
startup and compiles them into a prepared query it reuses for every request.

**What `allow` requires.** `default allow := false`. A request is allowed
only when **all six** of these hold at once:

- `scope_match`: the requested action is an exact token in `input.scope`
  (the space-separated scope string from the agent's Keycloak token, sourced
  from your manifest's `scope:` list).
- `ledger_scope_match`: the requested action is also present in
  `input.ledger_scope`, the effective scope the Fabric chaincode derived by
  intersecting every edge in the delegation chain up to the human root. This
  is not read from the token; an absent or empty `ledger_scope` denies, with
  no exception.
- `params_ok`: see `_param_limits` below.
- `depth_ok`: `input.delegation_depth` is between 1 and `input.max_delegation_depth`, which
  is the gateway's compiled-in `MaxDelegationDepth` (3), not the manifest's
  `max_delegation_depth`.
- `chain_valid`: the delegation chain hasn't passed `chain_expires_at`, if
  set.
- `delegation_ok`: if the caller claims a delegation via `X-Delegated-By`,
  the calling agent's name must be listed under the claimed delegator in
  `_delegate_allowlist`. A request that sends no such header passes this rule.

**Do you need to edit the policy at all for a new scope?** Usually not.
`scope_match` and `ledger_scope_match` don't enumerate scope names; they
check whether the requested action appears in whatever `input.scope`
and `input.ledger_scope` contain. `make provision` threads your
manifest's `scope:` list into both the Keycloak client and the ledger
delegation edge. So adding a new scope is normally:
add the name to your manifest's `scope:` list, then
`make provision` (or `make provision-reprovision` if the agent already
exists). You only need to touch `policy/gateway.rego` to add a **parameter-level**
constraint or a rule of your own.

**`_param_limits`: constraining what a call actually does.** Scope answers
"may this agent call `example_tool`?" It says nothing about the request
body. `_param_limits` maps an action name to per-parameter bounds (a
`min`, a `max`, or both):

```rego
_param_limits := {
    "<your_action_name>": {"<your_param_name>": {"min": 0, "max": 100000}},
}
```

It ships with two example entries, `k8s.get_pod_logs` (`tailLines` 1 to 2000) and
`scale_service` (`replicas` 1 to 8). Replace them with entries for your own actions. An
action absent from the map has no parameter constraint. For a listed action, a bounded
parameter must be present: a parameter that is absent, not a JSON number, or outside a set
bound is denied. An omitted side is unbounded, so a max-only bound accepts negative numbers.
Because an absent bounded parameter denies, make that parameter required in the tool's own
input schema at the same time.

**Beyond a min/max range: a rule of your own.** `_param_limits` only
expresses "this parameter must stay within this numeric range." A non-numeric check, a
comparison between two parameters, or a condition spanning more than one field has to be
written as its own Rego rule. Write that rule in `policy/gateway.rego` and add its name as one
more line in the `allow` body. Keep the rule and both maps in `gateway.rego`: the gateway
unit tests load only that file, so an `allow` body naming a rule from a second file fails to
compile there, and a second definition of `_param_limits` with a different value in another
file makes every request fail closed (for `_delegate_allowlist`, requests that send
`X-Delegated-By`). A worked example is in
[`policy/README.md`](../policy/README.md#add-a-new-rule).

**The rule must default to `false`, never `true`. This is easy to get
backwards.** It's tempting to reason "no opinion means allow, same as an
action with no entry in `_param_limits`," and write
`default <rule_name> := true`. That reasoning is wrong, and the failure is
silent: OPA's `default` applies whenever none of the rule's `if` bodies match,
including the case that was supposed to be denied. A
restrictive rule with a `true` default adds no restriction at all; every
input that doesn't match one of your `if` branches falls through
to `true` and is allowed, including the exact input the rule exists to
block. Default to `false`, and write `if` bodies only for the cases that
should be *allowed*.

Test a new rule against real inputs before it ships, not by reading it; see
[`policy/README.md`](../policy/README.md#testing).

**The restart requirement.** The gateway compiles the policy once
at process start and reuses that compiled query for every request after.
There is no file watch and no reload endpoint. An edit to the policy has no
effect until the gateway restarts:

```bash
docker compose restart gateway
```

## Restricting which agents a supervisor may delegate to

A caller can claim, per request, that it is acting on behalf of a delegation from another
named agent by sending `X-Delegated-By: <parent-agent-name>` on the child agent's own call.
Neither SDK adds it automatically, so pass it explicitly:
`agent.call(tool, body, headers={"X-Delegated-By": "<parent>"})`. The local proxy does not
forward client headers, so this header cannot be sent through it. The claim carries no
authority by itself: the caller still has to pass every other check (its own scope, its own
cert, its own depth). The claim only adds one more gate, checked against the
*named parent's* allow-list.

**`_delegate_allowlist`** in `policy/gateway.rego` maps a delegating agent's
name to the names of agents it may delegate to:

```rego
_delegate_allowlist := {
    "<supervisor_agent_name>": ["<specialist_agent_name>", "..."],
}
```

It ships empty. A request that never sends `X-Delegated-By` is unaffected by this map.
A request that sends the header is denied unless the claimed parent is in the map and lists
the caller, so with the shipped empty map every request carrying `X-Delegated-By` is refused
with 403. This is the same fail-closed shape as an absent bounded parameter in
`_param_limits`: missing data denies.

**This is independent of `max_delegation_depth`.** Depth is governed by the ledger: the
root edge's ceiling comes from the manifest at provisioning time, sub-delegated agents
inherit their parent's ceiling, and the gateway also refuses a stored depth above its
compiled-in ceiling of 3. `_delegate_allowlist` governs a different question: not "how
many hops," but "hops to *whom*." It doesn't change any agent's own
depth or scope. A specialist named on a supervisor's allow-list still only
has whatever scope its own identity grants it; being delegate-able adds
no capability by itself.

**Same restart requirement as above**: this is still `gateway.rego`.

## Keycloak scopes and staying in sync

You do not pre-register scopes in Keycloak. When `make provision` runs, the
provisioner looks up each manifest scope by name in Keycloak and creates the
client scope if it doesn't already exist, then attaches it to the agent's
client as an optional scope. A failure for one scope is only a warning and skips that scope.

The same scope string has to agree, lexically, across four places for a
request to be authorized: (1) the manifest's `scope:` list, (2) the
Keycloak client scope, (3) the token's `scope` claim and the ledger
delegation scope, and (4) the action name the gateway derives from the request. `make
provision` threads one string through (1) to (3) in a single
run, so they agree by construction as long as that's the only path you use.
They can drift apart if you edit Keycloak or the ledger by hand outside of
`make provision`, for example by renaming a scope in the manifest after the Keycloak
client scope and ledger delegation already exist under the old name.

---

## Idempotency and reprovisioning

Running `make provision` twice on the same manifest is safe:
- If `agents/provisioned/<name>/agent.json` exists, the agent is `active` on the ledger, and
  `agent.env` is present, the run is skipped. An active agent whose `agent.env` is missing
  fails instead, to avoid creating a duplicate identity.
- Use `make provision-reprovision` (or `aif agent <file> --reprovision`) to revoke the old
  agent and issue new credentials. This applies to every active agent in `agents/`.

```bash
make provision-reprovision
```

Reprovisioning issues a new UUID, DID and X.509 cert. It deletes the old Keycloak client
and creates a new one with a new secret; if the delete fails (a warning), the existing
client and its secret are reused. After revocation, the gateway refuses the old identity
once the revocation is committed to the ledger and the gateway's ledger cache entry has
expired (`HLF_CACHE_TTL`, 25 s by default).

The full skip and reprovision table is in
[`cmd/provision-agents/README.md`](../cmd/provision-agents/README.md#skip-and-reprovision).

---

## Gitignore

`agents/provisioned/` is gitignored. This directory contains private keys and client
secrets that **must never be committed**.

`agents/*.yaml` (personal manifests) are also gitignored to prevent accidental
commit of owner email addresses or internal scope names.

`agents/_template.yaml` is tracked and exempted from that ignore rule. It's
the one reference manifest kept in the repo. Copy it to get started (see
"Adding another agent" above).

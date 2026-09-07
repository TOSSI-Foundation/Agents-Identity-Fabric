# Agent Manifest Format

The **Agent Identity Fabric** provisions AI agents through a single YAML manifest
file. One manifest → one agent identity: an X.509 certificate issued by the Fabric
CA, a DPoP-bound Keycloak OAuth2 client, and a signed entry in the Fabric ledger.

The output is written to `agents/provisioned/<name>/` after a successful run.

---

## Manifest fields

```yaml
# Required fields
name: my-agent                # Unique identifier. Becomes the Fabric enrollmentID
                              # and the Keycloak clientId. Alphanumeric + hyphens.

scope:                        # OAuth2 scopes this agent is authorised to request.
  - example_tool               # Must use underscore format (example_tool, NOT
                              # example:tool). Must match an action name your
                              # policy/gateway.rego checks — see "Writing a
                              # policy for a new scope" below.

owner: you@example.com        # Human identity recorded in the delegation chain.
                              # Used by the gateway's Check 4 (DelegationChain).

# Optional fields
display_name: My Agent        # Human-readable label. Defaults to `name`.

provider: claude              # AI provider hint (documentation only — identity is
                              # in the harness process, not the model). Accepted
                              # values: claude | gemini | openai | codex | custom.

model: claude-sonnet-4-6      # Model identifier passed to the provider. Optional.

tools:                        # Tool names this agent calls through the gateway.
  - example_tool               # Used to print gateway endpoint URLs after provisioning.
                              # Does not affect identity issuance or OPA policy.

max_delegation_depth: 1       # Maximum delegation chain depth. Enforced by OPA.
                              # Default: 1.

delegation_expires_hours: 24  # How many hours the delegation chain entry is valid.
                              # Default: 24.

tags:                         # Arbitrary key-value metadata (no security meaning).
  - department: engineering
  - environment: staging

source: my-agents/my-agent.md             # Optional: path to a Claude Code agent
                                           # definition file. If set, `name` and
                                           # `display_name` are read from its YAML
                                           # frontmatter if not set in this manifest.
```

---

## Scope naming rules

Scopes **must** use underscore notation, not colon notation. The OPA policy and
Keycloak client scope names both use underscore format:

| Correct            | Wrong              |
|--------------------|-------------------|
| `example_tool`     | `example:tool`     |
| `read_documents`   | `read:documents`   |
| `restart_worker`   | `restart:worker`   |

The provisioning binary validates scope format and prints a correction hint if
colon notation is detected. There is otherwise no fixed catalogue of scope
names to choose from — see "Writing a policy for a new scope" below for how a
scope name actually takes effect.

---

## Choosing scope granularity

Getting the *name* right (above) is a formatting problem. Getting the
*number* of scopes right is a design problem, and it's easy to get wrong in
the direction that quietly gives away more access than intended.

**One scope per real capability, not one scope per backend.** A backend
server — especially a real MCP server, which usually exposes several
distinct functions (read, write, list, delete, and so on) — is not itself
a scope. If you register a single scope that stands in for "everything this
backend can do," granting that one scope grants all of it at once: there is
no way to authorize an agent to read without also authorizing it to write
or delete, because the gateway and OPA only ever see the one name you
chose. Give each distinct capability its own scope name instead, with its
own entry in `tools:`, even when several are served by the same backend
process. The cost is a few more lines in the manifest; the benefit is that
a scope actually means what a human reviewing an agent's permissions would
assume it means.

**A rule of thumb:** if you would ever plausibly want to grant one part of
a backend's functionality without the rest — or deny one part while
allowing the rest — that's two scopes, not one, even if today's agent
happens to need both.

**This is independent of how many backend processes exist.** Multiple
scopes can point at the same backend (see `docs/DEPLOYMENT.md`'s per-tool
routing); one backend process is never itself a reason to collapse its
capabilities into a single scope name.

---

## Provider field

The `provider` field is **documentation only**. The identity layer (X.509 cert,
Keycloak client, OPA policy) is identical for every provider. The cert and OAuth2
client can be used with any AI harness that supports mTLS and client_credentials
flows.

| Provider | Notes |
|----------|-------|
| `claude` | Claude Code / Anthropic API harness |
| `gemini` | Google Gemini harness |
| `openai` | OpenAI GPT / Assistants API harness |
| `codex`  | OpenAI Codex harness |
| `custom` | Any other harness or multi-provider setup |

---

## Running the provisioner

```bash
# Provision all manifests in agents/
make provision

# Force-reprovision an agent that already exists
make provision-reprovision

# ...or drive the provisioner directly. There is no root go.mod (this is a
# multi-module tree), so `go run` must be invoked from inside the module:
cd cmd/provision-agents && go run . --agents-dir agents/ \
  --root "$(git rev-parse --show-toplevel)" --reprovision
```

Prerequisites: `make up` must be running (identity service on
`https://127.0.0.1:8082` — HTTPS with a required client certificate — and
Keycloak on `http://localhost:8080`). The provisioner reads
`KEYCLOAK_ADMIN_PASSWORD` from `oauth/.env`.

---

## Output files

After a successful run, `agents/provisioned/<name>/` contains:

| File        | Perms | Contents |
|-------------|-------|----------|
| `agent.crt` | 0644  | PEM-encoded X.509 certificate (public) |
| `agent.key` | 0600  | PEM-encoded EC private key — **store securely, never commit** |
| `agent.env` | 0600  | Shell-sourceable credentials (client ID, client secret, paths) |
| `agent.json`| 0644  | Non-secret metadata: agent_id, DID, scope, owner, provisioned_at |

The **private key** is returned exactly once by the identity service and immediately
written to `agent.key`. It is never logged. If lost, use
`make provision-reprovision` to issue a new identity.

`agents/provisioned/` is gitignored. Never commit it.

---

## Using provisioned credentials

### Shell

```bash
source agents/provisioned/my-agent/agent.env

# Get a DPoP-bound access token
TOKEN=$(curl -s -X POST "$KEYCLOAK_TOKEN_URL" \
  --cert "$AGENT_CERT_PATH" --key "$AGENT_KEY_PATH" \
  -d "grant_type=client_credentials" \
  -d "client_id=$AGENT_CLIENT_ID" \
  -d "client_secret=$AGENT_CLIENT_SECRET" \
  -d "scope=$AGENT_SCOPE" | jq -r .access_token)

# Call the gateway (gateway enforces mTLS + DPoP + JWT + Fabric + OPA)
curl -X POST https://localhost:9090/example_tool \
  --cacert gateway/tls/server.crt \
  --cert "$AGENT_CERT_PATH" --key "$AGENT_KEY_PATH" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query": "hello"}'
```

> **Note:** Full DPoP binding (RFC 9449) requires generating a DPoP proof JWS and
> adding a `DPoP:` header on both the token request and the gateway call. The shell
> snippet above uses a plain Bearer token for illustration. See the Go and Python
> snippets below for DPoP-capable examples.

### Go harness

```go
package main

import (
    "bufio"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "net/http"
    "net/url"
    "os"
    "strings"
)

func loadEnv(path string) map[string]string {
    f, _ := os.Open(path)
    defer f.Close()
    m := map[string]string{}
    sc := bufio.NewScanner(f)
    for sc.Scan() {
        line := sc.Text()
        if idx := strings.IndexByte(line, '='); idx > 0 {
            m[line[:idx]] = line[idx+1:]
        }
    }
    return m
}

func main() {
    env := loadEnv("agents/provisioned/my-agent/agent.env")

    // mTLS client certificate
    cert, _ := tls.LoadX509KeyPair(env["AGENT_CERT_PATH"], env["AGENT_KEY_PATH"])
    tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}
    client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}

    // DPoP key pair (one per agent session)
    dpopKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
    _ = dpopKey // pass to your DPoP proof generator

    // Token request with DPoP proof
    tokenResp, _ := client.PostForm(env["KEYCLOAK_TOKEN_URL"], url.Values{
        "grant_type":    {"client_credentials"},
        "client_id":     {env["AGENT_CLIENT_ID"]},
        "client_secret": {env["AGENT_CLIENT_SECRET"]},
        "scope":         {env["AGENT_SCOPE"]},
    })
    // Parse tokenResp to get access_token, then call the gateway. Note the
    // scheme is Bearer, not DPoP: the gateway's extractBearer matches the
    // literal "Bearer " prefix, even though the token itself is DPoP-bound.
    //   req.Header.Set("Authorization", "Bearer "+accessToken)
    //   req.Header.Set("DPoP", buildDPoPProof(dpopKey, "POST", gatewayURL))
    _ = tokenResp
}
```

### Python harness

```python
import os, requests

def load_env(path):
    env = {}
    for line in open(path):
        line = line.strip()
        if "=" in line and not line.startswith("#"):
            k, v = line.split("=", 1)
            env[k] = v
    return env

env = load_env("agents/provisioned/my-agent/agent.env")

# mTLS session — present agent cert on every connection
session = requests.Session()
session.cert = (env["AGENT_CERT_PATH"], env["AGENT_KEY_PATH"])

# Get token (add DPoP proof header per RFC 9449 for full binding)
token_resp = session.post(env["KEYCLOAK_TOKEN_URL"], data={
    "grant_type":    "client_credentials",
    "client_id":     env["AGENT_CLIENT_ID"],
    "client_secret": env["AGENT_CLIENT_SECRET"],
    "scope":         env["AGENT_SCOPE"],
})
access_token = token_resp.json()["access_token"]

# Call the gateway
resp = session.post(
    "https://localhost:9090/example_tool",
    headers={"Authorization": f"Bearer {access_token}"},   # Bearer, not DPoP
    verify="gateway/tls/server.crt",
    json={"query": "hello"},
)
print(resp.status_code, resp.json())
```

---

## Adding another agent

1. Copy the template manifest:
   ```bash
   cp agents/_template.yaml agents/my-new-agent.yaml
   ```

2. Edit `name`, `scope`, `owner` in `agents/my-new-agent.yaml`.

3. Run the provisioner:
   ```bash
   make provision
   ```

The provisioner will:
- Enroll the agent with the Fabric CA (X.509 cert)
- Register the DID and cert hash on the Fabric ledger
- Record the delegation chain entry with TTL
- Create a DPoP-enabled Keycloak OAuth2 client
- Add the gateway-audience mapper
- Assign requested scopes as optional client scopes
- Write `agents/provisioned/my-new-agent/` with all credentials

No manual Keycloak UI steps needed — scopes are auto-created (see "Keycloak
scopes and staying in sync" below). There is no fixed number of agents you can
provision; `make provision` picks up every `agents/*.yaml` file.

---

## Routing a tool to its backend

A manifest's `scope`/`tools` entries only say a name is *authorized* — they
say nothing about where a request for that name actually goes. That's a
separate, deliberately separate concern: `cmd/provision-agents/
tool-endpoints.yaml`.

**Two ways a tool name resolves to a backend, chosen by one setting.** If
`TOOL_ROUTES_PATH` is unset in `.env` (the default), every action goes to a
single `DOWNSTREAM_URL` — correct when one agent's tools all live behind
one backend process, and the simplest starting point. If
`TOOL_ROUTES_PATH=/app/tool-routes.yaml` is set, the gateway instead reads
`tool-endpoints.yaml` and routes each action to its own registered
backend — correct once different tool names need to reach different
servers. Turning this on is **fail-closed and global**: every action any
agent might request needs an entry once it's on, not just the ones being
added right now — an action with no entry gets a 502, not a silent
fall-through to `DOWNSTREAM_URL`.

`.env` never holds the routes themselves — it's a one-line switch.
`tool-endpoints.yaml` is the actual routing table, and unlike `.env` it's
tracked in git, since it's meant to be reviewed the same as any other
config.

**Adding one route:**
```bash
aif tool add <tool_name> --url <backend-base-url>
```
The URL is a base address only, no path — the original `/<tool_name>` path
is preserved when the gateway proxies the request.

**Adding several at once.** `aif tool <routes-file.yaml>...` reads one or
more files shaped exactly like `tool-endpoints.yaml` itself — a `tools:`
map — and merges every entry in:
```yaml
tools:
  <tool_name>:
    url: <backend-base-url>
```
This scales better than repeated `aif tool add` calls once there's more
than a couple of routes to register.

**Fronting a real MCP server instead of a plain HTTP backend.** Use
`mcp_command` instead of `url` (or `aif tool add <tool_name> --mcp-command
"..."` for one at a time) — a real MCP server speaks stdio JSON-RPC, not
this gateway's header contract, so `aif_client.mcp_adapter` is started in
the background to bridge it, and the route records the adapter's own
address, not the MCP server's:
```yaml
tools:
  <tool_name>:
    mcp_command: "<the command that starts your MCP server>"
```
`mcp_command` is never itself written back to `tool-endpoints.yaml` — only
the resolved adapter address is, the same as a plain `url` entry ends up
looking.

**Same restart requirement as a policy edit, below.** Both
`TOOL_ROUTES_PATH` being newly set and `tool-endpoints.yaml`'s content
changing are only read by the gateway at process start —
`docker compose restart gateway` applies here too, unless this is all
configured before the stack's very first `aif up`.

---

## Writing a policy for a new scope

There is no fixed catalogue of scope names — `policy/gateway.rego` (214
lines, 76 of them non-comment) predefines no allowlist. This section is the
orientation the rest of this doc assumes: enough to write a policy for a new scope, not a full Rego
tutorial.

**Where it lives.** `policy/gateway.rego`. The gateway loads it once at
startup from `OPA_BUNDLE_PATH` (default `../policy`) and compiles it into a
prepared query it reuses for every request — see "The restart requirement"
below before you start editing.

**What `allow` requires.** `default allow := false`. A request is allowed
only when **all six** of these hold at once:

- `scope_match` — the requested action is an exact token in `input.scope`
  (the space-separated scope string from the agent's Keycloak token, sourced
  from your manifest's `scope:` list).
- `ledger_scope_match` — the requested action is also present in
  `input.ledger_scope`, the effective scope the Fabric chaincode derived by
  intersecting every edge in the delegation chain up to the human root. This
  is not read from the token; an absent or empty `ledger_scope` denies, with
  no exception.
- `params_ok` — see `_param_limits` below.
- `depth_ok` — `input.delegation_depth` is between 1 and
  `max_delegation_depth`.
- `chain_valid` — the delegation chain hasn't passed `chain_expires_at`, if
  set.
- `delegation_ok` — if the caller claims a delegation via `X-Delegated-By`,
  the claimed delegator's `_delegate_allowlist` entry must name this agent.
  A request that sends no such header passes unconditionally.

**Do you need to edit the policy at all for a new scope?** Usually not.
`scope_match` and `ledger_scope_match` don't enumerate scope names — they
just check whether the requested action appears in whatever `input.scope`
and `input.ledger_scope` turn out to contain. `make provision` threads your
manifest's `scope:` list into both the Keycloak token and the ledger
delegation record automatically. So adding a new scope is normally just:
add the name to your manifest's `scope:` (and `tools:`) list, then
`make provision` (or `make provision-reprovision` if the agent already
exists). You only need to touch `policy/gateway.rego` itself to add a **parameter-level**
constraint on that action.

**`_param_limits` — constraining what a call actually does.** Scope answers
"may this agent call `example_tool`?" It says nothing about the request
body. `_param_limits` maps an action name to per-parameter bounds — a
`min`, a `max`, or both:

```rego
_param_limits := {
    "<your_action_name>": {"<your_param_name>": {"min": 0, "max": 100000}},
}
```

Ships with two worked entries — `k8s.get_pod_logs.tailLines` (1–2000) and
`scale_service.replicas` (1–8) — kept as examples of the shape; an action
absent from the map has no parameter constraint, so neither affects your own
actions. `policy/gateway.rego` is otherwise a framework file, not a
deployment's config, the same way `agents/` ships with no manifests and
`tool-endpoints.yaml` ships with no routes. Add entries for your own
actions, in your own deployment; either `min` or `max` alone is enough when
only one side needs constraining. An action absent from the map has no
parameter constraint. A parameter that's absent, non-numeric, or outside
whichever bound is set fails closed (denied), by design — see the comments
directly above `_param_within` in `gateway.rego` for the reasoning per
case.

**Beyond a min/max range — a dedicated policy file.** `_param_limits` only
expresses "this parameter must stay within this numeric range." If a
constraint needs anything else — a non-numeric check, a comparison between
two parameters, a condition spanning more than one field — it doesn't fit
that map, and has to be written as its own Rego rule instead.

The pattern: a new file in `policy/` (any filename, same `package gateway`
as `gateway.rego`), defining one rule that evaluates to `true` or `false`
for your action, plus **one line** added to `gateway.rego`'s existing
`allow if { ... }` block, referencing that rule by name. This one line is
unavoidable — OPA only lets a second file in the same package add
*alternative* ways to satisfy an existing rule (an OR across `if` bodies);
it cannot restrict a rule that doesn't already reference it. There is no
way to add a policy constraint without this one touch to the framework's
own file, today.

**The rule must default to `false`, never `true` — this is easy to get
backwards.** It's tempting to reason "no opinion means allow, same as an
action with no entry in `_param_limits`," and write
`default <rule_name> := true`. That reasoning is wrong, and the failure is
silent: OPA's `default` fires whenever none of the rule's `if` bodies match
*any* case — including the case that was supposed to be denied. A
restrictive rule with a `true` default adds no restriction at all; every
input that doesn't happen to match one of your `if` branches falls through
to `true` and is allowed, including the exact input the rule exists to
block. Default to `false`, and write `if` bodies only for the cases that
should be *allowed* — the same shape `_param_limits` and every other rule
in `gateway.rego` already uses.

Verify a new rule like this against the real `opa` binary before it ships,
not by reading it — this exact mistake was caught live that way, not by
inspection.

**The restart requirement.** The gateway compiles `policy/gateway.rego` once
at process start and reuses that compiled query for every request after —
there is no file watch and no reload endpoint. An edit to the policy has no
effect until the gateway restarts:

```bash
docker compose restart gateway
```

## Restricting which agents a supervisor may delegate to

A supervisor-style agent (one that orchestrates other, independently
provisioned agents rather than calling tools itself) can claim, per request,
that it's acting on behalf of a delegation from another named agent — an
`X-Delegated-By: <parent-agent-name>` header, set by the caller on the child
agent's own call. Neither SDK adds it automatically, so pass it explicitly:
`agent.call(tool, body, headers={"X-Delegated-By": "<parent>"})`. This claim
carries no authority by itself: the caller
still has to pass every other check (its own scope, its own cert, its own
depth) — the claim only adds one more gate on top, checked against the
*named parent's* own allow-list.

**`_delegate_allowlist`** in `policy/gateway.rego` maps a delegating agent's
name to the names of agents it may delegate to:

```rego
_delegate_allowlist := {
    "<supervisor_agent_name>": ["<specialist_agent_name>", "..."],
}
```

Ships empty — a request that never sends `X-Delegated-By` is completely unaffected regardless of what's in this map;
it only ever adds a restriction, and only for callers that opt into
claiming a delegation at all. A claimed parent absent from the map, or a
caller not on that parent's list, fails closed (denied) — same shape as an
unbounded `_param_limits` lookup.

**This is independent of `max_delegation_depth`.** That field still governs
how deep a chain may go, set once at provisioning time on each agent's own
manifest. `_delegate_allowlist` governs a different question — not "how
many hops," but "hops to *whom*" — and doesn't change any agent's own
depth or scope. A specialist named on a supervisor's allow-list still only
has whatever scope its *own* manifest grants it; being delegate-able adds
no capability by itself.

**Same restart requirement as above** — this is still `gateway.rego`.

## Keycloak scopes and staying in sync

You do not pre-register scopes in Keycloak. When `make provision` runs, the
provisioner looks up each manifest scope by name in Keycloak and creates the
client scope if it doesn't already exist, then attaches it to the agent's
client as an optional scope — this happens automatically on every
`make provision` run.

The same scope string has to agree, lexically, across four places for a
request to be authorized: (1) the manifest's `scope:` list, (2) the
Keycloak client scope, (3) the token's `scope` claim and the ledger
delegation scope, and (4) what `policy/gateway.rego` checks the request
against. `make provision` threads one string through (1)-(3) in a single
run, so they agree by construction as long as that's the only path you use.
They can drift apart if you edit Keycloak or the ledger by hand outside of
`make provision` — e.g. renaming a scope in the manifest after the Keycloak
client scope and ledger delegation already exist under the old name.

---

## Idempotency and reprovisioning

Running `make provision` twice on the same manifest is safe:
- If `agents/provisioned/<name>/agent.json` exists and the agent is `active`, the
  run is skipped.
- Use `make provision-reprovision` to revoke the old agent and issue new credentials.

```bash
make provision-reprovision
```

Reprovisioning issues a new UUID, new X.509 cert, and new Keycloak client secret.
The old `agent.env` becomes invalid immediately on revocation.

---

## Gitignore

`agents/provisioned/` is gitignored. This directory contains private keys and client
secrets that **must never be committed**.

`agents/*.yaml` (personal manifests) are also gitignored to prevent accidental
commit of owner email addresses or internal scope names.

`agents/_template.yaml` is tracked and exempted from that ignore rule — it's
the one reference manifest kept in the repo. Copy it to get started (see
"Adding another agent" above).

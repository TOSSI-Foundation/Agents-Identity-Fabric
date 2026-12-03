<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Authoring rules: `agents/<name>.yaml` and `gateway.rego`

The two files you write by hand, and every rule the system actually enforces
on them. Every limit here was read out of the enforcing code, not the
comments around it.

This is the **constraints** reference. For the field-by-field walkthrough and
worked examples, see [`AGENT_MANIFEST.md`](AGENT_MANIFEST.md),
[`agents/README.md`](../agents/README.md) and [`policy/README.md`](../policy/README.md).
Start there if you're writing your first one; come back here when something is rejected
and you want to know why.

---

## Part 1: `agents/<name>.yaml`

### The minimum valid manifest

Three fields. Everything else has a default:

```yaml
name: my-agent
scope:
  - example_tool
owner: you@example.com
```

Copy `agents/_template.yaml` for the annotated version.

### Every field, with its real limit

| Field | Required | If omitted | Hard limit | Enforced by |
|---|---|---|---|---|
| `name` | **yes** | rejected | at most 256 chars; characters not checked | provisioner (required), `identity-service/service.go` (length) |
| `scope` | **yes**, at least 1 entry | rejected | whole list, space-joined, **at most 4096 chars**; no `:` in any entry | provisioner (`:`), `identity-service/service.go` (length) |
| `owner` | **yes** | rejected | at most 256 chars | provisioner (required), `identity-service/service.go` (length) |
| `tools` | no | no endpoint summary | none; informational. Checked against routes by `aif validate`, never against `scope` | not enforced |
| `max_delegation_depth` | no | **1** | at least 1; the gateway separately refuses any chain deeper than **3** | chaincode (ceiling at mint time), `MaxDelegationDepth` in `gateway/config.go` |
| `delegation_expires_hours` | no | **24** | none enforced | provisioner |
| `display_name` | no | falls back to `name` | none | none |
| `provider` | no | empty | none; stored in `agent.json` | never enforced |
| `model`, `tags` | no | empty | none; parsed but not stored | never enforced |

### The four that actually bite

**1. `scope` is capped at 4096 characters *in total*.** Not per entry: the
entire list joined with spaces. A supervisor agent with about 150 scopes fits
comfortably; a generated manifest with hundreds will not. Over the cap,
`identity-service` rejects the whole agent at provisioning time with
`scope must be ≤4096 chars`. The ledger has no such limit. This is an
input-sanity bound, so if you genuinely need more, that's the one number to
change (`identity-service/service.go`).

**2. `delegation_expires_hours` defaults to 24.** The template file
*sets* `720` explicitly. **Omit the field entirely and you get
24 hours.** After that the agent's delegation edge expires, the ledger
check (check 4) fails, and every request gets 401. The agent looks provisioned
and is non-functional, and a plain `make provision` still skips it because it is
registered as active. Set the field explicitly, and renew with `make provision-reprovision`
or `aif agent <file> --reprovision`.

**3. Scope entries use `_`, never `:`.** `read_docs`, not `read:docs`. The
provisioner rejects colons outright with a message telling you the
underscore form. A colon could never match anyway: each scope entry is compared with the
action name the gateway derives from the request path, and that path may contain only
letters, digits, `_` and `.`. `POST /x` needs `x`, `GET /x` needs `read_x`, and
`DELETE /x` needs `delete_x`.

**4. `max_delegation_depth: 1` means "cannot delegate."** It is not a
count of delegations allowed. Depth 1 means this agent is one hop from
its human owner. The value becomes the ceiling of the agent's root delegation edge, and the
chaincode refuses to create a delegation below it that would exceed that ceiling. Only raise
it for an agent that genuinely orchestrates others. The gateway also refuses any chain whose
stored depth is above its compiled-in ceiling of **3**, whatever the manifest asks for.

### What the ledger enforces that the manifest cannot override

Once an agent delegates, the chaincode owns the rules:

- **Scope may only attenuate.** A child's scope must be a subset of its
  parent's. Asking for a scope the parent doesn't hold fails with
  `delegation may only attenuate`: you cannot gain authority by delegating.
- **`maxDepth` is inherited from the parent and never raised.** A sub-delegated agent's own
  `max_delegation_depth` is ignored; it gets its parent's ceiling.
- **Any broken ancestor invalidates the whole chain.** Missing, revoked, or
  expired at *any* hop means the entire chain is invalid, fail-closed.

The delegation invariants and their limits are in
[`chaincode/README.md`](../chaincode/README.md#delegation-invariants).

---

## Part 2: `policy/gateway.rego`

### What must be there

The gateway loads every `.rego` file in `OPA_BUNDLE_PATH` (the `policy/` directory,
mounted at `/app/policy`) as a module. There is no OPA bundle format, so any other `.rego`
file you put in `policy/` is loaded too. It asks one question:
`data.gateway.allow`. The skeleton is fixed; these lines are load-bearing, not style:

```rego
package gateway          # the gateway queries data.gateway.allow; don't rename
import rego.v1

default allow := false   # FAIL-CLOSED. Never remove or flip this.

allow if {
    scope_match          # requested action is in the token's scope
    ledger_scope_match   # ...and in the scope the ledger currently grants
    params_ok            # request body is within configured bounds
    depth_ok             # delegation depth is 1..max (max = the gateway's 3)
    chain_valid          # delegation chain hasn't expired
    delegation_ok        # claimed delegator is allowed to delegate here
}
```

**All six must pass.** They are `AND`ed; there is no partial allow. If you
add a rule of your own, add it to this list; a rule defined but not listed in
`allow` does nothing. Write new rules in `gateway.rego` itself: the gateway unit tests load
only that file, so an `allow` body that names a rule from a second file fails to compile
there.

### What you're actually meant to edit

Two maps you populate per deployment. `_delegate_allowlist` ships **empty**;
`_param_limits` ships with two example entries
(`k8s.get_pod_logs` with `tailLines` 1 to 2000, and `scale_service` with `replicas` 1 to 8).
Keep both maps in `gateway.rego`: a second definition of `_param_limits` with a different value
in another `.rego` file makes every request fail closed (for `_delegate_allowlist`, every request
that sends `X-Delegated-By`). Nothing else in the file is deployment config.

**`_param_limits`**: bound what a call *does*, not just which verb it is.
Scope answers "may this agent approve payments?" It cannot answer "may this
agent approve a payment for one billion?"

```rego
_param_limits := {
    "approve_payment": {"amount": {"max": 5000}},
    "write_a1_policy": {"window_minutes": {"min": 1, "max": 60}},
}
```

Each bound takes `min`, `max`, or both; the omitted side is unconstrained, so a max-only
bound such as `amount` above accepts negative numbers. An action absent from the map has no
parameter constraint at all. For a listed action, every bounded parameter must be present
and a JSON number; a missing one denies, even if the tool has a default for it. Keys are
derived action names (`GET /x` is `read_x`).

**`_delegate_allowlist`**: which agents a supervisor may delegate to:

```rego
_delegate_allowlist := {
    "orchestrator-agent": ["worker-a", "worker-b"],
}
```

A request with no `X-Delegated-By` header is unaffected. A request with the header is
denied unless the named delegator lists the caller, so with the shipped empty map any
request carrying `X-Delegated-By` is refused. This only ever adds a restriction, never
removes one.

### Rules you must not weaken

Each of these is a property the system claims. Editing them doesn't
"configure" AIF, it silently removes a guarantee:

| Don't | Why |
|---|---|
| Remove `default allow := false` | Every unmatched request becomes an allow. This is the fail-closed anchor. |
| Add a fallback branch to `ledger_scope_match` | An absent or empty `ledger_scope` **must** deny. A "field missing, skip" branch makes the ledger's authority optional, which is the entire revocation property. |
| Give a new rule a `true` default, or let an absent bound or delegator fall through to allow | A listed action with a missing bounded parameter, and a claimed delegator absent from `_delegate_allowlist`, both deny. An action absent from `_param_limits` is the one intended pass: it has no constraint. |
| Drop a rule from the `allow` body | The rule keeps existing and stops being consulted. Nothing fails loudly. |

`chain_valid` is the one deliberate exception: if `chain_expires_at` is
absent the check is skipped, because per-hop expiry is separately enforced by
the chaincode. That's a documented design decision, not an oversight.

### Applying a change

The policy file is bind-mounted and compiled once at startup, so a restart picks it up:

```bash
docker compose restart gateway
```

Contrast with `.env` changes, which need `docker compose up -d gateway`:
environment values are fixed at container creation, while mounted files are read again
when the process starts. See [`DEPLOYMENT.md`](DEPLOYMENT.md#the-root-env-file).

---

## Runtime limits, once you're live

Limits that apply to requests rather than to files:

| Limit | Value | What happens over it |
|---|---|---|
| Request body | 1 MiB | **Rejected** with 400, never truncated: a partially read body can't be authorized. |
| Delegation depth | 3 (`MaxDelegationDepth`, compiled in) | Refused at the gateway (401 from the ledger check). |
| DPoP proof age | 60 s (`DPOP_MAX_AGE`) | Proof rejected (401). The window applies in both directions, so an `iat` up to 60 s in the future also passes. The shipped `docker-compose.yml` does not set it; add it under the gateway's `environment:` and run `docker compose up -d gateway`. |
| Ledger cache TTL | 25 s (`HLF_CACHE_TTL`) | Not a rejection. A revocation takes effect after it is committed to the ledger plus up to this long. |

Every status code the gateway returns is listed in
[`gateway/README.md`](../gateway/README.md#outcomes).

---

## Before you provision

```bash
aif validate     # same as: make validate-agents
```

It needs `python3` with PyYAML and no running stack. It reads the `tools:` lists of
`agents/*.yaml` and reports:

- **FAIL:** a tool in a manifest with no route in `cmd/provision-agents/tool-endpoints.yaml`.
  This check is skipped while that file has no routes (single-backend mode).
- **WARN:** a route whose backend host and port do not accept a TCP connection from the host.
- **WARN:** a `_param_limits` action in `policy/*.rego` that no manifest lists in `tools:`.

It does not compare `tools` with `scope`, and it does not check that a scope is reachable.
Details: [`scripts/README.md`](../scripts/README.md#validate-agentspy).

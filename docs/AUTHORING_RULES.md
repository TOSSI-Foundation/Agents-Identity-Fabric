# Authoring rules — `agent.yaml` and `gateway.rego`

The two files you write by hand, and every rule the system actually enforces
on them. Every limit here was read out of the enforcing code, not the
comments around it — where a template or a comment disagrees with the code,
this file follows the code and says so.

This is the **constraints** reference. For the field-by-field walkthrough and
worked examples, see [`AGENT_MANIFEST.md`](AGENT_MANIFEST.md) and
[`DEPLOYMENT.md`](DEPLOYMENT.md) §3–§4. Start there if you're writing your
first one; come back here when something is rejected and you want to know why.

---

## Part 1 — `agents/<name>.yaml`

### The minimum valid manifest

Three fields. Everything else has a default:

```yaml
name: my-agent
scope:
  - read_docs
owner: you@example.com
```

Copy `agents/_template.yaml` for the annotated version.

### Every field, with its real limit

| Field | Required | If omitted | Hard limit | Enforced by |
|---|---|---|---|---|
| `name` | **yes** | rejected | ≤256 chars | `identity-service/service.go` |
| `scope` | **yes**, ≥1 entry | rejected | whole list, space-joined, **≤4096 chars**; no `:` in any entry | `identity-service`, provisioner |
| `owner` | **yes** | rejected | ≤256 chars | `identity-service/service.go` |
| `tools` | no | no endpoint summary | each entry should match a `scope` entry | `aif validate` |
| `max_delegation_depth` | no | **1** | ceiling of **3** at the gateway | `gateway/config.go`, chaincode |
| `delegation_expires_hours` | no | **24** ⚠️ | none enforced | provisioner |
| `display_name` | no | falls back to `name` | — | — |
| `provider`, `model`, `tags` | no | informational only | — | never enforced |

### The four that actually bite

**1. `scope` is capped at 4096 characters *in total*.** Not per entry — the
entire list joined with spaces. A supervisor agent with ~150 scopes fits
comfortably; a generated manifest with hundreds will not. Over the cap,
`identity-service` rejects the whole agent at provisioning time with
`scope must be ≤4096 chars`. The ledger has no such limit — this is an
input-sanity bound, so if you genuinely need more, that's the one number to
change (`identity-service/service.go`).

**2. `delegation_expires_hours` defaults to 24, not 720.** The template file
*sets* `720` explicitly, and its comment says "Default: 720" — that describes
the template's value, not the code's. **Omit the field entirely and you get
24 hours.** After that the agent's delegation edge expires, the Fabric ledger
check (Check 4) fails, and every request 401s. The agent looks provisioned
and is non-functional. Set it explicitly, always.

**3. Scope entries use `_`, never `:`.** `read_docs`, not `read:docs`. The
provisioner rejects colons outright with a message telling you the
underscore form. This exists because scope tokens are split on spaces and
matched exactly in Rego — colons were a legacy convention that no longer
parses.

**4. `max_delegation_depth: 1` means "cannot delegate."** It is not a
count of delegations allowed. Depth 1 = this agent is a leaf, one hop from
its human owner. Only raise it for an agent that genuinely orchestrates
others, and it can never exceed **3** — the gateway rejects any chain deeper
than that regardless of what the manifest asks for.

### What the ledger enforces that the manifest cannot override

Once an agent delegates, the chaincode owns the rules:

- **Scope may only attenuate.** A child's scope must be a subset of its
  parent's. Asking for a scope the parent doesn't hold fails with
  `delegation may only attenuate` — you cannot gain authority by delegating.
- **`maxDepth` is inherited from the parent and never raised.** A child
  cannot grant itself a deeper ceiling than its parent had.
- **Any broken ancestor invalidates the whole chain.** Missing, revoked, or
  expired at *any* hop = the entire chain is invalid, fail-closed.

---

## Part 2 — `policy/gateway.rego`

### What must be there

The gateway loads this file as an OPA bundle and asks it one question:
`allow`. The skeleton is fixed — these lines are load-bearing, not style:

```rego
package gateway          # the gateway queries data.gateway.allow -- don't rename
import rego.v1

default allow := false   # FAIL-CLOSED. Never remove or flip this.

allow if {
    scope_match          # requested action is in the token's scope
    ledger_scope_match   # ...and in the scope the ledger currently grants
    params_ok            # request body is within configured bounds
    depth_ok             # delegation depth is 1..max
    chain_valid          # delegation chain hasn't expired
    delegation_ok        # claimed delegator is allowed to delegate here
}
```

**All six must pass.** They are `AND`ed — there is no partial allow. If you
add a rule of your own, add it to this list; a rule defined but not listed in
`allow` does nothing.

### What you're actually meant to edit

Two maps you populate per deployment. `_delegate_allowlist` is **empty by
default**; `_param_limits` ships with two worked entries
(`k8s.get_pod_logs.tailLines` 1–2000 and `scale_service.replicas` 1–8) as
examples of the shape. An action absent from `_param_limits` has no
constraint, so the system works without touching either map. Nothing else in
the file is deployment config.

**`_param_limits`** — bound what a call *does*, not just which verb it is.
Scope answers "may this agent approve payments?" It cannot answer "may this
agent approve a payment for one billion?"

```rego
_param_limits := {
    "approve_payment": {"amount": {"max": 5000}},
    "write_a1_policy": {"window_minutes": {"min": 1, "max": 60}},
}
```

Each bound takes `min`, `max`, or both; the omitted side is unconstrained.
An action absent from the map has no parameter constraint at all.

**`_delegate_allowlist`** — which agents a supervisor may delegate to:

```rego
_delegate_allowlist := {
    "orchestrator-agent": ["worker-a", "worker-b"],
}
```

A request with no `X-Delegated-By` header is unaffected. This only ever adds
a restriction, never removes one.

### Rules you must not weaken

Each of these is a property the system claims. Editing them doesn't
"configure" AIF, it silently removes a guarantee:

| Don't | Why |
|---|---|
| Remove `default allow := false` | Every unmatched request becomes an allow. This is the fail-closed anchor. |
| Add a fallback branch to `ledger_scope_match` | An absent/empty `ledger_scope` **must** deny. A "field missing, skip" branch makes the ledger's authority optional — which is the entire revocation property. |
| Give `_param_limits` / `_delegate_allowlist` a permissive default | Both are fail-closed by lookup: an absent entry in `_delegate_allowlist` is a *deny*, not a fall-through. |
| Drop a rule from the `allow` body | The rule keeps existing and stops being consulted. Nothing fails loudly. |

`chain_valid` is the one deliberate exception: if `chain_expires_at` is
absent the check is skipped, because per-hop expiry is separately enforced by
the chaincode. That's a documented design decision, not an oversight.

### Applying a change

The policy file is bind-mounted, so a plain restart picks it up:

```bash
docker compose restart gateway
```

Contrast with `.env` changes, which need `docker compose up -d gateway` —
env is baked in at container creation, files are re-read. See
[`DEPLOYMENT.md`](DEPLOYMENT.md#the-root-env-file).

---

## Runtime limits, once you're live

Limits that apply to requests rather than to files:

| Limit | Value | What happens over it |
|---|---|---|
| Request body | 1 MiB | **Rejected**, never truncated — a partially-read body can't be authorized. |
| Delegation depth | 3 | Chain rejected at the gateway. |
| DPoP proof age | 60s | Proof rejected as stale (`DPOP_MAX_AGE`). |
| Ledger cache TTL | 25s | Not a rejection — the ceiling on how long a revocation takes to take effect. |

---

## Before you provision

```bash
aif validate     # cross-checks manifests <-> tool routing <-> policy
```

It catches the mismatches that otherwise surface as a confusing 403 at
runtime: a tool in a manifest with no route, a scope no policy references,
a route pointing at a tool nobody holds. Run it after editing either file —
it needs no running stack.

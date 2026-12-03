<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / policy

# policy

This folder holds the Rego policy that the trust gateway evaluates as check 5. [`gateway.rego`](gateway.rego) decides whether an agent that has already passed checks 1 to 4 may perform the requested action with the given parameters. Edit it to bound request parameters, to allow delegation between named agents, or to add your own rules.

```mermaid
flowchart LR
    G["gateway: checks 1 to 4,<br/>binding, action, params"] --> I["input document"]
    I --> A["data.gateway.allow"]
    A --> S["scope_match"]
    A --> L["ledger_scope_match"]
    A --> P["params_ok"]
    A --> D["depth_ok"]
    A --> C["chain_valid"]
    A --> O["delegation_ok"]
    A -->|"true"| F["routing and proxy"]
    A -->|"anything else"| X["403 opa"]
```

## At a glance

| Item | Value |
|---|---|
| Language | Rego v1 (`package gateway`, `import rego.v1`), evaluated by OPA embedded in the gateway |
| File | [`gateway.rego`](gateway.rego) |
| Query | `data.gateway.allow`, `default allow := false` |
| Mounted in the gateway | `./policy` read-only at `/app/policy` (`OPA_BUNDLE_PATH`) |
| Loaded | once at gateway startup; no hot reload |
| Apply an edit | `docker compose restart gateway` |
| Test | `cd gateway && go test ./...` (runs this file through a symlink) |
| Deployment maps | `_param_limits`, `_delegate_allowlist` |

## How the gateway loads the policy

- `OPA_BUNDLE_PATH` points at this directory (`/app/policy` in the container). The gateway reads every file ending in `.rego` directly inside it and compiles them together. Subdirectories and other files, such as a `data.json`, are ignored. There is no OPA bundle format, no data document and no signature or integrity check.
- The query `data.gateway.allow` is prepared once at startup. A compile error stops the gateway from starting (`opa checker init failed`).
- There is no reload. After any edit, run `docker compose restart gateway`.
- An evaluation error, an undefined result, or any value other than `true` is a 403 with label `opa` and the log event `check5_opa_deny`.

> [!WARNING]
> Some mistakes compile and start cleanly, then refuse every request. Changing `package gateway` in `gateway.rego` makes `allow` undefined (`OPA returned empty result set`); an extra file in another package is ignored. A second file that gives `_param_limits` a different value raises `eval_conflict_error: complete rules must not produce multiple outputs` on every request, and a different `_delegate_allowlist` does the same for requests that send `X-Delegated-By`. Keep one definition of each map, in `gateway.rego`.

## The input document

The gateway builds this object for every request that reaches check 5.

| Field | Type | Source | Present |
|---|---|---|---|
| `agent_did` | string | DID from the client certificate (check 1) | always |
| `agent_name` | string | introspection `client_id`, which equals the agent manifest `name` | always, may be `""` |
| `scope` | string | token scope, space separated (check 3) | always |
| `ledger_scope` | array of strings | effective scope from the ledger or polled anchor (check 4) | always, `[]` when empty |
| `requested_action` | string | derived action name (see [Action names](#action-names)) | always |
| `params` | object | the JSON request body | always, `{}` when there is no body |
| `delegation_depth` | number | chain depth from check 4 | always |
| `max_delegation_depth` | number | the gateway's compiled ceiling `MaxDelegationDepth`, 3 | when above 0 (always, as shipped) |
| `chain_expires_at` | string | earliest chain expiry, RFC 3339 | when the chain has one |
| `human_sub` | string | raw `human_sub` token claim | always, may be `""` |
| `delegated_by` | string | first value of the `X-Delegated-By` request header | when the header is sent |

No rule reads `agent_did` or `human_sub`. The field list is built by hand in `gateway/opa.go`; a new field needs a gateway change before a rule can use it. See [`gateway/README.md`](../gateway/README.md#opa-input).

## The six rules

`allow` is true only when all six rules are true. Each rule is written so that missing data leaves it undefined, and undefined means deny.

| Rule | Allows when |
|---|---|
| `scope_match` | `requested_action` is an exact element of `scope` split on spaces. `action_a` does not match `action_ab`; an empty scope never matches. |
| `ledger_scope_match` | `ledger_scope` is not empty and contains `requested_action`. There is no "field missing" branch: the ledger grant is mandatory. |
| `params_ok` | the action has no entry in `_param_limits`, or every bounded parameter of the action is present, is a JSON number, and is within its bounds. |
| `depth_ok` | `delegation_depth` is at least 1 and at most `max_delegation_depth`; when `max_delegation_depth` is absent, at most `_default_max_depth` (3). |
| `chain_valid` | `chain_expires_at` parses as RFC 3339 and is in the future, or the field is absent. |
| `delegation_ok` | no `delegated_by` was sent, or `agent_name` is in `_delegate_allowlist[delegated_by]`. |

Effective authority is therefore the intersection of the token scope and the ledger scope. Revoking a delegation edge narrows `ledger_scope` on the next ledger lookup without reissuing any token.

Edge cases:

- `chain_valid` refuses a date without a time (`2099-01-01`) and any expiry after `2262-04-11T23:47:16Z`, because the nanosecond value overflows.
- An explicit empty string for `chain_expires_at` or `delegated_by`, or an explicit `max_delegation_depth` of 0, denies. The gateway omits these fields instead of sending empty values.

## Deployment maps

These two maps are the values meant to change per deployment. Everything else in the file is framework logic.

### `_param_limits`

Shipped value:

```rego
_param_limits := {
    "k8s.get_pod_logs": {"tailLines": {"min": 1, "max": 2000}},
    "scale_service": {"replicas": {"min": 1, "max": 8}},
}
```

Semantics:

- Keys are derived action names. Inner keys are top-level keys of the JSON request body; nested objects cannot be addressed.
- An action absent from the map has no parameter constraint.
- For a listed action, every listed parameter must be present. A missing bounded parameter denies, even if the tool itself has a default for it.
- Values must be JSON numbers. Strings such as `"5"`, booleans and `null` deny.
- Bounds are inclusive and compare numerically (`100.0` passes `max: 100`, `100.5` does not).
- A side that is omitted is unconstrained. A max-only bound such as `{"max": 100}` accepts negative numbers; add `"min"` if they must be refused.
- Parameters not listed for the action are ignored.
- The gateway decodes the body with Go's `encoding/json`: with duplicate keys the policy sees the last value, and integers above 2^53 are compared as rounded floats.

Shipped behavior: `scale_service` with `replicas` 8 is allowed, 0 or 9 is denied; `k8s.get_pod_logs` with `tailLines` 2000 is allowed, 2001 or a missing `tailLines` is denied.

### `_delegate_allowlist`

Shipped value:

```rego
_delegate_allowlist := {}
```

Semantics:

- A request without the `X-Delegated-By` header is not affected.
- A request with the header is allowed only if the calling agent's `agent_name` is listed under the delegator named in the header. An unknown delegator, an unlisted caller, or an empty `agent_name` denies.
- With the shipped empty map, any request that carries `X-Delegated-By` is refused with 403.
- Only the first header value counts. The gateway removes the header before proxying.
- The rule does not consult the ledger relationship between the two agents; it is a name-based allowlist.
- The SDKs do not send this header; the calling code must add it.

## Recipes

Every recipe ends with `docker compose restart gateway`, because the policy is read only at startup. Run the unit tests before restarting (see [Testing](#testing)).

### Add a bounded parameter

1. Work out the derived action name (see [Action names](#action-names)). For `POST /submit_order` it is `submit_order`.
2. Add an entry to the existing `_param_limits` map in `gateway.rego`. Do not define `_param_limits` in a second file.

   ```rego
   _param_limits := {
       "k8s.get_pod_logs": {"tailLines": {"min": 1, "max": 2000}},
       "scale_service": {"replicas": {"min": 1, "max": 8}},
       "submit_order": {"amount": {"min": 0, "max": 100}},
   }
   ```

3. Make the parameter mandatory in the tool server's own input schema (its `required[]` list) and in every caller, in the same change. Otherwise callers that rely on the tool's default are refused.
4. Run the gateway unit tests, then `docker compose restart gateway`.

### Allow a delegator

1. Replace the empty map in `gateway.rego`. The key is the value callers put in `X-Delegated-By`; the list holds the names of the calling agents (their manifest `name`, which is also their Keycloak `clientId`).

   ```rego
   _delegate_allowlist := {
       "supervisor-agent": ["specialist-a", "specialist-b"],
   }
   ```

2. Have the calling agent send `X-Delegated-By: supervisor-agent`.
3. Run `docker compose restart gateway`.

### Change the depth default

The ceiling the policy enforces comes from the gateway: `input.max_delegation_depth` is the compiled constant `MaxDelegationDepth` (3). To allow deeper chains, change that constant and rebuild the gateway, and mint the root delegation with a large enough `max_delegation_depth`; the full procedure is in [`gateway/README.md`](../gateway/README.md#delegation-depth-ceiling-for-example-depth-5). The policy needs no edit for that.

`_default_max_depth := 3` applies only when the input has no `max_delegation_depth`, which the shipped gateway always sends. If you change the gateway ceiling, set `_default_max_depth` to the same value for consistency, and mirror it in `gateway/testdata/policy_params/gateway.rego`. Keep both `depth_ok` bodies, and keep `input.delegation_depth >= 1` in each.

The manifest `max_delegation_depth` is not a policy value: it is the ceiling stored on the root delegation edge and enforced by the chaincode when delegations are minted.

### Add a new rule

Write the rule in `gateway.rego` and add its name as one more line in the `allow` body. Give it a `default <name> := false` and only allowing bodies. Example: allow `deploy` only to listed regions, leave other actions unaffected.

```rego
allow if {
    scope_match
    ledger_scope_match
    params_ok
    depth_ok
    chain_valid
    delegation_ok
    region_ok
}

_allowed_regions := {"eu-west-1", "eu-central-1"}

default region_ok := false

region_ok if {
    input.requested_action != "deploy"
}

region_ok if {
    input.requested_action == "deploy"
    input.params.region in _allowed_regions
}
```

A rule defined but not listed in `allow` is never consulted. The gateway would also load the rule from a separate `.rego` file in this folder, but the gateway unit tests load only `gateway.rego` (through the symlink), so an `allow` body that names a rule defined elsewhere fails to compile there (`rego_unsafe_var_error`). Keep new rules in `gateway.rego`.

## Action names

The gateway derives `requested_action` from the HTTP method and path. The path, with leading and trailing `/` removed, must be one segment of letters, digits, `_` and `.`; anything else is refused with 403 `action` before the policy runs.

| Request | `requested_action` |
|---|---|
| `GET /x` or `HEAD /x` | `read_x` |
| `POST /x`, `PUT /x`, `PATCH /x` | `x` |
| `DELETE /x` | `delete_x` |
| other methods, for example `OPTIONS /x` | `options_x` |

Scope grants, `_param_limits` keys and route keys all use these derived names: `GET /records` needs `read_records` in the token scope and in the ledger scope. `POST`, `PUT` and `PATCH` on the same path are one action.

## Testing

### Go unit tests

`gateway/testdata/policy/gateway.rego` is a symlink to this file, so the gateway tests run the production policy:

```bash
cd gateway && go test ./...
```

To run only the policy tests:

```bash
cd gateway && go test -count=1 -run 'TestOPA' ./...
```

The tests that load this file are `TestOPAStubPolicy_Allow`, `TestOPAStubPolicy_Deny`, `TestOPAPolicy_UnconstrainedActionNeedsNoParams`, `TestOPAPolicy_LedgerScopeNarrowsToken` and `TestOPAPolicy_EmptyLedgerScopeDenies`. `TestOPAStubPolicy_Allow` sends `approve_payment` with `amount` 500, and `TestOPAPolicy_UnconstrainedActionNeedsNoParams` sends `action_a` with no parameters, so a bound on those action names fails them. The parameter and delegation tests use a separate fixture, `gateway/testdata/policy_params/gateway.rego`, which copies the core rules with test-only map values; if you change the core rules, update that copy too.

### Evaluate one input with the OPA CLI

`scripts/install-prereqs.sh` installs the `opa` CLI at the version the gateway embeds. Save an input document, for example `input.json`:

```json
{
  "agent_did": "did:fabric:agent:1234",
  "agent_name": "ops-agent",
  "scope": "scale_service read_records",
  "ledger_scope": ["scale_service"],
  "requested_action": "scale_service",
  "params": {"replicas": 3},
  "delegation_depth": 1,
  "max_delegation_depth": 3,
  "chain_expires_at": "2099-01-01T00:00:00Z",
  "human_sub": ""
}
```

From the repository root:

```bash
opa eval --format pretty -d policy/ -i input.json 'data.gateway.allow'
```

This prints `true`. With `"replicas": 9` it prints `false`. To see which rule failed, query the whole package: `opa eval --format pretty -d policy/ -i input.json 'data.gateway'` lists every defined value, including `allow` and the two maps; a rule missing from the output is undefined, which is why `allow` is false.

## Helper scripts

| Script | What it does | Limits |
|---|---|---|
| `python3 scripts/policy_rules_to_rego.py <rules.yaml>` | Converts a file with `rules:` entries (`permission`, `agent`, `params` with `min`, `max`, `required`) into a `_param_limits` block and prints it; you paste it into `gateway.rego` yourself. Warnings go to stderr. | Does not edit the policy. Drops parameters marked `required: false` (and the whole action when none remain), because a bounded parameter must always be present. Ignores `type`. Bounds are per action, not per agent: it warns when two agents list the same action. Needs PyYAML. Self-check: `python3 scripts/test_policy_rules_to_rego.py`. |
| `python3 scripts/validate-agents.py` (also `make validate-agents`, `aif validate`) | Warns about `_param_limits` action keys in `policy/*.rego` that no manifest in `agents/` lists under `tools:`; also checks routes. | Warnings only, never a failure for policy keys. Compares against manifest `tools` names, not derived names such as `read_x`. Needs PyYAML. Self-check: `python3 scripts/test_validate_agents.py`. |

## Troubleshooting

<details><summary>Every request returns 403 after adding a file to <code>policy/</code></summary>

The new file gives `_param_limits` (or, for requests that send `X-Delegated-By`, `_delegate_allowlist`) a different value. The gateway starts, then those evaluations fail. The `check5_opa_deny` log line shows `eval_conflict_error`. Move the content into `gateway.rego` and run `docker compose restart gateway`.

</details>

<details><summary>A call to a bounded action returns 403 although the value is in range</summary>

Check that the parameter is a top-level JSON number (not a string such as `"5"`) and that every parameter listed for the action is present. Evaluate the same input with `opa eval ... 'data.gateway'` to see whether `params_ok` is missing from the output.

</details>

<details><summary>A GET call returns 403 although the scope contains the tool name</summary>

`GET /x` is the action `read_x`, and both the token scope and the ledger scope must contain `read_x`.

</details>

<details><summary>A policy edit has no effect</summary>

The gateway reads the policy only at startup. Run `docker compose restart gateway`. If the policy no longer compiles, the gateway exits with `opa checker init failed`; read `docker compose logs gateway`.

</details>

<details><summary>Requests with <code>X-Delegated-By</code> return 403</summary>

The shipped `_delegate_allowlist` is empty, so every such request is refused. Add the delegator and its allowed agents, or stop sending the header.

</details>

## Related

- [`gateway/README.md`](../gateway/README.md): pipeline, input document, depth ceiling
- [`docs/AUTHORING_RULES.md`](../docs/AUTHORING_RULES.md): manifest and policy authoring constraints
- [`docs/DEPLOYMENT.md`](../docs/DEPLOYMENT.md): writing policy constraints for a deployment
- [`agents/README.md`](../agents/README.md): manifest `scope`, `tools` and `max_delegation_depth`
- [`scripts/README.md`](../scripts/README.md): helper scripts
- [`chaincode/README.md`](../chaincode/README.md): where `ledger_scope` and the chain depth come from

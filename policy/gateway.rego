# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

package gateway

import rego.v1

# FAIL-CLOSED: default deny. Allow is only reached when all six rules pass.
default allow := false

# Depth ceiling used only when input has no max_delegation_depth (the gateway sends 3).
_default_max_depth := 3

# allow is true only when every rule is satisfied simultaneously.
allow if {
    scope_match
    ledger_scope_match
    params_ok
    depth_ok
    chain_valid
    delegation_ok
}

# ── Rule 1: scope_match ────────────────────────────────────────────────────────
# The requested action must appear as an exact token in the agent's space-separated
# scope string. Substring matches are rejected: "read:invoices" does not match
# "read:invoices approve:invoices" unless it is a distinct token in the split list.
scope_match if {
    # Split the scope string on space to get discrete grant tokens.
    grants := split(input.scope, " ")
    # The requested action must be an exact element of the grants list.
    input.requested_action in grants
}

# ── Rule 1b: ledger_scope_match ───────────────────────────────────────────────
# The requested action must ALSO be granted by the delegation chain as recorded on
# the ledger. input.ledger_scope is the effective scope the chaincode derived by
# intersecting every edge from this agent up to its human root; it is not read
# from the token.
#
# Rule 1 and Rule 1b are both required, so effective authority is the intersection
# of what Keycloak issued and what the ledger currently grants. That is what makes
# revocation work without token reissue: revoking a delegation edge shrinks
# ledger_scope on the next verification, and an unexpired token stops authorising
# the action it authorised a moment ago.
#
# FAIL-CLOSED: unlike chain_expires_at, an ABSENT or EMPTY ledger_scope denies.
# There is deliberately no "field missing, skip the check" branch here; that would
# make the ledger's authority optional, which is the entire property being claimed.
ledger_scope_match if {
    count(input.ledger_scope) > 0
    input.requested_action in input.ledger_scope
}

# ── Rule 1c: params_ok ────────────────────────────────────────────────────────
# Parameter-level authorization: constrain what the call actually DOES, not just
# which verb it is.
#
# Scope answers "may this agent approve payments?" It cannot answer "may this agent
# approve a payment for one billion?" Without this rule, an agent whose scope
# contains approve_payment passes every check for
# `POST /approve_payment {"amount": 1000000000}`, and the request body is authorized
# by nobody. input.params is the decoded JSON body, supplied by the gateway.
#
# _param_limits maps an action to per-parameter bounds. Each bound is
# {"min": <number>} and/or {"max": <number>}; an omitted side is unbounded, so a
# max-only bound also admits negative numbers. An action absent from the map has
# no parameter constraint. The two entries below are examples from a real
# deployment: replace them with your own actions. Keep the map in this file:
# a second .rego file giving _param_limits other values makes every request fail
# closed. Edits take effect after `docker compose restart gateway`.
#
# PAIRED TOOL CHANGE: adding a bound has two halves and they must land
# together. _param_within denies a bounded parameter that is ABSENT from the
# request (see the fail-closed note below); it cannot tell "the caller omitted
# it" from "the caller omitted it to take the tool's default". So if the tool
# declares that parameter optional-with-a-default, adding a bound here 403s
# every existing caller relying on that default, from the next gateway restart
# onward. The other half is making the parameter MANDATORY in the tool's own
# input schema (its `required[]`), so callers send it explicitly. Landing the
# bound alone breaks correct callers silently: the request is refused here and
# never reaches the tool server that could explain why.
#
# Example 1, scale_service: an on-call agent may scale a service, but not to an
# arbitrary replica count. Scope answers "may this agent scale?"; only a
# parameter bound answers "may it scale to 500?". The tool server can keep its
# own wider limit as defence in depth; this is the tighter policy ceiling,
# applied before the request reaches it.
# Example 2, k8s.get_pod_logs: an agent scoped to read pod logs may read a tail,
# not the whole log history of a production pod. Scope answers "may this agent
# read logs?"; only a parameter bound answers "may it pull ten million lines?".
#
# The tailLines bound is only safe because that tool declares tailLines in its
# required[] list. _param_within DENIES an absent bounded parameter, so a bound
# on an optional-with-a-default parameter would 403 every caller that relied on
# the default. The two changes are a pair and must never be split.
#
# To add a bound: add "<action>": {"<param>": {"min": N, "max": M}} below, make
# the parameter required in the tool, and restart the gateway. Use the derived
# action name (GET /x is read_x); policy/README.md explains the rules.
_param_limits := {
    "k8s.get_pod_logs": {"tailLines": {"min": 1, "max": 2000}},
    "scale_service": {"replicas": {"min": 1, "max": 8}},
}

params_ok if {
    not _param_limits[input.requested_action]
}

params_ok if {
    limits := _param_limits[input.requested_action]
    every key, bound in limits {
        _param_within(key, bound)
    }
}

# FAIL-CLOSED in three ways at once, all deliberate:
#   - parameter ABSENT        → input.params[key] undefined → rule undefined → deny.
#     A call with a bounded param missing entirely is malformed; refusing it
#     is correct.
#   - parameter NOT A NUMBER  → is_number fails → deny. This is what stops the
#     string "1e9" (or an object, or an array) from sliding past a numeric compare.
#   - parameter OUTSIDE the bound (below min, if set; above max, if set) → deny.
_param_within(key, bound) if {
    value := input.params[key]
    is_number(value)
    _above_min(value, bound)
    _below_max(value, bound)
}

# Two bodies each (OR), same shape as every other rule in this file: either
# that side of the bound isn't set at all, or the value satisfies it.
_above_min(_, bound) if {
    not bound.min
}
_above_min(value, bound) if {
    value >= bound.min
}

_below_max(_, bound) if {
    not bound.max
}
_below_max(value, bound) if {
    value <= bound.max
}

# ── Rule 2: depth_ok ──────────────────────────────────────────────────────────
# Delegation depth must be at least 1 (zero means no valid delegation chain)
# and must not exceed input.max_delegation_depth (the gateway's compiled-in
# MaxDelegationDepth, 3 as shipped), or _default_max_depth if input has none.
depth_ok if {
    # A zero depth fails this comparison and a missing one leaves it undefined;
    # either way the rule does not match and the request is denied.
    input.delegation_depth >= 1

    # Determine the effective ceiling.
    max_depth := input.max_delegation_depth
    input.delegation_depth <= max_depth
}

depth_ok if {
    # Fallback branch: max_delegation_depth not present in input.
    # Use the policy default.
    input.delegation_depth >= 1
    not input.max_delegation_depth
    input.delegation_depth <= _default_max_depth
}

# ── Rule 3: chain_valid ───────────────────────────────────────────────────────
# If chain_expires_at is present (RFC3339 string), the chain must not have expired.
# If chain_expires_at is absent, this check is skipped (chain TTL enforcement is
# optional; the gateway enforces per-hop expiry via Fabric chaincode separately).
#
# time.parse_rfc3339_ns returns nanoseconds since epoch; time.now_ns() does too.
chain_valid if {
    # chain_expires_at is present: verify it is in the future.
    expiry_ns := time.parse_rfc3339_ns(input.chain_expires_at)
    time.now_ns() < expiry_ns
}

chain_valid if {
    # chain_expires_at is absent: treat as valid (optional field).
    not input.chain_expires_at
}

# ── Rule 4: delegation_ok ─────────────────────────────────────────────────────
# A caller MAY claim (via the X-Delegated-By header, surfaced as
# input.delegated_by) that this specific call is being made on behalf of a
# delegation from another agent, for example a supervisor agent orchestrating named
# specialists, each independently provisioned with its own identity and
# scope. The claim carries no authority by itself: it only narrows what an
# already-independently-verified caller (checks 1-4 above already passed)
# may additionally be doing right now, gated against the CLAIMED delegator's
# own allow-list.
#
# _delegate_allowlist maps a delegating agent's name to the names of agents it
# may delegate to, for example {"supervisor": ["reporting", "svc-data"]}, using
# manifest names. It ships empty: a request without X-Delegated-By is unaffected,
# and a request that sends the header is refused until the claimed delegator is
# listed here. Neither SDK sends the header by itself. Restart the gateway after
# editing. This only ever adds a restriction, never removes one.
_delegate_allowlist := {}

delegation_ok if {
    # No delegation claimed: every agent that never delegates is unaffected.
    not input.delegated_by
}

delegation_ok if {
    # Delegation claimed: the calling agent's own name must appear in the
    # CLAIMED delegator's allow-list. An unrecognized delegator name (absent
    # from the map) or a caller not on that delegator's list makes this
    # lookup undefined, which is a deny, the same fail-closed shape as
    # _param_within: absent data denies, it never falls through to allow.
    allowed := _delegate_allowlist[input.delegated_by]
    input.agent_name in allowed
}

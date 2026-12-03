# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Test-only fixture for the params_ok/_param_within and delegation_ok
# families of tests in pipeline_test.go. Deliberately NOT a symlink to
# policy/gateway.rego (unlike testdata/policy/, which is): the real file
# ships _param_limits with two deployment examples and _delegate_allowlist
# empty, and those values are not what these tests need. Rego does not
# allow a second file in the same package to override a `:=`-assigned value,
# only to add alternative ways to satisfy an `if`-rule. Testing either
# mechanism therefore needs its own populated data, which cannot live in the
# production file.
#
# Everything below scope_match through chain_valid is copied verbatim from
# policy/gateway.rego -- these are stable, rarely-changed core rules, copied
# here (not symlinked) only because Rego's single-package data-override
# constraint leaves no way to share the file while giving these rules
# different data. If those core rules change, this copy needs updating too
# -- accepted deliberately, scoped down to this one file, not the pattern
# used for the rest of the test suite (testdata/policy/ stays symlinked).
package gateway

import rego.v1

default allow := false

_default_max_depth := 3

allow if {
	scope_match
	ledger_scope_match
	params_ok
	depth_ok
	chain_valid
	delegation_ok
}

scope_match if {
	grants := split(input.scope, " ")
	input.requested_action in grants
}

ledger_scope_match if {
	count(input.ledger_scope) > 0
	input.requested_action in input.ledger_scope
}

# Test-only data -- see file header. Mirrors what a deployment might add for
# an approve_payment-shaped tool: a flat ceiling, no floor.
_param_limits := {
	"approve_payment": {"amount": {"max": 100000}},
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

_param_within(key, bound) if {
	value := input.params[key]
	is_number(value)
	_above_min(value, bound)
	_below_max(value, bound)
}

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

depth_ok if {
	input.delegation_depth >= 1
	max_depth := input.max_delegation_depth
	input.delegation_depth <= max_depth
}

depth_ok if {
	input.delegation_depth >= 1
	not input.max_delegation_depth
	input.delegation_depth <= _default_max_depth
}

chain_valid if {
	expiry_ns := time.parse_rfc3339_ns(input.chain_expires_at)
	time.now_ns() < expiry_ns
}

chain_valid if {
	not input.chain_expires_at
}

# Test-only data -- see file header. A supervisor allowed to delegate to two
# named specialists, mirroring the shape a real deployment would add.
_delegate_allowlist := {
	"supervisor-agent": ["specialist-a", "specialist-b"],
}

delegation_ok if {
	not input.delegated_by
}

delegation_ok if {
	allowed := _delegate_allowlist[input.delegated_by]
	input.agent_name in allowed
}

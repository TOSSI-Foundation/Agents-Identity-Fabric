#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Self-check for validate-agents.py's _param_limit_actions -- run directly:
    python3 scripts/test_validate_agents.py
"""
import importlib.util
import pathlib

# validate-agents.py has a hyphen -- not a valid module name for a plain import.
_spec = importlib.util.spec_from_file_location(
    "validate_agents", pathlib.Path(__file__).parent / "validate-agents.py"
)
_mod = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_mod)
_param_limit_actions = _mod._param_limit_actions

REGO = """
_param_limits := {
    "write_a1_policy": {"window_minutes": {"min": 1, "max": 1440}, "rollback_threshold_pct": {"min": 0, "max": 100}},
    "raise_anomaly_flag": {"z_score": {"min": 0, "max": 10}},
}

_delegate_allowlist := {
    "rapp-monitor-agent": ["rapp-deployment-agent"],
}
"""

actions = _param_limit_actions(REGO)
# top-level action keys found ...
assert actions == {"write_a1_policy", "raise_anomaly_flag"}, actions
# ... nested param-bound keys (window_minutes, rollback_threshold_pct, z_score) excluded
for leaked in ("window_minutes", "rollback_threshold_pct", "z_score"):
    assert leaked not in actions, f"{leaked} leaked from a nested bound"
# _delegate_allowlist uses '[' not '{' for its values -- never matched, no false positive
assert "rapp-monitor-agent" not in actions

assert _param_limit_actions("no param limits here") == set()

print("OK")

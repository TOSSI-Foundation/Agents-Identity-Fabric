#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Self-check for policy_rules_to_rego.py -- run directly, no pytest needed:
    python3 scripts/test_policy_rules_to_rego.py
"""
import tempfile

from policy_rules_to_rego import convert

FIXTURE = """
rules:
  - permission: write_a1_policy
    agent: policy-enforcer-agent
    params:
      window_minutes: {type: int, min: 1, max: 1440, required: true}
      steering_offset_db: {type: int, min: -6, max: 6, required: false}
  - permission: raise_anomaly_flag
    agent: anomaly-detection-agent
    params:
      z_score: {type: float, min: 0, max: 10, required: false}
"""

with tempfile.NamedTemporaryFile("w", suffix=".yaml") as f:
    f.write(FIXTURE)
    f.flush()
    limits, warnings = convert(f.name)

# required:true param kept, required:false sibling excluded from the same action
assert limits["write_a1_policy"] == {"window_minutes": {"min": 1, "max": 1440}}, limits
# an action whose only param is required:false drops out of the map entirely
assert "raise_anomaly_flag" not in limits, limits
# both omissions are still surfaced, not silently dropped
assert len(warnings) == 2, warnings
assert "steering_offset_db" in warnings[0]
assert "z_score" in warnings[1]

print("OK")

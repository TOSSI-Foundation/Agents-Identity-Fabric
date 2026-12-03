#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Convert a policy-rules.yaml-shaped file into a policy/gateway.rego
_param_limits block.

Input shape (generic, not SMO-specific -- this is a reusable converter):

    rules:
      - permission: <action_name>
        agent: <informational, not used -- see WARNING below>
        params:
          <param_name>: {type: int|float, min: N, max: N, required: bool}

Prints the resulting Rego block to stdout -- does NOT write to
policy/gateway.rego directly. That file is security-critical and hand-
maintained; a text-based rewrite risks corrupting Rego syntax a real parser
would catch. Paste the printed block into _param_limits yourself, the same
review step every other change to that file gets.

Usage:
    python3 scripts/policy_rules_to_rego.py <path/to/policy-rules.yaml>
"""
from __future__ import annotations

import sys

import yaml


def convert(path: str) -> tuple[dict, list[str]]:
    with open(path) as f:
        doc = yaml.safe_load(f) or {}

    limits: dict[str, dict[str, dict[str, float]]] = {}
    warnings: list[str] = []
    seen_agents: dict[str, str] = {}

    for rule in doc.get("rules", []):
        action = rule["permission"]
        agent = rule.get("agent", "")
        params = rule.get("params", {})

        if action in seen_agents and seen_agents[action] != agent:
            warnings.append(
                f"{action!r} appears for both {seen_agents[action]!r} and {agent!r} -- "
                f"_param_limits is action-keyed, not agent-scoped; AIF cannot give these "
                f"two agents different bounds on the same action name."
            )
        seen_agents[action] = agent

        bound: dict[str, dict[str, float]] = {}
        for name, spec in params.items():
            if spec.get("required") is False:
                warnings.append(
                    f"{action}.{name} is required:false in the source -- excluded "
                    f"from the block below. AIF's _param_limits has no partial-bound "
                    f"concept (a listed param must always be present, fail-closed), "
                    f"so bounding it here would deny the source system's own "
                    f"legitimate omit-it case. The backend tool server stays the "
                    f"enforcement point for this one param, same as it already is "
                    f"for every param as defense-in-depth."
                )
                continue
            b = {}
            if "min" in spec:
                b["min"] = spec["min"]
            if "max" in spec:
                b["max"] = spec["max"]
            bound[name] = b
        if bound:
            limits[action] = bound

    return limits, warnings


def render_rego(limits: dict) -> str:
    lines = ["_param_limits := {"]
    for action, bounds in limits.items():
        parts = []
        for param, b in bounds.items():
            inner = ", ".join(f'"{k}": {v}' for k, v in b.items())
            parts.append(f'"{param}": {{{inner}}}')
        lines.append(f'    "{action}": {{{", ".join(parts)}}},')
    lines.append("}")
    return "\n".join(lines)


def main() -> int:
    if len(sys.argv) != 2:
        print(__doc__)
        return 1

    limits, warnings = convert(sys.argv[1])

    print("# Paste into policy/gateway.rego, replacing the existing")
    print("# _param_limits := {...} assignment:\n")
    print(render_rego(limits))

    if warnings:
        print("\n# --- WARNINGS, read before pasting ---", file=sys.stderr)
        for w in warnings:
            print(f"#  - {w}", file=sys.stderr)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())

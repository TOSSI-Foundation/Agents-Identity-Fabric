#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Cross-check manifests <-> tool routing <-> policy before you provision.

Catches the class of mismatch that otherwise only surfaces at runtime as an
unexplained 403/502: an agent granted a tool with no route configured, a
route pointing at a dead backend, or a policy rule referencing an action no
manifest actually grants.
"""
import glob
import os
import socket
import sys
from pathlib import Path
from urllib.parse import urlsplit

import yaml

# Repo root: derived from this script's location (scripts/ is one level below the
# root), overridable with AIF_ROOT for out-of-tree runs.
ROOT = os.environ.get("AIF_ROOT") or str(Path(__file__).resolve().parent.parent)
G, R, Y, N = "\033[0;32m", "\033[0;31m", "\033[0;33m", "\033[0m"
failed = 0


def fail(msg):
    global failed
    failed += 1
    print(f"  {R}FAIL{N}  {msg}")


def warn(msg):
    print(f"  {Y}WARN{N}  {msg}")


def manifest_tools():
    """{tool_name: [agent_name, ...]}"""
    out = {}
    for path in glob.glob(f"{ROOT}/agents/*.yaml"):
        if path.endswith("_template.yaml"):
            continue
        m = yaml.safe_load(open(path)) or {}
        for t in m.get("tools", []):
            out.setdefault(t, []).append(m.get("name", path))
    return out


def check_routing(tools):
    routes_path = f"{ROOT}/cmd/provision-agents/tool-endpoints.yaml"
    cfg = yaml.safe_load(open(routes_path)) or {}
    routes = cfg.get("tools") or {}
    if not routes:
        print("  (tool-endpoints.yaml is empty -- single-backend mode, routing check skipped)")
        return
    for name, agents in tools.items():
        if name not in routes:
            fail(f"tool {name!r} (granted by {', '.join(agents)}) has no route in tool-endpoints.yaml")
    for name, ep in routes.items():
        url = ep.get("url", "")
        host_port = urlsplit(url).netloc
        if not host_port:
            continue
        host, _, port = host_port.partition(":")
        try:
            socket.create_connection((host, int(port or 80)), timeout=2).close()
        except OSError as e:
            warn(f"tool {name!r} backend {url} unreachable ({e})")


def _param_limit_actions(text):
    """Top-level keys of `_param_limits := { ... }` only. A per-parameter
    bound (`"window_minutes": {"min": 1, "max": 1440}`) has the identical
    '"key": {' shape as an action entry one level up, but a param name isn't
    a tool/scope name and must never be checked against granted tools --
    walk brace depth instead of a flat regex so nested bounds are skipped."""
    import re
    m = re.search(r"_param_limits\s*:=\s*\{", text)
    if not m:
        return set()
    # Action names follow the gateway's rule: letters, digits, "_" and ".",
    # so dotted names such as k8s.get_pod_logs are checked too.
    key_re = re.compile(r'"([A-Za-z0-9_.]+)"\s*:\s*\{')
    depth, i, actions = 1, m.end(), set()
    while i < len(text) and depth > 0:
        c = text[i]
        if c == "{":
            depth += 1
        elif c == "}":
            depth -= 1
        elif depth == 1:
            km = key_re.match(text, i)
            if km:
                actions.add(km.group(1))
        i += 1
    return actions


def check_policy_orphans(tools):
    granted = set(tools)
    for path in glob.glob(f"{ROOT}/policy/*.rego"):
        text = open(path).read()
        for action in _param_limit_actions(text):
            if action not in granted:
                warn(f"{path}: policy references {action!r}, but no manifest grants it")


if __name__ == "__main__":
    tools = manifest_tools()
    check_routing(tools)
    check_policy_orphans(tools)
    print(f"\n  validate-agents: {failed} failed" if failed else "\n  validate-agents: clean")
    sys.exit(1 if failed else 0)

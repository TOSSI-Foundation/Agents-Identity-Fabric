#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""load-test-monitoring.py — generate real traffic so the Grafana dashboard
has real data to show, instead of empty graphs.

Two kinds of load:
  1. Gateway pipeline traffic, via the real aif_client SDK (real mTLS + DPoP +
     token) against whatever agents the operator has provisioned under
     agents/provisioned/ (write your own agents/*.yaml — copy
     agents/_template.yaml — and run `make provision`). Every provisioned
     agent gets calls against mcp-demo's single verification-sink route,
     POST /example_tool: 200 if the agent's manifest granted that scope, 403
     otherwise — both are valid gateway traffic and either way the pipeline
     ran. Each agent also gets OUT-OF-SCOPE calls against a synthetic action
     name no real manifest should ever grant (should be denied, 403).
  2. identity-service enrollment/revocation traffic — a batch of throwaway
     agents created and revoked directly, so the enrollment-latency histogram
     has enough samples for a meaningful p95.

Optionally, set AIF_LOAD_TEST_REVOKED_AGENT to the directory name (under
agents/provisioned/) of an agent you have already provisioned AND revoked, to
also generate revoked-agent traffic (expect 401 at the Fabric check). This is
opt-in on purpose: revoking one of your own agents is a deliberate,
destructive step this script will not take for you.

Usage:
    sdk/python/.venv/bin/python scripts/load-test-monitoring.py
"""
import json
import os
import random
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "sdk" / "python"))

import httpx  # noqa: E402
from aif_client import AIFAgent  # noqa: E402
from aif_client.errors import AuthenticationError, PermissionDeniedError  # noqa: E402

IDENTITY_SERVICE_URL = "http://localhost:8082"

# identity-service ships behind control-plane mTLS (docker-compose.yml). When the
# client material gen-secrets.sh wrote is present, speak HTTPS with that client
# cert -- a plain-HTTP request against the mTLS listener returns 400.
_ID_TLS = ROOT / "identity-service" / "tls"
_ID_MTLS = all((_ID_TLS / f).is_file() for f in ("client.crt", "client.key", "client-ca.crt"))
if _ID_MTLS:
    IDENTITY_SERVICE_URL = "https://localhost:8082"


def _identity_client() -> httpx.Client:
    if not _ID_MTLS:
        return httpx.Client(timeout=15.0)
    return httpx.Client(timeout=15.0, verify=str(_ID_TLS / "client-ca.crt"),
                        cert=(str(_ID_TLS / "client.crt"), str(_ID_TLS / "client.key")))
PROVISIONED_DIR = ROOT / "agents" / "provisioned"

# The only route mcp-demo actually implements (see mcp-demo/main.go) — a
# neutral verification sink, not a functional tool. Calling it is "in scope"
# traffic for any agent whose manifest granted this action name, and
# perfectly valid "out of scope" (403) traffic for any agent that didn't.
IN_SCOPE_ACTION = "example_tool"

# A synthetic action name no real agent manifest should ever grant — used to
# generate reliable out-of-scope (403) traffic regardless of which scopes the
# operator's own agents actually hold.
OUT_OF_SCOPE_ACTION = "synthetic_denied_action"

REVOKED_AGENT_ENV = "AIF_LOAD_TEST_REVOKED_AGENT"

IN_SCOPE_CALLS_PER_AGENT = 40
OUT_OF_SCOPE_CALLS_PER_AGENT = 15
REVOKED_AGENT_CALLS = 15
ENROLL_BATCH_SIZE = 25


def log(msg):
    print(f"[load-test] {msg}", flush=True)


def discover_provisioned_agents():
    """Every agent under agents/provisioned/ with an agent.env file — i.e.
    whatever the operator has run `make provision` against. No fixed name
    list: this script has no opinion on what the operator calls their agents.
    """
    if not PROVISIONED_DIR.is_dir():
        return []
    return sorted(
        p.name for p in PROVISIONED_DIR.iterdir()
        if (p / "agent.env").exists()
    )


def run_gateway_load():
    counts = {"allow": 0, "deny_403": 0, "deny_401": 0, "error": 0}

    agent_names = discover_provisioned_agents()
    if not agent_names:
        log(f"SKIP gateway load: no provisioned agents found under {PROVISIONED_DIR}")
        log("      Write your own agents/*.yaml (copy agents/_template.yaml) and run "
            "`make provision` first.")
        return counts

    for name in agent_names:
        env_path = PROVISIONED_DIR / name / "agent.env"
        with AIFAgent.from_env(str(env_path)) as agent:
            log(f"{name}: firing {IN_SCOPE_CALLS_PER_AGENT} calls against "
                f"{IN_SCOPE_ACTION!r} (200 if the manifest granted it, 403 otherwise — "
                "both are valid gateway traffic)...")
            for i in range(IN_SCOPE_CALLS_PER_AGENT):
                try:
                    r = agent.call(IN_SCOPE_ACTION, {"seq": i})
                    if r.status_code == 200:
                        counts["allow"] += 1
                    else:
                        log(f"  unexpected status {r.status_code}")
                        counts["error"] += 1
                except PermissionDeniedError:
                    counts["deny_403"] += 1
                except AuthenticationError as e:
                    log(f"  unexpected 401: {e}")
                    counts["error"] += 1
                time.sleep(0.05)

            log(f"{name}: firing {OUT_OF_SCOPE_CALLS_PER_AGENT} calls against "
                f"{OUT_OF_SCOPE_ACTION!r} — expecting 403...")
            for i in range(OUT_OF_SCOPE_CALLS_PER_AGENT):
                try:
                    r = agent.call(OUT_OF_SCOPE_ACTION, {"seq": i})
                    log(f"  unexpected status {r.status_code} on out-of-scope call "
                        "(expected a PermissionDeniedError)")
                    counts["error"] += 1
                except PermissionDeniedError:
                    counts["deny_403"] += 1
                except AuthenticationError:
                    counts["deny_401"] += 1
                time.sleep(0.05)

    revoked_name = os.environ.get(REVOKED_AGENT_ENV)
    if revoked_name:
        env_path = PROVISIONED_DIR / revoked_name / "agent.env"
        if env_path.exists():
            log(f"{revoked_name}: firing {REVOKED_AGENT_CALLS} calls against a "
                "revoked identity — expecting 401...")
            try:
                with AIFAgent.from_env(str(env_path)) as agent:
                    for i in range(REVOKED_AGENT_CALLS):
                        try:
                            r = agent.call(IN_SCOPE_ACTION, {"seq": i})
                            log(f"  unexpected status {r.status_code} for a revoked agent")
                            counts["error"] += 1
                        except AuthenticationError:
                            counts["deny_401"] += 1
                        except PermissionDeniedError:
                            counts["deny_403"] += 1
                        time.sleep(0.05)
            except AuthenticationError:
                # Token issuance itself can fail for a revoked agent depending on
                # how deep the revocation reaches (Keycloak client vs Fabric ledger
                # status) — either way it's a deny, just log it as such.
                log(f"  {REVOKED_AGENT_CALLS} calls all denied at token stage")
                counts["deny_401"] += REVOKED_AGENT_CALLS
        else:
            log(f"SKIP revoked-agent load: {REVOKED_AGENT_ENV}={revoked_name!r} but "
                f"{env_path} does not exist.")
    else:
        log(f"SKIP revoked-agent load: set {REVOKED_AGENT_ENV}=<agents/provisioned "
            "dir name> to include it (the agent must already be provisioned AND "
            "revoked via identity-service).")

    return counts


def run_identity_service_load():
    log(f"Creating + revoking {ENROLL_BATCH_SIZE} throwaway agents against "
        "identity-service directly (builds up the enrollment-latency sample)...")
    created = 0
    revoked = 0
    with _identity_client() as client:
        for i in range(ENROLL_BATCH_SIZE):
            role = random.choice(["load-test-agent", "load-test-reader"])
            resp = client.post(
                f"{IDENTITY_SERVICE_URL}/agents",
                json={
                    "role": role,
                    "scope": "load_test_scope",
                    "owner": f"load-test-{i}@example.com",
                },
            )
            if resp.status_code != 201:
                log(f"  create #{i} failed: {resp.status_code} {resp.text[:200]}")
                continue
            created += 1
            agent_id = resp.json()["agent_id"]

            # Revoke roughly half of them, so agents_revoked_total also moves.
            if i % 2 == 0:
                rr = client.post(
                    f"{IDENTITY_SERVICE_URL}/agents/{agent_id}/revoke",
                    json={"reason": "load-test cleanup"},
                )
                if rr.status_code == 204:
                    revoked += 1
    log(f"identity-service load: {created} created, {revoked} revoked")
    return {"created": created, "revoked": revoked}


def main():
    log("=== Gateway pipeline load ===")
    gw_counts = run_gateway_load()
    log(f"Gateway results: {gw_counts}")

    log("")
    log("=== identity-service enrollment load ===")
    id_counts = run_identity_service_load()

    log("")
    log("=== Summary ===")
    log(json.dumps({"gateway": gw_counts, "identity_service": id_counts}, indent=2))


if __name__ == "__main__":
    main()

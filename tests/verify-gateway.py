#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Integration verification through the LIVE 5-check gateway.

Each case asserts an enforced pipeline property. Unit tests prove them against
mocks; this proves them against real mTLS, real DPoP proofs, real Keycloak
introspection, and a real 3-org Fabric ledger.

It was written against the server_ops_app tool server, which exposes
get_metrics, scale_service and restart_service and is not part of this tree.
The bundled mcp-demo serves only /example_tool, so against the shipped stack
the equivalent end-to-end check is `make e2e`.
"""
import os, sys, json, subprocess, time
from pathlib import Path

# Repo root: derived from this script's location (tests/ is one level below the
# root), overridable with AIF_ROOT for out-of-tree runs.
ROOT = os.environ.get("AIF_ROOT") or str(Path(__file__).resolve().parent.parent)
sys.path.insert(0, f"{ROOT}/sdk/python")
from aif_client import AIFAgent
from aif_client.config import AgentConfig
from aif_client.errors import AuthenticationError, PermissionDeniedError

G, R = "\033[0;32m", "\033[0;31m"
N, B = "\033[0m", "\033[1m"
passed = failed = 0

def ok(m):
    global passed; passed += 1; print(f"  {G}PASS{N}  {m}")

def bad(m, got):
    global failed; failed += 1; print(f"  {R}FAIL{N}  {m}\n     got: {got}")

def agent(name):
    envp = f"{ROOT}/agents/provisioned/{name}/agent.env"
    # The gateway presents a self-signed dev server cert (CN=gateway-dev,
    # SAN=localhost). Point the SDK at it explicitly rather than disabling
    # verification, so the mTLS handshake is genuinely verified in both directions.
    os.environ["AIF_GATEWAY_CA"] = f"{ROOT}/gateway/tls/server.crt"
    return AIFAgent(AgentConfig.from_env(envp))

def call(a, method, path, body=None):
    try:
        r = a.post(path, body) if method == "POST" else a.get(path)
        return r.status_code, (r.text or "")[:160]
    except PermissionDeniedError as e:
        # The SDK raises on a deny rather than returning it. A 403 IS the result
        # under test here, so surface it as one instead of swallowing it.
        return 403, str(e)[:120]
    except AuthenticationError as e:
        return 401, str(e)[:120]
    except Exception as e:
        return None, f"{type(e).__name__}: {e}"

print(f"\n{B}── Baseline: in-scope call passes all 5 checks ───────────────────────{N}")
# Measured against the server_ops_app tool server. test-agent-allow is scoped
# to get_metrics (read-only, unconstrained) and scale_service (param-limited).
# get_metrics on a real service passes all 5 checks and returns 200.
fin = agent("test-agent-allow")
st, body = call(fin, "POST", "/get_metrics", {"service": "checkout-api"})
ok("test-agent-allow get_metrics(checkout-api) -> 200") if st == 200 else bad("expected 200", f"{st} {body}")

print(f"\n{B}── Phase C: parameter-level authorization ───────────────────────────{N}")
# _param_limits in policy/gateway.rego constrains scale_service.replicas to
# [1,8]. Unlike the old approve_payment fixture (which had no route to proxy
# to), scale_service is a REAL route on server_ops_app, so this section now
# proves BOTH the DENY path (param out of bound) AND the ALLOW path (param at
# and within the boundary) end to end.
st, body = call(fin, "POST", "/scale_service", {"service": "checkout-api", "replicas": 4})
ok("scale_service replicas=4 -> 200 (in bound [1,8], reaches tool server)") if st == 200 else bad("expected 200", f"{st} {body}")

# Boundary: replicas exactly at the ceiling (8) must ALLOW — proves the bound
# is <= and not <. This is now assertable end to end because scale_service is a
# live route (the coverage the old approve_payment version had to drop).
st, body = call(fin, "POST", "/scale_service", {"service": "checkout-api", "replicas": 8})
ok("scale_service replicas=8 -> 200 (exact ceiling, boundary is <=)") if st == 200 else bad("expected 200 at ceiling", f"{st} {body}")

st, body = call(fin, "POST", "/scale_service", {"service": "checkout-api", "replicas": 16})
ok("scale_service replicas=16 -> 403 (over ceiling, identity fine, PARAMS refused)") if st == 403 else bad("expected 403", f"{st} {body}")

st, body = call(fin, "POST", "/scale_service", {"service": "checkout-api", "replicas": "4"})
ok("string replicas -> 403 (is_number guard holds)") if st == 403 else bad("expected 403 for string replicas", f"{st} {body}")

st, body = call(fin, "POST", "/scale_service", {"service": "checkout-api"})
ok("missing replicas -> 403 (constrained param absent = deny)") if st == 403 else bad("expected 403 for missing param", f"{st} {body}")

print(f"\n{B}── Scope enforcement (check 5) ──────────────────────────────────────{N}")
# test-agent-allow does NOT hold restart_service in scope -> OPA denies at
# check 5 before the gateway proxies anything downstream.
st, body = call(fin, "POST", "/restart_service", {"service": "checkout-api"})
ok("test-agent-allow restart_service -> 403 (out of scope)") if st == 403 else bad("expected 403", f"{st} {body}")

res = agent("test-agent-deny")
st, body = call(res, "POST", "/get_metrics", {"service": "checkout-api"})
ok("test-agent-deny get_metrics -> 403 (out of scope)") if st == 403 else bad("expected 403", f"{st} {body}")

# Second positive-path identity, distinct scope. get_metrics has no entry in
# _param_limits, so this proves params_ok requires nothing for an unconstrained
# action, via a different agent/scope than the baseline.
sec = agent("test-agent-secondary")
st, body = call(sec, "POST", "/get_metrics", {"service": "auth-service"})
ok("test-agent-secondary get_metrics -> 200 (unconstrained action needs no params)") if st == 200 else bad("expected 200", f"{st} {body}")

print(f"\n{B}── Phase C: signed decision records ─────────────────────────────────{N}")
logs = subprocess.run(
    ["docker", "logs", "agent-identity-fabric-gateway-1"],
    capture_output=True, text=True).stdout + subprocess.run(
    ["docker", "logs", "agent-identity-fabric-gateway-1"],
    capture_output=True, text=True).stderr
recs = []
for line in logs.splitlines():
    if "decision_record" in line:
        try:
            recs.append(json.loads(json.loads(line)["record"]))
        except Exception:
            pass
if recs:
    ok(f"decision records emitted ({len(recs)} found)")
else:
    bad("expected signed decision records in gateway log", "none found")

signed = [r for r in recs if r.get("sig")]
ok(f"all {len(recs)} records carry a signature") if recs and len(signed) == len(recs) else bad("every record must be signed", f"{len(signed)}/{len(recs)}")

denies = [r for r in recs if r.get("decision") == "deny"]
allows = [r for r in recs if r.get("decision") == "allow"]
ok(f"both allows ({len(allows)}) and denies ({len(denies)}) are recorded") if denies and allows else bad("need signed allows AND denies", f"allow={len(allows)} deny={len(denies)}")

opa_denies = [r for r in denies if r.get("failed_check") == "opa"]
ok(f"denies name the refusing check (opa={len(opa_denies)})") if opa_denies else bad("denies must record failed_check", str(denies[:2]))

print()
print(f"  gateway: {G}{passed} passed{N}, " + (f"{R}{failed} failed{N}" if failed else "0 failed"))
json.dump({"passed": passed, "failed": failed, "records": len(recs)},
          open(f"{ROOT}/tests/results/gateway-verify.json", "w"), indent=2)
sys.exit(1 if failed else 0)

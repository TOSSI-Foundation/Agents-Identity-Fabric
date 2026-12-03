#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Gateway->MCP mutual TLS: proves the enforcement point cannot be bypassed.
#
# Before this existed, a container on app_net could POST to mcp-demo with forged
# gateway headers and execute a tool — HTTP 200, no cert, no token, invented DID.
# Access was restricted only by network topology, which is the location-based trust
# Zero Trust exists to eliminate. Each case below must FAIL to connect.
set -uo pipefail
NET=app_net
PASS=0; FAIL=0
GREEN='\033[0;32m'; RED='\033[0;31m'; NC='\033[0m'
ok()  { printf "  ${GREEN}PASS${NC}  %s\n" "$1"; PASS=$((PASS+1)); }
bad() { printf "  ${RED}FAIL${NC}  %s\n     got: %s\n" "$1" "$2"; FAIL=$((FAIL+1)); }

FORGED=(-H 'X-HLF-Verified: true' -H 'X-Agent-DID: did:fabric:agent:i-made-this-up'
        -H 'X-Human-Sub: attacker@evil.com' -H 'X-Agent-Scope: example_tool'
        -H 'X-Delegation-Depth: 1')
PAYLOAD='{"amount": 999999999}'

# The route below is /example_tool — the only tool route mcp-demo exposes
# post-demo-removal. What is under test here (the mTLS boundary rejecting
# non-gateway clients before any application logic runs) is orthogonal to
# which route name is used: every case must be refused at the TLS handshake
# or by the header check, never by the tool logic, so the route's identity is
# irrelevant to the assertions — it just needs to be a route that exists.
echo "── Direct-to-MCP bypass attempts (all must be refused) ──────────────"

# 1. Plain HTTP with forged headers — the attack that used to return 200.
code=$(docker run --rm --network "$NET" curlimages/curl:latest -s -o /dev/null \
  -w '%{http_code}' --max-time 10 -X POST http://mcp-demo:8181/example_tool \
  "${FORGED[@]}" -d "$PAYLOAD" 2>/dev/null)
[ "$code" != "200" ] && ok "plain HTTP + forged headers refused (HTTP $code)" \
  || bad "plain HTTP bypass must be refused" "HTTP $code — TOOL EXECUTED"

# 2. HTTPS but no client certificate.
code=$(docker run --rm --network "$NET" curlimages/curl:latest -sk -o /dev/null \
  -w '%{http_code}' --max-time 10 -X POST https://mcp-demo:8181/example_tool \
  "${FORGED[@]}" -d "$PAYLOAD" 2>/dev/null)
[ "$code" = "000" ] && ok "HTTPS without client cert refused at handshake" \
  || bad "no-cert connection must fail the handshake" "HTTP $code"

# 3. A REAL Fabric-CA-issued agent certificate. Chain verification alone would
#    admit this (every agent cert is issued by the same CA), so this is the case
#    the CN pin exists for.
#    agent.key is written 0600 by whoever provisioned the agent, and the curl
#    image runs as uid 100, so curl runs as the invoking user here. Otherwise
#    curl fails to load the key (exit 58) and the case would pass without ever
#    reaching mcp-demo. Only a TLS-layer refusal counts. Under TLS 1.3 the server
#    rejects the client certificate just after the handshake, so curl reports
#    35 (handshake failed), 55 (send failed) or 56 (receive failed) by timing.
AGENT=agents/provisioned/test-agent-allow
if [ -f "$AGENT/agent.crt" ]; then
  code=$(docker run --rm --network "$NET" --user "$(id -u):$(id -g)" -v "$PWD/$AGENT:/c:ro" curlimages/curl:latest \
    -sk -o /dev/null -w '%{http_code}' --max-time 10 --cert /c/agent.crt --key /c/agent.key \
    -X POST https://mcp-demo:8181/example_tool "${FORGED[@]}" -d "$PAYLOAD" 2>/dev/null)
  rc=$?
  if [ "$code" = "000" ] && { [ "$rc" = 35 ] || [ "$rc" = 55 ] || [ "$rc" = 56 ]; }; then
    ok "valid agent cert with wrong CN refused (CN pin holds)"
  else
    bad "only the gateway's CN may connect" "HTTP $code, curl exit $rc"
  fi
else
  echo "  SKIP  no provisioned test-agent-allow cert"
fi

# 4. The gateway's own path must still work.
# --user 65532:65532: provisioner-key.pem is group-owned by 65532 (the real
# gateway container's uid/gid, see scripts/lib-org-perms.sh) and mode 640, not
# world-readable. curlimages/curl's default user (100:101) can't open it --
# that's the permission fix working as intended, not a bug -- so this check
# has to impersonate the one identity that's actually allowed to read it.
code=$(docker run --rm --network "$NET" --user 65532:65532 \
  -v "$PWD/identity-service/keystore:/k:ro" \
  -v "$PWD/mcp-demo/tls:/t:ro" curlimages/curl:latest -s -o /dev/null -w '%{http_code}' \
  --max-time 10 --cacert /t/server.crt --cert /k/provisioner-cert.pem --key /k/provisioner-key.pem \
  https://mcp-demo:8181/health 2>/dev/null)
[ "$code" = "200" ] && ok "gateway identity still reaches /health (HTTP 200)" \
  || bad "the gateway must still be able to connect" "HTTP $code"

echo
printf "  mTLS: ${GREEN}%d passed${NC}, " "$PASS"
[ "$FAIL" -gt 0 ] && printf "${RED}%d failed${NC}\n" "$FAIL" || printf "0 failed\n"
exit $([ "$FAIL" -eq 0 ] && echo 0 || echo 1)

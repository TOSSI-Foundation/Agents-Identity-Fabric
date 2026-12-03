#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# measure-revocation.sh — Revoke an agent and measure how long until
# the identity-service confirms the revocation on the ledger.
#
# The gateway caches each agent's ledger answer for HLF_CACHE_TTL (default 25s,
# set on the gateway service in docker-compose.yml, or 0 to disable the cache).
# After the ledger confirms revocation, the gateway denies that agent once its
# cache entry expires. Worst-case propagation is therefore
# T_ledger_confirm + cache lifetime.
#
# This script measures T_ledger_confirm only and adds GATEWAY_CACHE_TTL_S, which
# must match the gateway's HLF_CACHE_TTL in seconds:
#   GATEWAY_CACHE_TTL_S=10 make revoke-agent ID=<agent-id>
# It does not call the gateway.
#
# Usage: ./measure-revocation.sh <agent-id>
#        make revoke-agent ID=<agent-id>

set -euo pipefail

##############################################################################
# Prerequisites check
##############################################################################
for cmd in jq bc curl; do
  if ! command -v "$cmd" &>/dev/null; then
    echo "[ERROR] Required tool not found: $cmd" >&2
    echo "        Install it and retry. (jq: https://jqlang.org, bc: standard POSIX tool)" >&2
    exit 1
  fi
done

##############################################################################
# Arguments
##############################################################################
AGENT_ID="${1:-}"
if [[ -z "$AGENT_ID" ]]; then
  echo "Usage: $0 <agent-id>" >&2
  exit 1
fi

# identity-service ships behind control-plane mTLS (docker-compose.yml). When the
# client material gen-secrets.sh wrote is present, speak HTTPS with that client
# cert -- a plain-HTTP request against the mTLS listener returns 400.
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ID_TLS="${ROOT}/identity-service/tls"
ID_CURL=()
if [ -f "${ID_TLS}/client.crt" ] && [ -f "${ID_TLS}/client.key" ] && [ -f "${ID_TLS}/client-ca.crt" ]; then
  IDENTITY_URL="${IDENTITY_SERVICE_URL:-https://localhost:8082}"
  ID_CURL=(--cacert "${ID_TLS}/client-ca.crt" --cert "${ID_TLS}/client.crt" --key "${ID_TLS}/client.key")
else
  IDENTITY_URL="${IDENTITY_SERVICE_URL:-http://localhost:8082}"
fi
REASON="${REVOKE_REASON:-revocation-drill-$(date +%s)}"

echo "=== REVOCATION PROPAGATION DRILL ==="
echo "Agent ID     : $AGENT_ID"
echo "Identity URL : $IDENTITY_URL"
echo "Reason       : $REASON"
echo ""

# Confirm agent is currently active
status=$(curl -sf "${ID_CURL[@]}" "$IDENTITY_URL/agents/$AGENT_ID" | jq -r '.status' 2>/dev/null || echo "unknown")
if [[ "$status" != "active" ]]; then
  echo "[WARN] Agent status is '$status' (not active). Revocation drill is most meaningful on an active agent."
fi

# Record revocation start time
T_START=$(date +%s%N)
T_START_HUMAN=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
echo "[$T_START_HUMAN] Sending revocation request..."

http_code=$(curl -s -o /dev/null -w "%{http_code}" "${ID_CURL[@]}" -X POST "$IDENTITY_URL/agents/$AGENT_ID/revoke" \
  -H "Content-Type: application/json" \
  -d "{\"reason\": \"$REASON\"}")

if [[ "$http_code" != "204" ]]; then
  echo "[ERROR] Revocation request failed (HTTP $http_code)." >&2
  exit 1
fi

T_REVOKE=$(date +%s%N)
echo "[$(date -u +"%H:%M:%SZ")] Revocation request accepted (HTTP 204)."

# Poll until identity-service confirms status=revoked on ledger
echo "[$(date -u +"%H:%M:%SZ")] Polling identity-service for ledger confirmation..."
POLL_INTERVAL=1
MAX_WAIT=30
ELAPSED=0
CONFIRMED=false

while [[ $ELAPSED -lt $MAX_WAIT ]]; do
  confirmed_status=$(curl -sf "${ID_CURL[@]}" "$IDENTITY_URL/agents/$AGENT_ID" | jq -r '.status' 2>/dev/null || echo "")
  if [[ "$confirmed_status" == "revoked" ]]; then
    CONFIRMED=true
    break
  fi
  sleep $POLL_INTERVAL
  ELAPSED=$((ELAPSED + POLL_INTERVAL))
done

T_CONFIRMED=$(date +%s%N)

if [[ "$CONFIRMED" != "true" ]]; then
  echo "[ERROR] Ledger did not confirm revocation within ${MAX_WAIT}s — check Fabric peer connectivity." >&2
  exit 1
fi

# Calculate elapsed time in milliseconds
T_LEDGER_MS=$(( (T_CONFIRMED - T_START) / 1000000 ))
T_LEDGER_S=$(echo "scale=2; $T_LEDGER_MS / 1000" | bc)

GATEWAY_CACHE_TTL_S="${GATEWAY_CACHE_TTL_S:-25}"  # keep equal to the gateway's HLF_CACHE_TTL
WORST_CASE_S=$(echo "scale=2; $T_LEDGER_S + $GATEWAY_CACHE_TTL_S" | bc)

echo ""
echo "=== RESULTS ==="
printf "Ledger confirmation time : %.2fs (%dms)\n" "$T_LEDGER_S" "$T_LEDGER_MS"
printf "Gateway cache TTL        : %ss (GATEWAY_CACHE_TTL_S; must match HLF_CACHE_TTL)\n" "$GATEWAY_CACHE_TTL_S"
printf "Worst-case propagation   : %.2fs\n" "$WORST_CASE_S"
echo ""
if (( $(echo "$WORST_CASE_S < 30" | bc -l) )); then
  echo "[PASS] Worst-case propagation (${WORST_CASE_S}s) is under the 30s target."
else
  echo "[WARN] Worst-case propagation (${WORST_CASE_S}s) EXCEEDS 30s target."
  echo "       Consider lowering HLF_CACHE_TTL on the gateway service."
  echo "       Current: ${GATEWAY_CACHE_TTL_S}s. To hit 30s target with ${T_LEDGER_S}s ledger time,"
  TARGET_TTL=$(echo "scale=0; 30 - $T_LEDGER_S" | bc)
  echo "       set HLF_CACHE_TTL to ${TARGET_TTL}s or less."
fi

echo ""
echo "NOTE: Full gateway propagation requires the gateway's cache to expire."
echo "      The gateway will deny all requests from agent $AGENT_ID"
echo "      within ${GATEWAY_CACHE_TTL_S}s of the ledger confirmation above."

#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# network-status.sh — Check health of Agent Identity Fabric containers.
# Exits 0 if everything is running, 1 if anything is down.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

CHANNEL_NAME="agent-trust-channel"
FAIL=0

##############################################################################
# Helper: check a named container is running
##############################################################################
check_container() {
  local name="$1"
  local status
  status=$(docker inspect --format='{{.State.Status}}' "${name}" 2>/dev/null || echo "not_found")
  if [ "${status}" = "running" ]; then
    echo "[  OK  ] ${name} is running"
  else
    echo "[ FAIL ] ${name} status: ${status}" >&2
    FAIL=1
  fi
}

##############################################################################
# Helper: query peer channel list (proves peer + orderer + channel are healthy)
##############################################################################
check_peer_channel() {
  local container="$1"
  local msp_env=("${@:2}")

  local result
  result=$(docker exec "${msp_env[@]}" "${container}" \
    peer channel list 2>&1) || true

  if echo "${result}" | grep -q "${CHANNEL_NAME}"; then
    echo "[  OK  ] ${container} sees channel ${CHANNEL_NAME}"
  else
    echo "[ FAIL ] ${container} does not see channel ${CHANNEL_NAME}" >&2
    echo "         Output: ${result}" >&2
    FAIL=1
  fi
}

##############################################################################
# 1. Container status
##############################################################################
echo "=== Container Status ==="
check_container "ca_securityorg"
check_container "ca_businessorg"
check_container "ca_auditorg"
check_container "orderer.example.com"
check_container "peer0.securityorg.example.com"
check_container "peer0.businessorg.example.com"
check_container "peer0.auditorg.example.com"
check_container "cli"

##############################################################################
# 2. Channel membership — only run if all containers are up
##############################################################################
if [ "${FAIL}" -eq 0 ]; then
  echo ""
  echo "=== Channel Membership ==="

  PEER_BASE="/opt/gopath/src/github.com/hyperledger/fabric/peer"

  # SecurityOrg (CLI default)
  check_peer_channel "cli"

  # BusinessOrg
  check_peer_channel "cli" \
    -e "CORE_PEER_LOCALMSPID=BusinessOrgMSP" \
    -e "CORE_PEER_ADDRESS=peer0.businessorg.example.com:9051" \
    -e "CORE_PEER_TLS_CERT_FILE=${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.crt" \
    -e "CORE_PEER_TLS_KEY_FILE=${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.key" \
    -e "CORE_PEER_TLS_ROOTCERT_FILE=${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt" \
    -e "CORE_PEER_MSPCONFIGPATH=${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp"

  # AuditOrg
  check_peer_channel "cli" \
    -e "CORE_PEER_LOCALMSPID=AuditOrgMSP" \
    -e "CORE_PEER_ADDRESS=peer0.auditorg.example.com:11051" \
    -e "CORE_PEER_TLS_CERT_FILE=${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.crt" \
    -e "CORE_PEER_TLS_KEY_FILE=${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.key" \
    -e "CORE_PEER_TLS_ROOTCERT_FILE=${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt" \
    -e "CORE_PEER_MSPCONFIGPATH=${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/users/Admin@auditorg.example.com/msp"
fi

##############################################################################
# 3. Operations health endpoints (HTTP /healthz where available)
##############################################################################
echo ""
echo "=== Operations Endpoints ==="

check_ops_health() {
  local label="$1"
  local url="$2"
  local http_code
  http_code=$(curl -sk -o /dev/null -w "%{http_code}" "${url}" 2>/dev/null || echo "000")
  if [ "${http_code}" = "200" ]; then
    echo "[  OK  ] ${label} operations health: HTTP ${http_code}"
  else
    echo "[ WARN ] ${label} operations health: HTTP ${http_code} (non-fatal)" >&2
    # Operations endpoints are optional; don't set FAIL
  fi
}

check_ops_health "peer0.securityorg" "http://localhost:9444/healthz"
check_ops_health "peer0.businessorg" "http://localhost:9445/healthz"
check_ops_health "peer0.auditorg"    "http://localhost:9446/healthz"
check_ops_health "orderer"           "http://localhost:9443/healthz"

##############################################################################
# 4. Summary
##############################################################################
echo ""
if [ "${FAIL}" -eq 0 ]; then
  echo "[SUCCESS] All components are healthy. Channel: ${CHANNEL_NAME}"
  exit 0
else
  echo "[FAIL] One or more components are unhealthy. See output above." >&2
  exit 1
fi

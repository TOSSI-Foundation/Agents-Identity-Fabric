#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# integration-test.sh — End-to-end tests for all three chaincodes on agent-trust-channel.
# Assumes network is up, channel created, and all chaincodes installed + committed.
# Invokes via docker exec into the CLI container.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

CHANNEL="agent-trust-channel"
CLI="cli"
PEER_BASE="/opt/gopath/src/github.com/hyperledger/fabric/peer"
ORDERER_CA="${PEER_BASE}/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem"
ORDERER_ADDR="orderer.example.com:7050"

PASS_COUNT=0
FAIL_COUNT=0

##############################################################################
# Helpers
##############################################################################
pass() {
  echo "[  PASS  ] $*"
  PASS_COUNT=$((PASS_COUNT + 1))
}

fail() {
  echo "[ FAIL ] $*" >&2
  FAIL_COUNT=$((FAIL_COUNT + 1))
}

# invoke <chaincode> <function> [args...]
invoke_cc() {
  local cc="$1"
  local fn="$2"
  shift 2
  local args_json=""

  if [ "$#" -gt 0 ]; then
    # Build args array: ["fn","arg1","arg2",...]
    args_json='"Args":["'"${fn}"'"'
    for arg in "$@"; do
      args_json="${args_json},\"${arg}\""
    done
    args_json="${args_json}]"
  else
    args_json='"Args":["'"${fn}"'"]'
  fi

  docker exec -e CORE_PEER_MSPCONFIGPATH="${PEER_BASE}/organizations/peerOrganizations/securityorg.example.com/users/system-provisioner@securityorg.example.com/msp" "${CLI}" peer chaincode invoke \
    -o "${ORDERER_ADDR}" \
    --ordererTLSHostnameOverride orderer.example.com \
    --tls \
    --cafile "${ORDERER_CA}" \
    -C "${CHANNEL}" \
    -n "${cc}" \
    --peerAddresses peer0.securityorg.example.com:7051 \
    --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt" \
    --peerAddresses peer0.businessorg.example.com:9051 \
    --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt" \
    --peerAddresses peer0.auditorg.example.com:11051 \
    --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt" \
    -c "{${args_json}}" \
    --waitForEvent 2>&1
}

# query_cc <chaincode> <function> [args...]  — returns stdout
query_cc() {
  local cc="$1"
  local fn="$2"
  shift 2
  local args_json=""

  if [ "$#" -gt 0 ]; then
    args_json='"Args":["'"${fn}"'"'
    for arg in "$@"; do
      args_json="${args_json},\"${arg}\""
    done
    args_json="${args_json}]"
  else
    args_json='"Args":["'"${fn}"'"]'
  fi

  docker exec "${CLI}" peer chaincode query \
    -C "${CHANNEL}" \
    -n "${cc}" \
    -c "{${args_json}}" 2>&1
}

##############################################################################
# Preflight
##############################################################################
echo "[INFO] Starting integration tests on channel: ${CHANNEL}"
echo "[INFO] Verifying CLI container is available..."

if ! docker exec "${CLI}" echo "CLI ready" &>/dev/null; then
  echo "[ERROR] CLI container '${CLI}' is not running. Run network-up.sh first." >&2
  exit 1
fi

##############################################################################
# Test 1 — agentregistry: RegisterAgent
##############################################################################
echo ""
echo "=== Test 1: agentregistry.RegisterAgent ==="
TEST_DID="did:fabric:test-agent-001"
CERT_HASH="sha256:abc123"
ROLE="example-role"
SCOPE="read:financial write:reports"
OWNER="human-sub-001"

if invoke_cc agentregistry RegisterAgent \
    "${TEST_DID}" "${CERT_HASH}" "${ROLE}" "${SCOPE}" "${OWNER}" \
    2>&1 | grep -qE "(Chaincode invoke successful|status:200)"; then
  pass "RegisterAgent DID=${TEST_DID}"
else
  fail "RegisterAgent failed"
fi

# Brief delay for state to commit
sleep 2

##############################################################################
# Test 2 — agentregistry: GetAgent
##############################################################################
echo ""
echo "=== Test 2: agentregistry.GetAgent ==="
QUERY_RESULT=$(query_cc agentregistry GetAgent "${TEST_DID}")
echo "[INFO] GetAgent result: ${QUERY_RESULT}"

if echo "${QUERY_RESULT}" | grep -q "${TEST_DID}"; then
  pass "GetAgent returned record for DID=${TEST_DID}"
else
  fail "GetAgent did not return expected DID. Got: ${QUERY_RESULT}"
fi

##############################################################################
# Test 3 — agentregistry: IsAgentActive
##############################################################################
echo ""
echo "=== Test 3: agentregistry.IsAgentActive ==="
ACTIVE_RESULT=$(query_cc agentregistry IsAgentActive "${TEST_DID}")
echo "[INFO] IsAgentActive result: ${ACTIVE_RESULT}"

if echo "${ACTIVE_RESULT}" | grep -qiE "(true|active)"; then
  pass "IsAgentActive=true for DID=${TEST_DID}"
else
  fail "IsAgentActive did not return true. Got: ${ACTIVE_RESULT}"
fi

##############################################################################
# Test 4 — delegationchain: RecordDelegation
##############################################################################
echo ""
echo "=== Test 4: delegationchain.RecordDelegation ==="
DELEG_ID="deleg-001"
DELEG_FROM="human-sub-001"
DELEG_TO="${TEST_DID}"
DELEG_MAX_DEPTH="3"
DELEG_SCOPE="${SCOPE}"
DELEG_ISSUED="2026-06-19T00:00:00Z"
DELEG_EXPIRES="2027-06-19T00:00:00Z"

# NOTE: depth is no longer an argument. The chaincode derives it by walking to the
# human root and returns it. DELEG_FROM is a human sub, so this mints at depth 1.
if invoke_cc delegationchain RecordDelegation \
    "${DELEG_ID}" "${DELEG_FROM}" "${DELEG_TO}" \
    "${DELEG_MAX_DEPTH}" "${DELEG_SCOPE}" \
    "${DELEG_ISSUED}" "${DELEG_EXPIRES}" \
    2>&1 | grep -qE "(Chaincode invoke successful|status:200)"; then
  pass "RecordDelegation id=${DELEG_ID} from=${DELEG_FROM} to=${DELEG_TO}"
else
  fail "RecordDelegation failed"
fi

sleep 2

##############################################################################
# Test 5 — delegationchain: ValidateChain
##############################################################################
echo ""
echo "=== Test 5: delegationchain.ValidateChain ==="
VALIDATE_RESULT=$(query_cc delegationchain ValidateChain "${TEST_DID}" "${DELEG_MAX_DEPTH}")
echo "[INFO] ValidateChain result: ${VALIDATE_RESULT}"

if echo "${VALIDATE_RESULT}" | grep -qiE "(true|valid)"; then
  pass "ValidateChain=true for DID=${TEST_DID} maxDepth=${DELEG_MAX_DEPTH}"
else
  fail "ValidateChain did not return true. Got: ${VALIDATE_RESULT}"
fi

##############################################################################
# Test 6 — revocationmgr: RevokeAgent
##############################################################################
echo ""
echo "=== Test 6: revocationmgr.RevokeAgent ==="
REVOKE_REASON="test-revocation"

if invoke_cc revocationmgr RevokeAgent \
    "${TEST_DID}" "${REVOKE_REASON}" \
    2>&1 | grep -qE "(Chaincode invoke successful|status:200)"; then
  pass "RevokeAgent DID=${TEST_DID} reason=${REVOKE_REASON}"
else
  fail "RevokeAgent failed"
fi

sleep 2

##############################################################################
# Test 7 — revocationmgr: CheckRevocationStatus
##############################################################################
echo ""
echo "=== Test 7: revocationmgr.CheckRevocationStatus ==="
REVOKE_RESULT=$(query_cc revocationmgr CheckRevocationStatus "${TEST_DID}")
echo "[INFO] CheckRevocationStatus result: ${REVOKE_RESULT}"

if echo "${REVOKE_RESULT}" | grep -qiE "(true|revoked)"; then
  pass "CheckRevocationStatus=revoked for DID=${TEST_DID}"
else
  fail "CheckRevocationStatus did not show revoked. Got: ${REVOKE_RESULT}"
fi

##############################################################################
# Summary
##############################################################################
echo ""
echo "============================================"
echo " Integration Test Results"
echo "============================================"
echo " PASS: ${PASS_COUNT}"
echo " FAIL: ${FAIL_COUNT}"
echo "============================================"

if [ "${FAIL_COUNT}" -gt 0 ]; then
  echo "[FAIL] ${FAIL_COUNT} test(s) failed." >&2
  exit 1
else
  echo "[SUCCESS] All ${PASS_COUNT} integration tests passed."
  exit 0
fi

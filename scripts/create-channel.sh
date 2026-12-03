#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# create-channel.sh — Create agent-trust-channel and join all three peers.
# Runs via docker exec into the CLI container.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

CHANNEL_NAME="agent-trust-channel"
CLI="cli"

# Paths as seen from INSIDE the CLI container
PEER_BASE="/opt/gopath/src/github.com/hyperledger/fabric/peer"
ORDERER_CA="${PEER_BASE}/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem"
CHANNEL_TX="${PEER_BASE}/channel-artifacts/${CHANNEL_NAME}.tx"

echo "[INFO] Waiting for CLI container to be ready..."
retries=20
until docker exec "${CLI}" echo "CLI ready" &>/dev/null; do
  retries=$((retries - 1))
  if [ "${retries}" -eq 0 ]; then
    echo "[ERROR] CLI container did not become ready." >&2
    exit 1
  fi
  sleep 3
done

# macOS Docker Desktop VirtioFS bug: bind-mounted files return EDEADLK (resource
# deadlock avoided) when read by the peer binary. Copying via docker cp bypasses
# the bind mount and lets peer read config normally.
echo "[INFO] Copying core.yaml into CLI container (macOS VirtioFS workaround)..."
docker cp "${PROJECT_ROOT}/network/peercfg/core.yaml" "${CLI}:/etc/hyperledger/peercfg/core.yaml"

##############################################################################
# 1. Create channel (SecurityOrg admin is the CLI default)
##############################################################################
echo "[INFO] Creating channel ${CHANNEL_NAME}..."
docker exec "${CLI}" peer channel create \
  -o orderer.example.com:7050 \
  -c "${CHANNEL_NAME}" \
  -f "${CHANNEL_TX}" \
  --outputBlock "${PEER_BASE}/channel-artifacts/${CHANNEL_NAME}.block" \
  --tls \
  --cafile "${ORDERER_CA}"

echo "[INFO] Channel ${CHANNEL_NAME} created."

##############################################################################
# 2. Join SecurityOrg peer (default CLI identity)
##############################################################################
echo "[INFO] Joining peer0.securityorg to ${CHANNEL_NAME}..."
docker exec "${CLI}" peer channel join \
  -b "${PEER_BASE}/channel-artifacts/${CHANNEL_NAME}.block"

echo "[INFO] peer0.securityorg joined."

##############################################################################
# 3. Join BusinessOrg peer
##############################################################################
echo "[INFO] Joining peer0.businessorg to ${CHANNEL_NAME}..."
docker exec \
  -e CORE_PEER_LOCALMSPID=BusinessOrgMSP \
  -e CORE_PEER_ADDRESS=peer0.businessorg.example.com:9051 \
  -e CORE_PEER_TLS_CERT_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.crt" \
  -e CORE_PEER_TLS_KEY_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.key" \
  -e CORE_PEER_TLS_ROOTCERT_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt" \
  -e CORE_PEER_MSPCONFIGPATH="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp" \
  "${CLI}" peer channel join \
  -b "${PEER_BASE}/channel-artifacts/${CHANNEL_NAME}.block"

echo "[INFO] peer0.businessorg joined."

##############################################################################
# 4. Join AuditOrg peer
##############################################################################
echo "[INFO] Joining peer0.auditorg to ${CHANNEL_NAME}..."
docker exec \
  -e CORE_PEER_LOCALMSPID=AuditOrgMSP \
  -e CORE_PEER_ADDRESS=peer0.auditorg.example.com:11051 \
  -e CORE_PEER_TLS_CERT_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.crt" \
  -e CORE_PEER_TLS_KEY_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.key" \
  -e CORE_PEER_TLS_ROOTCERT_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt" \
  -e CORE_PEER_MSPCONFIGPATH="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/users/Admin@auditorg.example.com/msp" \
  "${CLI}" peer channel join \
  -b "${PEER_BASE}/channel-artifacts/${CHANNEL_NAME}.block"

echo "[INFO] peer0.auditorg joined."

##############################################################################
# 5. Update anchor peers
##############################################################################
echo "[INFO] Updating SecurityOrg anchor peer..."
docker exec "${CLI}" peer channel update \
  -o orderer.example.com:7050 \
  -c "${CHANNEL_NAME}" \
  -f "${PEER_BASE}/channel-artifacts/SecurityOrgMSPanchors.tx" \
  --tls \
  --cafile "${ORDERER_CA}"

echo "[INFO] Updating BusinessOrg anchor peer..."
docker exec \
  -e CORE_PEER_LOCALMSPID=BusinessOrgMSP \
  -e CORE_PEER_ADDRESS=peer0.businessorg.example.com:9051 \
  -e CORE_PEER_TLS_CERT_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.crt" \
  -e CORE_PEER_TLS_KEY_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/server.key" \
  -e CORE_PEER_TLS_ROOTCERT_FILE="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt" \
  -e CORE_PEER_MSPCONFIGPATH="${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp" \
  "${CLI}" peer channel update \
  -o orderer.example.com:7050 \
  -c "${CHANNEL_NAME}" \
  -f "${PEER_BASE}/channel-artifacts/BusinessOrgMSPanchors.tx" \
  --tls \
  --cafile "${ORDERER_CA}"

echo "[INFO] Updating AuditOrg anchor peer..."
docker exec \
  -e CORE_PEER_LOCALMSPID=AuditOrgMSP \
  -e CORE_PEER_ADDRESS=peer0.auditorg.example.com:11051 \
  -e CORE_PEER_TLS_CERT_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.crt" \
  -e CORE_PEER_TLS_KEY_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/server.key" \
  -e CORE_PEER_TLS_ROOTCERT_FILE="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt" \
  -e CORE_PEER_MSPCONFIGPATH="${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/users/Admin@auditorg.example.com/msp" \
  "${CLI}" peer channel update \
  -o orderer.example.com:7050 \
  -c "${CHANNEL_NAME}" \
  -f "${PEER_BASE}/channel-artifacts/AuditOrgMSPanchors.tx" \
  --tls \
  --cafile "${ORDERER_CA}"

echo "[INFO] Anchor peer updates complete."
echo "[SUCCESS] Channel ${CHANNEL_NAME} created and all peers joined with anchor peers set."

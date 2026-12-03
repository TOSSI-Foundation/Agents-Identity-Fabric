#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# deploy-cc.sh: install, approve, and commit all three chaincodes via Fabric lifecycle.
# Run once per new network. It is NOT safe to re-run against committed chaincodes:
# approving the same sequence again fails. To upgrade deployed chaincode, raise
# CC_SEQUENCE (and CC_VERSION, which names the package) and run the lifecycle steps
# again; chaincode/README.md describes the procedure.
# All peer commands run inside the CLI container; paths are container-side.
set -euo pipefail

##############################################################################
# 0. Paths and config
##############################################################################
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
export PROJECT_ROOT

NETWORK_DIR="${PROJECT_ROOT}/network"
export FABRIC_CFG_PATH="${NETWORK_DIR}/peercfg"

# Base path as seen from INSIDE the CLI container
PEER_BASE="/opt/gopath/src/github.com/hyperledger/fabric/peer"
# Chaincode source base as seen from INSIDE the CLI container
CC_BASE="/opt/gopath/src/github.com/chaincode"

CHANNEL="agent-trust-channel"
ORDERER="orderer.example.com:7050"
ORDERER_CA="${PEER_BASE}/organizations/ordererOrganizations/example.com/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem"

# Chaincode names
CC_NAMES=("agentregistry" "delegationchain" "revocationmgr")
CC_VERSION="1.0"   # package label suffix; change it when the chaincode code changes
CC_SEQUENCE=1      # must increase by one for every new definition on a live channel

# Per-org config: "domain MSP_ID port cli_tls_ca cli_admin_msp"
# Adding an organization: add its line here and its --peerAddresses and
# --tlsRootCertFiles pair to the commit command below. No endorsement policy is
# passed, so the channel default from network/configtx.yaml applies.
PEER_ORGS=(
  "securityorg.example.com SecurityOrgMSP 7051 ${PEER_BASE}/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt ${PEER_BASE}/organizations/peerOrganizations/securityorg.example.com/users/Admin@securityorg.example.com/msp"
  "businessorg.example.com BusinessOrgMSP 9051 ${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt ${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/users/Admin@businessorg.example.com/msp"
  "auditorg.example.com AuditOrgMSP 11051 ${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt ${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/users/Admin@auditorg.example.com/msp"
)

echo "[INFO] deploy-cc.sh — Agent Identity Fabric chaincode deployment"
echo "[INFO] Channel: ${CHANNEL} | Chaincodes: ${CC_NAMES[*]}"

##############################################################################
# 0b. Copy chaincode source into container (macOS Docker Desktop VirtioFS
#     bind-mounted directories return EDEADLK when read by Go toolchain).
#     Using docker cp instead of the bind mount path is the fix.
##############################################################################
echo "[INFO] Copying chaincode source into CLI container (VirtioFS workaround)..."
docker exec cli mkdir -p /tmp/chaincode
docker cp "${PROJECT_ROOT}/chaincode/agentregistry"   cli:/tmp/chaincode/agentregistry
docker cp "${PROJECT_ROOT}/chaincode/delegationchain" cli:/tmp/chaincode/delegationchain
docker cp "${PROJECT_ROOT}/chaincode/revocationmgr"   cli:/tmp/chaincode/revocationmgr
CC_BASE="/tmp/chaincode"
echo "[INFO] Chaincode source ready at /tmp/chaincode inside CLI."

##############################################################################
# 1. Helper: run peer command as a given org inside the CLI container
##############################################################################
run_as_org() {
  local org_domain=$1 msp_id=$2 port=$3 tls_ca=$4 admin_msp=$5
  shift 5
  docker exec cli env \
    CORE_PEER_LOCALMSPID="${msp_id}" \
    CORE_PEER_ADDRESS="peer0.${org_domain}:${port}" \
    CORE_PEER_TLS_ROOTCERT_FILE="${tls_ca}" \
    CORE_PEER_MSPCONFIGPATH="${admin_msp}" \
    peer "$@"
}

##############################################################################
# 2. Prepare package dir inside CLI container
##############################################################################
docker exec cli mkdir -p /tmp/cc-packages

declare -A CC_PKG_IDS

for CC_NAME in "${CC_NAMES[@]}"; do
  CC_SRC="${CC_BASE}/${CC_NAME}"
  PKG_FILE="/tmp/cc-packages/${CC_NAME}_${CC_VERSION}.tar.gz"

  echo ""
  echo "[INFO] ===== ${CC_NAME} ====="

  # 2a. Package inside CLI container (skip if already packaged)
  if docker exec cli test -f "${PKG_FILE}" 2>/dev/null; then
    echo "[INFO] Package already exists in CLI: ${PKG_FILE}"
  else
    echo "[INFO] Packaging ${CC_NAME} inside CLI container..."
    docker exec cli peer lifecycle chaincode package "${PKG_FILE}" \
      --path "${CC_SRC}" \
      --lang golang \
      --label "${CC_NAME}_${CC_VERSION}"
    echo "[INFO] Packaged → ${PKG_FILE} (inside CLI)"
  fi

  # 2b. Install on each org's peer
  for org_spec in "${PEER_ORGS[@]}"; do
    read -r org_domain msp_id port tls_ca admin_msp <<< "${org_spec}"
    echo "[INFO] Installing ${CC_NAME} on peer0.${org_domain}..."
    run_as_org "${org_domain}" "${msp_id}" "${port}" "${tls_ca}" "${admin_msp}" \
      lifecycle chaincode install "${PKG_FILE}" 2>&1 | grep -E "(successfully|error|Error)" || true
  done

  # 2c. Query installed to get package ID (SecurityOrg peer as reference)
  read -r sd_domain sd_msp sd_port sd_ca sd_admin <<< "${PEER_ORGS[0]}"
  echo "[INFO] Querying installed chaincodes on SecurityOrg peer..."
  PKG_ID=$(run_as_org "${sd_domain}" "${sd_msp}" "${sd_port}" "${sd_ca}" "${sd_admin}" \
    lifecycle chaincode queryinstalled 2>&1 \
    | grep "${CC_NAME}_${CC_VERSION}" \
    | sed 's/.*Package ID: \([^,]*\).*/\1/' | head -1)

  echo "[INFO] Package ID for ${CC_NAME}: ${PKG_ID}"
  CC_PKG_IDS["${CC_NAME}"]="${PKG_ID}"

  # 2d. Approve for each org
  for org_spec in "${PEER_ORGS[@]}"; do
    read -r org_domain msp_id port tls_ca admin_msp <<< "${org_spec}"
    echo "[INFO] Approving ${CC_NAME} for org ${msp_id}..."
    run_as_org "${org_domain}" "${msp_id}" "${port}" "${tls_ca}" "${admin_msp}" \
      lifecycle chaincode approveformyorg \
        --channelID "${CHANNEL}" \
        --name "${CC_NAME}" \
        --version "${CC_VERSION}" \
        --package-id "${CC_PKG_IDS[$CC_NAME]}" \
        --sequence "${CC_SEQUENCE}" \
        --tls \
        --cafile "${ORDERER_CA}" \
        --orderer "${ORDERER}" 2>&1 | tail -2
  done

  # 2e. Check commit readiness
  echo "[INFO] Checking commit readiness for ${CC_NAME}..."
  read -r sd_domain sd_msp sd_port sd_ca sd_admin <<< "${PEER_ORGS[0]}"
  run_as_org "${sd_domain}" "${sd_msp}" "${sd_port}" "${sd_ca}" "${sd_admin}" \
    lifecycle chaincode checkcommitreadiness \
      --channelID "${CHANNEL}" \
      --name "${CC_NAME}" \
      --version "${CC_VERSION}" \
      --sequence "${CC_SEQUENCE}" \
      --tls \
      --cafile "${ORDERER_CA}" \
      --output json 2>&1

  # 2f. Commit
  echo "[INFO] Committing ${CC_NAME} to channel ${CHANNEL}..."
  run_as_org "${sd_domain}" "${sd_msp}" "${sd_port}" "${sd_ca}" "${sd_admin}" \
    lifecycle chaincode commit \
      --channelID "${CHANNEL}" \
      --name "${CC_NAME}" \
      --version "${CC_VERSION}" \
      --sequence "${CC_SEQUENCE}" \
      --tls \
      --cafile "${ORDERER_CA}" \
      --orderer "${ORDERER}" \
      --peerAddresses "peer0.securityorg.example.com:7051" \
        --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt" \
      --peerAddresses "peer0.businessorg.example.com:9051" \
        --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/businessorg.example.com/peers/peer0.businessorg.example.com/tls/ca.crt" \
      --peerAddresses "peer0.auditorg.example.com:11051" \
        --tlsRootCertFiles "${PEER_BASE}/organizations/peerOrganizations/auditorg.example.com/peers/peer0.auditorg.example.com/tls/ca.crt" \
      2>&1 | tail -3

  echo "[INFO] ${CC_NAME} committed successfully."
done

##############################################################################
# 3. Verify all chaincodes are committed
##############################################################################
echo ""
echo "[INFO] Verifying committed chaincodes on channel ${CHANNEL}..."
read -r sd_domain sd_msp sd_port sd_ca sd_admin <<< "${PEER_ORGS[0]}"
run_as_org "${sd_domain}" "${sd_msp}" "${sd_port}" "${sd_ca}" "${sd_admin}" \
  lifecycle chaincode querycommitted --channelID "${CHANNEL}" --output json 2>&1

echo ""
echo "[SUCCESS] All chaincodes deployed: ${CC_NAMES[*]}"
echo "[INFO]    Channel: ${CHANNEL} | Version: ${CC_VERSION} | Sequence: ${CC_SEQUENCE}"
echo "[INFO]    Next: run scripts/integration-test.sh"

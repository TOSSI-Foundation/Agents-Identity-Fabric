#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# network-up.sh — Bring up the Agent Identity Fabric network
# Uses Fabric CA (never cryptogen). Single-node Raft orderer (dev-only).
set -euo pipefail

##############################################################################
# 0. Paths
##############################################################################
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
export PROJECT_ROOT

NETWORK_DIR="${PROJECT_ROOT}/network"
export FABRIC_CFG_PATH="${NETWORK_DIR}"

# shellcheck source=lib-org-perms.sh
source "${SCRIPT_DIR}/lib-org-perms.sh"

echo "[INFO] PROJECT_ROOT=${PROJECT_ROOT}"
echo "[INFO] FABRIC_CFG_PATH=${FABRIC_CFG_PATH}"

##############################################################################
# 1. Check prerequisites
##############################################################################
echo "[INFO] Checking prerequisites..."

if ! command -v docker &>/dev/null; then
  echo "[ERROR] docker not found. Install Docker Desktop and retry." >&2
  exit 1
fi

# Support both 'docker-compose' (v1) and 'docker compose' (v2 plugin)
if command -v docker-compose &>/dev/null; then
  DOCKER_COMPOSE="docker-compose"
elif docker compose version &>/dev/null 2>&1; then
  DOCKER_COMPOSE="docker compose"
else
  echo "[ERROR] Neither docker-compose nor 'docker compose' plugin found." >&2
  exit 1
fi
echo "[INFO] Using compose command: ${DOCKER_COMPOSE}"

if ! command -v fabric-ca-client &>/dev/null; then
  echo "[ERROR] fabric-ca-client not found. Install Fabric CA client v1.5.21 and add to PATH." >&2
  exit 1
fi

if ! command -v configtxgen &>/dev/null; then
  echo "[ERROR] configtxgen not found. Install Fabric tools v2.5.16 and add to PATH." >&2
  exit 1
fi

##############################################################################
# 2. Clean slate for organizations dir (removes generated crypto from a previous
#    run; it does not make this script safe to run against a live network)
##############################################################################
echo "[INFO] Preparing organizations directory..."
mkdir -p "${NETWORK_DIR}/system-genesis-block"
mkdir -p "${NETWORK_DIR}/channel-artifacts"

# Reclaim anything a previous run left root-owned (e.g. a run that predates the
# pre-create below, or one that died between CA startup and teardown). Without
# this the rm -rf and mkdir that follow abort under set -e.
normalize_org_perms "${NETWORK_DIR}/organizations"

# Remove stale crypto if re-running. fabric-ca/ must go too: it holds each CA's
# ca-cert.pem (the root the identities below are issued against) and
# fabric-ca-server.db (the identity registry). Keeping it while wiping every
# issued cert is incoherent — the CA still believes peer0/admin are registered,
# so the register calls in section 4 fail with "Identity 'peer0' is already
# registered", and any cert that did get issued would chain to the previous
# run's root. A real bring-up once had stale material
# here masking a CA bootstrap failure, which is the same hazard.
rm -rf "${NETWORK_DIR}/organizations/peerOrganizations" \
       "${NETWORK_DIR}/organizations/ordererOrganizations" \
       "${NETWORK_DIR}/organizations/fabric-ca"

# Pre-create the CA bind-mount sources BEFORE docker compose runs. If these are
# missing at container start the Docker daemon creates them — and their parent
# network/organizations — as root:root, which makes the peerOrganizations mkdir
# in section 4 fail with "Permission denied". Creating them here as the invoking
# user keeps the whole tree host-owned. See scripts/lib-org-perms.sh for the
# full rationale and the docs that record this bug.
mkdir -p "${NETWORK_DIR}/organizations/fabric-ca/securityorg" \
         "${NETWORK_DIR}/organizations/fabric-ca/businessorg" \
         "${NETWORK_DIR}/organizations/fabric-ca/auditorg"

##############################################################################
# 3. Start CAs
##############################################################################
echo "[INFO] Starting Fabric CAs..."
${DOCKER_COMPOSE} -f "${NETWORK_DIR}/docker-compose-ca.yml" up -d

echo "[INFO] Waiting for CAs to initialise (15s)..."
sleep 15

# The CA servers run as root and have just written ca-cert.pem / tls-cert.pem
# with restrictive modes. Normalize now so the fabric-ca-client enrolls below —
# which run as the host user and read --tls.certfiles — can open them.
normalize_org_perms "${NETWORK_DIR}/organizations"

# Helper: wait until CA TLS cert appears (fabric-ca-server writes it on first boot)
wait_for_ca_tls() {
  local cert_path="$1"
  local label="$2"
  local retries=30
  echo "[INFO] Waiting for ${label} TLS cert at ${cert_path}..."
  until [ -f "${cert_path}" ]; do
    retries=$((retries - 1))
    if [ "${retries}" -eq 0 ]; then
      echo "[ERROR] Timed out waiting for ${label} TLS cert." >&2
      exit 1
    fi
    sleep 2
  done
  echo "[INFO] ${label} TLS cert found."
}

##############################################################################
# 4. Enroll identities — SecurityOrg
#
# Sections 4 to 6 repeat the same steps for each organization: enroll the CA's
# bootstrap admin, write the NodeOUs config, register and enroll peer0 (MSP and
# TLS) and the organization admin. Section 7 enrolls the orderer from the
# SecurityOrg CA. To add an organization, copy one section with its own domain,
# MSP name and CA port, then add its anchor-peer transaction to section 8.
#
# Development credentials, all fixed in this script:
#   - admin:adminpw is each CA's bootstrap admin. It must match `-b admin:adminpw`
#     in network/docker-compose-ca.yml (and CA_ADMIN_SECRET in docker-compose.yml
#     for the SecurityOrg CA). A CA reads that password only when it first creates
#     its database, so change both before the first bring-up.
#   - peer0pw, <org>adminpw, ordererpw and ordereradminpw are one-time enrollment
#     secrets used only below. Change them here for a shared environment.
##############################################################################
echo "[INFO] ===== SecurityOrg ====="

SECURITY_CA_TLS="${NETWORK_DIR}/organizations/fabric-ca/securityorg/tls-cert.pem"
SECURITY_CA_CERT="${NETWORK_DIR}/organizations/fabric-ca/securityorg/ca-cert.pem"
wait_for_ca_tls "${SECURITY_CA_TLS}" "ca_securityorg"

# 4a. Enroll CA admin
export FABRIC_CA_CLIENT_HOME="${NETWORK_DIR}/organizations/peerOrganizations/securityorg.example.com"
mkdir -p "${FABRIC_CA_CLIENT_HOME}"

echo "[INFO] Enrolling SecurityOrg CA admin..."
fabric-ca-client enroll \
  -u https://admin:adminpw@localhost:7054 \
  --caname ca-securityorg \
  --tls.certfiles "${SECURITY_CA_TLS}"

# Write NodeOUs config.yaml
mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp"
cat > "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" <<EOF
NodeOUs:
  Enable: true
  ClientOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: client
  PeerOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: peer
  AdminOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: admin
  OrdererOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: orderer
EOF

# 4b. Register peer0
echo "[INFO] Registering peer0.securityorg..."
fabric-ca-client register \
  --caname ca-securityorg \
  --id.name peer0 \
  --id.secret peer0pw \
  --id.type peer \
  --tls.certfiles "${SECURITY_CA_TLS}"

# 4c. Register org admin
echo "[INFO] Registering SecurityOrg admin user..."
fabric-ca-client register \
  --caname ca-securityorg \
  --id.name securityorgadmin \
  --id.secret securityorgadminpw \
  --id.type admin \
  --tls.certfiles "${SECURITY_CA_TLS}"

# 4d. Enroll peer0
echo "[INFO] Enrolling peer0.securityorg..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com"
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/msp" \
  --csr.hosts peer0.securityorg.example.com \
  --tls.certfiles "${SECURITY_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/msp/config.yaml"

# 4e. Enroll peer0 TLS
echo "[INFO] Enrolling peer0.securityorg TLS..."
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls" \
  --enrollment.profile tls \
  --csr.hosts peer0.securityorg.example.com \
  --csr.hosts localhost \
  --tls.certfiles "${SECURITY_CA_TLS}"

# Rename TLS files to conventional names
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/server.crt"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/keystore/"*_sk \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/server.key"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/tlscacerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.securityorg.example.com/tls/ca.crt"

# 4f. Enroll org admin user
echo "[INFO] Enrolling SecurityOrg admin user..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/users/Admin@securityorg.example.com"
fabric-ca-client enroll \
  -u https://securityorgadmin:securityorgadminpw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/users/Admin@securityorg.example.com/msp" \
  --tls.certfiles "${SECURITY_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/users/Admin@securityorg.example.com/msp/config.yaml"

# Build org-level MSP (signcerts + admincerts + cacerts)
mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/admincerts"
cp "${FABRIC_CA_CLIENT_HOME}/users/Admin@securityorg.example.com/msp/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/msp/admincerts/"

# tlscacerts for org MSP
mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts"
cp "${SECURITY_CA_CERT}" \
   "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts/tlsca.securityorg.example.com-cert.pem"

##############################################################################
# 5. Enroll identities — BusinessOrg
##############################################################################
echo "[INFO] ===== BusinessOrg ====="

BUSINESS_CA_TLS="${NETWORK_DIR}/organizations/fabric-ca/businessorg/tls-cert.pem"
BUSINESS_CA_CERT="${NETWORK_DIR}/organizations/fabric-ca/businessorg/ca-cert.pem"
wait_for_ca_tls "${BUSINESS_CA_TLS}" "ca_businessorg"

export FABRIC_CA_CLIENT_HOME="${NETWORK_DIR}/organizations/peerOrganizations/businessorg.example.com"
mkdir -p "${FABRIC_CA_CLIENT_HOME}"

echo "[INFO] Enrolling BusinessOrg CA admin..."
fabric-ca-client enroll \
  -u https://admin:adminpw@localhost:8054 \
  --caname ca-businessorg \
  --tls.certfiles "${BUSINESS_CA_TLS}"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp"
cat > "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" <<EOF
NodeOUs:
  Enable: true
  ClientOUIdentifier:
    Certificate: cacerts/localhost-8054-ca-businessorg.pem
    OrganizationalUnitIdentifier: client
  PeerOUIdentifier:
    Certificate: cacerts/localhost-8054-ca-businessorg.pem
    OrganizationalUnitIdentifier: peer
  AdminOUIdentifier:
    Certificate: cacerts/localhost-8054-ca-businessorg.pem
    OrganizationalUnitIdentifier: admin
  OrdererOUIdentifier:
    Certificate: cacerts/localhost-8054-ca-businessorg.pem
    OrganizationalUnitIdentifier: orderer
EOF

echo "[INFO] Registering peer0.businessorg..."
fabric-ca-client register \
  --caname ca-businessorg \
  --id.name peer0 \
  --id.secret peer0pw \
  --id.type peer \
  --tls.certfiles "${BUSINESS_CA_TLS}"

echo "[INFO] Registering BusinessOrg admin user..."
fabric-ca-client register \
  --caname ca-businessorg \
  --id.name businessorgadmin \
  --id.secret businessorgadminpw \
  --id.type admin \
  --tls.certfiles "${BUSINESS_CA_TLS}"

echo "[INFO] Enrolling peer0.businessorg..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com"
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:8054 \
  --caname ca-businessorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/msp" \
  --csr.hosts peer0.businessorg.example.com \
  --tls.certfiles "${BUSINESS_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/msp/config.yaml"

echo "[INFO] Enrolling peer0.businessorg TLS..."
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:8054 \
  --caname ca-businessorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls" \
  --enrollment.profile tls \
  --csr.hosts peer0.businessorg.example.com \
  --csr.hosts localhost \
  --tls.certfiles "${BUSINESS_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/server.crt"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/keystore/"*_sk \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/server.key"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/tlscacerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.businessorg.example.com/tls/ca.crt"

echo "[INFO] Enrolling BusinessOrg admin user..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/users/Admin@businessorg.example.com"
fabric-ca-client enroll \
  -u https://businessorgadmin:businessorgadminpw@localhost:8054 \
  --caname ca-businessorg \
  -M "${FABRIC_CA_CLIENT_HOME}/users/Admin@businessorg.example.com/msp" \
  --tls.certfiles "${BUSINESS_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/users/Admin@businessorg.example.com/msp/config.yaml"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/admincerts"
cp "${FABRIC_CA_CLIENT_HOME}/users/Admin@businessorg.example.com/msp/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/msp/admincerts/"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts"
cp "${BUSINESS_CA_CERT}" \
   "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts/tlsca.businessorg.example.com-cert.pem"

##############################################################################
# 6. Enroll identities — AuditOrg
##############################################################################
echo "[INFO] ===== AuditOrg ====="

AUDIT_CA_TLS="${NETWORK_DIR}/organizations/fabric-ca/auditorg/tls-cert.pem"
AUDIT_CA_CERT="${NETWORK_DIR}/organizations/fabric-ca/auditorg/ca-cert.pem"
wait_for_ca_tls "${AUDIT_CA_TLS}" "ca_auditorg"

export FABRIC_CA_CLIENT_HOME="${NETWORK_DIR}/organizations/peerOrganizations/auditorg.example.com"
mkdir -p "${FABRIC_CA_CLIENT_HOME}"

echo "[INFO] Enrolling AuditOrg CA admin..."
fabric-ca-client enroll \
  -u https://admin:adminpw@localhost:9054 \
  --caname ca-auditorg \
  --tls.certfiles "${AUDIT_CA_TLS}"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp"
cat > "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" <<EOF
NodeOUs:
  Enable: true
  ClientOUIdentifier:
    Certificate: cacerts/localhost-9054-ca-auditorg.pem
    OrganizationalUnitIdentifier: client
  PeerOUIdentifier:
    Certificate: cacerts/localhost-9054-ca-auditorg.pem
    OrganizationalUnitIdentifier: peer
  AdminOUIdentifier:
    Certificate: cacerts/localhost-9054-ca-auditorg.pem
    OrganizationalUnitIdentifier: admin
  OrdererOUIdentifier:
    Certificate: cacerts/localhost-9054-ca-auditorg.pem
    OrganizationalUnitIdentifier: orderer
EOF

echo "[INFO] Registering peer0.auditorg..."
fabric-ca-client register \
  --caname ca-auditorg \
  --id.name peer0 \
  --id.secret peer0pw \
  --id.type peer \
  --tls.certfiles "${AUDIT_CA_TLS}"

echo "[INFO] Registering AuditOrg admin user..."
fabric-ca-client register \
  --caname ca-auditorg \
  --id.name auditorgadmin \
  --id.secret auditorgadminpw \
  --id.type admin \
  --tls.certfiles "${AUDIT_CA_TLS}"

echo "[INFO] Enrolling peer0.auditorg..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com"
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:9054 \
  --caname ca-auditorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/msp" \
  --csr.hosts peer0.auditorg.example.com \
  --tls.certfiles "${AUDIT_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/msp/config.yaml"

echo "[INFO] Enrolling peer0.auditorg TLS..."
fabric-ca-client enroll \
  -u https://peer0:peer0pw@localhost:9054 \
  --caname ca-auditorg \
  -M "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls" \
  --enrollment.profile tls \
  --csr.hosts peer0.auditorg.example.com \
  --csr.hosts localhost \
  --tls.certfiles "${AUDIT_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/server.crt"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/keystore/"*_sk \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/server.key"
cp "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/tlscacerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/peers/peer0.auditorg.example.com/tls/ca.crt"

echo "[INFO] Enrolling AuditOrg admin user..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/users/Admin@auditorg.example.com"
fabric-ca-client enroll \
  -u https://auditorgadmin:auditorgadminpw@localhost:9054 \
  --caname ca-auditorg \
  -M "${FABRIC_CA_CLIENT_HOME}/users/Admin@auditorg.example.com/msp" \
  --tls.certfiles "${AUDIT_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/users/Admin@auditorg.example.com/msp/config.yaml"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/admincerts"
cp "${FABRIC_CA_CLIENT_HOME}/users/Admin@auditorg.example.com/msp/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/msp/admincerts/"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts"
cp "${AUDIT_CA_CERT}" \
   "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts/tlsca.auditorg.example.com-cert.pem"

##############################################################################
# 7. Orderer org — enroll from SecurityOrg CA
##############################################################################
echo "[INFO] ===== Orderer Org ====="

export FABRIC_CA_CLIENT_HOME="${NETWORK_DIR}/organizations/ordererOrganizations/example.com"
mkdir -p "${FABRIC_CA_CLIENT_HOME}"

echo "[INFO] Enrolling Orderer org CA admin..."
fabric-ca-client enroll \
  -u https://admin:adminpw@localhost:7054 \
  --caname ca-securityorg \
  --tls.certfiles "${SECURITY_CA_TLS}"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp"
cat > "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" <<EOF
NodeOUs:
  Enable: true
  ClientOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: client
  PeerOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: peer
  AdminOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: admin
  OrdererOUIdentifier:
    Certificate: cacerts/localhost-7054-ca-securityorg.pem
    OrganizationalUnitIdentifier: orderer
EOF

echo "[INFO] Registering orderer identity..."
fabric-ca-client register \
  --caname ca-securityorg \
  --id.name orderer \
  --id.secret ordererpw \
  --id.type orderer \
  --tls.certfiles "${SECURITY_CA_TLS}"

echo "[INFO] Registering orderer admin user..."
fabric-ca-client register \
  --caname ca-securityorg \
  --id.name ordereradmin \
  --id.secret ordereradminpw \
  --id.type admin \
  --tls.certfiles "${SECURITY_CA_TLS}"

echo "[INFO] Enrolling orderer MSP..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com"
fabric-ca-client enroll \
  -u https://orderer:ordererpw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/msp" \
  --csr.hosts orderer.example.com \
  --tls.certfiles "${SECURITY_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/msp/config.yaml"

echo "[INFO] Enrolling orderer TLS..."
fabric-ca-client enroll \
  -u https://orderer:ordererpw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls" \
  --enrollment.profile tls \
  --csr.hosts orderer.example.com \
  --csr.hosts localhost \
  --tls.certfiles "${SECURITY_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/server.crt"
cp "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/keystore/"*_sk \
   "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/server.key"
cp "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/tlscacerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/tls/ca.crt"

# Orderer org-level MSP tlscacerts (needed by configtxgen)
mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts"
cp "${SECURITY_CA_CERT}" \
   "${FABRIC_CA_CLIENT_HOME}/msp/tlscacerts/tlsca.example.com-cert.pem"

# Orderer admin
echo "[INFO] Enrolling orderer admin user..."
mkdir -p "${FABRIC_CA_CLIENT_HOME}/users/Admin@example.com"
fabric-ca-client enroll \
  -u https://ordereradmin:ordereradminpw@localhost:7054 \
  --caname ca-securityorg \
  -M "${FABRIC_CA_CLIENT_HOME}/users/Admin@example.com/msp" \
  --tls.certfiles "${SECURITY_CA_TLS}"

cp "${FABRIC_CA_CLIENT_HOME}/msp/config.yaml" \
   "${FABRIC_CA_CLIENT_HOME}/users/Admin@example.com/msp/config.yaml"

mkdir -p "${FABRIC_CA_CLIENT_HOME}/msp/admincerts"
cp "${FABRIC_CA_CLIENT_HOME}/users/Admin@example.com/msp/signcerts/"*.pem \
   "${FABRIC_CA_CLIENT_HOME}/msp/admincerts/"

# tlscacerts for orderer MSP node
mkdir -p "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/msp/tlscacerts"
cp "${SECURITY_CA_CERT}" \
   "${FABRIC_CA_CLIENT_HOME}/orderers/orderer.example.com/msp/tlscacerts/tlsca.example.com-cert.pem"

##############################################################################
# 8. Generate genesis block and channel tx
##############################################################################
echo "[INFO] Generating genesis block..."
configtxgen \
  -profile AgentTrustGenesis \
  -channelID system-channel \
  -outputBlock "${NETWORK_DIR}/system-genesis-block/genesis.block"

echo "[INFO] Generating channel transaction..."
configtxgen \
  -profile AgentTrustChannel \
  -outputCreateChannelTx "${NETWORK_DIR}/channel-artifacts/agent-trust-channel.tx" \
  -channelID agent-trust-channel

echo "[INFO] Generating anchor peer updates..."
configtxgen \
  -profile AgentTrustChannel \
  -outputAnchorPeersUpdate "${NETWORK_DIR}/channel-artifacts/SecurityOrgMSPanchors.tx" \
  -channelID agent-trust-channel \
  -asOrg SecurityOrgMSP

configtxgen \
  -profile AgentTrustChannel \
  -outputAnchorPeersUpdate "${NETWORK_DIR}/channel-artifacts/BusinessOrgMSPanchors.tx" \
  -channelID agent-trust-channel \
  -asOrg BusinessOrgMSP

configtxgen \
  -profile AgentTrustChannel \
  -outputAnchorPeersUpdate "${NETWORK_DIR}/channel-artifacts/AuditOrgMSPanchors.tx" \
  -channelID agent-trust-channel \
  -asOrg AuditOrgMSP

##############################################################################
# 9. Ensure peercfg directory exists (core.yaml must be present for CLI)
##############################################################################
mkdir -p "${NETWORK_DIR}/peercfg"
# The fabric-tools image ships core.yaml; if running configtxgen locally we
# only need FABRIC_CFG_PATH to point at configtx.yaml. The CLI container
# mounts network/peercfg as /etc/hyperledger/peercfg; if it's empty the peer
# will fall back to the image default, which is fine for dev.

##############################################################################
# 10. Start orderer and peers
##############################################################################
echo "[INFO] Starting orderer and peers..."
${DOCKER_COMPOSE} -f "${NETWORK_DIR}/docker-compose-net.yml" up -d

echo "[INFO] Waiting for peers to start (10s)..."
sleep 10

##############################################################################
# 11. Create channel and join peers
##############################################################################
echo "[INFO] Creating channel and joining peers..."
"${SCRIPT_DIR}/create-channel.sh"

##############################################################################
# 12. Normalize crypto material ownership/modes for the non-root app tier
##############################################################################
# The gateway and mcp-demo containers run non-root and must read the CA trust
# anchor under organizations/fabric-ca/. Folding this in here replaces the
# manual post-fabric-up chmod documented in docs/MTLS_SETUP.md "Troubleshooting"
# — a hazard seen in a real bring-up.
normalize_org_perms "${NETWORK_DIR}/organizations"

echo ""
echo "[SUCCESS] Network is up. Channel: agent-trust-channel"
echo "[SUCCESS] Peers: SecurityOrg=7051 BusinessOrg=9051 AuditOrg=11051"
echo "[SUCCESS] Orderer: orderer.example.com:7050"

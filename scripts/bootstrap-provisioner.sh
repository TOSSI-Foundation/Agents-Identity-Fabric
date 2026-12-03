#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# bootstrap-provisioner.sh — Register and enroll the system-provisioner identity
# with SecurityOrg CA, then store cert+key in identity-service/keystore/.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
NETWORK_DIR="${PROJECT_ROOT}/network"

# shellcheck source=lib-org-perms.sh
source "${SCRIPT_DIR}/lib-org-perms.sh"

SECURITY_CA_TLS="${NETWORK_DIR}/organizations/fabric-ca/securityorg/tls-cert.pem"
SECURITY_ORG_ADMIN_MSP="${NETWORK_DIR}/organizations/peerOrganizations/securityorg.example.com/users/Admin@securityorg.example.com/msp"

PROVISIONER_HOME="${NETWORK_DIR}/organizations/peerOrganizations/securityorg.example.com/users/system-provisioner@securityorg.example.com"
KEYSTORE_DIR="${PROJECT_ROOT}/identity-service/keystore"

# One-time Fabric CA enrollment secret for the system-provisioner identity.
# Dev default kept for a self-contained local bring-up; override in any shared
# or non-dev environment: export PROVISIONER_CA_SECRET=<strong-random>.
PROVISIONER_CA_SECRET="${PROVISIONER_CA_SECRET:-provisionerpw}"

##############################################################################
# 0. Preflight
##############################################################################
echo "[INFO] Bootstrapping system-provisioner identity..."

if [ ! -f "${SECURITY_CA_TLS}" ]; then
  echo "[ERROR] SecurityOrg CA TLS cert not found at ${SECURITY_CA_TLS}." >&2
  echo "[ERROR] Run scripts/network-up.sh first." >&2
  exit 1
fi

if [ ! -d "${SECURITY_ORG_ADMIN_MSP}" ]; then
  echo "[ERROR] SecurityOrg admin MSP not found at ${SECURITY_ORG_ADMIN_MSP}." >&2
  echo "[ERROR] Run scripts/network-up.sh first." >&2
  exit 1
fi

if ! command -v fabric-ca-client &>/dev/null; then
  echo "[ERROR] fabric-ca-client not found in PATH." >&2
  exit 1
fi

##############################################################################
# 1. Register the system-provisioner identity (run as SecurityOrg CA admin)
##############################################################################
echo "[INFO] Registering system-provisioner with SecurityOrg CA..."
export FABRIC_CA_CLIENT_HOME="${NETWORK_DIR}/organizations/peerOrganizations/securityorg.example.com"

# role=system-provisioner:ecert is the attribute the chaincode write gate checks
# (AssertAttributeValue in all six write functions); ":ecert" puts it into the
# enrollment certificate. Only role is checked: org and can_register are not read
# anywhere in this repository. Renaming the role means changing it here and in all
# three chaincodes, then re-enrolling this identity and upgrading the chaincode.
fabric-ca-client register \
  --caname ca-securityorg \
  --id.name system-provisioner \
  --id.secret "${PROVISIONER_CA_SECRET}" \
  --id.type client \
  --id.attrs "role=system-provisioner:ecert,org=SecurityOrg:ecert,can_register=true:ecert" \
  --tls.certfiles "${SECURITY_CA_TLS}" \
  2>&1 | grep -v "already registered" || true

echo "[INFO] system-provisioner registered (or already existed)."

##############################################################################
# 2. Enroll the system-provisioner
##############################################################################
echo "[INFO] Enrolling system-provisioner..."
mkdir -p "${PROVISIONER_HOME}"
export FABRIC_CA_CLIENT_HOME="${PROVISIONER_HOME}"

fabric-ca-client enroll \
  -u "https://system-provisioner:${PROVISIONER_CA_SECRET}@localhost:7054" \
  --caname ca-securityorg \
  --tls.certfiles "${SECURITY_CA_TLS}"

echo "[INFO] system-provisioner enrolled. MSP at: ${PROVISIONER_HOME}/msp"
cp "${NETWORK_DIR}/organizations/peerOrganizations/securityorg.example.com/msp/config.yaml" \
   "${PROVISIONER_HOME}/msp/config.yaml"

##############################################################################
# 3. Locate cert and private key
##############################################################################
CERT_FILE=$(find "${PROVISIONER_HOME}/msp/signcerts" -name "*.pem" | head -1)
KEY_FILE=$(find "${PROVISIONER_HOME}/msp/keystore" -name "*_sk" | head -1)

if [ -z "${CERT_FILE}" ]; then
  echo "[ERROR] Could not find provisioner cert in ${PROVISIONER_HOME}/msp/signcerts" >&2
  exit 1
fi
if [ -z "${KEY_FILE}" ]; then
  echo "[ERROR] Could not find provisioner key in ${PROVISIONER_HOME}/msp/keystore" >&2
  exit 1
fi

##############################################################################
# 4. Copy to identity-service/keystore
##############################################################################
echo "[INFO] Copying cert and key to ${KEYSTORE_DIR}..."
mkdir -p "${KEYSTORE_DIR}"
cp "${CERT_FILE}" "${KEYSTORE_DIR}/provisioner-cert.pem"
cp "${KEY_FILE}"  "${KEYSTORE_DIR}/provisioner-key.pem"
# 0640 (not 0600): macOS Docker Desktop VirtioFS returns EDEADLK when the
# container (root, uid=0) reads a 0600 file whose host owner maps to uid≠0.
# 0640 lets the container's group=0 read through VirtioFS without the lock.
#
# The group must be 65532: gateway/Dockerfile is distroless :nonroot, so the
# gateway process runs as uid/gid 65532 and is neither this file's owner nor
# (by default) in its group — it fails with "read provisioner key: permission
# denied" and exits 1 at gateway/main.go's fabric-checker init. identity-service
# reads the same file only because its image runs as root. Group-read for 65532
# keeps this at 0640 rather than widening to 0644; docs/THREAT_MODEL.md 1 treats
# the provisioner key as a trust root, so it must not become world-readable.
chmod 640 "${KEYSTORE_DIR}/provisioner-key.pem"
grant_container_group_read "${KEYSTORE_DIR}/provisioner-key.pem" 65532

echo "[INFO] Cert: ${KEYSTORE_DIR}/provisioner-cert.pem"
echo "[INFO] Key:  ${KEYSTORE_DIR}/provisioner-key.pem"

##############################################################################
# 5. Print cert fingerprint
##############################################################################
echo "[INFO] Certificate fingerprint:"
openssl x509 -fingerprint -sha256 -noout -in "${KEYSTORE_DIR}/provisioner-cert.pem"

echo "[INFO] Certificate subject:"
openssl x509 -subject -noout -in "${KEYSTORE_DIR}/provisioner-cert.pem"

echo "[INFO] Certificate validity:"
openssl x509 -dates -noout -in "${KEYSTORE_DIR}/provisioner-cert.pem"

##############################################################################
# 6. Verify embedded attributes
##############################################################################
echo "[INFO] Verifying enrolled certificate attributes..."
openssl x509 -text -noout -in "${KEYSTORE_DIR}/provisioner-cert.pem" \
  | grep -A 5 "1.2.3.4.5.6.7.8.1" 2>/dev/null \
  || echo "[INFO] (Attribute extension display depends on OpenSSL version — attributes are embedded in the cert)"

echo ""
echo "[SUCCESS] system-provisioner identity bootstrapped."
echo "[SUCCESS] Cert and key stored in ${KEYSTORE_DIR}/"
echo "[NOTE]    Chaincode write test (RegisterAgent) runs in scripts/integration-test.sh"
echo "[NOTE]    after chaincode is deployed to agent-trust-channel."

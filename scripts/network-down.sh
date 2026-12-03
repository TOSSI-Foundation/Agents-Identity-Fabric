#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# network-down.sh — Tear down the Agent Identity Fabric network.
# Removes all containers, volumes, generated crypto, and artifacts.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
NETWORK_DIR="${PROJECT_ROOT}/network"

# shellcheck source=lib-org-perms.sh
source "${SCRIPT_DIR}/lib-org-perms.sh"

echo "[INFO] Tearing down Agent Identity Fabric network..."

# Support both docker-compose v1 and v2
if command -v docker-compose &>/dev/null; then
  DOCKER_COMPOSE="docker-compose"
elif docker compose version &>/dev/null 2>&1; then
  DOCKER_COMPOSE="docker compose"
else
  echo "[WARN] docker-compose not found; skipping container teardown." >&2
  DOCKER_COMPOSE=""
fi

##############################################################################
# 1. Bring down peers/orderer/cli
##############################################################################
if [ -n "${DOCKER_COMPOSE}" ] && [ -f "${NETWORK_DIR}/docker-compose-net.yml" ]; then
  echo "[INFO] Stopping and removing peer/orderer containers..."
  ${DOCKER_COMPOSE} -f "${NETWORK_DIR}/docker-compose-net.yml" down \
    --volumes \
    --remove-orphans \
    2>/dev/null || true
else
  echo "[INFO] docker-compose-net.yml not found or compose unavailable — skipping."
fi

##############################################################################
# 2. Bring down CAs
##############################################################################
if [ -n "${DOCKER_COMPOSE}" ] && [ -f "${NETWORK_DIR}/docker-compose-ca.yml" ]; then
  echo "[INFO] Stopping and removing CA containers..."
  ${DOCKER_COMPOSE} -f "${NETWORK_DIR}/docker-compose-ca.yml" down \
    --volumes \
    --remove-orphans \
    2>/dev/null || true
else
  echo "[INFO] docker-compose-ca.yml not found or compose unavailable — skipping."
fi

##############################################################################
# 3. Remove generated crypto material
##############################################################################
# Anything the CA containers wrote is root-owned; with set -e the rm below would
# abort the teardown on the first EACCES. Reclaim ownership first.
normalize_org_perms "${NETWORK_DIR}/organizations"

# fabric-ca/ holds each CA's root cert and its fabric-ca-server.db identity
# registry. `docker compose down --volumes` above already discards the CA state
# volumes, so leaving this on disk produces a CA that comes back up with fresh
# state but a registry that still lists peer0/admin — the next network-up.sh
# then fails at "Identity 'peer0' is already registered". Nothing under
# network/organizations is git-tracked, so removing it is safe.
for dir in \
  "${NETWORK_DIR}/organizations/peerOrganizations" \
  "${NETWORK_DIR}/organizations/ordererOrganizations" \
  "${NETWORK_DIR}/organizations/fabric-ca" \
  "${NETWORK_DIR}/system-genesis-block" \
  "${NETWORK_DIR}/channel-artifacts"
do
  if [ -d "${dir}" ]; then
    echo "[INFO] Removing ${dir}..."
    rm -rf "${dir}"
  fi
done

##############################################################################
# 4. Remove any lingering chaincode Docker images created by Fabric
##############################################################################
echo "[INFO] Cleaning up dev chaincode images (if any)..."
docker images --format "{{.Repository}}:{{.Tag}}" \
  | grep -E "^dev-peer" \
  | xargs -r docker rmi -f \
  2>/dev/null || true

##############################################################################
# 5. Remove named Docker network if empty
##############################################################################
if docker network inspect fabric_test &>/dev/null; then
  echo "[INFO] Removing Docker network fabric_test..."
  docker network rm fabric_test 2>/dev/null || true
fi

echo ""
echo "[SUCCESS] Network torn down. All containers, volumes, and crypto material removed."

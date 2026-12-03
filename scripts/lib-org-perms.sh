#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Shared helper: fixes ownership/permissions on network/organizations and
# individual cert/key files after Fabric CA containers (running as root)
# create them, so the non-root gateway container (group 65532) can read them.

_perm_helper_image() {
  local candidate
  for candidate in alpine:latest busybox:latest hyperledger/fabric-ca:1.5.21; do
    if docker image inspect "${candidate}" &>/dev/null; then echo "${candidate}"; return; fi
  done
  echo "alpine:latest"
}

grant_container_group_read() {
  local file="$1" gid="$2"
  [ -f "${file}" ] || return 0

  if ! command -v docker &>/dev/null; then
    echo "[WARN] docker unavailable — leaving ${file} at its current mode." >&2
    return 0
  fi

  local dir base img
  dir="$(cd "$(dirname "${file}")" && pwd)"
  base="$(basename "${file}")"
  img="$(_perm_helper_image)"

  echo "[INFO] Granting gid ${gid} read access to ${file} (0640)..."
  if ! docker run --rm -v "${dir}:/target" "${img}" \
        sh -c "chown :${gid} '/target/${base}' && chmod 640 '/target/${base}'" \
        >/dev/null 2>&1; then
    echo "[WARN] Could not set group ${gid} on ${file}." >&2
    echo "[WARN] Manual fix: sudo chgrp ${gid} ${file} && sudo chmod 640 ${file}" >&2
    return 0
  fi
}

normalize_org_perms() {
  local org_dir="$1"
  [ -d "${org_dir}" ] || return 0

  if ! command -v docker &>/dev/null; then
    echo "[WARN] docker unavailable — skipping ownership normalization of ${org_dir}." >&2
    return 0
  fi

  local img
  img="$(_perm_helper_image)"

  echo "[INFO] Normalizing ownership of ${org_dir} to $(id -u):$(id -g)..."
  if ! docker run --rm -v "${org_dir}:/organizations" "${img}" \
        chown -R "$(id -u):$(id -g)" /organizations >/dev/null 2>&1; then
    echo "[WARN] Could not chown ${org_dir}; subsequent steps may hit EACCES." >&2
    echo "[WARN] Manual fix: sudo chown -R \$(id -u):\$(id -g) ${org_dir}" >&2
    return 0
  fi

  find "${org_dir}" -type d -exec chmod 0755 {} + 2>/dev/null || true
  find "${org_dir}" -type f \
       \( -name '*.pem' -o -name '*.crt' -o -name 'config.yaml' \) \
       ! -path '*/keystore/*' \
       -exec chmod 0644 {} + 2>/dev/null || true

  find "${org_dir}" -type d -name keystore -exec chmod 0700 {} + 2>/dev/null || true
  find "${org_dir}" -type f \
       \( -name '*_sk' -o -name '*.key' -o -path '*/keystore/*' \) \
       -exec chmod 0600 {} + 2>/dev/null || true
}

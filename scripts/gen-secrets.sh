#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# scripts/gen-secrets.sh
# ---------------------------------------------------------------------------
# Self-bootstrap the pre-Keycloak secrets for `make up`.
#
# Generates (only if missing; never overwrites an existing file):
#   - oauth/.env             : KEYCLOAK_ADMIN + KEYCLOAK_ADMIN_PASSWORD (strong random)
#   - identity-service/.env  : WALLET_PASSPHRASE (strong random)
#
# These two files can be generated up front because nothing downstream needs
# the value to match a value held by another already-running component. The
# gateway secret is DIFFERENT: it must match the client secret Keycloak holds,
# so it can only be retrieved AFTER Keycloak is up — see gen-gateway-secret.sh.
#
# Security:
#   - Generated secret values are NEVER echoed to stdout or any log.
#   - Files are written with 0600 perms.
#   - Both files are gitignored (.env pattern); verified at runtime.
#
# Rotating a value: delete the file and run `make app-up` again. Two effects to
# plan for: a new KEYCLOAK_ADMIN_PASSWORD does not change the password stored in
# an existing Keycloak volume, and a new WALLET_PASSPHRASE makes existing wallet
# files under identity-service/wallet unreadable. The TLS material generated
# further down follows the same only-if-missing rule, and its dev certificates
# are valid for 365 days: delete the directory to get new ones.
# ---------------------------------------------------------------------------
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# shellcheck source=lib-org-perms.sh
source "${ROOT}/scripts/lib-org-perms.sh"

OAUTH_ENV="${ROOT}/oauth/.env"
IDENTITY_ENV="${ROOT}/identity-service/.env"

echo "[gen-secrets] Checking pre-Keycloak secrets..."

# ---------------------------------------------------------------------------
# Preconditions
# ---------------------------------------------------------------------------
if ! command -v openssl >/dev/null 2>&1; then
  echo "[gen-secrets] ERROR: 'openssl' is required to generate secrets but was not found on PATH." >&2
  echo "[gen-secrets]        Install openssl and re-run 'make up'." >&2
  exit 1
fi

# rand_secret prints a strong URL-safe random secret to stdout.
# Caller captures it and writes it straight to a file — it is never logged.
rand_secret() {
  # 24 bytes of entropy, base64; strip chars that are awkward in env files.
  openssl rand -base64 24 | tr -d '\n=+/'
}

# write_env_file <path> <var=value...>  — writes 0600, never echoes values.
write_kv_file() {
  local path="$1"; shift
  local dir
  dir="$(dirname "${path}")"
  if [ ! -d "${dir}" ]; then
    echo "[gen-secrets] ERROR: directory '${dir}' does not exist (run from a full checkout)." >&2
    exit 1
  fi
  ( umask 077; : > "${path}" )
  local kv
  for kv in "$@"; do
    printf '%s\n' "${kv}" >> "${path}"
  done
  chmod 600 "${path}"
}

# ---------------------------------------------------------------------------
# oauth/.env  — Keycloak admin credentials
# ---------------------------------------------------------------------------
if [ -f "${OAUTH_ENV}" ]; then
  echo "[gen-secrets] oauth/.env already exists — leaving it untouched."
else
  echo "[gen-secrets] Generating oauth/.env (Keycloak admin credentials)..."
  KC_ADMIN_PASS="$(rand_secret)"
  if [ -z "${KC_ADMIN_PASS}" ]; then
    echo "[gen-secrets] ERROR: failed to generate a Keycloak admin password." >&2
    exit 1
  fi
  write_kv_file "${OAUTH_ENV}" \
    "KEYCLOAK_ADMIN=admin" \
    "KEYCLOAK_ADMIN_PASSWORD=${KC_ADMIN_PASS}"
  unset KC_ADMIN_PASS
  echo "[gen-secrets] Wrote oauth/.env (value not shown)."
fi

# ---------------------------------------------------------------------------
# identity-service/.env  — wallet passphrase
# ---------------------------------------------------------------------------
if [ -f "${IDENTITY_ENV}" ]; then
  echo "[gen-secrets] identity-service/.env already exists — leaving it untouched."
else
  echo "[gen-secrets] Generating identity-service/.env (wallet passphrase)..."
  WALLET_PASS="$(rand_secret)"
  if [ -z "${WALLET_PASS}" ]; then
    echo "[gen-secrets] ERROR: failed to generate a wallet passphrase." >&2
    exit 1
  fi
  write_kv_file "${IDENTITY_ENV}" \
    "WALLET_PASSPHRASE=${WALLET_PASS}"
  unset WALLET_PASS
  echo "[gen-secrets] Wrote identity-service/.env (value not shown)."
fi

# ---------------------------------------------------------------------------
# gateway/tls/  — dev server TLS cert (self-signed, P-256)
# The gateway needs a real TLS cert to run ListenAndServeTLS so the e2e test
# can do real mTLS. In dev we generate a self-signed cert. The cert is in a
# gitignored directory; the e2e test and the SDKs trust gateway/tls/server.crt.
# ---------------------------------------------------------------------------
GATEWAY_TLS_DIR="${ROOT}/gateway/tls"
GATEWAY_TLS_CERT="${GATEWAY_TLS_DIR}/server.crt"
GATEWAY_TLS_KEY="${GATEWAY_TLS_DIR}/server.key"

if [ -f "${GATEWAY_TLS_CERT}" ] && [ -f "${GATEWAY_TLS_KEY}" ]; then
  echo "[gen-secrets] gateway/tls/ already exists — leaving it untouched."
else
  echo "[gen-secrets] Generating gateway dev TLS cert (self-signed P-256)..."
  mkdir -p "${GATEWAY_TLS_DIR}"

  # Include this host's real IP alongside localhost -- additive, not a
  # replacement, so existing host-only consumers are unaffected. Without it,
  # anything reaching the gateway from OUTSIDE this host's own loopback (a
  # Docker container, another machine on the LAN) fails TLS verification
  # with an address mismatch, and the cert has to be regenerated by hand
  # later -- found the hard way in a real deployment, folded in
  # here so nobody hits it again. Best-effort: falls back to localhost-only
  # if no IP can be determined (e.g. no network at build time).
  HOST_IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
  SAN="DNS:localhost,IP:127.0.0.1"
  if [ -n "${HOST_IP}" ]; then
    SAN="${SAN},IP:${HOST_IP}"
  else
    echo "[gen-secrets] WARN: could not determine this host's IP -- gateway cert will only be valid for localhost. Regenerate gateway/tls/ by hand, with a SAN for that address, if you need to reach the gateway from a container or another machine."
  fi

  openssl req -x509 \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "${GATEWAY_TLS_KEY}" \
    -out "${GATEWAY_TLS_CERT}" \
    -days 365 -nodes \
    -subj "/CN=gateway-dev" \
    -addext "subjectAltName=${SAN}" \
    2>/dev/null
  # Group 65532 = the uid/gid the distroless :nonroot gateway image runs as.
  # At 0600 the gateway cannot read its own TLS key and exits on startup. Kept
  # at 0640 rather than the 0644 used for the MCP key below, because this key
  # terminates the operator-facing TLS listener.
  chmod 640 "${GATEWAY_TLS_KEY}"
  grant_container_group_read "${GATEWAY_TLS_KEY}" 65532
  echo "[gen-secrets] Wrote gateway/tls/server.crt + server.key."
fi

# ---------------------------------------------------------------------------
# MCP tool server TLS — the server side of gateway->MCP mutual TLS.
#
# Without this the MCP server accepts any connection that sends the gateway's
# headers, so anything able to reach its port bypasses all five checks. Generated
# automatically here so mTLS is on by default and costs the operator no extra step.
# ---------------------------------------------------------------------------
MCP_TLS_DIR="${ROOT}/mcp-demo/tls"
MCP_TLS_CERT="${MCP_TLS_DIR}/server.crt"
MCP_TLS_KEY="${MCP_TLS_DIR}/server.key"

if [ -f "${MCP_TLS_CERT}" ] && [ -f "${MCP_TLS_KEY}" ]; then
  echo "[gen-secrets] mcp-demo/tls/ already exists — leaving it untouched."
else
  echo "[gen-secrets] Generating mcp-demo dev TLS cert (self-signed P-256)..."
  mkdir -p "${MCP_TLS_DIR}"
  openssl req -x509 \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "${MCP_TLS_KEY}" \
    -out "${MCP_TLS_CERT}" \
    -days 365 -nodes \
    -subj "/CN=mcp-demo" \
    -addext "subjectAltName=DNS:mcp-demo,DNS:localhost,IP:127.0.0.1" \
    2>/dev/null
  # mcp-demo runs as root in its container, so the private key needs no wider access.
  chmod 600 "${MCP_TLS_KEY}"
  echo "[gen-secrets] Wrote mcp-demo/tls/server.crt + server.key."
fi

# ---------------------------------------------------------------------------
# identity-service control-plane mTLS.
#
# identity-service is the most privileged component in the system (it holds the
# provisioner identity that can write to every chaincode). Its API is bound to
# loopback only (127.0.0.1) AND requires a client certificate whose Subject CN is
# on an allowlist. We generate a small dev CA and issue two leaf certs from it:
#   - server.crt/.key  : presented by identity-service (CN=identity-service)
#   - client.crt/.key  : presented by the host-side callers (aif / provision-agents),
#                        CN=system-provisioner (the allowlisted control-plane CN)
#   - client-ca.crt    : the CA, so the server can verify the client cert
# All are self-signed dev material in a gitignored directory. Production must
# replace this with certs from the real Fabric CA.
# ---------------------------------------------------------------------------
ID_TLS_DIR="${ROOT}/identity-service/tls"
ID_SERVER_CRT="${ID_TLS_DIR}/server.crt"
ID_SERVER_KEY="${ID_TLS_DIR}/server.key"
ID_CLIENT_CRT="${ID_TLS_DIR}/client.crt"
ID_CLIENT_KEY="${ID_TLS_DIR}/client.key"
ID_CA_CRT="${ID_TLS_DIR}/client-ca.crt"
ID_CA_KEY="${ID_TLS_DIR}/client-ca.key"
ID_CLIENT_CN="system-provisioner"

if [ -f "${ID_SERVER_CRT}" ] && [ -f "${ID_CLIENT_CRT}" ]; then
  echo "[gen-secrets] identity-service/tls/ already exists — leaving it untouched."
else
  echo "[gen-secrets] Generating identity-service control-plane mTLS (CA + server + client, P-256)..."
  mkdir -p "${ID_TLS_DIR}"

  # 1) Dev CA
  openssl req -x509 \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "${ID_CA_KEY}" -out "${ID_CA_CRT}" \
    -days 365 -nodes -subj "/CN=identity-service-dev-ca" \
    2>/dev/null

  # 2) Server cert (CN=identity-service), valid for loopback names the callers use.
  openssl req -new \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "${ID_SERVER_KEY}" -out "${ID_TLS_DIR}/server.csr" \
    -nodes -subj "/CN=identity-service" 2>/dev/null
  openssl x509 -req \
    -in "${ID_TLS_DIR}/server.csr" \
    -CA "${ID_CA_CRT}" -CAkey "${ID_CA_KEY}" -CAcreateserial \
    -out "${ID_SERVER_CRT}" -days 365 \
    -extfile <(printf 'subjectAltName=DNS:identity-service,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n') \
    2>/dev/null

  # 3) Client cert for the host-side callers (CN must match IDENTITY_ALLOWED_CLIENT_CNS).
  openssl req -new \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "${ID_CLIENT_KEY}" -out "${ID_TLS_DIR}/client.csr" \
    -nodes -subj "/CN=${ID_CLIENT_CN}" 2>/dev/null
  openssl x509 -req \
    -in "${ID_TLS_DIR}/client.csr" \
    -CA "${ID_CA_CRT}" -CAkey "${ID_CA_KEY}" -CAcreateserial \
    -out "${ID_CLIENT_CRT}" -days 365 \
    -extfile <(printf 'extendedKeyUsage=clientAuth\n') \
    2>/dev/null

  rm -f "${ID_TLS_DIR}/server.csr" "${ID_TLS_DIR}/client.csr"
  # Server key is read by the identity-service container (bind-mounted ro); client
  # key is read by host-side aif/provision-agents running as this user. 0600 is fine
  # for both since the container runs as root and the CN pin is the real control.
  chmod 600 "${ID_SERVER_KEY}" "${ID_CLIENT_KEY}" "${ID_CA_KEY}"
  echo "[gen-secrets] Wrote identity-service/tls/ (CA + server + client cert, CN=${ID_CLIENT_CN})."
fi

# ---------------------------------------------------------------------------
# Safety net: refuse to continue if either file is somehow git-tracked.
# ---------------------------------------------------------------------------
if command -v git >/dev/null 2>&1 && git -C "${ROOT}" rev-parse --git-dir >/dev/null 2>&1; then
  for f in "oauth/.env" "identity-service/.env"; do
    if git -C "${ROOT}" ls-files --error-unmatch "${f}" >/dev/null 2>&1; then
      echo "[gen-secrets] ERROR: ${f} is tracked by git — secrets must never be committed." >&2
      echo "[gen-secrets]        Run: git rm --cached ${f}" >&2
      exit 1
    fi
  done
fi

echo "[gen-secrets] Pre-Keycloak secrets ready."

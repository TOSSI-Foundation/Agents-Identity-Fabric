#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# oauth/scripts/bootstrap-keycloak.sh
# ---------------------------------------------------------------------------
# Post-startup Keycloak bootstrap, in six steps (numbered as the script prints them):
#   1. Wait for Keycloak to answer on its management port.
#   2. Log in to the master realm with the admin credentials (kcadm.sh).
#   3. Check the agent-identity realm imported correctly, including gateway-introspect.
#   4. Idempotently create the three e2e fixture clients that
#      scripts/e2e_gateway_test.go authenticates as (e2e-allow, e2e-deny-scope,
#      e2e-revoked), with their scopes and mappers. They are deliberately NOT in
#      realm-export.json, which only declares gateway-introspect (the client the
#      gateway authenticates as for token introspection). They are test-only
#      identities, so `make e2e` owes nothing to any operator-authored agent.
#   5. Print secrets and export lines for those clients (dev/local use).
#   6. Grant realm-management roles to the gateway-introspect service account.
#
# IMPORTANT: This script prints client secrets (for dev/local use only).
#            In production, secrets must be stored in a secrets manager
#            (AWS Secrets Manager, HashiCorp Vault, K8s Secret) and never
#            printed to a terminal.
#
# Security notes:
#   - The admin password reaches the container over docker exec stdin, never on
#     the host command line or in docker inspect. Inside the container it is
#     passed to kcadm.sh as an argument for the length of that one call.
#   - Admin password is NEVER printed or logged anywhere in this script.
#   - Script aborts if run in CI (stdout captured to logs would expose secrets).
#
# Prerequisites:
#   - Keycloak container named 'keycloak' is running
#   - KEYCLOAK_ADMIN and KEYCLOAK_ADMIN_PASSWORD env vars are set
#     (source oauth/.env before running)
#
# Usage:
#   cd <project-root>
#   source oauth/.env
#   bash oauth/scripts/bootstrap-keycloak.sh
# ---------------------------------------------------------------------------

set -euo pipefail

# ---------------------------------------------------------------------------
# SECURITY GUARD: Abort if running in CI to prevent secrets appearing in logs
# ---------------------------------------------------------------------------
if [ -n "${CI:-}" ] || [ -n "${GITHUB_ACTIONS:-}" ] || [ -n "${GITLAB_CI:-}" ] || [ -n "${JENKINS_URL:-}" ]; then
  echo "ERROR: This script must not run in CI/CD pipelines."
  echo "       Client secrets would be captured in CI logs."
  echo "       Use a secrets manager (Vault, AWS SM, K8s Secret) in CI."
  exit 1
fi

# ---------------------------------------------------------------------------
# Config
# ---------------------------------------------------------------------------
KC_CONTAINER="${KC_CONTAINER:-keycloak}"
KC_URL="${KC_URL:-http://localhost:8080}"
REALM="${REALM:-agent-identity}"
ADMIN_USER="${KEYCLOAK_ADMIN:-admin}"
# KEYCLOAK_ADMIN_PASSWORD is intentionally NOT printed anywhere in this script.
# It is read from env once and passed to kcadm.sh via stdin — never echoed.
ADMIN_PASS="${KEYCLOAK_ADMIN_PASSWORD:?ERROR: KEYCLOAK_ADMIN_PASSWORD env var must be set}"

# The three e2e fixture clients scripts/e2e_gateway_test.go drives, and the
# realm-level client-scope each is granted. e2e-allow and e2e-revoked share a
# scope on purpose — e2e-revoked's 401 must come from Fabric revocation, not
# from a scope mismatch, so it needs the SAME grant as e2e-allow before it is
# revoked out from under it mid-test.
E2E_CLIENTS=("e2e-allow" "e2e-deny-scope" "e2e-revoked")
declare -A E2E_SCOPE=(
  ["e2e-allow"]="example_tool"
  ["e2e-deny-scope"]="other_scope"
  ["e2e-revoked"]="example_tool"
)
declare -A E2E_DESCRIPTION=(
  ["e2e-allow"]="e2e fixture: full 5-check pass, expects 200 (scripts/e2e_gateway_test.go)"
  ["e2e-deny-scope"]="e2e fixture: OPA scope mismatch, expects 403 (scripts/e2e_gateway_test.go)"
  ["e2e-revoked"]="e2e fixture: ledger-revoked, expects 401 (scripts/e2e_gateway_test.go)"
)
E2E_SECRET_ENV_VAR=(
  "e2e-allow:E2E_ALLOW_SECRET"
  "e2e-deny-scope:E2E_DENY_SCOPE_SECRET"
  "e2e-revoked:E2E_REVOKED_SECRET"
)

# ---------------------------------------------------------------------------
# LOW-1 FIX: Trap ensures kcadm session token file is always cleaned up,
# even if the script exits early due to an error.
# /tmp/kcadm.config contains a session token (not the admin password).
# ---------------------------------------------------------------------------
cleanup() {
  docker exec -i "${KC_CONTAINER}" rm -f /tmp/kcadm.config 2>/dev/null || true
}
trap cleanup EXIT

# ---------------------------------------------------------------------------
# Helper: run kcadm.sh inside the Keycloak container
# ---------------------------------------------------------------------------
kcadm_cmd() {
  docker exec -i "${KC_CONTAINER}" /opt/keycloak/bin/kcadm.sh "$@"
}

# client_uuid: resolve a client's internal UUID by clientId, or empty string.
client_uuid() {
  kcadm_cmd get clients \
    -r "${REALM}" \
    --query clientId="$1" \
    --fields id \
    --config /tmp/kcadm.config 2>/dev/null \
    | grep -o '"id" : "[^"]*"' | head -1 | grep -o '[a-f0-9-]\{36\}' || true
}

# ---------------------------------------------------------------------------
# Step 1: Wait for Keycloak healthcheck to pass
# ---------------------------------------------------------------------------
echo ""
echo "=== [1/6] Waiting for Keycloak to be ready at ${KC_URL} ==="
MAX_WAIT=180
WAIT_INTERVAL=5
ELAPSED=0

until curl -sf "${KC_URL_MGMT:-http://localhost:9000}/health/ready" > /dev/null 2>&1; do
  if [ "${ELAPSED}" -ge "${MAX_WAIT}" ]; then
    echo "ERROR: Keycloak did not become ready within ${MAX_WAIT} seconds."
    echo "Check: docker logs ${KC_CONTAINER}"
    exit 1
  fi
  echo "  Waiting... (${ELAPSED}s elapsed)"
  sleep "${WAIT_INTERVAL}"
  ELAPSED=$((ELAPSED + WAIT_INTERVAL))
done
echo "  Keycloak is ready."

# ---------------------------------------------------------------------------
# Step 2: Authenticate kcadm to the Keycloak admin API
# MEDIUM-1 FIX: Admin password passed via stdin piping to avoid it appearing
# in process lists or docker inspect output. The approach:
#   1. Write a minimal shell script to a temp file inside the container
#   2. Pipe the password via stdin using `--password -` (stdin flag)
# ---------------------------------------------------------------------------
echo ""
echo "=== [2/6] Authenticating to Keycloak admin API ==="

# Pipe the admin password to kcadm via stdin.
# The ADMIN_PASS variable is never passed as a command-line argument.
# kcadm.sh does not support --password - (stdin) natively in all versions,
# so we use a printf pipe via docker exec stdin instead.
#
# The password appears in:
#   - The parent shell's environment (ADMIN_PASS variable), never in host child args
#   - The stdin pipe to the container, invisible to ps aux on the host
#   - kcadm.sh's --password argument inside the container, for this one call
printf '%s' "${ADMIN_PASS}" | docker exec -i "${KC_CONTAINER}" \
  /bin/sh -c '
    PASS=$(cat)
    /opt/keycloak/bin/kcadm.sh config credentials \
      --server http://localhost:8080 \
      --realm master \
      --user "${KEYCLOAK_ADMIN}" \
      --password "${PASS}" \
      --config /tmp/kcadm.config
  ' 2>/dev/null

echo "  Authenticated as ${ADMIN_USER} (password not logged)."

# ---------------------------------------------------------------------------
# Step 3: Verify realm imported correctly
# ---------------------------------------------------------------------------
echo ""
echo "=== [3/6] Verifying realm '${REALM}' ==="

REALM_CHECK=$(kcadm_cmd get realms/"${REALM}" \
  --config /tmp/kcadm.config \
  --fields id,realm,enabled,accessTokenLifespan 2>/dev/null || echo "ERROR")

if echo "${REALM_CHECK}" | grep -q '"realm" : "agent-identity"'; then
  echo "  Realm 'agent-identity' found and enabled."
  # Parse and show accessTokenLifespan (should be 300 seconds)
  TTL=$(echo "${REALM_CHECK}" | grep -o '"accessTokenLifespan" : [0-9]*' | grep -o '[0-9]*' || echo "unknown")
  echo "  Access token lifespan: ${TTL}s (expected: 300)"
else
  echo "ERROR: Realm '${REALM}' not found or import failed."
  echo "Check: docker logs ${KC_CONTAINER} | grep import"
  exit 1
fi

# Verify the introspection client (declared in realm-export.json) imported.
GW_CHECK=$(kcadm_cmd get clients \
  -r "${REALM}" \
  --query clientId=gateway-introspect \
  --config /tmp/kcadm.config \
  --fields clientId,enabled,serviceAccountsEnabled 2>/dev/null || echo "[]")
if echo "${GW_CHECK}" | grep -q '"clientId" : "gateway-introspect"'; then
  echo "  [OK] gateway-introspect"
else
  echo "  [MISSING] gateway-introspect — check oauth/realm-export.json and restart Keycloak"
fi

# ---------------------------------------------------------------------------
# Step 4: Idempotently create the e2e fixture client-scopes and clients.
# Unlike gateway-introspect, these are NOT declared in realm-export.json —
# they are test-only fixtures for scripts/e2e_gateway_test.go, created here so
# the e2e test does not depend on any operator-authored agent.
# ---------------------------------------------------------------------------
echo ""
echo "=== [4/6] Ensuring e2e fixture client-scopes and clients exist ==="

ensure_client_scope() {
  local scope_name="$1"
  local existing
  existing=$(kcadm_cmd get client-scopes -r "${REALM}" --config /tmp/kcadm.config 2>/dev/null \
    | grep -c "\"name\" : \"${scope_name}\"" || true)
  if [ "${existing}" -gt 0 ]; then
    echo "  [SKIP] client-scope '${scope_name}' already exists"
    return
  fi
  kcadm_cmd create client-scopes -r "${REALM}" --config /tmp/kcadm.config \
    -s name="${scope_name}" \
    -s protocol=openid-connect \
    -s 'attributes={"include.in.token.scope":"true","display.on.consent.screen":"false"}' \
    2>/dev/null \
    && echo "  [OK] client-scope '${scope_name}' created" \
    || echo "  [WARN] client-scope '${scope_name}' creation returned non-zero (may already exist)"
}

ensure_client() {
  local client_id="$1" description="$2" scope_name="$3"
  if [ -n "$(client_uuid "${client_id}")" ]; then
    echo "  [SKIP] client '${client_id}' already exists"
    return
  fi
  local body
  body=$(cat <<JSON
{
  "clientId": "${client_id}",
  "name": "${client_id}",
  "description": "${description}",
  "enabled": true,
  "publicClient": false,
  "clientAuthenticatorType": "client-secret",
  "standardFlowEnabled": false,
  "implicitFlowEnabled": false,
  "directAccessGrantsEnabled": false,
  "serviceAccountsEnabled": true,
  "authorizationServicesEnabled": false,
  "protocol": "openid-connect",
  "bearerOnly": false,
  "consentRequired": false,
  "fullScopeAllowed": false,
  "nodeReRegistrationTimeout": -1,
  "defaultClientScopes": ["${scope_name}"],
  "optionalClientScopes": [],
  "attributes": {
    "dpop_bound_access_tokens": "true",
    "use.refresh.tokens": "false",
    "backchannel.logout.session.required": "false"
  },
  "protocolMappers": [
    {
      "name": "human-sub-mapper",
      "protocol": "openid-connect",
      "protocolMapper": "oidc-usermodel-attribute-mapper",
      "consentRequired": false,
      "config": {
        "userinfo.token.claim": "false",
        "user.attribute": "human_sub",
        "id.token.claim": "false",
        "access.token.claim": "true",
        "claim.name": "human_sub",
        "jsonType.label": "String"
      }
    },
    {
      "name": "actor-claim-mapper",
      "protocol": "openid-connect",
      "protocolMapper": "oidc-hardcoded-claim-mapper",
      "consentRequired": false,
      "config": {
        "claim.value": "{\"sub\":\"${client_id}\"}",
        "userinfo.token.claim": "false",
        "id.token.claim": "false",
        "access.token.claim": "true",
        "claim.name": "act",
        "jsonType.label": "JSON"
      }
    },
    {
      "name": "client-id-mapper",
      "protocol": "openid-connect",
      "protocolMapper": "oidc-usersessionmodel-note-mapper",
      "consentRequired": false,
      "config": {
        "user.session.note": "clientId",
        "id.token.claim": "false",
        "access.token.claim": "true",
        "userinfo.token.claim": "false",
        "claim.name": "client_id",
        "jsonType.label": "String"
      }
    },
    {
      "name": "gateway-audience",
      "protocol": "openid-connect",
      "protocolMapper": "oidc-audience-mapper",
      "consentRequired": false,
      "config": {
        "included.client.audience": "gateway-introspect",
        "id.token.claim": "false",
        "access.token.claim": "true"
      }
    }
  ]
}
JSON
)
  printf '%s' "${body}" | kcadm_cmd create clients -r "${REALM}" --config /tmp/kcadm.config -f - 2>/dev/null \
    && echo "  [OK] client '${client_id}' created" \
    || echo "  [WARN] client '${client_id}' creation returned non-zero (may already exist)"
}

# Unique scope names across the fixture set (example_tool, other_scope).
declare -A SEEN_SCOPES=()
for CLIENT in "${E2E_CLIENTS[@]}"; do
  SCOPE="${E2E_SCOPE[${CLIENT}]}"
  if [ -z "${SEEN_SCOPES[${SCOPE}]:-}" ]; then
    ensure_client_scope "${SCOPE}"
    SEEN_SCOPES[${SCOPE}]=1
  fi
done

for CLIENT in "${E2E_CLIENTS[@]}"; do
  ensure_client "${CLIENT}" "${E2E_DESCRIPTION[${CLIENT}]}" "${E2E_SCOPE[${CLIENT}]}"
done

# ---------------------------------------------------------------------------
# Step 5: Print client secrets (DEV ONLY — never log admin password)
# ---------------------------------------------------------------------------
echo ""
echo "=== [5/6] e2e fixture client secrets (DEV USE ONLY — do not commit or share) ==="
echo ""
echo "  These are the generated client secrets for local development."
echo "  In production: use a secrets manager. Never hardcode."
echo ""

for ENTRY in "${E2E_SECRET_ENV_VAR[@]}"; do
  CLIENT="${ENTRY%%:*}"
  ENV_VAR="${ENTRY##*:}"

  CLIENT_UUID="$(client_uuid "${CLIENT}")"
  if [ -z "${CLIENT_UUID}" ]; then
    echo "  [WARN] Could not find client UUID for ${CLIENT} — skipping"
    continue
  fi

  SECRET=$(kcadm_cmd get clients/"${CLIENT_UUID}"/client-secret \
    -r "${REALM}" \
    --config /tmp/kcadm.config 2>/dev/null | grep -o '"value" : "[^"]*"' | grep -o '"[^"]*"$' | tr -d '"' || echo "COULD_NOT_RETRIEVE")

  echo "  ${CLIENT}: ${SECRET}"
  echo "    export ${ENV_VAR}=${SECRET}"
done

echo ""
echo "  To regenerate a client secret: Keycloak Admin Console (http://localhost:8080/admin),"
echo "  realm agent-identity, Clients, <client>, Credentials, Regenerate."
echo "  Then re-run this script to print the new value and export line."
echo ""

# ---------------------------------------------------------------------------
# Step 6: Grant realm-management roles to gateway-introspect service account
# The gateway uses gateway-introspect only to call the introspection endpoint,
# which authenticates the client and, since Keycloak 26.6.2, requires
# gateway-introspect in the token's audience (the gateway-audience mapper).
# These roles go further: manage-clients lets anyone holding the gateway's
# client secret administer this realm's clients. Review them for production.
# ---------------------------------------------------------------------------
echo ""
echo "=== [6/6] Granting realm-management roles to gateway-introspect service account ==="
GW_UUID="$(client_uuid gateway-introspect)"
RM_UUID="$(client_uuid realm-management)"

if [ -z "${GW_UUID}" ] || [ -z "${RM_UUID}" ]; then
  echo "  [WARN] Could not find gateway-introspect or realm-management UUID — skipping role grants"
else
  SA_ID=$(kcadm_cmd get clients/"${GW_UUID}"/service-account-user \
    -r "${REALM}" \
    --config /tmp/kcadm.config 2>/dev/null | grep -o '"id" : "[^"]*"' | head -1 | grep -o '[a-f0-9-]\{36\}' || echo "")
  if [ -z "${SA_ID}" ]; then
    echo "  [WARN] Could not find gateway-introspect service account user — skipping"
  else
    ROLES="view-clients view-realm view-users manage-clients query-clients"
    for ROLE in ${ROLES}; do
      ROLE_ID=$(kcadm_cmd get clients/"${RM_UUID}"/roles/"${ROLE}" \
        -r "${REALM}" \
        --config /tmp/kcadm.config 2>/dev/null | grep -o '"id" : "[^"]*"' | head -1 | grep -o '[a-f0-9-]\{36\}' || echo "")
      if [ -z "${ROLE_ID}" ]; then
        echo "  [WARN] Role '${ROLE}' not found in realm-management — skipping"
        continue
      fi
      kcadm_cmd add-roles \
        -r "${REALM}" \
        --uusername service-account-gateway-introspect \
        --cclientid realm-management \
        --rolename "${ROLE}" \
        --config /tmp/kcadm.config 2>/dev/null \
        && echo "  [OK] granted ${ROLE}" \
        || echo "  [SKIP] ${ROLE} (already granted or error)"
    done
  fi
fi

# Note: cleanup trap handles /tmp/kcadm.config deletion automatically on exit

echo "=== Bootstrap complete ==="
echo ""
echo "Keycloak admin UI: ${KC_URL}/admin"
echo "Realm OIDC discovery: ${KC_URL}/realms/${REALM}/.well-known/openid-configuration"
echo "Token endpoint: ${KC_URL}/realms/${REALM}/protocol/openid-connect/token"
echo "Introspection endpoint: ${KC_URL}/realms/${REALM}/protocol/openid-connect/token/introspect"

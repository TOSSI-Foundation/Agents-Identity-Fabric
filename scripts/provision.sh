#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# scripts/provision.sh
# ---------------------------------------------------------------------------
# TUI wrapper around cmd/provision-agents.
#
# Usage:
#   bash scripts/provision.sh [--reprovision] [--yes|-y]
#
# Flags:
#   --reprovision  : pass --reprovision to the Go binary (revoke + recreate)
#   --yes | -y     : skip the confirmation prompt
#
# Requires: go, curl, jq (jq only for post-run result display)
# ---------------------------------------------------------------------------
set -euo pipefail

# ─── Colour palette ────────────────────────────────────────────────────────────
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
MAGENTA='\033[0;35m'
BOLD='\033[1m'
DIM='\033[2m'
NC='\033[0m'

# ─── Root detection ────────────────────────────────────────────────────────────
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT}"

# ─── Argument parsing ──────────────────────────────────────────────────────────
OPT_REPROVISION=0
OPT_YES=0

for arg in "$@"; do
  case "${arg}" in
    --reprovision)  OPT_REPROVISION=1 ;;
    --yes|-y)       OPT_YES=1 ;;
    *)
      printf "${RED}[provision]${NC} Unknown flag: %s\n" "${arg}" >&2
      printf "  Usage: bash scripts/provision.sh [--reprovision] [--yes|-y]\n" >&2
      exit 1
      ;;
  esac
done

AGENTS_DIR="${ROOT}/agents"
AGENTS_LABEL="agents/ (your manifests)"

PROVISIONED_DIR="${ROOT}/agents/provisioned"
# identity-service ships behind control-plane mTLS (docker-compose.yml). When the
# client material gen-secrets.sh wrote is present, the preflight must speak HTTPS
# with that client cert, exactly as the provisioner below does -- a plain-HTTP
# probe against the mTLS listener returns 400 and reads as "not healthy".
IDENTITY_URL="http://localhost:8082"
ID_CURL=()
if [ -f "${ROOT}/identity-service/tls/client.crt" ] && [ -f "${ROOT}/identity-service/tls/client.key" ] && [ -f "${ROOT}/identity-service/tls/client-ca.crt" ]; then
  IDENTITY_URL="https://localhost:8082"
  ID_CURL=(--cacert "${ROOT}/identity-service/tls/client-ca.crt" --cert "${ROOT}/identity-service/tls/client.crt" --key "${ROOT}/identity-service/tls/client.key")
fi
KEYCLOAK_URL="http://localhost:8080"
# Keycloak 17+ serves /health/* on the separate management port, not the app
# port — 8080/health/ready returns 404 even when the server is fully up. Same
# default as oauth/scripts/bootstrap-keycloak.sh and scripts/gen-gateway-secret.sh.
# KEYCLOAK_URL above stays on 8080: admin API, token and introspection
# endpoints do live there.
KEYCLOAK_URL_MGMT="${KC_URL_MGMT:-http://localhost:9000}"

# ─── Helpers ───────────────────────────────────────────────────────────────────
info()    { printf "  ${BLUE}→${NC}  %s\n" "$*"; }
ok()      { printf "  ${GREEN}✓${NC}  %s\n" "$*"; }
warn()    { printf "  ${YELLOW}⚠${NC}  %s\n" "$*"; }
fail()    { printf "\n  ${RED}✗${NC}  ${BOLD}%s${NC}\n\n" "$*" >&2; exit 1; }
section() { printf "\n${BOLD}${CYAN}  %s${NC}\n" "$*"; }

# progress_bar <phase> <total> <label>
# Prints a filled/unfilled bar: ████████░░░░░░░░
progress_bar() {
  local phase="$1"
  local total="$2"
  local label="$3"
  local bar_width=32
  local filled=$(( bar_width * phase / total ))
  local empty=$(( bar_width - filled ))
  local bar=""
  local i
  for (( i=0; i<filled; i++ )); do bar="${bar}█"; done
  for (( i=0; i<empty;  i++ )); do bar="${bar}░"; done
  printf "  ${DIM}Phase %d/%d${NC} ${CYAN}%s${NC}  %s\n" \
    "${phase}" "${total}" "${bar}" "${label}"
}

# ─── Banner ────────────────────────────────────────────────────────────────────
print_banner() {
  printf "\n"
  printf "${BOLD}${CYAN}  ╔═══════════════════════════════════════════════════════════════╗${NC}\n"
  printf "${BOLD}${CYAN}  ║                                                               ║${NC}\n"
  printf "${BOLD}${CYAN}  ║${NC}${BOLD}    A G E N T   I D E N T I T Y   F A B R I C               ${BOLD}${CYAN}║${NC}\n"
  printf "${BOLD}${CYAN}  ║${NC}${DIM}    Cryptographic Trust Layer for AI Agents                  ${BOLD}${CYAN}║${NC}\n"
  printf "${BOLD}${CYAN}  ║                                                               ║${NC}\n"
  printf "${BOLD}${CYAN}  ╚═══════════════════════════════════════════════════════════════╝${NC}\n"
  printf "\n"
  printf "  ${BLUE}[PROVISION]${NC}  Issuing X.509 certificates and Keycloak clients.\n"
  printf "  ${DIM}Source: %s${NC}\n\n" "${AGENTS_LABEL}"
}

# ─── Phase tracker ─────────────────────────────────────────────────────────────
print_phases() {
  local current="$1"
  printf "\n"
  progress_bar 1 4 "Pre-flight checks"
  progress_bar 2 4 "Scanning manifests"
  progress_bar 3 4 "Provisioning agents"
  progress_bar 4 4 "Summary"
  printf "\n"
  # Highlight the current phase in green
  case "${current}" in
    1) printf "  ${GREEN}${BOLD}Running: Phase 1 — Pre-flight checks${NC}\n\n" ;;
    2) printf "  ${GREEN}${BOLD}Running: Phase 2 — Scanning manifests${NC}\n\n" ;;
    3) printf "  ${GREEN}${BOLD}Running: Phase 3 — Provisioning agents${NC}\n\n" ;;
    4) printf "  ${GREEN}${BOLD}Running: Phase 4 — Summary${NC}\n\n" ;;
  esac
}

# ─── Phase 1: Pre-flight checks ───────────────────────────────────────────────
preflight() {
  section "Phase 1/4  Pre-flight checks"

  # go binary
  if ! command -v go >/dev/null 2>&1; then
    fail "go is not on PATH.  Install Go >= 1.26 and retry."
  fi
  ok "go found: $(go version | awk '{print $3}')"

  # curl
  if ! command -v curl >/dev/null 2>&1; then
    fail "curl is required for health checks but was not found on PATH."
  fi

  # identity-service
  info "Checking identity-service at ${IDENTITY_URL}/health ..."
  local http_code
  http_code=$(curl -sf -o /dev/null -w "%{http_code}" --max-time 5 "${ID_CURL[@]}" \
    "${IDENTITY_URL}/health" 2>/dev/null) || true
  if [ "${http_code}" != "200" ]; then
    fail "Identity service is not healthy at ${IDENTITY_URL}/health (got HTTP ${http_code:-000}).
        Bring the stack up first:  make up"
  fi
  ok "Identity service is healthy."

  # Keycloak
  info "Checking Keycloak at ${KEYCLOAK_URL_MGMT}/health/ready ..."
  http_code=$(curl -sf -o /dev/null -w "%{http_code}" --max-time 5 \
    "${KEYCLOAK_URL_MGMT}/health/ready" 2>/dev/null) || true
  if [ "${http_code}" != "200" ]; then
    fail "Keycloak is not healthy at ${KEYCLOAK_URL_MGMT}/health/ready (got HTTP ${http_code:-000}).
        Bring the stack up first:  make up"
  fi
  ok "Keycloak is healthy."
}

# ─── Phase 2: Scan manifests ──────────────────────────────────────────────────

# parse_yaml_field <file> <field>
# Extracts a scalar value from a flat YAML file using grep + awk.
# Handles both "field: value" and "field:value" with optional leading spaces.
parse_yaml_field() {
  local file="$1"
  local field="$2"
  grep -E "^[[:space:]]*${field}:[[:space:]]" "${file}" 2>/dev/null \
    | head -1 \
    | awk -F': ' '{sub(/^[[:space:]]+/,"",$2); print $2}' \
    | tr -d '"' \
    | tr -d "'" \
    | tr -d '\r'
}

# parse_scope_summary <file>
# Returns the first scope entry + count of remaining (e.g. "read_docs +2").
parse_scope_summary() {
  local file="$1"
  # Extract lines that are list items under scope: (start with "  - ")
  local scope_lines
  scope_lines=$(awk '
    /^scope:/{found=1;next}
    found && /^[[:space:]]*-[[:space:]]/{print $NF;next}
    found && /^[^[:space:]]/{exit}
  ' "${file}" 2>/dev/null | tr -d '"' | tr -d "'")
  local first
  first=$(printf "%s" "${scope_lines}" | head -1)
  local count
  count=$(printf "%s\n" "${scope_lines}" | grep -c '[^[:space:]]' 2>/dev/null || echo 0)
  local extra=$(( count - 1 ))
  if [ -z "${first}" ]; then
    printf "(none)"
  elif [ "${extra}" -gt 0 ]; then
    printf "%s +%d" "${first}" "${extra}"
  else
    printf "%s" "${first}"
  fi
}

scan_manifests() {
  section "Phase 2/4  Scanning manifests"

  mapfile -t YAML_FILES < <(find "${AGENTS_DIR}" -maxdepth 1 -name "*.yaml" | sort 2>/dev/null || true)

  if [ "${#YAML_FILES[@]}" -eq 0 ]; then
    printf "\n"
    warn "No *.yaml files found in ${AGENTS_DIR}."
    printf "\n"
    printf "  ${DIM}Copy the template to get started:${NC}\n"
    printf "    cp agents/_template.yaml agents/my-agent.yaml\n"
    printf "    # edit agents/my-agent.yaml\n"
    printf "    bash scripts/provision.sh\n\n"
    exit 0
  fi

  local count="${#YAML_FILES[@]}"

  # Print manifest table header
  printf "\n"
  printf "  ${BOLD}┌─────────────────────────────────────────────────────────────────────┐${NC}\n"
  printf "  ${BOLD}│${NC}  AGENTS TO PROVISION%47s${BOLD}│${NC}\n" "${count} found  "
  printf "  ${BOLD}├──────────────────────┬────────────┬────────────────────┬────────────┤${NC}\n"
  printf "  ${BOLD}│${NC}  %-20s${BOLD}│${NC}  %-10s${BOLD}│${NC}  %-18s${BOLD}│${NC}  %-8s  ${BOLD}│${NC}\n" \
    "Name" "Provider" "Scope" "Owner"
  printf "  ${BOLD}├──────────────────────┼────────────┼────────────────────┼────────────┤${NC}\n"

  for f in "${YAML_FILES[@]}"; do
    local name provider scope_summary owner
    name=$(parse_yaml_field "${f}" "name")
    provider=$(parse_yaml_field "${f}" "provider")
    scope_summary=$(parse_scope_summary "${f}")
    owner=$(parse_yaml_field "${f}" "owner")
    # Truncate for column widths
    name="${name:0:20}"
    provider="${provider:0:10}"
    scope_summary="${scope_summary:0:18}"
    owner="${owner:0:10}"
    printf "  ${BOLD}│${NC}  %-20s${BOLD}│${NC}  %-10s${BOLD}│${NC}  %-18s${BOLD}│${NC}  %-10s${BOLD}│${NC}\n" \
      "${name}" "${provider}" "${scope_summary}" "${owner}"
  done

  printf "  ${BOLD}└──────────────────────┴────────────┴────────────────────┴────────────┘${NC}\n"
  printf "\n"
}

# ─── Confirmation prompt ───────────────────────────────────────────────────────
confirm() {
  if [ "${OPT_YES}" -eq 1 ]; then
    return 0
  fi
  local extra=""
  if [ "${OPT_REPROVISION}" -eq 1 ]; then
    extra=" ${YELLOW}(--reprovision: existing agents will be REVOKED and recreated)${NC}"
  fi
  # Without a terminal there is nobody to answer; refuse instead of reporting success.
  if [ ! -t 0 ]; then
    fail "No terminal to confirm provisioning. Re-run with --yes (make provision ARGS=--yes)."
  fi
  printf "  Proceed with provisioning?%b [y/N] " "${extra}"
  local ans
  read -r ans
  case "${ans}" in
    y|Y|yes|YES) return 0 ;;
    *)
      printf "\n  Aborted.\n\n"
      exit 0
      ;;
  esac
}

# ─── Phase 3: Run the Go binary ───────────────────────────────────────────────
run_provision_binary() {
  section "Phase 3/4  Provisioning agents"
  printf "\n"

  # "." not "./cmd/provision-agents/": this repo has no root go.mod (it is a
  # multi-module layout), so `go run` must be invoked from inside the module.
  local go_args=(".")
  # Relative to --root, not absolute: the binary does
  # filepath.Join(*root, *agentsDir) (main.go:178) and its flag default is the
  # relative "agents/". Passing the absolute path doubles the prefix.
  go_args+=("--agents-dir" "${AGENTS_DIR#"${ROOT}/"}/")
  go_args+=("--root" "${ROOT}")
  if [ "${OPT_REPROVISION}" -eq 1 ]; then
    go_args+=("--reprovision")
  fi

  info "Running: go run ${go_args[*]}"
  printf "\n"
  printf "  ${DIM}────────────────────────────────────────────────────────────────────${NC}\n"

  # Control-plane mTLS: if the identity-service dev certs exist (generated by
  # scripts/gen-secrets.sh), point the provisioner at the client cert so it can
  # reach identity-service over loopback mTLS. Absent → the tool falls back to
  # plain HTTP, matching a server without mTLS material.
  ID_TLS="${ROOT}/identity-service/tls"
  if [ -f "${ID_TLS}/client.crt" ] && [ -f "${ID_TLS}/client.key" ] && [ -f "${ID_TLS}/client-ca.crt" ]; then
    export AIF_IDENTITY_URL="https://localhost:8082"
    export AIF_IDENTITY_CLIENT_CERT="${ID_TLS}/client.crt"
    export AIF_IDENTITY_CLIENT_KEY="${ID_TLS}/client.key"
    export AIF_IDENTITY_CA="${ID_TLS}/client-ca.crt"
  fi

  # Run the Go binary; capture its exit code without triggering set -e.
  # Subshell so the cd does not leak into Phase 4. --agents-dir and --root are
  # absolute and the binary joins every output path off --root, so its own cwd
  # does not matter.
  set +e
  (cd "${ROOT}/cmd/provision-agents" && go run "${go_args[@]}")
  GO_EXIT=$?
  set -e

  printf "  ${DIM}────────────────────────────────────────────────────────────────────${NC}\n\n"

  if [ "${GO_EXIT}" -ne 0 ]; then
    fail "Provisioning binary exited with code ${GO_EXIT}.
        Check the output above for the specific error.
        Common causes:
          - Stack not fully up:  make up
          - Keycloak realm not imported yet:  make app-up
          - Invalid manifest field — check agents/*.yaml for typos"
  fi
}

# ─── Phase 4: Post-run result boxes ───────────────────────────────────────────

# usage_snippet <provider>
# Prints provider-specific instructions for using the issued credentials.
usage_snippet() {
  local provider="${1:-custom}"
  case "${provider}" in
    claude)
      printf "  │  ── Usage with Claude ──────────────────────────────────────────  │\n"
      printf "  │  Set AGENT_CERT_PATH and AGENT_KEY_PATH in your MCP client        │\n"
      printf "  │  configuration. Source agent.env for all environment variables.   │\n"
      printf "  │    source agents/provisioned/<name>/agent.env                     │\n"
      ;;
    openai)
      printf "  │  ── Usage with OpenAI ──────────────────────────────────────────  │\n"
      printf "  │  Use cert.pem + key.pem as client TLS credentials in your         │\n"
      printf "  │  OpenAI function-calling HTTP client.                             │\n"
      printf "  │    source agents/provisioned/<name>/agent.env                     │\n"
      ;;
    gemini)
      printf "  │  ── Usage with Gemini ──────────────────────────────────────────  │\n"
      printf "  │  Configure mTLS in your Gemini tool-use HTTP client using the     │\n"
      printf "  │  issued cert + key as client TLS credentials.                     │\n"
      printf "  │    source agents/provisioned/<name>/agent.env                     │\n"
      ;;
    *)
      printf "  │  ── Usage (custom client) ─────────────────────────────────────  │\n"
      printf "  │  Mount agent.crt + agent.key as TLS client credentials in your   │\n"
      printf "  │  HTTP client. Gateway mTLS endpoint: :9090                        │\n"
      printf "  │    source agents/provisioned/<name>/agent.env                     │\n"
      ;;
  esac
}

print_result_boxes() {
  section "Phase 4/4  Summary"
  printf "\n"

  if ! command -v jq >/dev/null 2>&1; then
    warn "jq not found — skipping per-agent result boxes."
    warn "Install jq (brew install jq) to enable full post-provision display."
    printf "\n"
    return
  fi

  if [ ! -d "${PROVISIONED_DIR}" ]; then
    warn "agents/provisioned/ directory does not exist — no agents were provisioned yet."
    printf "\n"
    return
  fi

  local any_found=0

  # Iterate over provisioned agent directories that have an agent.json
  while IFS= read -r -d '' agent_json; do
    local agent_dir
    agent_dir="$(dirname "${agent_json}")"
    local agent_name
    agent_name="$(basename "${agent_dir}")"

    # Only show agents whose source manifest came from the AGENTS_DIR we just processed.
    if [ ! -f "${AGENTS_DIR}/${agent_name}.yaml" ]; then
      continue
    fi

    local did provider scope_raw owner creds_path
    did=$(jq -r '.did // "unknown"' "${agent_json}" 2>/dev/null || echo "unknown")
    provider=$(jq -r '.provider // "custom"' "${agent_json}" 2>/dev/null || echo "custom")
    scope_raw=$(jq -r '.scope // [] | join("  ")' "${agent_json}" 2>/dev/null || echo "")
    owner=$(jq -r '.owner // ""' "${agent_json}" 2>/dev/null || echo "")
    creds_path="agents/provisioned/${agent_name}/"

    # Truncate DID for display
    local did_display="${did:0:54}"

    printf "  ${GREEN}┌────────────────────────────────────────────────────────────────────┐${NC}\n"
    printf "  ${GREEN}│${NC}  ${GREEN}${BOLD}✓${NC}  %-42s  ${DIM}[%s]${NC}%*s${GREEN}│${NC}\n" \
      "${agent_name}" "${provider}" 0 ""
    printf "  ${GREEN}├────────────────────────────────────────────────────────────────────┤${NC}\n"
    printf "  ${GREEN}│${NC}  DID:     %-58s${GREEN}│${NC}\n" "${did_display}"
    printf "  ${GREEN}│${NC}  Scope:   %-58s${GREEN}│${NC}\n" "${scope_raw:0:58}"
    printf "  ${GREEN}│${NC}  Owner:   %-58s${GREEN}│${NC}\n" "${owner:0:58}"
    printf "  ${GREEN}│${NC}  Creds:   %-58s${GREEN}│${NC}\n" "${creds_path}"
    printf "  ${GREEN}│${NC}%68s${GREEN}│${NC}\n" ""
    usage_snippet "${provider}"
    printf "  ${GREEN}└────────────────────────────────────────────────────────────────────┘${NC}\n"
    printf "\n"
    any_found=1
  done < <(find "${PROVISIONED_DIR}" -name "agent.json" -print0 2>/dev/null | sort -z)

  if [ "${any_found}" -eq 0 ]; then
    warn "No provisioned agents found in agents/provisioned/."
  fi
}

# ─── Final summary table ───────────────────────────────────────────────────────
print_final_summary() {
  local succeeded=0
  local skipped=0

  if [ -d "${PROVISIONED_DIR}" ] && command -v jq >/dev/null 2>&1; then
    while IFS= read -r -d '' agent_json; do
      succeeded=$(( succeeded + 1 ))
    done < <(find "${PROVISIONED_DIR}" -name "agent.json" -print0 2>/dev/null | sort -z)
  fi

  printf "  ${BOLD}┌─────────────────────────────────────────────────────────────────┐${NC}\n"
  printf "  ${BOLD}│${NC}  ${BOLD}PROVISION COMPLETE${NC}%47s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}├─────────────────────────────────────────────────────────────────┤${NC}\n"
  printf "  ${BOLD}│${NC}  ${GREEN}✓${NC}  Total provisioned in agents/provisioned/:  %-18s${BOLD}│${NC}\n" \
    "${succeeded} agent(s)"
  printf "  ${BOLD}│${NC}%67s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}│${NC}  ${DIM}Next steps:${NC}%55s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}│${NC}    1. source agents/provisioned/<name>/agent.env%19s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}│${NC}    2. Use AGENT_CLIENT_ID + AGENT_CLIENT_SECRET for DPoP token%5s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}│${NC}    3. Use AGENT_CERT_PATH + AGENT_KEY_PATH for mTLS%16s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}│${NC}    4. Send to gateway:  Authorization: Bearer <token>%13s${BOLD}│${NC}\n" ""
  printf "  ${BOLD}└─────────────────────────────────────────────────────────────────┘${NC}\n"
  printf "\n"
}

# ─── Main ──────────────────────────────────────────────────────────────────────
print_banner
preflight
scan_manifests
confirm
run_provision_binary
print_result_boxes
print_final_summary

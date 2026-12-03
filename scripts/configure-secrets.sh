#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# =============================================================================
#  scripts/configure-secrets.sh  —  Agent Identity Fabric
# =============================================================================
#  Interactive first-time secret configuration.
#
#  Handles three .env files:
#    oauth/.env              — Keycloak admin + demo agent client secrets
#    identity-service/.env   — wallet passphrase
#    gateway/.env            — auto-populated by 'make up'; shown read-only here
#
#  Each file is checked against .gitignore before any write.
#  Existing values are shown masked (first 4 chars + ****).
#  You choose per-file: keep or regenerate.
#
#  Usage
#    bash scripts/configure-secrets.sh
# =============================================================================
set -euo pipefail

# ── Colours ───────────────────────────────────────────────────────────────────
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
BOLD='\033[1m'
DIM='\033[2m'
NC='\033[0m'

# ── Paths ─────────────────────────────────────────────────────────────────────
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

OAUTH_ENV="${ROOT}/oauth/.env"
IDENTITY_ENV="${ROOT}/identity-service/.env"
GATEWAY_ENV="${ROOT}/gateway/.env"

# ── Banner ────────────────────────────────────────────────────────────────────
print_banner() {
  printf "\n"
  printf "${BOLD}${CYAN}  ╔═══════════════════════════════════════════════════════════════╗${NC}\n"
  printf "${BOLD}${CYAN}  ║                                                               ║${NC}\n"
  printf "${BOLD}${CYAN}  ║${NC}${BOLD}    A G E N T   I D E N T I T Y   F A B R I C               ${BOLD}${CYAN}║${NC}\n"
  printf "${BOLD}${CYAN}  ║${NC}${DIM}    Cryptographic Trust Layer for AI Agents                  ${DIM}${BOLD}${CYAN}║${NC}\n"
  printf "${BOLD}${CYAN}  ║                                                               ║${NC}\n"
  printf "${BOLD}${CYAN}  ╚═══════════════════════════════════════════════════════════════╝${NC}\n"
  printf "\n"
  printf "  ${BLUE}[SECRET CONFIGURATOR]${NC}  Walk through first-time .env setup.\n\n"
}

# ── Logging helpers ───────────────────────────────────────────────────────────
log_ok()     { printf "  ${GREEN}✓${NC}  %s\n" "$*"; }
log_fail()   { printf "  ${RED}✗${NC}  %s\n" "$*"; }
log_info()   { printf "  ${BLUE}→${NC}  %s\n" "$*"; }
log_warn()   { printf "  ${YELLOW}⚠${NC}  %s\n" "$*"; }
log_head()   {
  printf "\n"
  printf "  ${BOLD}%s${NC}\n" "$*"
  printf "  %s\n" "$(printf '─%.0s' $(seq 1 60))"
}
log_kv()     {
  # log_kv "KEY" "masked_value"
  printf "      ${DIM}%-38s${NC}  %s\n" "$1" "$2"
}

# ── Mask a secret value ───────────────────────────────────────────────────────
mask() {
  local val="$1"
  if [ -z "$val" ]; then
    printf '%s' "${DIM}(empty)${NC}"
    return
  fi
  if [ "${#val}" -le 4 ]; then
    printf '%s' "****"
    return
  fi
  printf '%s' "${val:0:4}****"
}

# ── Random secret generation ──────────────────────────────────────────────────
# Outputs 32 URL-safe chars via openssl; never printed to screen by callers
rand_secret() {
  openssl rand -base64 32 | tr -d '\n=+/' | cut -c1-32
}

# ── Read a value from an .env file ───────────────────────────────────────────
env_get() {
  local file="$1" key="$2"
  [ -f "$file" ] || { echo ""; return; }
  grep -E "^${key}=" "$file" 2>/dev/null | head -1 | cut -d'=' -f2- || echo ""
}

# ── Write key=value pairs to a file (0600, never echoes values) ──────────────
write_env() {
  local path="$1"; shift
  local dir
  dir="$(dirname "${path}")"
  if [ ! -d "$dir" ]; then
    printf "${RED}  ERROR: directory '%s' does not exist.${NC}\n" "$dir" >&2
    exit 1
  fi
  ( umask 177; : > "${path}" )
  local kv
  for kv in "$@"; do
    printf '%s\n' "${kv}" >> "${path}"
  done
  chmod 600 "${path}"
}

# ── Safety: refuse to write a file that git would track ──────────────────────
assert_gitignored() {
  local file="$1"
  # Relative path from repo root (for the check-ignore call)
  local rel="${file#${ROOT}/}"

  if ! command -v git >/dev/null 2>&1; then
    log_warn "git not found — cannot verify gitignore status of ${rel}. Proceeding."
    return
  fi
  if ! git -C "${ROOT}" rev-parse --git-dir >/dev/null 2>&1; then
    log_warn "Not inside a git repo — cannot verify gitignore for ${rel}. Proceeding."
    return
  fi
  if ! git -C "${ROOT}" check-ignore -q "${rel}" 2>/dev/null; then
    printf "\n${RED}"
    printf "  ╔═══════════════════════════════════════════════════════════╗\n"
    printf "  ║  SAFETY ABORT                                             ║\n"
    printf "  ║  %s is NOT gitignored.\n" "${rel}"
    printf "  ║  Writing secrets here would commit them to git history.   ║\n"
    printf "  ╚═══════════════════════════════════════════════════════════╝\n"
    printf "${NC}\n"
    printf "  Add it to .gitignore first:  echo '%s' >> .gitignore\n" "${rel}"
    printf "\n"
    exit 1
  fi
}

# ── Interactive yes/no prompt ─────────────────────────────────────────────────
ask_yn() {
  # Returns 0 for yes, 1 for no
  local prompt="$1" default="${2:-n}"
  local yn_hint
  if [ "$default" = "y" ]; then yn_hint="Y/n"; else yn_hint="y/N"; fi
  local answer
  while true; do
    printf "  ${YELLOW}?${NC}  %s [%s]: " "$prompt" "$yn_hint"
    read -r answer || answer="$default"
    answer="${answer:-$default}"
    case "$answer" in
      [Yy]|[Yy][Ee][Ss]) return 0 ;;
      [Nn]|[Nn][Oo]|"")  return 1 ;;
      *) printf "  Please type y or n.\n" ;;
    esac
  done
}

# ─────────────────────────────────────────────────────────────────────────────
#  Group 1 — oauth/.env
#  Variables: KEYCLOAK_ADMIN, KEYCLOAK_ADMIN_PASSWORD,
#             KEYCLOAK_CLIENT_SECRET_{FINANCE,RESEARCH,OPS,PARTNER}
#  The four KEYCLOAK_CLIENT_SECRET_* values are placeholders: nothing in this
#  repository reads them. Agent client secrets come from Keycloak at provisioning.
# ─────────────────────────────────────────────────────────────────────────────
WRITTEN_FILES=()
KEPT_KEYS=()

configure_oauth() {
  log_head "Group 1 of 3 — oauth/.env   (Keycloak admin + demo agent secrets)"

  local exists=false
  if [ -f "${OAUTH_ENV}" ] && [ -s "${OAUTH_ENV}" ]; then
    exists=true
  fi

  if $exists; then
    printf "\n  ${BOLD}Current values (masked):${NC}\n"
    for key in KEYCLOAK_ADMIN KEYCLOAK_ADMIN_PASSWORD \
               KEYCLOAK_CLIENT_SECRET_FINANCE KEYCLOAK_CLIENT_SECRET_RESEARCH \
               KEYCLOAK_CLIENT_SECRET_OPS KEYCLOAK_CLIENT_SECRET_PARTNER; do
      local val
      val=$(env_get "${OAUTH_ENV}" "${key}")
      if [ -n "$val" ]; then
        log_kv "${key}" "$(mask "$val")"
      else
        log_kv "${key}" "${DIM}(not set)${NC}"
      fi
    done
    printf "\n"

    if ! ask_yn "Regenerate oauth/.env with new random secrets?" "n"; then
      log_info "Keeping existing oauth/.env."
      KEPT_KEYS+=("oauth/.env  (KEYCLOAK_ADMIN_PASSWORD + demo client secrets)")
      return
    fi
  fi

  assert_gitignored "${OAUTH_ENV}"

  log_info "Generating secrets..."
  local kc_admin_pass finance research ops partner
  kc_admin_pass="$(rand_secret)"
  finance="$(rand_secret)"
  research="$(rand_secret)"
  ops="$(rand_secret)"
  partner="$(rand_secret)"

  write_env "${OAUTH_ENV}" \
    "KEYCLOAK_ADMIN=admin" \
    "KEYCLOAK_ADMIN_PASSWORD=${kc_admin_pass}" \
    "KEYCLOAK_CLIENT_SECRET_FINANCE=${finance}" \
    "KEYCLOAK_CLIENT_SECRET_RESEARCH=${research}" \
    "KEYCLOAK_CLIENT_SECRET_OPS=${ops}" \
    "KEYCLOAK_CLIENT_SECRET_PARTNER=${partner}"

  unset kc_admin_pass finance research ops partner

  log_ok "Wrote oauth/.env  (perms: 600, values not shown)"
  printf "  ${DIM}  Note: KEYCLOAK_CLIENT_SECRET_* are placeholders that nothing reads.\n"
  printf "        Agent client secrets are created by Keycloak during provisioning.${NC}\n"
  WRITTEN_FILES+=("${OAUTH_ENV}")
}

# ─────────────────────────────────────────────────────────────────────────────
#  Group 2 — identity-service/.env
#  Variables: WALLET_PASSPHRASE
# ─────────────────────────────────────────────────────────────────────────────
configure_identity() {
  log_head "Group 2 of 3 — identity-service/.env   (wallet passphrase)"

  local exists=false
  if [ -f "${IDENTITY_ENV}" ] && [ -s "${IDENTITY_ENV}" ]; then
    exists=true
  fi

  if $exists; then
    printf "\n  ${BOLD}Current values (masked):${NC}\n"
    local val
    val=$(env_get "${IDENTITY_ENV}" "WALLET_PASSPHRASE")
    if [ -n "$val" ]; then
      log_kv "WALLET_PASSPHRASE" "$(mask "$val")"
    else
      log_kv "WALLET_PASSPHRASE" "${DIM}(not set)${NC}"
    fi
    printf "\n"
    printf "  ${YELLOW}⚠${NC}  ${BOLD}Regenerating the wallet passphrase makes existing encrypted wallets\n"
    printf "     unreadable.${NC} Only do this on a fresh setup or after 'make reset'.\n\n"

    if ! ask_yn "Regenerate identity-service/.env with a new passphrase?" "n"; then
      log_info "Keeping existing identity-service/.env."
      KEPT_KEYS+=("identity-service/.env  (WALLET_PASSPHRASE)")
      return
    fi
  fi

  assert_gitignored "${IDENTITY_ENV}"

  log_info "Generating wallet passphrase..."
  local passphrase
  passphrase="$(rand_secret)"

  write_env "${IDENTITY_ENV}" \
    "WALLET_PASSPHRASE=${passphrase}"

  unset passphrase

  log_ok "Wrote identity-service/.env  (perms: 600, value not shown)"
  WRITTEN_FILES+=("${IDENTITY_ENV}")
}

# ─────────────────────────────────────────────────────────────────────────────
#  Group 3 — gateway/.env
#  KEYCLOAK_GATEWAY_SECRET is auto-retrieved from Keycloak by gen-gateway-secret.sh
#  during 'make up'. This section is informational only.
# ─────────────────────────────────────────────────────────────────────────────
configure_gateway() {
  log_head "Group 3 of 3 — gateway/.env   (Keycloak introspection secret)"

  local exists=false
  if [ -f "${GATEWAY_ENV}" ] && [ -s "${GATEWAY_ENV}" ]; then
    exists=true
  fi

  if $exists; then
    printf "\n  ${BOLD}Current values (masked):${NC}\n"
    local val
    val=$(env_get "${GATEWAY_ENV}" "KEYCLOAK_GATEWAY_SECRET")
    if [ -n "$val" ]; then
      log_kv "KEYCLOAK_GATEWAY_SECRET" "$(mask "$val")"
    else
      log_kv "KEYCLOAK_GATEWAY_SECRET" "${DIM}(not set)${NC}"
    fi
    printf "\n"
  fi

  printf "  ${BLUE}→${NC}  ${BOLD}KEYCLOAK_GATEWAY_SECRET${NC} is auto-populated by ${BOLD}make up${NC}.\n"
  printf "     It is retrieved directly from Keycloak after it boots\n"
  printf "     (see scripts/gen-gateway-secret.sh).\n"
  printf "     You do not need to set it manually here.\n\n"

  if $exists; then
    printf "  ${DIM}  'make app-up' rewrites gateway/.env from the secret Keycloak holds.\n"
    printf "     To rotate it, regenerate the gateway-introspect secret in the Keycloak\n"
    printf "     Admin Console (Clients, gateway-introspect, Credentials), then run make app-up.\n${NC}\n"
  fi
}

# ─────────────────────────────────────────────────────────────────────────────
#  Summary
# ─────────────────────────────────────────────────────────────────────────────
print_summary() {
  log_head "Setup Complete"

  if [ "${#WRITTEN_FILES[@]}" -gt 0 ]; then
    printf "\n  ${GREEN}${BOLD}Files written:${NC}\n"
    local f
    for f in "${WRITTEN_FILES[@]}"; do
      printf "    ${GREEN}✓${NC}  %s\n" "$f"
    done
  fi

  if [ "${#KEPT_KEYS[@]}" -gt 0 ]; then
    printf "\n  ${BLUE}Values kept from previous configuration:${NC}\n"
    local k
    for k in "${KEPT_KEYS[@]}"; do
      printf "    ${BLUE}→${NC}  %s\n" "$k"
    done
  fi

  printf "\n"
  printf "${YELLOW}"
  printf "  ╔══════════════════════════════════════════════════════════════╗\n"
  printf "  ║  IMPORTANT — Back up your .env files!                       ║\n"
  printf "  ║                                                              ║\n"
  printf "  ║  These files are NOT committed to git and cannot be         ║\n"
  printf "  ║  recovered if lost. Store them in a password manager or     ║\n"
  printf "  ║  secrets vault (e.g. 1Password, Vault, AWS Secrets Manager).║\n"
  printf "  ╚══════════════════════════════════════════════════════════════╝\n"
  printf "${NC}\n"

  printf "  Locations to back up:\n"
  printf "    ${DIM}oauth/.env${NC}\n"
  printf "    ${DIM}identity-service/.env${NC}\n"
  printf "    ${DIM}gateway/.env${NC}  (after 'make up' creates it)\n"
  printf "\n"
  printf "  ${GREEN}${BOLD}Next step:  make up${NC}  — to start the full stack.\n\n"
}

# ── Preflight checks ─────────────────────────────────────────────────────────
preflight() {
  if ! command -v openssl >/dev/null 2>&1; then
    printf "${RED}  ✗ 'openssl' is required to generate secrets but was not found.${NC}\n"
    printf "  Run 'bash scripts/install-prereqs.sh' first.\n\n"
    exit 1
  fi
}

# ── Main ──────────────────────────────────────────────────────────────────────
main() {
  print_banner
  preflight
  configure_oauth
  configure_identity
  configure_gateway
  print_summary
}

main "$@"

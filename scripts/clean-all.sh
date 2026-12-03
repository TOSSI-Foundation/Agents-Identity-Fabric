#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# =============================================================================
# scripts/clean-all.sh — Nuclear reset for Agent Identity Fabric
#
# Removes every generated/runtime artifact. Never deletes git-tracked source.
#
# Usage:
#   bash scripts/clean-all.sh           # interactive prompt for .env removal
#   bash scripts/clean-all.sh --confirm # skip prompts (used by make clean-hard)
#   bash scripts/clean-all.sh --images  # also remove Docker images (~2 GB)
# =============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT"

# shellcheck source=lib-org-perms.sh
source "$SCRIPT_DIR/lib-org-perms.sh"

# ---------------------------------------------------------------------------
# Flags
# ---------------------------------------------------------------------------
CONFIRM=false
REMOVE_IMAGES=false
for arg in "$@"; do
  case "$arg" in
    --confirm) CONFIRM=true ;;
    --images)  REMOVE_IMAGES=true ;;
    *) printf 'Unknown flag: %s\n' "$arg" >&2; exit 1 ;;
  esac
done

# ---------------------------------------------------------------------------
# Counters
# ---------------------------------------------------------------------------
N_CONTAINERS=0
N_VOLUMES=0
N_CRYPTO=0
N_AGENTS=0
N_SECRETS=0
N_BINARIES=0

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

# is_tracked: returns 0 if the file is tracked by git, non-zero otherwise
is_tracked() {
  local rel="${1#$ROOT/}"
  git -C "$ROOT" ls-files --error-unmatch "$rel" >/dev/null 2>&1
}

# safe_rm: delete one file only if it is not git-tracked; skip silently if tracked
safe_rm() {
  local f="$1"
  [[ -f "$f" ]] || return 0
  is_tracked "$f" && return 0
  printf '  rm %s\n' "$f"
  rm -f "$f"
}

# ---------------------------------------------------------------------------
# Non-interactive banner
# ---------------------------------------------------------------------------
if $CONFIRM; then
  printf '\n'
  printf '!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n'
  printf '!  NON-INTERACTIVE MODE (--confirm flag): deleting without prompts  !\n'
  printf '!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n'
  printf '\n'
fi

# ===========================================================================
# [1/7] Docker containers
# ===========================================================================
printf '\n=== [1/7] Stopping containers ===\n'
N_CONTAINERS=$(docker ps -q 2>/dev/null | wc -l | tr -d ' ') || N_CONTAINERS=0

for cf in \
  "network/docker-compose-ca.yml" \
  "network/docker-compose-net.yml" \
  "docker-compose.yml"; do
  if [[ -f "$ROOT/$cf" ]]; then
    printf '  docker compose -f %s down --volumes --remove-orphans\n' "$cf"
    docker compose -f "$ROOT/$cf" down --volumes --remove-orphans 2>/dev/null || true
  fi
done

# ===========================================================================
# [2/7] Named volumes (belt-and-suspenders after compose down)
# ===========================================================================
printf '\n=== [2/7] Removing named volumes ===\n'

while IFS= read -r vol; do
  case "$vol" in
    agent-identity-fabric_keycloak_data|network_ca_*|network_orderer.*|network_peer0.*)
      printf '  docker volume rm %s\n' "$vol"
      docker volume rm "$vol" 2>/dev/null && N_VOLUMES=$((N_VOLUMES + 1)) || true
      ;;
  esac
done < <(docker volume ls -q 2>/dev/null || true)

# ===========================================================================
# [3/7] Docker images (opt-in via --images)
# ===========================================================================
printf '\n=== [3/7] Docker images ===\n'

if $REMOVE_IMAGES; then
  printf '  WARNING: This will require re-pulling ~2 GB of images on next make up.\n'
  while IFS= read -r img; do
    printf '  docker rmi %s\n' "$img"
    docker rmi "$img" 2>/dev/null || true
  done < <(docker images --format '{{.Repository}}:{{.Tag}}' 2>/dev/null \
            | grep -E '^(hyperledger/fabric|quay\.io/keycloak/keycloak|agent-identity-fabric)' \
            || true)
else
  printf '  (skipped — pass --images to also remove ~2 GB of Docker images)\n'
fi

# ===========================================================================
# [4/7] Fabric crypto + generated network artifacts
# ===========================================================================
printf '\n=== [4/7] Fabric crypto + network artifacts ===\n'

# network/organizations/ — walk file-by-file to preserve tracked CA configs
if [[ -d "$ROOT/network/organizations" ]]; then
  # CA-container-written files are root-owned. Under `set -e` the unguarded
  # `rm -f` in the walk below aborts the whole script on the first EACCES,
  # silently skipping steps [5/7]–[7/7]. Reclaim ownership before walking.
  normalize_org_perms "$ROOT/network/organizations"
  printf '  Walking network/organizations/ (keeping tracked fabric-ca configs)...\n'
  _crypto_before=$N_CRYPTO
  while IFS= read -r -d '' f; do
    if ! is_tracked "$f"; then
      rm -f "$f"
      N_CRYPTO=$((N_CRYPTO + 1))
    fi
  done < <(find "$ROOT/network/organizations" -type f -print0 2>/dev/null)
  find "$ROOT/network/organizations" -type d -empty -delete 2>/dev/null || true
  printf '    removed %d file(s)\n' "$((N_CRYPTO - _crypto_before))"
fi

# Fully-generated directories (nothing tracked inside)
for d in \
  "$ROOT/network/system-genesis-block" \
  "$ROOT/network/channel-artifacts" \
  "$ROOT/network/cc-packages" \
  "$ROOT/bin" \
  "$ROOT/config"; do
  if [[ -d "$d" ]]; then
    cnt=$(find "$d" -type f 2>/dev/null | wc -l | tr -d ' ')
    printf '  rm -rf %s  (%d files)\n' "${d#$ROOT/}" "$cnt"
    rm -rf "$d"
    N_CRYPTO=$((N_CRYPTO + cnt))
  fi
done

# Stray .block / .tx files
while IFS= read -r -d '' f; do
  safe_rm "$f"
  N_CRYPTO=$((N_CRYPTO + 1))
done < <(find "$ROOT" -maxdepth 6 \( -name "*.block" -o -name "*.tx" \) \
          -not -path "$ROOT/.git/*" -print0 2>/dev/null)

# ===========================================================================
# [5/7] Identity material
# ===========================================================================
printf '\n=== [5/7] Identity material ===\n'

for d in \
  "$ROOT/identity-service/keystore" \
  "$ROOT/identity-service/wallet" \
  "$ROOT/agents/provisioned"; do
  if [[ -d "$d" ]]; then
    cnt=$(find "$d" -type f 2>/dev/null | wc -l | tr -d ' ')
    printf '  rm -rf %s  (%d files)\n' "${d#$ROOT/}" "$cnt"
    rm -rf "$d"
    N_AGENTS=$((N_AGENTS + cnt))
  fi
done

# gateway/tls/ (generated dev cert — covered by .gitignore but remove explicitly)
if [[ -d "$ROOT/gateway/tls" ]]; then
  cnt=$(find "$ROOT/gateway/tls" -type f 2>/dev/null | wc -l | tr -d ' ')
  printf '  rm -rf gateway/tls  (%d files)\n' "$cnt"
  rm -rf "$ROOT/gateway/tls"
fi

# ===========================================================================
# [6/7] Generated .env secrets
# ===========================================================================
printf '\n=== [6/7] Generated secrets (.env files) ===\n'

ENV_FILES=(
  "$ROOT/oauth/.env"
  "$ROOT/gateway/.env"
  "$ROOT/identity-service/.env"
)

EXISTING_ENVS=()
for f in "${ENV_FILES[@]}"; do
  [[ -f "$f" ]] && EXISTING_ENVS+=("$f")
done

if [[ ${#EXISTING_ENVS[@]} -gt 0 ]]; then
  printf '\n'
  printf '  WARNING: This will remove all generated secrets.\n'
  printf "           Run 'make setup' to generate new ones before 'make up'.\n"
  printf '\n'
  printf '  Files to remove:\n'
  for f in "${EXISTING_ENVS[@]}"; do
    printf '    %s\n' "${f#$ROOT/}"
  done
  printf '\n'

  PROCEED=false
  if $CONFIRM; then
    PROCEED=true
  else
    read -r -p "  Remove secrets? [y/N] " _answer
    [[ "${_answer,,}" == "y" ]] && PROCEED=true
  fi

  if $PROCEED; then
    for f in "${EXISTING_ENVS[@]}"; do
      safe_rm "$f"
      N_SECRETS=$((N_SECRETS + 1))
    done
    printf '  Secrets removed.\n'
  else
    printf '  Secrets kept.\n'
  fi
else
  printf '  No .env files found.\n'
fi

# ===========================================================================
# [7/7] Binaries, LaTeX artifacts, temp files
# ===========================================================================
printf '\n=== [7/7] Binaries + misc artifacts ===\n'

# Go service binaries — derive name from module path basename
for svc_dir in \
  "$ROOT/identity-service" \
  "$ROOT/gateway" \
  "$ROOT/mcp-demo" \
  "$ROOT/cmd/provision-agents" \
  "$ROOT/chaincode/agentregistry" \
  "$ROOT/chaincode/delegationchain" \
  "$ROOT/chaincode/revocationmgr"; do
  gomod="$svc_dir/go.mod"
  if [[ -f "$gomod" ]]; then
    bin_name=$(grep '^module ' "$gomod" | awk '{print $2}' | xargs basename)
    bin_path="$svc_dir/$bin_name"
    if [[ -f "$bin_path" ]]; then
      safe_rm "$bin_path"
      N_BINARIES=$((N_BINARIES + 1))
    fi
  fi
done

# LaTeX build artifacts in report/ (keep .tex, .bib, and image/figure files)
if [[ -d "$ROOT/report" ]]; then
  LATEX_EXTS=( aux log out toc lof lot bbl blg fls fdb_latexmk synctex.gz pdf dvi nav snm vrb )
  for ext in "${LATEX_EXTS[@]}"; do
    while IFS= read -r -d '' f; do
      [[ "$f" =~ /figures?/ ]] && continue  # keep pdfs that are source figures
      safe_rm "$f"
    done < <(find "$ROOT/report" -name "*.$ext" -type f -print0 2>/dev/null)
  done
fi

# gitignored *.log files scattered through the tree
while IFS= read -r -d '' f; do
  safe_rm "$f"
done < <(find "$ROOT" -maxdepth 7 -name "*.log" \
          -not -path "$ROOT/.git/*" -print0 2>/dev/null)

# /tmp scratch files created by this project
find /tmp -maxdepth 1 -name "aif-*" -exec rm -f {} + 2>/dev/null || true
rm -f /tmp/seed-demo-output.json 2>/dev/null || true

# ===========================================================================
# Post-cleanup: verify no tracked files were disturbed
# ===========================================================================
printf '\n=== Post-cleanup git status ===\n'
GIT_STATUS=$(git -C "$ROOT" status --short 2>/dev/null || true)
if [[ -n "$GIT_STATUS" ]]; then
  printf '  WARNING: modified tracked files detected after clean:\n'
  while IFS= read -r line; do
    printf '    %s\n' "$line"
  done <<< "$GIT_STATUS"
else
  printf '  git status: clean\n'
fi

# ===========================================================================
# Summary
# ===========================================================================
printf '\n'
printf '========================================\n'
printf '  clean-all.sh complete\n'
printf '========================================\n'
printf '  Containers stopped   : %d\n' "$N_CONTAINERS"
printf '  Named volumes removed: %d\n' "$N_VOLUMES"
printf '  Crypto files removed : %d\n' "$N_CRYPTO"
printf '  Agent files removed  : %d\n' "$N_AGENTS"
printf '  Secrets removed      : %d\n' "$N_SECRETS"
printf '  Binaries removed     : %d\n' "$N_BINARIES"
printf '\n'
printf "  Run 'make setup && make up' to bring the stack back up from scratch.\n"
printf '\n'

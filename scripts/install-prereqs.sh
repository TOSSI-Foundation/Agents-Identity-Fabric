#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# =============================================================================
#  scripts/install-prereqs.sh  —  Agent Identity Fabric
# =============================================================================
#  Checks every tool the project needs, installs what is missing, and confirms
#  the Docker daemon is actually reachable before you waste time debugging.
#
#  Supported platforms
#    macOS       arm64 + x86_64   (via Homebrew)
#    Linux       Ubuntu / Debian  (apt)
#                Fedora / RHEL    (dnf)
#                Arch / Manjaro   (pacman)
#                Alpine           (apk)
#    WSL2        routed to the matching Linux path above
#
#  Usage
#    bash scripts/install-prereqs.sh            # check + install missing deps
#    bash scripts/install-prereqs.sh --check    # report only — no changes (CI-safe)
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

# ── CLI flags ─────────────────────────────────────────────────────────────────
CHECK_ONLY=false
for arg in "$@"; do
  case "$arg" in
    --check)   CHECK_ONLY=true ;;
    --help|-h)
      printf "Usage: %s [--check]\n" "$0"
      printf "  --check   Read-only status report — no installs (CI-safe).\n"
      exit 0 ;;
    *)
      printf "${RED}Unknown flag: %s${NC}\n" "$arg" >&2
      exit 1 ;;
  esac
done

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
  if $CHECK_ONLY; then
    printf "  ${YELLOW}[CHECK MODE]${NC}  Reporting only — no changes will be made.\n\n"
  else
    printf "  ${BLUE}[PREREQ INSTALLER]${NC}  Missing tools will be installed automatically.\n\n"
  fi
}

# ── Logging helpers ───────────────────────────────────────────────────────────
log_ok()   { printf "  ${GREEN}✓${NC}  %-30s %s\n" "$1" "${2:-}"; }
log_fail() { printf "  ${RED}✗${NC}  %-30s %s\n" "$1" "${2:-}"; }
log_info() { printf "  ${BLUE}→${NC}  %s\n" "$*"; }
log_warn() { printf "  ${YELLOW}⚠${NC}  %s\n" "$*"; }
log_step() { printf "\n${BOLD}${BLUE}  ▸ %s${NC}\n" "$*"; }
log_head() {
  printf "\n"
  printf "  ${BOLD}%s${NC}\n" "$*"
  printf "  %s\n" "$(printf '─%.0s' $(seq 1 60))"
}

# ── Summary state (parallel indexed arrays — bash 3.2 safe) ──────────────────
SUM_NAMES=()
SUM_STATUS=()   # ok | missing | no_daemon | outdated
SUM_DETAIL=()

add_result() {
  SUM_NAMES+=("$1")
  SUM_STATUS+=("$2")
  SUM_DETAIL+=("$3")
}

# ── OS / arch detection ───────────────────────────────────────────────────────
OS_TYPE=""       # macos | linux | wsl2
LINUX_DISTRO=""  # ubuntu | debian | fedora | rhel | arch | alpine | unsupported
ARCH=""          # amd64 | arm64
PKG_MGR=""       # brew | apt | dnf | pacman | apk

detect_platform() {
  log_step "Detecting platform"

  local kernel machine
  kernel="$(uname -s)"
  machine="$(uname -m)"

  case "$machine" in
    x86_64)         ARCH="amd64" ;;
    aarch64|arm64)  ARCH="arm64" ;;
    *)
      printf "${RED}  ✗ Unsupported architecture: %s${NC}\n" "$machine" >&2
      exit 1 ;;
  esac

  case "$kernel" in
    Darwin)
      OS_TYPE="macos"
      PKG_MGR="brew"
      log_info "macOS ${ARCH} detected"
      ;;
    Linux)
      if uname -r 2>/dev/null | grep -qi microsoft; then
        OS_TYPE="wsl2"
        log_info "WSL2 (Linux on Windows) detected — using Linux install paths"
      else
        OS_TYPE="linux"
      fi
      if [ -f /etc/os-release ]; then
        local distro_id
        distro_id="$(. /etc/os-release && printf '%s' "${ID:-unknown}")"
        case "$distro_id" in
          ubuntu)                       LINUX_DISTRO="ubuntu"; PKG_MGR="apt"     ;;
          debian)                       LINUX_DISTRO="debian"; PKG_MGR="apt"     ;;
          fedora)                       LINUX_DISTRO="fedora"; PKG_MGR="dnf"     ;;
          rhel|centos|rocky|almalinux) LINUX_DISTRO="rhel";   PKG_MGR="dnf"     ;;
          arch|manjaro)                LINUX_DISTRO="arch";   PKG_MGR="pacman"  ;;
          alpine)                       LINUX_DISTRO="alpine"; PKG_MGR="apk"     ;;
          *)
            LINUX_DISTRO="unsupported"
            log_warn "Distro '${distro_id}' is not in the supported list."
            log_warn "Supported: ubuntu debian fedora rhel arch alpine"
            log_warn "Auto-install will be skipped — install dependencies manually."
            ;;
        esac
        log_info "Linux ${LINUX_DISTRO:-unknown} ${ARCH} detected  (pkg: ${PKG_MGR:-none})"
      else
        LINUX_DISTRO="unsupported"
        log_warn "/etc/os-release not found — cannot identify distro."
      fi
      ;;
    MINGW*|MSYS*|CYGWIN*)
      printf "\n${RED}  ✗ Native Windows (PowerShell / MSYS / Cygwin) is NOT supported.${NC}\n"
      printf "  Please use WSL2 — see: ${DIM}https://learn.microsoft.com/windows/wsl/install${NC}\n\n"
      exit 1 ;;
    *)
      printf "${RED}Unsupported kernel: %s${NC}\n" "$kernel" >&2
      exit 1 ;;
  esac
}

# ── Elevated runner ───────────────────────────────────────────────────────────
elevate() {
  if [ "${EUID:-$(id -u)}" -eq 0 ]; then
    "$@"
  elif command -v sudo >/dev/null 2>&1; then
    sudo "$@"
  else
    printf "${RED}  Need root access but sudo is unavailable. Run manually:${NC}\n  %s\n" "$*" >&2
    exit 1
  fi
}

# ── Version comparison (bash 3.2 compatible — no sort -V) ────────────────────
# Returns 0 (true) when $1 >= $2
version_ge() {
  local a="$1" b="$2"
  local IFS='.'
  read -ra A <<< "$a"
  read -ra B <<< "$b"
  local i
  for i in "${!B[@]}"; do
    local av bv
    av="${A[$i]:-0}"; av="${av%%[^0-9]*}"
    bv="${B[$i]:-0}"; bv="${bv%%[^0-9]*}"
    if   [ "${av:-0}" -lt "${bv:-0}" ]; then return 1
    elif [ "${av:-0}" -gt "${bv:-0}" ]; then return 0
    fi
  done
  return 0
}

# ── Read pinned versions from project files ───────────────────────────────────
get_min_go_version() {
  local f="${ROOT}/network/VERSIONS.md"
  [ -f "$f" ] || { echo "1.21"; return; }
  local ver
  ver=$(grep -E '[0-9]+\.[0-9]+\.x' "$f" \
        | grep -oE '[0-9]+\.[0-9]+\.x' | head -1 \
        | grep -oE '[0-9]+\.[0-9]+') 2>/dev/null || true
  echo "${ver:-1.21}"
}

get_pinned_opa_version() {
  local f="${ROOT}/gateway/go.mod"
  [ -f "$f" ] || { echo "1.17.1"; return; }
  local ver
  ver=$(grep 'open-policy-agent/opa ' "$f" \
        | grep -oE 'v[0-9]+\.[0-9]+\.[0-9]+' | head -1 \
        | tr -d 'v') 2>/dev/null || true
  echo "${ver:-1.17.1}"
}

get_fabric_versions() {
  local f="${ROOT}/network/VERSIONS.md"
  if [ -f "$f" ]; then
    local fver caver
    fver=$(grep -E 'fabric-peer\s*\|' "$f" \
           | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) 2>/dev/null || true
    caver=$(grep -E 'fabric-ca\s*\|' "$f" \
            | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) 2>/dev/null || true
    FABRIC_VERSION="${fver:-2.5.16}"
    FABRIC_CA_VERSION="${caver:-1.5.21}"
  else
    FABRIC_VERSION="2.5.16"
    FABRIC_CA_VERSION="1.5.21"
  fi
}

# ── Docker Engine ─────────────────────────────────────────────────────────────
install_docker_macos() {
  if ! command -v brew >/dev/null 2>&1; then
    log_warn "Homebrew not found. Install it first: https://brew.sh"
    log_warn "Then re-run this script."
    return 1
  fi
  log_info "Installing Docker Desktop via Homebrew (this may take a minute)..."
  brew install --cask docker
}

install_docker_apt() {
  log_info "Adding Docker's official apt repository..."
  elevate apt-get update -qq
  elevate apt-get install -y -qq ca-certificates curl gnupg lsb-release
  elevate install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg \
    | elevate tee /etc/apt/keyrings/docker.asc >/dev/null
  elevate chmod a+r /etc/apt/keyrings/docker.asc
  local id codename
  id="$(. /etc/os-release && printf '%s' "${ID}")"
  codename="$(. /etc/os-release && printf '%s' "${VERSION_CODENAME:-}")"
  if [ -z "$codename" ]; then
    codename="$(lsb_release -cs 2>/dev/null)" || codename="$(uname -r)"
  fi
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/%s %s stable\n' \
    "$(dpkg --print-architecture)" "${id}" "${codename}" \
    | elevate tee /etc/apt/sources.list.d/docker.list >/dev/null
  elevate apt-get update -qq
  elevate apt-get install -y -qq \
    docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  elevate systemctl enable --now docker 2>/dev/null || \
    log_warn "Could not start Docker daemon — you may need: sudo systemctl start docker"
}

install_docker_dnf() {
  elevate dnf install -y -q docker docker-compose-plugin
  elevate systemctl enable --now docker 2>/dev/null || \
    log_warn "Could not start Docker daemon — try: sudo systemctl start docker"
}

install_docker_pacman() {
  elevate pacman -Sy --noconfirm docker docker-compose
  elevate systemctl enable --now docker 2>/dev/null || true
}

install_docker_apk() {
  elevate apk add --no-cache docker docker-compose
  elevate rc-update add docker boot 2>/dev/null || true
  elevate service docker start 2>/dev/null || true
}

check_docker() {
  log_step "Docker Engine"
  local installed=false
  if command -v docker >/dev/null 2>&1; then
    installed=true
  fi

  if ! $installed; then
    log_fail "docker" "not found"
    if $CHECK_ONLY || [ "$LINUX_DISTRO" = "unsupported" ]; then
      add_result "Docker Engine" "missing" "not installed"
      return
    fi
    log_info "Installing Docker Engine..."
    case "${OS_TYPE}" in
      macos)        install_docker_macos ;;
      linux|wsl2)
        case "${LINUX_DISTRO}" in
          ubuntu|debian) install_docker_apt    ;;
          fedora|rhel)   install_docker_dnf    ;;
          arch)          install_docker_pacman ;;
          alpine)        install_docker_apk    ;;
          *)
            log_warn "Cannot auto-install Docker for this distro."
            log_warn "See: https://docs.docker.com/engine/install/"
            add_result "Docker Engine" "missing" "manual install required"
            return ;;
        esac ;;
    esac
  fi

  # Verify daemon responds
  local ver
  ver=$(docker version --format '{{.Server.Version}}' 2>/dev/null) || ver=""
  if [ -n "$ver" ]; then
    log_ok "Docker Engine" "${ver}"
    add_result "Docker Engine" "ok" "${ver}"
  else
    log_warn "Docker binary found but daemon is not responding yet."
    add_result "Docker Engine" "no_daemon" "installed — daemon not running"
  fi
}

# ── Docker Compose v2 ─────────────────────────────────────────────────────────
check_docker_compose() {
  log_step "Docker Compose v2 plugin"
  local ver
  ver=$(docker compose version --short 2>/dev/null) || ver=""
  if [ -n "$ver" ]; then
    log_ok "Docker Compose v2" "${ver}"
    add_result "Docker Compose v2" "ok" "${ver}"
  else
    log_fail "docker compose" "not found (ensure Docker Compose v2 plugin is installed)"
    log_warn "On Linux try: sudo apt-get install docker-compose-plugin"
    log_warn "On macOS Docker Desktop includes Compose v2 — make sure it is running."
    add_result "Docker Compose v2" "missing" "plugin not found (needs 'docker compose', not 'docker-compose')"
  fi
}

# ── Go ────────────────────────────────────────────────────────────────────────
install_go() {
  local min_ver="$1"
  # Download the exact minimum version we need from go.dev
  local dl_url="https://go.dev/dl/go${min_ver}.0"
  log_info "Downloading Go ${min_ver} from go.dev..."
  case "${OS_TYPE}" in
    macos)
      if command -v brew >/dev/null 2>&1; then
        brew install go
      else
        log_warn "Homebrew not found. Download Go from: https://go.dev/dl/"
        return 1
      fi ;;
    linux|wsl2)
      local tarball="go${min_ver}.0.linux-${ARCH}.tar.gz"
      local url="https://go.dev/dl/${tarball}"
      case "${LINUX_DISTRO}" in
        ubuntu|debian)
          # golang-go from apt is often stale; install from official tarball
          curl -fsSL "${url}" -o "/tmp/${tarball}"
          elevate tar -C /usr/local -xzf "/tmp/${tarball}"
          rm -f "/tmp/${tarball}"
          # Ensure it's on PATH for this shell
          export PATH="/usr/local/go/bin:${PATH}"
          # Append to /etc/profile.d
          printf 'export PATH="/usr/local/go/bin:$PATH"\n' \
            | elevate tee /etc/profile.d/golang.sh >/dev/null
          log_info "Added /usr/local/go/bin to PATH via /etc/profile.d/golang.sh"
          log_warn "Run 'source /etc/profile.d/golang.sh' or open a new terminal after setup."
          ;;
        fedora|rhel)
          elevate dnf install -y -q golang ;;
        arch)
          elevate pacman -Sy --noconfirm go ;;
        alpine)
          elevate apk add --no-cache go ;;
        *)
          log_warn "Cannot auto-install Go for this distro. Download from: https://go.dev/dl/"
          return 1 ;;
      esac ;;
  esac
}

check_go() {
  log_step "Go"
  local min_ver
  min_ver=$(get_min_go_version)
  log_info "Minimum required version from network/VERSIONS.md: ${min_ver}"

  local installed=false
  local cur_ver=""
  if command -v go >/dev/null 2>&1; then
    cur_ver=$(go version 2>/dev/null | grep -oE 'go[0-9]+\.[0-9]+(\.[0-9]+)?' | head -1 | tr -d 'go') || true
    installed=true
  fi

  if $installed && [ -n "$cur_ver" ]; then
    if version_ge "$cur_ver" "$min_ver"; then
      log_ok "Go" "${cur_ver}  (minimum: ${min_ver})"
      add_result "Go" "ok" "${cur_ver}"
      return
    else
      log_warn "Go ${cur_ver} is below minimum ${min_ver}."
    fi
  else
    log_fail "go" "not found"
  fi

  if $CHECK_ONLY; then
    add_result "Go" "missing" "${cur_ver:-not installed} (need ≥ ${min_ver})"
    return
  fi

  install_go "$min_ver"
  # Re-check
  cur_ver=$(go version 2>/dev/null | grep -oE 'go[0-9]+\.[0-9]+(\.[0-9]+)?' | head -1 | tr -d 'go') || true
  if [ -n "$cur_ver" ]; then
    log_ok "Go" "${cur_ver}"
    add_result "Go" "ok" "${cur_ver}"
  else
    add_result "Go" "missing" "install may have succeeded — open a new terminal and re-run"
  fi
}

# ── git ───────────────────────────────────────────────────────────────────────
check_git() {
  log_step "git"
  if command -v git >/dev/null 2>&1; then
    local ver
    ver=$(git --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ver="?"
    log_ok "git" "${ver}"
    add_result "git" "ok" "${ver}"
    return
  fi
  log_fail "git" "not found"
  if $CHECK_ONLY; then
    add_result "git" "missing" "not installed"
    return
  fi
  log_info "Installing git..."
  case "${OS_TYPE}" in
    macos)        brew install git ;;
    linux|wsl2)
      case "${LINUX_DISTRO}" in
        ubuntu|debian) elevate apt-get install -y -qq git ;;
        fedora|rhel)   elevate dnf install -y -q git ;;
        arch)          elevate pacman -Sy --noconfirm git ;;
        alpine)        elevate apk add --no-cache git ;;
        *) log_warn "Install git manually for this distro." ;;
      esac ;;
  esac
  local ver
  ver=$(git --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ver="?"
  log_ok "git" "${ver}"
  add_result "git" "ok" "${ver}"
}

# ── curl ──────────────────────────────────────────────────────────────────────
check_curl() {
  log_step "curl"
  if command -v curl >/dev/null 2>&1; then
    local ver
    ver=$(curl --version 2>/dev/null | head -1 | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ver="?"
    log_ok "curl" "${ver}"
    add_result "curl" "ok" "${ver}"
    return
  fi
  log_fail "curl" "not found"
  if $CHECK_ONLY; then
    add_result "curl" "missing" "not installed"
    return
  fi
  log_info "Installing curl..."
  case "${OS_TYPE}" in
    macos) brew install curl ;;
    linux|wsl2)
      case "${LINUX_DISTRO}" in
        ubuntu|debian) elevate apt-get install -y -qq curl ;;
        fedora|rhel)   elevate dnf install -y -q curl ;;
        arch)          elevate pacman -Sy --noconfirm curl ;;
        alpine)        elevate apk add --no-cache curl ;;
        *) log_warn "Install curl manually." ;;
      esac ;;
  esac
  local ver
  ver=$(curl --version 2>/dev/null | head -1 | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ver="?"
  log_ok "curl" "${ver}"
  add_result "curl" "ok" "${ver}"
}

# ── jq ────────────────────────────────────────────────────────────────────────
check_jq() {
  log_step "jq"
  if command -v jq >/dev/null 2>&1; then
    local ver
    ver=$(jq --version 2>/dev/null | tr -d 'jq-') || ver="?"
    log_ok "jq" "${ver}"
    add_result "jq" "ok" "${ver}"
    return
  fi
  log_fail "jq" "not found"
  if $CHECK_ONLY; then
    add_result "jq" "missing" "not installed"
    return
  fi
  log_info "Installing jq..."
  case "${OS_TYPE}" in
    macos) brew install jq ;;
    linux|wsl2)
      case "${LINUX_DISTRO}" in
        ubuntu|debian) elevate apt-get install -y -qq jq ;;
        fedora|rhel)   elevate dnf install -y -q jq ;;
        arch)          elevate pacman -Sy --noconfirm jq ;;
        alpine)        elevate apk add --no-cache jq ;;
        *) log_warn "Install jq manually." ;;
      esac ;;
  esac
  local ver
  ver=$(jq --version 2>/dev/null | tr -d 'jq-') || ver="?"
  log_ok "jq" "${ver}"
  add_result "jq" "ok" "${ver}"
}

# ── OPA CLI ───────────────────────────────────────────────────────────────────
install_opa() {
  local need_ver="$1"
  local bin_dir
  case "${OS_TYPE}" in
    macos) bin_dir="/usr/local/bin" ;;
    *)     bin_dir="/usr/local/bin" ;;
  esac

  local os_slug arch_slug
  case "${OS_TYPE}" in
    macos)        os_slug="darwin" ;;
    linux|wsl2)   os_slug="linux"  ;;
    *)            os_slug="linux"  ;;
  esac
  case "${ARCH}" in
    amd64) arch_slug="amd64" ;;
    arm64) arch_slug="arm64" ;;
    *)     arch_slug="amd64" ;;
  esac

  local url="https://github.com/open-policy-agent/opa/releases/download/v${need_ver}/opa_${os_slug}_${arch_slug}_static"
  log_info "Downloading OPA v${need_ver} from GitHub releases..."
  curl -fsSL "${url}" -o /tmp/opa_download
  elevate install -m 0755 /tmp/opa_download "${bin_dir}/opa"
  rm -f /tmp/opa_download
}

check_opa() {
  log_step "OPA CLI  (Open Policy Agent)"
  local need_ver
  need_ver=$(get_pinned_opa_version)
  log_info "Pinned version from gateway/go.mod: ${need_ver}"

  if command -v opa >/dev/null 2>&1; then
    local cur_ver
    cur_ver=$(opa version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || cur_ver=""
    if [ -n "$cur_ver" ] && version_ge "$cur_ver" "$need_ver"; then
      log_ok "opa" "${cur_ver}  (need ≥ ${need_ver})"
      add_result "OPA CLI" "ok" "${cur_ver}"
      return
    else
      log_warn "OPA ${cur_ver:-unknown} is below required ${need_ver}."
    fi
  else
    log_fail "opa" "not found"
  fi

  if $CHECK_ONLY; then
    add_result "OPA CLI" "missing" "need ≥ ${need_ver}"
    return
  fi

  # macOS: prefer brew
  if [ "${OS_TYPE}" = "macos" ] && command -v brew >/dev/null 2>&1; then
    log_info "Installing OPA via Homebrew..."
    brew install opa
  else
    install_opa "$need_ver"
  fi

  local cur_ver
  cur_ver=$(opa version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || cur_ver="?"
  log_ok "opa" "${cur_ver}"
  add_result "OPA CLI" "ok" "${cur_ver}"
}

# ── Hyperledger Fabric tools  (peer / configtxgen / fabric-ca-client) ────────
check_fabric_tools() {
  log_step "Hyperledger Fabric tools  (peer / configtxgen / fabric-ca-client)"

  # Resolve pinned versions (sets FABRIC_VERSION, FABRIC_CA_VERSION)
  get_fabric_versions
  log_info "Required: peer ${FABRIC_VERSION}, fabric-ca-client ${FABRIC_CA_VERSION}"

  # OS / arch slugs for download URLs
  local os_slug arch_slug
  case "${OS_TYPE}" in
    macos)        os_slug="darwin" ;;
    linux|wsl2)   os_slug="linux"  ;;
    *)            os_slug="linux"  ;;
  esac
  case "${ARCH}" in
    amd64) arch_slug="amd64" ;;
    arm64) arch_slug="arm64" ;;
    *)     arch_slug="amd64" ;;
  esac

  # ── Check each binary ──────────────────────────────────────────────────────
  local fabric_ok=true

  # peer
  local peer_ver=""
  if command -v peer >/dev/null 2>&1; then
    peer_ver=$(peer version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || peer_ver=""
  fi
  if [ -n "$peer_ver" ] && version_ge "$peer_ver" "${FABRIC_VERSION}"; then
    log_ok "peer" "${peer_ver}"
  else
    [ -n "$peer_ver" ] && log_fail "peer" "${peer_ver} (need >= ${FABRIC_VERSION})" \
                        || log_fail "peer" "not found"
    fabric_ok=false
  fi

  # configtxgen
  local ctx_ver=""
  if command -v configtxgen >/dev/null 2>&1; then
    ctx_ver=$(configtxgen -version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ctx_ver=""
  fi
  if [ -n "$ctx_ver" ] && version_ge "$ctx_ver" "${FABRIC_VERSION}"; then
    log_ok "configtxgen" "${ctx_ver}"
  else
    [ -n "$ctx_ver" ] && log_fail "configtxgen" "${ctx_ver} (need >= ${FABRIC_VERSION})" \
                       || log_fail "configtxgen" "not found"
    fabric_ok=false
  fi

  # fabric-ca-client
  local ca_ver=""
  if command -v fabric-ca-client >/dev/null 2>&1; then
    ca_ver=$(fabric-ca-client version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || ca_ver=""
  fi
  if [ -n "$ca_ver" ] && version_ge "$ca_ver" "${FABRIC_CA_VERSION}"; then
    log_ok "fabric-ca-client" "${ca_ver}"
  else
    [ -n "$ca_ver" ] && log_fail "fabric-ca-client" "${ca_ver} (need >= ${FABRIC_CA_VERSION})" \
                      || log_fail "fabric-ca-client" "not found"
    fabric_ok=false
  fi

  # ── All present and sufficient — done ─────────────────────────────────────
  if $fabric_ok; then
    add_result "Fabric Tools" "ok" "peer ${peer_ver}, ca-client ${ca_ver}"
    return
  fi

  # ── Missing or outdated — bail if check-only ──────────────────────────────
  if $CHECK_ONLY; then
    add_result "Fabric Tools" "missing" \
      "peer ${peer_ver:-not found}, ca-client ${ca_ver:-not found}; need peer>=${FABRIC_VERSION} ca>=${FABRIC_CA_VERSION}"
    return
  fi

  # ── Download Fabric peer/configtxgen archive ───────────────────────────────
  mkdir -p "${HOME}/fabric-tools"
  local fabric_url="https://github.com/hyperledger/fabric/releases/download/v${FABRIC_VERSION}/hyperledger-fabric-${os_slug}-${arch_slug}-${FABRIC_VERSION}.tar.gz"
  log_info "Downloading Fabric ${FABRIC_VERSION} binaries (${os_slug}-${arch_slug}, ~25 MB)..."
  if ! curl -fsSL "${fabric_url}" -o /tmp/fabric.tar.gz; then
    log_warn "Failed to download Fabric binaries from: ${fabric_url}"
    log_warn "Check your internet connection or download manually and extract to ~/fabric-tools/"
    add_result "Fabric Tools" "missing" "download failed — install manually to ~/fabric-tools/bin/"
    return
  fi
  tar -C "${HOME}/fabric-tools" -xzf /tmp/fabric.tar.gz
  rm -f /tmp/fabric.tar.gz

  # ── Download Fabric CA client archive ─────────────────────────────────────
  local ca_url="https://github.com/hyperledger/fabric-ca/releases/download/v${FABRIC_CA_VERSION}/hyperledger-fabric-ca-${os_slug}-${arch_slug}-${FABRIC_CA_VERSION}.tar.gz"
  log_info "Downloading Fabric CA client ${FABRIC_CA_VERSION} binaries (${os_slug}-${arch_slug})..."
  if ! curl -fsSL "${ca_url}" -o /tmp/fabric-ca.tar.gz; then
    log_warn "Failed to download Fabric CA client from: ${ca_url}"
    log_warn "Check your internet connection or download manually and extract to ~/fabric-tools/"
    add_result "Fabric Tools" "missing" "CA client download failed — install manually to ~/fabric-tools/bin/"
    return
  fi
  tar -C "${HOME}/fabric-tools" -xzf /tmp/fabric-ca.tar.gz
  rm -f /tmp/fabric-ca.tar.gz

  # ── Wire PATH for this session ─────────────────────────────────────────────
  export PATH="${HOME}/fabric-tools/bin:${PATH}"

  # ── Permanently add to shell rc file ──────────────────────────────────────
  local path_line='export PATH="$HOME/fabric-tools/bin:$PATH"'
  case "${OS_TYPE}" in
    macos)
      local zshrc="${HOME}/.zshrc"
      local bash_profile="${HOME}/.bash_profile"
      grep -qxF "${path_line}" "${zshrc}" 2>/dev/null \
        || printf '%s\n' "${path_line}" >> "${zshrc}"
      grep -qxF "${path_line}" "${bash_profile}" 2>/dev/null \
        || printf '%s\n' "${path_line}" >> "${bash_profile}"
      ;;
    linux|wsl2)
      local bashrc="${HOME}/.bashrc"
      grep -qxF "${path_line}" "${bashrc}" 2>/dev/null \
        || printf '%s\n' "${path_line}" >> "${bashrc}"
      ;;
  esac

  # ── Verify extraction worked ───────────────────────────────────────────────
  local installed_peer_ver=""
  installed_peer_ver=$("${HOME}/fabric-tools/bin/peer" version 2>/dev/null \
    | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1) || installed_peer_ver=""

  if [ -n "$installed_peer_ver" ]; then
    log_ok "peer" "${installed_peer_ver}  (installed to ~/fabric-tools/bin/)"
    add_result "Fabric Tools" "ok" "peer ${installed_peer_ver}, ca-client ${FABRIC_CA_VERSION}"
  else
    log_warn "Extraction completed but 'peer' binary did not respond — check ~/fabric-tools/bin/"
    add_result "Fabric Tools" "missing" "extraction may have failed — verify ~/fabric-tools/bin/"
    return
  fi

  log_warn "Run: source ~/.zshrc   (or open a new terminal) to pick up the new PATH"
}

# ── Docker daemon reachability ────────────────────────────────────────────────
check_docker_daemon() {
  log_step "Docker daemon  (final reachability check)"
  if docker info >/dev/null 2>&1; then
    log_ok "Docker daemon" "reachable"
    return 0
  fi

  printf "\n${RED}"
  printf "  ╔══════════════════════════════════════════════════════════╗\n"
  printf "  ║  Docker is installed but the daemon is NOT running.     ║\n"
  printf "  ╚══════════════════════════════════════════════════════════╝\n"
  printf "${NC}\n"

  case "${OS_TYPE}" in
    macos)
      printf "  On macOS:  open Docker Desktop from the Applications folder,\n"
      printf "             wait for the whale icon to appear in the menu bar,\n"
      printf "             then re-run this script.\n" ;;
    linux|wsl2)
      printf "  On Linux:  ${BOLD}sudo systemctl start docker${NC}\n"
      printf "             To enable on boot: ${BOLD}sudo systemctl enable docker${NC}\n"
      if [ "${OS_TYPE}" = "wsl2" ]; then
        printf "\n  In WSL2:   Docker Desktop for Windows must be running with\n"
        printf "             'Enable WSL 2 integration' turned on for this distro.\n"
      fi ;;
  esac
  printf "\n"
  return 1
}

# ── Summary table ─────────────────────────────────────────────────────────────
print_summary() {
  local any_missing=false
  local i

  log_head "Installation Summary"
  printf "\n"

  for i in "${!SUM_NAMES[@]}"; do
    local name="${SUM_NAMES[$i]}"
    local st="${SUM_STATUS[$i]}"
    local detail="${SUM_DETAIL[$i]}"
    case "$st" in
      ok)
        printf "  ${GREEN}✓${NC}  %-26s ${DIM}%s${NC}\n" "$name" "$detail" ;;
      no_daemon)
        printf "  ${YELLOW}⚠${NC}  %-26s ${YELLOW}%s${NC}\n" "$name" "$detail"
        any_missing=true ;;
      *)
        printf "  ${RED}✗${NC}  %-26s ${RED}%s${NC}\n" "$name" "$detail"
        any_missing=true ;;
    esac
  done

  printf "\n"
  if $any_missing; then
    if $CHECK_ONLY; then
      printf "  ${YELLOW}Some dependencies are missing. Run without --check to install them.${NC}\n\n"
    else
      printf "  ${YELLOW}One or more dependencies could not be installed automatically.${NC}\n"
      printf "  ${YELLOW}Address the items marked ✗ or ⚠ above, then re-run this script.${NC}\n\n"
    fi
    return 1
  else
    printf "  ${GREEN}${BOLD}All prerequisites satisfied.${NC}\n"
    if ! $CHECK_ONLY; then
      printf "  ${GREEN}Run 'make setup' to configure secrets, or 'make up' to start the stack.${NC}\n"
    fi
    printf "\n"
    return 0
  fi
}

# ── Main ──────────────────────────────────────────────────────────────────────
main() {
  print_banner
  detect_platform

  log_head "Checking dependencies"
  check_docker
  check_docker_compose
  check_go
  check_git
  check_curl
  check_jq
  check_opa
  check_fabric_tools

  # Only check daemon reachability if Docker seems installed
  local docker_ok=false
  local i
  for i in "${!SUM_NAMES[@]}"; do
    if [ "${SUM_NAMES[$i]}" = "Docker Engine" ] && [ "${SUM_STATUS[$i]}" = "ok" ]; then
      docker_ok=true
    fi
  done

  if $docker_ok; then
    check_docker_daemon || true
  fi

  print_summary
}

main "$@"

#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# Generates a self-signed server cert for a downstream tool server's mTLS.
# Usage: gen-server-cert.sh <CN> <output-dir> [extra-IP-or-host ...]
set -euo pipefail
CN="${1:?usage: gen-server-cert.sh <CN> <output-dir> [extra-IP-or-host ...]}"
DIR="${2:?usage: gen-server-cert.sh <CN> <output-dir> [extra-IP-or-host ...]}"
shift 2

SAN="DNS:$CN,DNS:localhost,IP:127.0.0.1"
for host in "$@"; do
  if [[ "$host" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    SAN="$SAN,IP:$host"
  else
    SAN="$SAN,DNS:$host"
  fi
done

if [ -f "$DIR/server.crt" ] && [ -f "$DIR/server.key" ]; then
  echo "[gen-server-cert] $DIR already has a cert -- leaving it untouched (delete it first to regenerate with new addresses)." >&2
else
  mkdir -p "$DIR"
  openssl req -x509 \
    -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -keyout "$DIR/server.key" \
    -out "$DIR/server.crt" \
    -days 365 -nodes \
    -subj "/CN=$CN" \
    -addext "subjectAltName=$SAN" \
    2>/dev/null
  chmod 644 "$DIR/server.key"
  echo "[gen-server-cert] Wrote $DIR/server.crt + server.key (CN=$CN, allowed addresses: $SAN)." >&2
fi

echo "DOWNSTREAM_CA=$DIR/server.crt"

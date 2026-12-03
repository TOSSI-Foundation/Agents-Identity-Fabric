#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

# down.sh — Stop the application-layer stack (docker-compose.yml).
#
# Prometheus/Grafana (the optional `monitoring` profile) get special handling:
# they're useful to leave running across a `make down` (e.g. while iterating
# on the app layer, you don't want to lose your dashboard history). If they're
# currently up, this script asks before touching them:
#   - interactive shell (has a TTY): prompts, default is "keep it running"
#   - non-interactive (CI, piped):   defaults to "keep it running", just warns
#
# Either way, the exact command to stop monitoring later is always printed.
set -uo pipefail

echo "[make] Stopping application services..."

MONITORING_UP=""
if docker ps --format '{{.Names}}' 2>/dev/null | grep -qE '^(prometheus|grafana)$'; then
    MONITORING_UP=1
fi

if [ -n "${MONITORING_UP}" ]; then
    STOP_MONITORING=0
    if [ -t 0 ]; then
        printf "[make] Prometheus + Grafana are running. Stop them too? [y/N] "
        read -r REPLY
        case "${REPLY}" in
            y|Y|yes|YES) STOP_MONITORING=1 ;;
            *) STOP_MONITORING=0 ;;
        esac
    else
        echo "[make] WARNING: Prometheus + Grafana are running and this shell is non-interactive — leaving them up."
    fi

    if [ "${STOP_MONITORING}" = "1" ]; then
        docker compose --profile monitoring down -v 2>/dev/null || true
    else
        echo "[make] Leaving monitoring running. Stop it later with: make monitoring-down"
        docker compose stop keycloak gateway identity-service mcp-demo 2>/dev/null || true
        docker compose rm -f keycloak gateway identity-service mcp-demo 2>/dev/null || true
    fi
else
    docker compose down -v 2>/dev/null || true
fi

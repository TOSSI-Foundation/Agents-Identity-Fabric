# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

.PHONY: up fabric-up app-up e2e down reset revoke-agent logs status setup check-prereqs provision provision-reprovision validate-agents clean clean-hard help monitoring-up monitoring-down aif-build

# Project root
ROOT := $(shell pwd)

# Fabric tools — install-prereqs.sh puts them in ~/fabric-tools/bin; add to PATH
export PATH := $(HOME)/fabric-tools/bin:$(PATH)

# Colors
GREEN  := \033[0;32m
YELLOW := \033[0;33m
NC     := \033[0m

setup: ## First-time setup: install prerequisites then configure secrets
	@bash scripts/install-prereqs.sh
	@bash scripts/configure-secrets.sh
	@echo ""
	@printf "  $(GREEN)Setup complete. Open a new shell, then run 'make up' to start the stack.$(NC)\n\n"

check-prereqs: ## Check prerequisites without installing anything (CI-safe)
	@bash scripts/install-prereqs.sh --check

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(GREEN)%-20s$(NC) %s\n", $$1, $$2}'

up: fabric-up app-up ## Bring up the entire stack from clean state
	@echo "$(GREEN)Stack is up. Copy agents/_template.yaml to agents/<name>.yaml, then run 'make provision'.$(NC)"

fabric-up: ## Bootstrap Fabric network (peers, orderer, CAs, channel, chaincode)
	@echo "[make] Starting Fabric network..."
	@bash scripts/network-up.sh
	@echo "[make] Deploying chaincodes..."
	@bash scripts/deploy-cc.sh
	@echo "[make] Bootstrapping provisioner identity..."
	@bash scripts/bootstrap-provisioner.sh
	@echo "$(GREEN)[make] Fabric network ready.$(NC)"

app-up: ## Start application containers (self-bootstraps all secrets)
	@echo "[make] Generating pre-Keycloak secrets (oauth/.env, identity-service/.env)..."
	@bash scripts/gen-secrets.sh
	@echo "[make] Starting Keycloak first (gateway secret depends on it)..."
	@docker compose up -d --build keycloak
	@echo "[make] Waiting for Keycloak to become healthy + realm import..."
	@set -a; . ./oauth/.env; set +a; bash oauth/scripts/bootstrap-keycloak.sh >/dev/null \
	  || (echo "$(YELLOW)[make] ERROR: Keycloak never became healthy or realm import failed.$(NC)"; \
	      echo "        Check: docker compose logs keycloak"; exit 1)
	@echo "[make] Retrieving gateway introspection client secret from Keycloak..."
	@set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh \
	  || (echo "$(YELLOW)[make] ERROR: could not provision gateway/.env from Keycloak (see message above).$(NC)"; exit 1)
	@echo "[make] Starting remaining application services..."
	@docker compose up -d --build identity-service gateway mcp-demo
	@echo "$(GREEN)[make] Application services ready.$(NC)"

provision: ## Provision your agents from agents/*.yaml manifests (requires: make up). ARGS=--yes to skip the prompt
	@bash scripts/provision.sh $(ARGS)

provision-reprovision: ## Revoke + re-issue all agents (requires: make up). ARGS=--yes to skip the prompt
	@bash scripts/provision.sh --reprovision $(ARGS)

validate-agents: ## Cross-check manifests <-> tool routing <-> policy before provisioning
	@python3 scripts/validate-agents.py

e2e: ## Run full 5-check gateway e2e test (requires live stack: make up first)
	@echo "[make] Running TestE2EGatewayMatrix (mTLS → DPoP → JWT → Fabric → OPA)..."
	@cd scripts && go test -v -tags e2e -run TestE2EGatewayMatrix -timeout 120s .
	@echo "$(GREEN)[make] e2e complete.$(NC)"

revoke-agent: ## Revoke an agent and measure propagation time. Usage: make revoke-agent ID=<agent-id>
	@test -n "$(ID)" || (echo "Usage: make revoke-agent ID=<agent-id>"; exit 1)
	@bash scripts/measure-revocation.sh "$(ID)"

down: ## Stop and remove all containers and volumes (asks before touching monitoring, if it's running)
	@bash scripts/down.sh
	@echo "[make] Stopping Fabric network..."
	@bash scripts/network-down.sh 2>/dev/null || true
	@echo "$(GREEN)[make] All services stopped.$(NC)"

reset: down up ## Tear down everything and bring back up from clean state

monitoring-up: ## Start optional Prometheus + Grafana (requires: make up first)
	@docker compose --profile monitoring up -d prometheus grafana
	@echo "$(GREEN)[make] Monitoring ready — Grafana: http://localhost:3000  Prometheus: http://localhost:9099$(NC)"

monitoring-down: ## Stop Prometheus + Grafana (leaves the rest of the stack running)
	@docker compose --profile monitoring stop prometheus grafana
	@docker compose --profile monitoring rm -f prometheus grafana
	@echo "$(GREEN)[make] Monitoring stopped.$(NC)"

clean: ## Remove all generated artifacts; prompts before deleting .env secrets
	@bash scripts/clean-all.sh

clean-hard: ## Non-interactive nuclear reset (no prompts — deletes everything including secrets)
	@bash scripts/clean-all.sh --confirm

logs: ## Tail logs from all application services
	@docker compose logs -f

status: ## Show status of all services
	@docker compose ps
	@bash scripts/network-status.sh 2>/dev/null || true

aif-build: ## Build the aif CLI and symlink it onto PATH (/usr/local/bin)
	@cd cmd/aif && go build -o aif .
	@sudo ln -sf "$(ROOT)/cmd/aif/aif" /usr/local/bin/aif
	@echo "$(GREEN)[make] aif installed -- try 'aif doctor'$(NC)"

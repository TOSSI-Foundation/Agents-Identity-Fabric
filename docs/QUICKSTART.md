# Quickstart — Agent Identity Fabric

This guide walks you from a fresh clone to running agents with cryptographic identities in one sitting. No manual toolchain setup — `make setup` handles everything.

---

## What is this?

Agent Identity Fabric (AIF) gives AI agents cryptographic identities and enforces least-privilege authorization at the infrastructure layer — not by convention or prompt engineering.

Every agent gets an X.509 certificate (like a TLS certificate for a website, but for an AI agent). Every request the agent makes passes through a trust gateway that runs 5 security checks in order before the agent can use any tool. If any check fails, the request is denied immediately and the tool is never reached.

```
                    ┌─────────────────────────────────────────────────┐
                    │              TRUST GATEWAY                      │
                    │                                                 │
  Agent sends  ───▶ │  [1]mTLS  [2]DPoP  [3]JWT  [4]Fabric  [5]OPA  │
  request           │                                                 │
                    │  Fail at any step → DENY (tool never reached)   │
                    │  All 5 pass       → ALLOW (tool executes)       │
                    └──────────────────────────┬──────────────────────┘
                                               │
                                               ▼
                                    ┌────────────────────┐
                                    │ MCP Verification   │
                                    │ Sink (echoes proof) │
                                    └────────────────────┘
```

The 5 checks:
1. **mTLS** — agent presents its X.509 certificate; gateway verifies it against the Fabric CA root
2. **DPoP** — agent proves it holds the private key for this specific request (anti token-theft)
3. **JWT** — Keycloak confirms the OAuth token is active and cryptographically bound to the key from step 2
4. **Fabric ledger** — Hyperledger Fabric confirms the agent is registered and not revoked
5. **OPA policy** — Open Policy Agent checks scope, delegation depth, and chain expiry

---

## Full System Architecture

```
┌────────────────────────────────────────────────────────────────────┐
│  LAYER 0 — YOUR AGENTS                                             │
│                                                                    │
│  Operator-defined, one manifest per agent (agents/*.yaml)          │
│  (X.509 cert + DPoP keypair + OAuth2 client + Fabric identity)     │
└──────────────────────────────┬─────────────────────────────────────┘
                               │  mTLS + DPoP proof + Bearer token
                               ▼
┌────────────────────────────────────────────────────────────────────┐
│  LAYER 1 — TRUST GATEWAY  (port 9090, mTLS only)                  │
│                                                                    │
│  ┌─────────┐  ┌─────────┐  ┌─────────┐  ┌─────────┐  ┌────────┐  │
│  │ Check 1 │→ │ Check 2 │→ │ Check 3 │→ │ Check 4 │→ │Check 5 │  │
│  │  mTLS   │  │  DPoP   │  │   JWT   │  │ Fabric  │  │  OPA   │  │
│  └─────────┘  └─────────┘  └─────────┘  └─────────┘  └────────┘  │
│    401 deny     401 deny     401 deny     401 deny    403 deny     │
└───────────────────────────────┬────────────────────────────────────┘
                                │ All 5 pass
                     ┌──────────┴───────────┐
                     ▼                      ▼
          ┌─────────────────┐    ┌─────────────────────────────────┐
          │ Keycloak 26     │    │  MCP VERIFICATION SINK          │
          │ OAuth 2.0 AS    │    │  (port 8181, internal only)     │
          │ DPoP-bound JWTs │    │                                 │
          │ port 8080       │    │  One neutral route. Performs   │
          └─────────────────┘    │  no real function — echoes     │
          ┌─────────────────┐    │  back proof the gateway vetted │
          │ OPA (embedded)  │    │  the request:                  │
          │ Rego policies   │    │  Reads gateway headers only:   │
          └─────────────────┘    │  X-Human-Sub, X-Agent-DID,     │
                     │           │  X-Agent-Scope,                │
                     ▼           │  X-Delegation-Depth,           │
          ┌─────────────────┐    │  X-HLF-Verified                │
          │ Identity Service│    └─────────────────────────────────┘
          │ port 8082       │
          │ POST /agents    │
          │ POST /delegations│
          └────────┬────────┘
                   │
                   ▼
          ┌─────────────────────────────────────────────────────┐
          │ HYPERLEDGER FABRIC 2.5                              │
          │                                                     │
          │  AgentRegistry    DelegationChain    RevocationMgr  │
          │  (is this agent   (valid chain?      (is this agent │
          │   registered?)     depth <= 3?)       revoked?)     │
          │                                                     │
          │  Stores HASHES ONLY — no PII, no raw data on-chain  │
          │                                                     │
          │  SecurityOrg CA  BusinessOrg CA  AuditOrg CA        │
          │  (port 7054)     (port 8054)     (port 9054)        │
          └─────────────────────────────────────────────────────┘
```

---

## Prerequisites

**The short answer:** just run `make setup` after cloning. It detects your OS and installs everything automatically.

`make setup` installs or verifies (idempotent — safe to re-run):
- **Docker** + Docker Compose v2 (macOS: Docker Desktop; Linux: Docker Engine)
- **Go 1.26+** (the gateway, identity-service, mcp-demo and both `cmd/` service modules declare `go 1.26.4`; `make provision` runs `go run` in one of them)
- **Hyperledger Fabric tools** — `peer`, `configtxgen`, `fabric-ca-client` — downloaded from official GitHub releases to `~/fabric-tools/bin/` and added to your PATH permanently
- **OPA** (Open Policy Agent) binary
- **jq**, **curl**

`bc` is not installed or checked by `make setup`, but Step 9
(`make revoke-agent`) requires it — install it separately if it is missing.

If a tool is already at the right version, the script prints "already installed" and moves on.

> **Windows users:** Hyperledger Fabric has no native Windows binaries. Install [WSL 2](https://learn.microsoft.com/en-us/windows/wsl/install) (Ubuntu), then follow these instructions inside WSL. Enable Docker Desktop's WSL integration.

> **Apple Silicon (M1/M2/M3):** `make setup` detects `arm64` and downloads the correct `darwin-arm64` Fabric binaries automatically.

---

## Step 1 — Clone the repository

```bash
git clone <repo-url>
cd agent-identity-fabric
```

---

## Step 2 — Install prerequisites and configure secrets

```bash
make setup
```

This runs two scripts back-to-back:

**Part A — `scripts/install-prereqs.sh`** checks every required tool and installs anything missing. Already-installed tools are skipped with "already installed ✓". At the end it prints a summary of what was installed vs. skipped.

**Part B — `scripts/configure-secrets.sh`** is an interactive TUI that walks you through three secret groups:

```
  Group 1 of 3 — oauth/.env   (Keycloak admin + agent client secrets)
  Group 2 of 3 — identity-service/.env   (wallet passphrase)
  Group 3 of 3 — gateway/.env   (auto-filled by make up — informational only)
```

For each group, you are shown the current values (masked as `first4****`) and asked whether to keep or regenerate. On a fresh clone, all files are missing — they will be generated with random secrets and written with `chmod 600`.

> **Important:** Back up `oauth/.env` and `identity-service/.env`. They are gitignored and cannot be recovered. Store them in a password manager or secrets vault.

When `make setup` finishes you should see:
```
  Setup complete. Run 'aif up' to start the stack.
```

(The Makefile points at the `aif` CLI. This guide stays on `make` throughout —
both work. To get `aif` itself, run `make aif-build`, which builds `cmd/aif`
and symlinks it onto your PATH using `sudo`.)

---

## Step 3 — Define your agents

Agent definitions live in `agents/*.yaml`. A fully-commented template is provided:

```bash
cp agents/_template.yaml agents/my-agent.yaml
```

Open `agents/my-agent.yaml` and fill in the fields:

```yaml
# Unique identifier — used as Fabric DID suffix and Keycloak client ID
name: my-agent

# Human-readable name shown in Keycloak Admin UI and logs
display_name: "My Agent"

# AI provider — affects the credential snippet printed after provisioning
# One of: claude | openai | gemini | codex | custom
provider: claude

# Model (informational — stored in agent.json for audit, not enforced by the gateway)
model: claude-sonnet-4-6

# Scopes this agent is permitted to use — any underscore-format name you choose
scope:
  - example_tool

# Tools this agent can invoke through the gateway (must match scope names above)
tools:
  - example_tool

# Maximum delegation depth (1 = cannot sub-delegate; 2 = one level of sub-agents)
max_delegation_depth: 1

# How long the delegation credential is valid (hours). 720 = 30 days.
delegation_expires_hours: 720

# Human owner recorded in the Fabric delegation chain
owner: you@example.com

# Optional free-form tags (stored in agent.json for audit — not enforced at runtime)
tags:
  - team: engineering
  - environment: production
```

**One file per agent.** You can define multiple agents before running `make provision` — the provisioner picks up all `agents/*.yaml` files (excluding `_template.yaml`).

**Scope names are not a fixed catalogue.** `policy/gateway.rego` predefines no
allowlist — pick any scope string (without a `:`) that names what your agent
is allowed to do. At request time, the policy checks `input.requested_action`
against both `input.scope` (from the Keycloak token, sourced from your
manifest) and `input.ledger_scope` (from the Fabric delegation record); both
must grant the action. `make provision` auto-creates the matching Keycloak
client scope and writes the ledger delegation for every scope your manifest
lists — there is nothing to pre-register by hand.

`policy/gateway.rego`'s optional `_param_limits` parameter-level check ships
with two worked entries — `k8s.get_pod_logs.tailLines` (1–2000) and
`scale_service.replicas` (1–8) — kept as examples of the shape. An action
absent from the map has no parameter constraint, so neither affects your own
actions; the file is a framework file, not a deployment's config. See the
policy-authoring guide in [docs/AGENT_MANIFEST.md](AGENT_MANIFEST.md) for
how to reason about a new scope name and, if needed, add your own
`_param_limits` entry — and note that `policy/gateway.rego` is compiled once
at gateway startup, so an edit to it requires restarting the gateway
(`docker compose restart gateway`) before it takes effect.

---

## Step 4 — Start the stack

```bash
make up
```

Expected time: **3–5 minutes** on first run (Docker image pulls + chaincode compilation). Subsequent runs are faster once layers are cached.

`make up` runs two stages:

**Stage 1 — Fabric network** (`make fabric-up`)
```
scripts/network-up.sh:
  ├── Starts 3 Fabric CA containers (SecurityOrg :7054, BusinessOrg :8054, AuditOrg :9054)
  ├── Enrolls all org admin and peer identities
  ├── Generates genesis block + channel artifacts via configtxgen
  ├── Starts Raft orderer + 3 peer containers
  └── Creates channel agent-trust-channel and joins all 3 peers
scripts/deploy-cc.sh:
  └── Deploys 3 chaincodes: agentregistry, delegationchain, revocationmgr
scripts/bootstrap-provisioner.sh:
  └── Enrolls system-provisioner identity (used by identity-service)
```

**Stage 2 — Application containers** (`make app-up`)
```
docker compose up:
  ├── Keycloak (port 8080) — imports realm with agent client templates
  ├── bootstrap-keycloak.sh — adds audience mappers + grants realm-management roles
  ├── gen-gateway-secret.sh — retrieves gateway-introspect secret from Keycloak
  ├── identity-service (127.0.0.1:8082) — REST API for agent provisioning (HTTPS, client cert required)
  ├── gateway (port 9090) — trust gateway, 5-check pipeline
  └── mcp-demo (port 8181) — MCP verification sink, internal only
```

When it finishes:
```
[make] Application services ready.
Stack is up. Run 'aif agent <your-manifest>.yaml' to provision your agents.
```

Verify all containers are healthy:
```bash
make status
# or: docker compose ps
```

---

## Step 5 — Provision your agents

```bash
make provision
```

This launches a 4-phase TUI:

```
  ══════════════════════════════════════════════════════════
       AGENT IDENTITY FABRIC — Provisioner
  ══════════════════════════════════════════════════════════

  Phase 1/4  Pre-flight checks
    ✓  Identity service is healthy.   (https://localhost:8082/health, client cert)
    ✓  Keycloak is healthy.          (http://localhost:9000/health/ready)
    ✓  jq available

  Phase 2/4  Scanning agent manifests
  ┌──────────────────────────────────────────────────────────┐
  │  Name         Provider   Scope             Owner         │
  ├──────────────────────────────────────────────────────────┤
  │  my-agent     claude     example_tool      you@...       │
  └──────────────────────────────────────────────────────────┘
  Found 1 agent manifest(s).

  Phase 3/4  Provisioning
    ✓  my-agent  →  did:fabric:agent:a1b2c3d4-...

  Phase 4/4  Results
  ┌─────────────────────────────────────────────────────────┐
  │  my-agent                                               │
  │  DID: did:fabric:agent:a1b2c3d4-...                     │
  │  Cert: agents/provisioned/my-agent/agent.crt            │
  │  Key:  agents/provisioned/my-agent/agent.key            │
  └─────────────────────────────────────────────────────────┘

  Provisioned 1/1 agents successfully.
```

### What's in `agents/provisioned/<name>/`

| File | Contents |
|------|---------|
| `agent.crt` | X.509 certificate (used for mTLS) |
| `agent.key` | EC private key — returned once by the API; the service *also* keeps a copy, encrypted at rest in its age-scrypt wallet |
| `agent.env` | Credential bundle read by the SDK: `AGENT_CLIENT_ID`, `AGENT_CLIENT_SECRET`, `KEYCLOAK_TOKEN_URL`, `AGENT_DID`, `AGENT_SCOPE`, `AGENT_CERT_PATH`, `AGENT_KEY_PATH`, `GATEWAY_URL` |
| `agent.json` | Full record — DID, scope, owner, delegation ID, expiry timestamp |

> **Security:** The private key is returned once in the API response, and the identity service *also* retains it, encrypted at rest with age-scrypt under `WALLET_PASSPHRASE` (`identity-service/wallet.go`). That wallet is dev-grade key custody, not an HSM. In production, move the caller's copy to a secrets manager (Vault, AWS Secrets Manager, 1Password Secrets Automation) — not in the repo or a temp file — and back the service's wallet with a KMS or HSM.

### Rotate credentials

```bash
make provision-reprovision
```

Revokes all existing agent credentials on the Fabric ledger, then re-issues fresh certificates and Keycloak clients. Use when credentials expire or need rotation.

---

## Step 6 — Verify the pipeline (proof of allow and deny)

`make e2e` drives the real 5-check pipeline with real mTLS certs and
DPoP-bound tokens — including both deny paths, not just the allow path: a
scope mismatch is refused by OPA (Check 5, 403) before the tool is reached,
and a revoked agent is refused at the Fabric ledger check (Check 4, 401)
before OPA is ever consulted. If no agents are provisioned it reports that
clearly rather than failing silently.

The test authenticates as three fixture Keycloak clients (`e2e-allow`,
`e2e-deny-scope`, `e2e-revoked`) and reads their secrets from the
environment, so create them and export the secrets first — without them the
test hard-fails rather than skipping:

```bash
# 1. Create the three fixture clients (idempotent; prints each client's secret)
set -a; . ./oauth/.env; set +a
bash oauth/scripts/bootstrap-keycloak.sh

# 2. Export the three secrets it printed
export E2E_ALLOW_SECRET=...
export E2E_DENY_SCOPE_SECRET=...
export E2E_REVOKED_SECRET=...

# 3. Run the test
make e2e
```

Expected:
```
=== RUN   TestE2EGatewayMatrix
    ...
--- PASS: TestE2EGatewayMatrix (23.38s)
PASS
```

`make e2e` uses its own fixture identities, independent of anything in
`agents/*.yaml`. To see the same deny happen with the agent **you**
provisioned in Step 5: your `my-agent` manifest granted only `example_tool`
(Step 3), so ask the gateway for a different action and it refuses at OPA
(Check 5) before the tool is ever reached — the SDK surfaces this as
`PermissionDeniedError` (a plain HTTP client without a valid DPoP proof
would fail earlier, at Check 2/3, which is why this uses the SDK rather than
raw curl — see the DPoP note under Step 7):

```python
from aif_client import AIFAgent, PermissionDeniedError

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")

# In scope — passes all 5 checks
resp = agent.call("example_tool", {"query": "hello"})
print(resp.status_code)   # 200

# Not in your manifest's scope — refused by OPA, the tool is never reached
try:
    agent.call("not_a_granted_scope", {"query": "hello"})
except PermissionDeniedError as e:
    print(e.status_code)  # 403
```

To see the Check 4 (ledger) deny path the same way, revoke the agent first
(Step 9) and re-run the in-scope call — it now fails with
`AuthenticationError` (401) before OPA is ever consulted, even though the
scope is fine and the token hasn't expired.

---

## Step 7 — Use your agent credentials (the SDK)

Passing the gateway's 5 checks requires mTLS + a DPoP-bound OAuth token + a fresh
DPoP proof per request. **Don't hand-roll it** — use the Python SDK.

```bash
pip install -e sdk/python
```

```python
from aif_client import AIFAgent

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
resp = agent.call("example_tool", {"query": "architecture overview"})
print(resp.status_code, resp.json())
```

The SDK loads the whole `agent.env` bundle and handles mTLS, the token (cached +
auto-refreshed), per-request DPoP proofs, and retry-on-401. Your code never
touches tokens, DPoP, or TLS config.

**Any other language** (Node, Go, curl, a Claude Code MCP server) — run the
sidecar and speak plain HTTP to `127.0.0.1`:

```bash
python -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
curl -X POST http://127.0.0.1:4001/example_tool -d '{"query":"authentication"}'
```

Full reference: [sdk/python/README.md](../sdk/python/README.md). Per-provider
wiring (Claude / OpenAI / Gemini / custom): [docs/PROVIDER_SETUP.md](PROVIDER_SETUP.md).

The gateway endpoint is `https://localhost:9090` (or your production hostname). It requires mTLS — plain HTTP connections are refused.

---

## Step 8 — Monitoring (optional)

Prometheus + Grafana, off by default — nothing above starts them.

```bash
make monitoring-up      # Grafana → http://localhost:3000   Prometheus → http://localhost:9099
```

Grafana opens with no login and one pre-loaded dashboard, **Agent Identity Fabric — Overview**: gateway pipeline throughput/latency/deny-reasons, Keycloak request rate, and Fabric peer/orderer health — all three scraped with zero extra config (Fabric and Keycloak already expose their own metrics; only the gateway needed instrumenting). identity-service is instrumented too, but its `/metrics` sits behind the same control-plane mTLS listener as the rest of its API, so Prometheus does not scrape it and its panels stay empty.

Generate some real traffic so the graphs aren't empty:

```bash
make provision
pip install -e sdk/python
python3 scripts/load-test-monitoring.py
```

This fires real requests (real mTLS + DPoP + tokens, via the SDK) at your provisioned agents — in-scope calls that should succeed, out-of-scope calls that should be denied, and a revoked-agent case — plus a batch of throwaway agents against identity-service so the enrollment-latency histogram has a real sample.

```bash
make monitoring-down    # stop Prometheus + Grafana; rest of the stack keeps running
```

Full detail (example PromQL queries, what `make down` does if monitoring is still up): see [README.md § Monitoring](../README.md#monitoring-optional).

---

## Step 9 — Revoke an agent

```bash
AGENT_ID=$(jq -r '.agent_id' agents/provisioned/my-agent/agent.json)
make revoke-agent ID="$AGENT_ID"
```

Expected output:
```
=== REVOCATION PROPAGATION DRILL ===
Agent ID     : a1b2c3d4-...
Ledger confirmation time : 1.23s
Polling gateway until agent is rejected...
Worst-case propagation   : 26.23s
[PASS] Under 30s target.
```

After revocation, any request from that agent returns 401 at Check 4, even with a valid Keycloak token.

---

## Step 10 — Tear down

```bash
make down        # stop containers and remove volumes
make reset       # full teardown + bring back up from clean state
make clean       # nuclear reset — removes ALL generated artifacts (prompts before deleting .env secrets)
make clean-hard  # same but non-interactive (CI-safe, skips all prompts)
```

If Prometheus/Grafana are running, `make down` asks first (interactive shell) or warns and leaves them up (non-interactive) — either way it prints `make monitoring-down` as the command to stop them. `make down` itself never touches monitoring unless you say yes.

Full clean + fresh start:
```bash
make clean-hard && make setup && make up && make provision
```

---

## Ports reference

| Port | Service |
|------|---------|
| 7050 | Fabric orderer (gRPC) |
| 7051 | SecurityOrg peer0 (gRPC) |
| 7054 | SecurityOrg Fabric CA |
| 8054 | BusinessOrg Fabric CA |
| 9054 | AuditOrg Fabric CA |
| 8080 | Keycloak Admin UI → http://localhost:8080/admin |
| 9000 | Keycloak management port — `health/ready` and `/metrics` (Keycloak 26 does not serve health on 8080) |
| 8082 | Identity service REST API — published on `127.0.0.1` only, HTTPS with a required client certificate (`https://127.0.0.1:8082`) |
| 9090 | Trust gateway (mTLS only — requires a client cert) |
| 9091 | Trust gateway metrics (`/metrics`, plain HTTP — separate from 9090 since Prometheus has no client cert; published on `127.0.0.1` only, since it is unauthenticated) |
| 8181 | MCP verification sink (internal only — not published on the host; reached only via the gateway) |
| 9099 | Prometheus (optional — `make monitoring-up`; 9090 was already taken by the gateway) |
| 3000 | Grafana (optional — `make monitoring-up`, no login) |

---

## Troubleshooting

**`make setup` says Fabric tools installed but `peer: command not found` in a new terminal**

The install added `~/fabric-tools/bin` to `~/.zshrc` (macOS/zsh) or `~/.bashrc` (Linux), but the current shell hasn't sourced it. Fix:

```bash
source ~/.zshrc    # macOS/zsh
# or
source ~/.bashrc   # Linux/bash
which peer         # should print ~/fabric-tools/bin/peer
```

---

**`make fabric-up` fails: `CORE_VM_DOCKER_HOSTCONFIG_NETWORKMODE` or chaincode container unreachable**

```bash
docker network ls | grep fabric_test
# If missing:
make down && make fabric-up
```

---

**`make provision` fails: `connection refused` on identity-service or Keycloak**

The stack must be up first. Check:

```bash
make status
curl --cacert identity-service/tls/client-ca.crt \
  --cert identity-service/tls/client.crt --key identity-service/tls/client.key \
  https://localhost:8082/health
curl http://localhost:9000/health/ready
```

Keycloak takes up to 90s to finish realm import on first boot. Check logs:

```bash
docker compose logs keycloak | tail -20
```

---

**A request is denied at Check 5 (OPA) with a scope mismatch**

There is no scope allowlist to edit — `policy/gateway.rego` checks
`input.requested_action` against `input.scope` and `input.ledger_scope`
directly (see the policy-authoring guide in
[docs/AGENT_MANIFEST.md](AGENT_MANIFEST.md)). Confirm the action name is
listed in your manifest's `scope:`, re-run `make provision` so Keycloak and
the ledger pick up the change, and if you edited `policy/gateway.rego`
directly, restart the gateway — it compiles the policy once at startup and
does not reload it.

---

**`oauth/.env` still contains `<replace-with-strong-password>`**

Run `make setup` — it generates proper random secrets. On a re-run, answer `y` at the "Regenerate oauth/.env?" prompt.

---

**Gateway returns 401 on every request**

Check `KEYCLOAK_GATEWAY_SECRET` in `gateway/.env` matches the `gateway-introspect` client secret in Keycloak:

```bash
cat gateway/.env | grep SECRET
# Compare with: Keycloak Admin UI → Clients → gateway-introspect → Credentials
```

Also verify Fabric peers are healthy — if any peer is down, Check 4 fails closed by design:

```bash
make status
docker compose ps
```

---

**`make provision` fails: identity-service returns 503**

Keycloak takes up to 90s to complete realm import. Wait for it to be healthy, then check identity-service:

```bash
docker compose ps keycloak     # wait for "healthy"
curl --cacert identity-service/tls/client-ca.crt \
  --cert identity-service/tls/client.crt --key identity-service/tls/client.key \
  https://localhost:8082/health
```

If identity-service returns 500:
```bash
bash scripts/bootstrap-provisioner.sh
docker compose restart identity-service
```

---

**`make revoke-agent` times out**

Resource contention on your Docker host:

```bash
docker stats
docker compose logs gateway | tail -20
```

If ledger confirmation exceeds 5 seconds on your hardware, the 30-second worst-case claim may not hold. This is a known limitation of single-node Raft on constrained hardware.

---

**Docker disk space after multiple `make reset` runs**

```bash
docker system prune      # remove stopped containers and dangling images
docker system prune -a   # remove ALL unused images (more aggressive)
```

---

**macOS Docker Desktop: `resource deadlock avoided` in container logs**

This is a known Docker Desktop VirtioFS bug. Bind-mounted files can return `EDEADLK` or block on `read()` for several minutes when first accessed.

The gateway and identity-service include retry logic (60 retries × a constant 5s ≈ 5-minute window). If retrying, wait — it should eventually succeed.

If permanently stuck (retry window exhausted), refresh the inode to clear the VirtioFS lock:

```bash
cp gateway/tls/server.crt /tmp/vfs_tmp && mv /tmp/vfs_tmp gateway/tls/server.crt
cp gateway/tls/server.key /tmp/vfs_tmp && mv /tmp/vfs_tmp gateway/tls/server.key
docker compose restart gateway
```

**Root cause:** VirtioFS holds a per-inode kernel lock. Moving a file to `/tmp` and back creates a new inode with no lock. This works even though the path is the same.

---

## Key design decisions

**Why Hyperledger Fabric?**
The ledger is append-only and cryptographically signed by multiple organizations. A revocation cannot be undone or backdated — making it a trustworthy source of truth for agent status, unlike a database any admin can edit.

**Why DPoP?**
A plain Bearer token can be stolen and replayed. DPoP binds the token to a specific cryptographic key — the agent must prove it holds the private key on every request (by signing method + URL + timestamp). A stolen DPoP token is useless without the matching key.

**Why OPA?**
Policy enforcement in application code mixes into business logic and is hard to audit. OPA keeps policy in a separate, readable Rego file (`policy/gateway.rego`) that can be versioned, reviewed, and tested independently.

**Why fail-closed?**
Any check could fail for legitimate technical reasons (Keycloak down, Fabric peer slow, OPA unreachable). A fail-open design lets requests through during outages — the opposite of security. AIF treats unavailability as a deny.


### Gateway → MCP mutual TLS

`make up` enables mutual TLS between the gateway and the tool server automatically —
the certificate is generated for you and no configuration is required. It is what
stops anything that can reach the tool server's port from bypassing all five checks.

Confirm it is on:

```bash
./tests/verify-mtls.sh          # 3 passed, 1 skipped by default
```

Two bypass attempts are refused and the gateway's own path still works. The
third case — a real Fabric-CA-issued agent cert refused by the CN pin — is
skipped unless `agents/provisioned/test-agent-allow/agent.crt` exists. To get
the full 4/4, provision that fixture first:

```bash
cp tests/agents/allow-agent.yaml agents/ && make provision
```

Full configuration reference, including how to point the gateway at your own MCP
server: [`MTLS_SETUP.md`](MTLS_SETUP.md).

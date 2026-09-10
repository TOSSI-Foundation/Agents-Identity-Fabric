# Agent Identity Fabric

**Cryptographic identity and authorization for AI agents.**

Every AI agent request passes through a 5-check pipeline before reaching any tool — mTLS certificate verification, DPoP proof-of-possession, Keycloak JWT introspection, Hyperledger Fabric ledger lookup, and OPA policy evaluation. All five must pass, in order. Any failure stops the request immediately and returns a deny. The MCP server that executes tools carries no scope/authorization logic of its own — it trusts the gateway's verified identity headers completely; enforcement lives entirely in the gateway. (As of the gateway→MCP mutual-TLS hardening, the tool server also refuses any connection that doesn't present the gateway's own certificate — see [`docs/MTLS_SETUP.md`](docs/MTLS_SETUP.md) — but that's transport-level bypass protection, not a second copy of the authorization logic.)

---

## Architecture

```
  AGENT                       TRUST GATEWAY (5 checks, fail-closed)
  ┌─────────┐  mTLS cert   ┌──────┐  ┌──────┐  ┌──────┐  ┌──────┐  ┌──────┐
  │Your     │─────────────▶│Check │─▶│Check │─▶│Check │─▶│Check │─▶│Check │
  │Agent    │  DPoP proof  │  1   │  │  2   │  │  3   │  │  4   │  │  5   │
  │(agent.  │  Bearer tok  │ mTLS │  │ DPoP │  │ JWT  │  │ HLF  │  │ OPA  │
  │ yaml)   │              └──────┘  └──────┘  └──────┘  └──────┘  └──────┘
  └─────────┘               401▲      401▲      401▲      401▲      403▲
                                │          │         │         │         │
                            DENY on any failure — downstream never reached
                                                       │
                                              All 5 pass │
                                                         ▼
  SUPPORTING SERVICES                         MCP VERIFICATION SINK
  ┌────────────────────┐                      ┌──────────────────────────┐
  │ Keycloak (OAuth AS)│ ◀── Check 3 ────────▶│ Echoes headers back as   │
  │ DPoP-bound JWTs    │                      │  X-Human-Sub             │
  └────────────────────┘                      │  X-Agent-DID             │
  ┌────────────────────┐                      │  X-Agent-Scope           │
  │ OPA Policy Engine  │ ◀── Check 5 ────────▶│  X-Delegation-Depth      │
  │ Rego: scope+depth  │                      │  X-HLF-Verified          │
  └────────────────────┘                      │ proof — no function      │
  ┌────────────────────┐                      └──────────────────────────┘
  │ Hyperledger Fabric │ ◀── Checks 4+3 ──┐
  │ AgentRegistry      │                  │
  │ DelegationChain    │   Identity Service (REST API)
  │ RevocationMgr      │   POST /agents   → provisions X.509 cert + HLF record
  └────────────────────┘   POST /delegations → writes delegation chain
                           (wraps Fabric CA + chaincode submissions)
```

---

## Install and run

```bash
make aif-build   # one-time: builds cmd/aif and symlinks it onto PATH (uses sudo)
aif setup        # one-time: installs Fabric tooling, generates secrets
aif up           # brings up Fabric, Keycloak, identity-service, the gateway
```

Point it at your own tools — one line in a root `.env`, which you create
(it's gitignored, and every value has a working default without it):

```bash
echo "DOWNSTREAM_URL=http://host.docker.internal:8000" >> .env
```

That's the whole integration for a single-backend deployment: your existing
tool server keeps running exactly as it is, and the gateway goes in front of
it. Tools split across several backends use `aif tool add <name> --url ...`
instead. Full `.env` reference — every variable, and the two rules that
cost people an afternoon — in
[`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md#the-root-env-file).

Then write and provision an agent:

```bash
cp agents/_template.yaml agents/my-agent.yaml
# edit: name, scope, owner
aif agent agents/my-agent.yaml    # issues an X.509 cert + Keycloak client
```

Add `--yes` to provision without the confirmation prompt (CI, deploy
scripts, anywhere without a TTY).

`aif` is one binary in front of the `make`/`docker compose` underneath it
(`make aif-build` is what puts it on your PATH) —
see `aif` with no arguments for the full command list, or
[`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md#aif-command-reference) for what
each one does and what it actually creates.

**This README is the map, not the walkthrough.** For writing a tool server,
routing tools to backends, writing policy, connecting an agent, and every
gotcha this project has actually hit running it for real — follow
[`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) step by step. Already have your
own agents and tool server, just not this gateway in front of them yet?
That doc's first section is for you specifically.

---

## SDKs

Two native SDKs, same wire format, same gateway — pick whichever matches
your agent's runtime. Neither should be hand-rolled: passing all five
checks means presenting an mTLS client cert, holding a DPoP-bound OAuth
token, and attaching a fresh DPoP proof to every request.

**Python**
```bash
pip install -e sdk/python
```
```python
from aif_client import AIFAgent

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
resp = agent.call("search_web", {"query": "fabric ca"})   # runs the full 5-check gateway
```
Reference: [`sdk/python/README.md`](sdk/python/README.md).

**TypeScript / Node**
```bash
cd sdk/typescript && npm install && npm run build
```
```typescript
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv("agents/provisioned/my-agent/agent.env");
const resp = await agent.call("search_web", { query: "fabric ca" });
```
Reference: [`sdk/typescript/README.md`](sdk/typescript/README.md).

**Can't embed either** (a compiled binary, curl, a quick manual test, a
language with no SDK yet)? Run the bundled sidecar instead — plain HTTP in,
fully authenticated request out, works from anything:

```bash
aif connect curl my-agent
curl -X POST http://127.0.0.1:<port>/search_web -d '{"query":"fabric ca"}'
```

---

## How It Works (short version)

**Provisioning:** A call to `POST /agents` on the identity-service triggers Fabric CA enrollment, issuing an X.509 certificate whose Subject **Common Name** is the Fabric CA enrollment ID, `agent-<uuid>`. No Subject Alternative Name is set, and the DID is deliberately not carried as a cert attribute at all (`identity-service/service.go` `buildCSR`, `identity-service/ca.go` `Register`). Check 1 reconstructs the DID from the CN by swapping the `agent-` prefix for `did:fabric:agent:` (`gateway/mtls.go`). The DID and cert hash are registered to the Fabric ledger (`AgentRegistry` chaincode). The cert and private key are returned to the caller once, and the key is *also* retained by the service, encrypted at rest with age-scrypt under `WALLET_PASSPHRASE` (`identity-service/wallet.go`). That wallet is dev-grade key custody, not an HSM.

**Each request:** The agent presents its X.509 cert over mTLS (Check 1), attaches a per-request DPoP proof binding the HTTP method, the URL, and — via `ath` — the access token it accompanies (Check 2), and sends that DPoP-bound Bearer token from Keycloak (Check 3). The gateway queries the Fabric ledger for active/revoked status and the delegation chain depth (Check 4), requires the token's `client_id` to name the same agent the certificate does, and refuses any path that is not a single action name, then passes all context to OPA for scope and depth policy evaluation (Check 5). All five must pass; on any failure the request stops and the downstream MCP server is never contacted.

**Revocation:** `POST /revoke` writes to `RevocationMgr` chaincode. The gateway's Fabric cache (TTL = 25 seconds) expires and the next request sees the revoked status. Worst-case propagation: ledger confirmation time + 25 seconds, targeting under 30 seconds total.

---

## Monitoring (optional)

Off by default — `aif up` never starts it. Bring it up separately, on top of an already-running stack:

```bash
make monitoring-up      # Grafana → http://localhost:3000   Prometheus → http://localhost:9099
```

Grafana opens with anonymous viewer access and one pre-loaded dashboard, **Agent Identity Fabric — Overview**, covering:

- **Trust gateway** — pipeline throughput and latency (p50/p95/p99), denials broken down by which of the 5 checks failed, and per-check latency (mTLS/DPoP/JWT/Fabric/OPA) so a slowdown is attributable to a specific check.
- **identity-service** — agent enrollment (cert + DID issuance) latency, broken into CA register / CA enroll / ledger write / wallet store sub-steps, plus enrolled/revoked counts. These panels ship empty: identity-service serves `/metrics` on the same control-plane listener as the rest of its API, which requires a client certificate, so the shipped `monitoring/prometheus.yml` does not scrape it — see the comment there for the two ways to wire it up.
- **Keycloak** — request rate and average latency (native Quarkus metrics; `KC_METRICS_ENABLED=true`).
- **Hyperledger Fabric** — orderer/peer node health and ledger height (native Fabric operations metrics — already enabled in `network/docker-compose-net.yml`, nothing extra to configure).

Config lives in `monitoring/` (`prometheus.yml` scrape targets, `grafana/provisioning/` for the datasource + dashboard auto-load, `grafana/dashboards/aif-overview.json` for the dashboard itself — edit and it reloads within 30s, no rebuild). No auth in front of Grafana — dev/demo only, see [Production Gaps](#production-gaps).

### Run / stop / measure

**Run** — bring up the full stack, then monitoring, then generate some real traffic so the graphs aren't empty:

```bash
aif up                                              # Fabric + Keycloak + gateway + identity-service
make monitoring-up                                  # Prometheus + Grafana
aif agent agents/my-agent.yaml                       # issues real certs/tokens
python3 scripts/load-test-monitoring.py             # after: pip install -e sdk/python
```

`load-test-monitoring.py` uses the real `aif_client` SDK (real mTLS + DPoP + tokens, not mocked) to fire both in-scope calls (expect 200) and out-of-scope calls (expect 403) against your provisioned agents, plus calls against a revoked agent (expect 401), and separately creates + revokes a batch of throwaway agents directly against identity-service so the enrollment-latency histogram has a real sample size. Edit the constants at the top of the script (`IN_SCOPE_CALLS_PER_AGENT`, etc.) to change the volume, and the agent-name constants to match your own `agents/*.yaml`.

**Measure** — open `http://localhost:3000` (Grafana, no login) and the **Agent Identity Fabric — Overview** dashboard, or query Prometheus directly:

```bash
# example: p95 pipeline latency over the last 15 minutes
curl -sG http://localhost:9099/api/v1/query \
  --data-urlencode 'query=histogram_quantile(0.95, sum(rate(aif_gateway_pipeline_duration_seconds_bucket[15m])) by (le))'

# example: denials by which check failed
curl -sG http://localhost:9099/api/v1/query \
  --data-urlencode 'query=sum(rate(aif_gateway_requests_total{outcome="deny"}[15m])) by (denied_check)'
```

**Stop** — `make monitoring-down` stops Prometheus + Grafana only, leaving the rest of the stack running. `aif down` (which stops everything) checks first: if monitoring is running, an interactive shell is asked "Stop them too? [y/N]" (default keeps them running); a non-interactive shell just prints a warning and leaves them up. Either way it always prints the exact command to stop monitoring afterward.

---

## Production Gaps

This is a working proof-of-concept. Before any real deployment:

- **Key custody** — replace the file wallet (`filippo.io/age` scrypt) with an HSM or KMS (AWS KMS / Thales).
- **Keycloak** — runs in `start-dev` mode; requires production mode + TLS + external database.
- **RFC 8693 delegation** — the `sub=human, act=agent` model is approximated via protocol mappers; full RFC 8693 requires a custom Keycloak SPI.
- **Raft consensus** — single-node, crash-fault-tolerant only; not Byzantine fault tolerant.
- **Gateway HA** — single instance; needs a cluster for real load. DPoP replay resistance and the Fabric revocation cache are both scoped to that single instance today — see [`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md) §5.
- **Fabric CA credentials** — `adminpw` appears in dev config files, and `scripts/bootstrap-provisioner.sh` defaults `PROVISIONER_CA_SECRET` to `provisionerpw`; replace both before any shared environment.
- **PQC** — classical crypto only in MVP; ML-DSA/ML-KEM migration path is designed but not built. Transport is already post-quantum-*capable* (TLS 1.3 floor, hybrid ML-KEM key agreement) — this gap is about the identity/signing layer, not the wire.
- **Grafana auth** — the optional monitoring dashboard (`make monitoring-up`) runs with anonymous viewer access; put it behind real auth (or a VPN/tunnel) before exposing it anywhere but localhost.
- **JWT introspection is uncached** — every request makes a live call to Keycloak. Local JWKS verification would remove that round-trip, but isn't built.

---

## Documentation

**Start here:** [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) — the one walkthrough, from a fresh checkout or from an existing multi-agent system, including the `aif` command reference.

| Doc | What it covers |
|---|---|
| [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) | The full deployment walkthrough — writing a tool server, routing, policy, connecting an agent, known gotchas, the `aif` command reference |
| [`docs/QUICKSTART.md`](docs/QUICKSTART.md) | Getting the stack itself running for the first time — ports reference, troubleshooting, key design decisions |
| [`docs/AGENT_MANIFEST.md`](docs/AGENT_MANIFEST.md) | Manifest field reference, scope granularity, tool routing, writing policy (`_param_limits`, `_delegate_allowlist`), Keycloak sync |
| [`docs/AUTHORING_RULES.md`](docs/AUTHORING_RULES.md) | The constraints on the two files you hand-write — every enforced limit, what defaults bite, and which policy rules must not be weakened |
| [`docs/PROVIDER_SETUP.md`](docs/PROVIDER_SETUP.md) | Per-provider credential usage — Claude, OpenAI, Gemini, custom/homegrown |
| [`docs/TOOL_SERVER_SPEC.md`](docs/TOOL_SERVER_SPEC.md) | The header contract your own tool server must satisfy, in any language |
| [`docs/MTLS_SETUP.md`](docs/MTLS_SETUP.md) | Gateway↔MCP mutual TLS — how it works, verifying it, using it with your own MCP server |
| [`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md) | Trusted/untrusted components, threats addressed and not addressed, deployment assumptions |
| [`docs/ZERO_TRUST.md`](docs/ZERO_TRUST.md) | NIST SP 800-207 tenet-by-tenet positioning — where the Zero Trust claim holds and where it ends |
| [`sdk/python/README.md`](sdk/python/README.md) | The Python SDK: `AIFAgent`, the cross-language sidecar proxy, the MCP bridge, how the auth works |
| [`sdk/typescript/README.md`](sdk/typescript/README.md) | The TypeScript/Node SDK — same API shape as Python, zero runtime dependencies |
| [`CONTRIBUTING.md`](CONTRIBUTING.md) | Project structure, pipeline invariants, running the test suites, commit style |

# Agent Identity Fabric

**Cryptographic identity and authorization for AI agents.**

AIF puts a gateway in front of the tools your AI agents call. Every request must prove who the agent is and what it may do before the tool server sees it: a client certificate, a DPoP proof bound to the access token, a live token check with Keycloak, the agent's status and delegation chain on a Hyperledger Fabric ledger, and an OPA policy decision. Any failure refuses the request, and every decision is written as a signed record.

This repository is a working development stack. Read [Before production](#before-production) before running it anywhere shared.

## How it fits together

Each request, in order. Checks 1 to 5 are the gateway's checks:

```mermaid
flowchart LR
    AG["Agent code<br/>with the AIF SDK"]
    KC["Keycloak"]
    GW["gateway"]
    LED["Fabric ledger<br/>3 organizations"]
    TS["Tool server<br/>(mcp-demo or yours)"]

    AG -- "(1) token request with DPoP proof<br/>(only when no valid token is cached)" --> KC
    AG -- "(2) call with client certificate, DPoP proof, token<br/>(check 1 mTLS, check 2 DPoP)" --> GW
    GW -- "(3) introspect the token (check 3)" --> KC
    GW -- "(4) agent status and delegation chain (check 4)" --> LED
    GW -- "(5) policy inside the gateway (check 5),<br/>then forward over mTLS with identity headers" --> TS
```

Provisioning happens once per agent and is not on the request path:

```mermaid
flowchart LR
    CLI["aif CLI or<br/>make provision"]
    IDS["identity-service"]
    LED2["Fabric CA and ledger"]
    KC2["Keycloak"]
    BUN["agents/provisioned/NAME/<br/>credential bundle"]

    CLI -- "(A) enroll agent, record delegation" --> IDS
    IDS -- "(B) certificate and ledger writes" --> LED2
    CLI -- "(C) OAuth client and scopes" --> KC2
    CLI -- "(D) write agent.crt, agent.key, agent.env" --> BUN
```

The gateway runs these stages in order and stops at the first failure:

| Stage | Refused with |
|---|---|
| 1. Client certificate (mTLS) | 401 |
| 2. DPoP proof, bound to the token by `ath` | 401 |
| 3. Token introspection with Keycloak | 401 |
| 4. Ledger: agent active, not revoked, valid delegation chain | 401 |
| Token belongs to the same agent as the certificate | 403 |
| Path is a single action name | 403 |
| Body is a JSON object, no query string | 400 |
| 5. OPA policy: scope, parameter bounds, depth, expiry | 403 |
| Route exists (only when per-tool routing is on) | 502 |
| Decision record signed | 503 |

[`gateway/README.md`](gateway/README.md) explains each stage, the headers the tool server receives, and every setting.

## Quick start

This path brings the stack up on one Linux machine and makes one authorized call.

### 1. Prerequisites

- Linux, or macOS with bash 4 or newer and GNU coreutils (the scripts use `declare -A` and GNU `date`).
- Docker with the Compose plugin, and your user in the `docker` group. `make setup` installs Docker if it is missing but does not add you to the group:

  ```bash
  sudo usermod -aG docker "$USER"   # then log out and back in
  ```

- `git`, `make`, `sudo`, `openssl`.
- Python 3.10 or newer with `venv`, for the SDK.

`make setup` checks and installs the rest (Go, `jq`, `curl`, OPA, and the Fabric `fabric-ca-client` and `configtxgen` binaries), then asks about secrets. `make check-prereqs` only checks. Open a new login shell afterwards (or run `source /etc/profile.d/golang.sh`) so the newly installed Go is on your `PATH`.

```bash
git clone <repository-url> AIF && cd AIF
make setup
```

### 2. Start the stack

```bash
make up
```

This starts the Fabric network, deploys the three chaincodes, enrolls the `system-provisioner` identity, generates development secrets and TLS certificates, and starts Keycloak, `identity-service`, the `gateway` and `mcp-demo`. It takes several minutes the first time. `make status` shows what is running.

### 3. Provision an agent

The template already grants `example_tool`, the one action the bundled `mcp-demo` serves.

```bash
cp agents/_template.yaml agents/my-agent.yaml
make provision            # answer y at the prompt, or: make provision ARGS=--yes
```

The bundle lands in `agents/provisioned/my-agent/`: `agent.crt`, `agent.key`, `agent.env`, `agent.json`. [`agents/README.md`](agents/README.md) describes every manifest field.

### 4. Make a call

```bash
python3 -m venv .venv && . .venv/bin/activate
pip install -e sdk/python
python3 - <<'PY'
from aif_client import AIFAgent

with AIFAgent.from_env("agents/provisioned/my-agent/agent.env") as agent:
    resp = agent.call("example_tool", {"note": "hello"})
    print(resp.status_code, resp.json())
PY
```

A `200` with `agent_did`, `delegation_depth` and `hlf_verified` in the body means all stages passed. The SDK handled the certificate, the token, the DPoP proofs and token refresh. [`sdk/README.md`](sdk/README.md) compares the Python SDK, the TypeScript SDK, the local proxy for any language and the MCP bridge.

### 5. Prove it refuses

```bash
make e2e
```

This live test enrolls three fixture agents and expects `200`, a `403` from policy and a `401` for a revoked agent. It needs three exported client secrets first; [`docs/QUICKSTART.md`](docs/QUICKSTART.md#step-7-run-the-end-to-end-test) shows the two commands.

### 6. Stop

```bash
make down
```

> [!CAUTION]
> `make down` removes every `dev-peer*` chaincode image on the host, not only this project's, and `make clean` / `make clean-hard` delete volumes named `network_ca_*`, `network_orderer.*` and `network_peer0.*`. On a machine that runs another Fabric network, read [`scripts/README.md`](scripts/README.md) first.

## Repository map

| Folder | What it is |
|---|---|
| [`gateway/`](gateway/README.md) | The trust gateway: checks, gates, forwarding, decision records, metrics |
| [`policy/`](policy/README.md) | The OPA policy the gateway evaluates at check 5, and how to change it |
| [`chaincode/`](chaincode/README.md) | `agentregistry`, `delegationchain`, `revocationmgr` smart contracts |
| [`network/`](network/README.md) | The Fabric network: organizations, peers, CAs, channel, policies |
| [`identity-service/`](identity-service/README.md) | Control-plane API that enrolls agents, records delegations, revokes |
| [`oauth/`](oauth/README.md) | Keycloak realm, bootstrap script and secret flow |
| [`agents/`](agents/README.md) | Agent manifests you write, and the credential bundles provisioning creates |
| [`cmd/aif/`](cmd/aif/README.md) | The `aif` CLI: bring-up, agents, tools, connecting clients |
| [`cmd/provision-agents/`](cmd/provision-agents/README.md) | The provisioner behind `make provision` and `aif agent` |
| [`cmd/revocation-service/`](cmd/revocation-service/README.md) | A polled, single-service trust anchor for comparison experiments |
| [`mcp-demo/`](mcp-demo/README.md) | A verification tool server that echoes the identity the gateway verified |
| [`sdk/`](sdk/README.md) | Python and TypeScript client SDKs |
| [`scripts/`](scripts/README.md) | Bring-up, secrets, teardown, provisioning wrappers and helpers |
| [`tests/`](tests/README.md) | Live verification suites |
| [`monitoring/`](monitoring/README.md) | Optional Prometheus and Grafana |
| [`docs/`](docs/README.md) | Guides and reference documents |

## Where to go next

- **Run it on a shared machine or integrate your own tools:** [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md), then [`docs/TOOL_SERVER_SPEC.md`](docs/TOOL_SERVER_SPEC.md) and [`docs/MTLS_SETUP.md`](docs/MTLS_SETUP.md).
- **Write agents:** [`agents/README.md`](agents/README.md), [`sdk/README.md`](sdk/README.md), [`docs/PROVIDER_SETUP.md`](docs/PROVIDER_SETUP.md).
- **Restrict what agents can do:** [`policy/README.md`](policy/README.md) and [`docs/AUTHORING_RULES.md`](docs/AUTHORING_RULES.md).
- **Change delegation depth, cache lifetime, passwords or organizations:** the "Change it for your deployment" section of [`gateway/`](gateway/README.md), [`network/`](network/README.md), [`chaincode/`](chaincode/README.md) and [`oauth/`](oauth/README.md).
- **Review security:** [`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md).
- **Contribute:** [`CONTRIBUTING.md`](CONTRIBUTING.md).

## Before production

The shipped stack uses development defaults. Each item links to where it is configured.

- [ ] **Passwords and secrets.** The Fabric CAs start with `admin:adminpw` and the provisioner enrolls with `provisionerpw` ([`network/README.md`](network/README.md)). Keycloak admin and wallet secrets are generated per install ([`scripts/README.md`](scripts/README.md)).
- [ ] **Certificates.** The gateway, `mcp-demo` and control-plane certificates are self-signed and valid for 365 days.
- [ ] **Exposed ports.** Fabric, Keycloak (8080, 9000) and the gateway (9090) are published on all interfaces; identity-service, gateway metrics, Prometheus and Grafana are loopback only. Grafana allows anonymous viewing.
- [ ] **Keycloak** runs in `start-dev` mode with its embedded database.
- [ ] **Key custody.** Agent keys in the identity-service wallet are encrypted with `age` (scrypt passphrase); use an HSM or KMS for real deployments. The `system-provisioner` key signs ledger writes and decision records, and is mounted into identity-service, the gateway and `mcp-demo`.
- [ ] **One gateway process.** DPoP replay protection and the ledger cache are per process, and token introspection calls Keycloak on every request.
- [ ] **Consensus.** One Raft orderer; crash fault tolerant, not Byzantine fault tolerant.
- [ ] **Chaincode containers.** The Fabric peers mount the host Docker socket to run chaincode.

[`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md) lists what AIF defends against and what it does not.

## License

MIT. See [`LICENSE`](LICENSE).

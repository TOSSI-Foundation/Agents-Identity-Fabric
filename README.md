<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

<p align="center">
  <img src="docs/images/tossi_logo.webp" width="96" alt="TOSSI logo">
</p>

<h1 align="center">TOSSI Agent Identity Fabric</h1>

<p align="center">
  Cryptographic identity and authorization for the AI agents of TOSSI: a gateway that checks every tool call an agent makes.
</p>

<p align="center">
  <a href="#getting-started"><b>Getting started</b></a>
  &nbsp;·&nbsp;
  <a href="https://tossi.org/docs/">Documentation</a>
  &nbsp;·&nbsp;
  <a href="#standards-alignment">Standards alignment</a>
  &nbsp;·&nbsp;
  <a href="#build-from-source">Build from source</a>
</p>

## Overview

TOSSI Agent Identity Fabric (AIF) puts a gateway in front of the tools that AI agents call. Every request must prove
who the agent is and what it may do before the tool server sees it: a client certificate, a DPoP proof bound to the
access token, a live token check with Keycloak, the agent's status and delegation chain on a Hyperledger Fabric
ledger, and an OPA policy decision. Any failure refuses the request, and every decision is written as a signed record.

The design is aligned with the AIMS reference model of the IETF WIMSE working group
([draft-ietf-wimse-aims-00](https://datatracker.ietf.org/doc/draft-ietf-wimse-aims/)).
[Standards alignment](#standards-alignment) maps each layer.

This repository is a working development stack. Read [Before production](#before-production) before running it
anywhere shared.

| Item | Value |
|---|---|
| Languages | Go (gateway, identity-service, chaincode, CLI), Python and TypeScript (client SDKs), Rego (policy) |
| Ledger | Hyperledger Fabric 2.5.16, Fabric CA 1.5.21, three organizations, one Raft orderer |
| Identity provider | Keycloak 26.6.3 |
| Policy engine | Open Policy Agent, embedded in the gateway |
| Licence | Apache-2.0 |

## Features

| Feature | Description |
|---|---|
| mTLS client certificates | Each agent has an X.509 certificate from the Fabric CA, checked on every call (check 1). |
| DPoP-bound tokens | A DPoP proof on every request, bound to the access token by `ath` (check 2). |
| Token introspection | The gateway checks each access token live with Keycloak (check 3). |
| Ledger identity | One DID per agent (`did:fabric:agent:<uuid>`). Agent status, delegations and revocations are kept on a Fabric ledger shared by three organizations (check 4). |
| Delegation chains | Every request is checked against the agent's delegation chain. A sub-delegation must have a scope that is a subset of its parent's. |
| Policy as code | An OPA policy checks scope, parameter bounds, delegation depth and expiry (check 5). |
| Signed decision records | Every allow and deny is logged as an ECDSA-signed record. |
| Client SDKs | Python and TypeScript SDKs, a local proxy for any language, and an MCP bridge. |
| Monitoring | Optional Prometheus and Grafana. |

## How it works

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

The ports published by `docker-compose.yml`:

| Service | Port |
|---|---|
| Keycloak | 8080, and 9000 for the management interface |
| gateway (agent traffic, mTLS and DPoP) | 9090 |
| gateway metrics | 9091, loopback only |
| identity-service | 8082, loopback only |
| Prometheus, Grafana (optional) | 9099 and 3000, loopback only |

## Getting started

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
git clone https://github.com/TOSSI-Foundation/tossi-aif.git && cd tossi-aif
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

## Build from source

`make up` builds the `identity-service`, `gateway` and `mcp-demo` images from their Dockerfiles with Docker Compose.
Each Go component is its own module and can be built and tested on its own:

```bash
make aif-build                                       # the aif CLI, linked into /usr/local/bin
cd gateway && go test ./...                          # gateway unit tests, no live stack needed
cd identity-service && go test -count=1 ./...
(cd chaincode/agentregistry && go test -count=1 ./...)   # also delegationchain and revocationmgr
```

`make help` lists every target, including `validate-agents`, `revoke-agent`, `monitoring-up` and `reset`.

## Project layout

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

## Standards alignment

AIF is aligned with the AIMS reference model ([draft-ietf-wimse-aims-00](https://datatracker.ietf.org/doc/draft-ietf-wimse-aims/), *AI Identity Management System*, IETF WIMSE working group, Informational, September 2026). AIMS defines no new protocol. It describes the functions an agent identity system needs as a stack (identifier, credentials, provisioning, authentication, authorization, and monitoring with remediation), with policy and compliance spanning every layer, and it points to existing standards for each: WIMSE and SPIFFE identifiers, OAuth 2.0, token introspection, the OAuth Security Best Current Practice (RFC 9700) and the Shared Signals Framework.

"Aligned" here means every AIMS layer has a working AIF counterpart, as mapped below. It is not a conformance claim: the draft is at revision 00 and defines no conformance tests.

The left column is the layer stack of the draft (its Figure 2), and the right column is what implements each layer in AIF:

```mermaid
flowchart LR
    subgraph AIMS["AIMS reference model"]
        M6["Monitoring, observability<br/>and remediation"]
        M5["Authorization"]
        M4["Authentication"]
        M3["Provisioning"]
        M2["Credentials"]
        M1["Identifier"]
        MP["Policy<br/>(spans all layers)"]
        MC["Compliance<br/>(spans all layers)"]
    end
    subgraph AIF["AIF"]
        F6["Signed decision record per request,<br/>revocation written to the ledger"]
        F5["Keycloak client per agent, introspection (check 3),<br/>delegation chain (check 4), OPA (check 5)"]
        F4["Client certificate over mTLS (check 1),<br/>DPoP proof per request (check 2)"]
        F3["identity-service and provision-agents<br/>write the credential bundle"]
        F2["X.509 certificate from the Fabric CA,<br/>DPoP-bound access token"]
        F1["One DID per agent,<br/>in the certificate and on the ledger"]
        FP["policy/gateway.rego and<br/>agent manifests, in git"]
        FC["Ledger history and signed<br/>decision records as evidence"]
    end
    M6 -.- F6
    M5 -.- F5
    M4 -.- F4
    M3 -.- F3
    M2 -.- F2
    M1 -.- F1
    MP -.- FP
    MC -.- FC
```

| AIMS layer | What the draft asks | What AIF does | Status |
|---|---|---|---|
| Identifier (§6) | Exactly one WIMSE identifier per agent: a URI naming the agent inside a trust domain. | One DID per agent, `did:fabric:agent:<uuid>`, stored on the ledger and carried in the certificate. It is unique and stable, but it has no trust-domain part, so it is not in WIMSE form. | Partial |
| Credentials (§7) | Credentials cryptographically bound to the identifier, with an explicit expiry, preferably short-lived. Static API keys are an anti-pattern. | An X.509 certificate from the Fabric CA (valid for one year) and a 5-minute access token bound to the agent's DPoP key. The Keycloak client secret the agent uses to request tokens is static. | Partial |
| Provisioning (§8) | Issuance at runtime with automatic rotation, and posture assessment at issuance. The LLM must never have access to credentials. | Issued once by `make provision` or `aif agent`; renewing means reprovisioning. No posture assessment. The key is used by the SDK, local proxy or MCP bridge, and the model only calls tools through them. | Partial |
| Authentication (§9) | mTLS, or an application-layer proof such as WIMSE Proof Tokens or HTTP Message Signatures. | mTLS with the agent certificate (check 1) and a DPoP proof bound to the token on every request (check 2). DPoP is not a WIMSE Proof Token; it is one of the two sender-constraining methods RFC 9700 recommends. | Aligned |
| Authorization (§10) | OAuth 2.0 with the agent as `client_id` and the user it acts for as `sub`; opaque tokens checked by introspection; tools do not pass the agent's token on. | One Keycloak client per agent, whose `client_id` must match the certificate's agent (403 otherwise). Introspection (check 3) and OPA policy (check 5). The owner is the root edge of the delegation chain on the ledger (check 4) instead of the token `sub`. The gateway removes `Authorization` and `DPoP` before forwarding. | Aligned |
| Monitoring and remediation (§11) | Tamper-evident audit of every decision with listed fields; revoked authorization must not be used once revocation is signalled; Shared Signals (SSF/CAEP) for change notifications. | Every allow and deny is logged as an ECDSA-signed record with `ts`, `agent_did`, `human_sub`, `action`, `decision` and `failed_check`. Each record is signed on its own, so a deleted line goes unnoticed. Revocation is a ledger write the gateway enforces once its cache entry expires (`HLF_CACHE_TTL`, 25 s by default). No correlation ID or risk field, and no push signal. | Partial |
| Policy (§12) | Policy as code, versioned and reviewable. | Rego in [`policy/`](policy/README.md) and YAML manifests in [`agents/`](agents/README.md). | Aligned |
| Compliance (§13) | Audit recorded evidence against the policy. | The ledger keeps identities, delegations and revocations; the gateway emits signed decision records. No compliance reporting is built in. | Evidence only |

**Where AIF goes further than the draft.** Identity, delegation and revocation records live on a Hyperledger Fabric ledger shared by three organizations, where a chaincode write needs endorsements from a majority of them, instead of in one identity provider's database. Every request is checked against the agent's delegation chain, and the policy limits its depth and expiry; the chaincode only accepts a sub-delegation whose scope is a subset of its parent's. The policy bounds individual request parameters, and a token is refused unless it belongs to the same agent as the client certificate.

**Open alignment work.** Three gaps need design and chaincode work; none of them is a configuration change:

1. **Short-lived certificates with automatic rotation (§7, §8).** Certificates last a year and change only through reprovisioning, which also issues a new DID. Rotating under the same DID needs a re-enrollment path in identity-service, and a registry chaincode function to replace `certHash` on the agent record, which otherwise keeps the first certificate's hash.
2. **Posture assessment at issuance (§8).** Provisioning trusts the operator who runs it. AIMS expects evidence about the agent's runtime (for example SPIFFE workload attestation, TPM or TEE evidence) to decide whether a credential is issued and for how long. That is a new trust input to identity-service and to the ledger record.
3. **Revocation push (§11).** The gateway sees a revocation only when its cache entry expires, and no chaincode emits events today. Closing the gap needs revocation events from the chaincode, cache eviction in the gateway on each event, and a Shared Signals (SSF/CAEP) transmitter for parties outside AIF.

Smaller steps, each contained in one or two components: a WIMSE-form identifier such as `wimse://<trust-domain>/agent/<uuid>` next to the DID, Keycloak "Signed JWT" client authentication (RFC 7523) in place of the static client secret, and a request ID in the decision record. [`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md#5-threats-not-addressed) covers what the current gaps allow.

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

## Documentation

- **Run it on a shared machine or integrate your own tools:** [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md), then [`docs/TOOL_SERVER_SPEC.md`](docs/TOOL_SERVER_SPEC.md) and [`docs/MTLS_SETUP.md`](docs/MTLS_SETUP.md).
- **Write agents:** [`agents/README.md`](agents/README.md), [`sdk/README.md`](sdk/README.md), [`docs/PROVIDER_SETUP.md`](docs/PROVIDER_SETUP.md).
- **Restrict what agents can do:** [`policy/README.md`](policy/README.md) and [`docs/AUTHORING_RULES.md`](docs/AUTHORING_RULES.md).
- **Change delegation depth, cache lifetime, passwords or organizations:** the "Change it for your deployment" section of [`gateway/`](gateway/README.md), [`network/`](network/README.md), [`chaincode/`](chaincode/README.md) and [`oauth/`](oauth/README.md).
- **Review security:** [`docs/THREAT_MODEL.md`](docs/THREAT_MODEL.md).
- **Contribute:** [`CONTRIBUTING.md`](CONTRIBUTING.md).

## License

Licensed under the Apache License, Version 2.0 (see [LICENSE](LICENSE)). Copyright 2026 TOSSI Foundation.
`network/peercfg/core.yaml` comes from Hyperledger Fabric and keeps its original notice; see [NOTICE](NOTICE).
Go, Python and TypeScript dependencies are fetched at build time under their own licences.

## References

| Project | Use in this repository | Licence |
|---|---|---|
| [Hyperledger Fabric](https://github.com/hyperledger/fabric) | Ledger network (peers 2.5.16, orderer, Fabric CA 1.5.21); `network/peercfg/core.yaml` is taken from it | Apache-2.0 |
| [fabric-gateway](https://github.com/hyperledger/fabric-gateway) | Ledger client in the gateway and identity-service | Apache-2.0 |
| [fabric-contract-api-go](https://github.com/hyperledger/fabric-contract-api-go) | The three chaincodes | Apache-2.0 |
| [Open Policy Agent](https://github.com/open-policy-agent/opa) | Policy evaluation in the gateway (check 5) | Apache-2.0 |
| [jwx](https://github.com/lestrrat-go/jwx) | JWT and DPoP handling in the gateway | MIT |
| [age](https://github.com/FiloSottile/age) | Encryption of agent keys in the identity-service wallet | BSD-3-Clause |
| [Prometheus client_golang](https://github.com/prometheus/client_golang) | Metrics of the gateway and identity-service | Apache-2.0 |
| [gRPC-Go](https://github.com/grpc/grpc-go) | Transport to the Fabric peers | Apache-2.0 |
| IETF draft-ietf-wimse-aims-00 | AI Identity Management System reference model (see [Standards alignment](#standards-alignment)) | Specification |
| IETF RFC 9449 | OAuth 2.0 Demonstrating Proof of Possession (DPoP) | Specification |
| IETF RFC 9700 | Best Current Practice for OAuth 2.0 Security | Specification |
| IETF RFC 7662 | OAuth 2.0 Token Introspection | Specification |

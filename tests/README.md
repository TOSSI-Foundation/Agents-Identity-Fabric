<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / tests

# tests

Live verification suites that run against a running stack, and the fixture agent manifests they use. Unit tests are not here; they sit next to the code they test (see [Every test command](#every-test-command)). Read this before you run a suite by hand, or to find which test covers what. None of these suites runs in CI.

```mermaid
flowchart LR
    VM["verify-mtls.sh"] -->|"curl containers on app_net"| MCP["mcp-demo :8181"]
    VC["verify-chaincode.sh"] -->|"docker exec cli"| PEERS["Fabric peers<br/>agent-trust-channel"]
    VG["verify-gateway.py"] -->|"Python SDK"| GW["gateway :9090"]
    E2E["make e2e<br/>scripts/e2e_gateway_test.go"] --> GW
    GW --> MCP
    GW -.->|"verify-gateway.py only"| SOA["server_ops_app<br/>not in this repository"]
```

## At a glance

| Item | Value |
|---|---|
| Contents | `verify-mtls.sh`, `verify-chaincode.sh`, `verify-gateway.py`, and `agents/` (three fixture manifests) |
| Needs | a running stack; each suite lists its own prerequisites below |
| Run from | the repository root |
| Results | `PASS`, `FAIL` and `SKIP` lines, a summary line, exit `0` only if nothing failed |
| In-tree end-to-end test for the gateway | `make e2e` (in `scripts/`, not here) |
| State changes | `verify-chaincode.sh` writes to the ledger on every run; the others do not write (provisioning the fixtures does) |

| Suite | Proves | Works against the shipped stack |
|---|---|---|
| [`verify-mtls.sh`](#verify-mtlssh) | `mcp-demo` refuses every client except the gateway's certificate | yes (case 3 needs the `test-agent-allow` fixture) |
| [`verify-chaincode.sh`](#verify-chaincodesh) | Delegation rules and write authorization hold on the live ledger | yes |
| [`verify-gateway.py`](#verify-gatewaypy) | Scope and parameter limits end to end, and signed decision records | no: needs the external `server_ops_app` tool server |

## verify-mtls.sh

Checks that nothing on the Docker network can reach `mcp-demo` directly with forged identity headers. Every attempt sends `X-HLF-Verified: true`, an invented `X-Agent-DID`, `X-Human-Sub`, `X-Agent-Scope: example_tool` and `X-Delegation-Depth: 1` to `POST /example_tool`.

### Prerequisites

- The stack is up (`make up`): Docker network `app_net` and `mcp-demo` on `mcp-demo:8181` with mTLS.
- Docker can pull `curlimages/curl:latest`.
- `identity-service/keystore/provisioner-cert.pem` and `provisioner-key.pem` (written by `make up`) and `mcp-demo/tls/server.crt`.
- For case 3 only: the `test-agent-allow` fixture is provisioned, so `agents/provisioned/test-agent-allow/agent.crt` exists (see [Provision the fixture agents](#provision-the-fixture-agents)).

### Run

```bash
./tests/verify-mtls.sh
```

Run it from the repository root; it uses relative paths.

| Case | Attempt | Passes when |
|---|---|---|
| 1 | Plain HTTP to `http://mcp-demo:8181/example_tool` | the HTTP status is anything but `200` |
| 2 | HTTPS with no client certificate | the connection fails (`000`) |
| 3 | HTTPS with the real, CA-issued `test-agent-allow` certificate, whose Common Name is not the gateway's | the connection is refused at the TLS layer: status `000` and curl exit code `35`, `55` or `56` (with TLS 1.3 the server rejects the certificate just after the handshake, so the code depends on timing). Only this proves the Common Name pin. |
| 4 | `GET https://mcp-demo:8181/health` with the gateway's provisioner certificate | the status is `200` |

Case 3 runs curl as your user (`--user "$(id -u):$(id -g)"`) so it can read `agent.key`, which is mode 0600. Case 4 runs as `65532:65532`, the group that may read `provisioner-key.pem`. Each case times out after 10 s.

### Expected output

Without the fixture, case 3 prints `SKIP` and is not counted:

```text
── Direct-to-MCP bypass attempts (all must be refused) ──────────────
  PASS  plain HTTP + forged headers refused (HTTP 400)
  PASS  HTTPS without client cert refused at handshake
  SKIP  no provisioned test-agent-allow cert
  PASS  gateway identity still reaches /health (HTTP 200)

  mTLS: 3 passed, 0 failed
```

With `test-agent-allow` provisioned, the `SKIP` line becomes `PASS  valid agent cert with wrong CN refused (CN pin holds)` and the summary is `mTLS: 4 passed, 0 failed`. The status in case 1 is whatever `mcp-demo` answers to plain HTTP on its TLS port.

## verify-chaincode.sh

Drives the deployed chaincode through the `cli` container and checks 13 assertions on the live ledger.

### Prerequisites

- The Fabric network with chaincode deployed and the provisioner identity bootstrapped: `make fabric-up` (part of `make up`). It needs container `cli`, channel `agent-trust-channel`, chaincodes `delegationchain` and `revocationmgr`, and the `system-provisioner` MSP under `network/organizations`.
- Docker, and GNU `date` (it uses `date -u -d '+24 hours'`, so it runs on Linux, not stock macOS).
- No environment variables.

### Run

```bash
bash tests/verify-chaincode.sh
```

| Section | Assertions |
|---|---|
| Depth is derived | a human-rooted delegation gets depth 1; a sub-delegation gets depth 2 from its parent; a parent with no delegation cannot delegate |
| Scope attenuation | a child asking for more scope than its parent is refused |
| Single active edge | a second active delegation to the same agent is refused |
| Ceiling inheritance | `GetChainInfo` reports depth 2, and the effective scope is the intersection along the chain |
| Transitive revocation | revoking the parent edge invalidates the child's chain |
| Mint authorization | a BusinessOrg identity cannot mint an edge, and the refused mint left no state; a SecurityOrg admin without the `system-provisioner` role can neither mint an edge nor revoke an agent (checked by error text, not only by failure) |
| Determinism | SecurityOrg and BusinessOrg peers return byte-identical `GetChainInfo` |

The last line is `chaincode: 13 passed, 0 failed` when everything holds.

### What it writes to the ledger

Every run picks a random suffix `<R>` (bash `$RANDOM`) and commits, as the `system-provisioner` identity:

1. Delegation edge `d-root-<R>` from `alice@corp` to `did:fabric:agent:A<R>`, scope `read_invoices approve_payment`, ceiling 3, expiring 24 hours later.
2. Delegation edge `d-sub-<R>` from `did:fabric:agent:A<R>` to `did:fabric:agent:B<R>`, scope `read_invoices`.
3. A revocation of `d-root-<R>`.

The refused writes commit nothing, and queries write nothing. Ledger writes cannot be deleted, so these records stay on the channel until the network is recreated (`make down`, then `make up`). Each write is sent for endorsement to two of the three peers, `peer0.securityorg.example.com:7051` and `peer0.businessorg.example.com:9051`, which satisfies the channel's MAJORITY endorsement policy. Do not run it against a ledger you use for anything else.

## verify-gateway.py

Calls the live gateway through the Python SDK and checks 13 assertions: an in-scope call, `scale_service` parameter limits (replicas 4 and 8 allowed; 16, the string `"4"` and a missing value denied), out-of-scope calls denied, a second agent allowed, and, from the gateway container's log, that decision records exist, all carry a signature, include both allows and denies, and name `opa` as the failed check for some denies.

> [!IMPORTANT]
> This suite was written for an external tool server, `server_ops_app`, which serves `get_metrics`, `scale_service` and `restart_service` and is not in this repository. Against the shipped `mcp-demo`, which serves only `/example_tool`, the allow cases fail. Use `make e2e` to test the shipped stack end to end.

### Prerequisites

- The stack is up, with the gateway's `DOWNSTREAM_URL` pointing at a running `server_ops_app`.
- All three fixtures provisioned: `test-agent-allow`, `test-agent-deny`, `test-agent-secondary` (see below).
- The shipped policy bound `scale_service.replicas` between 1 and 8 in `policy/gateway.rego`.
- `gateway/tls/server.crt` (the script sets `AIF_GATEWAY_CA` to it).
- The Python SDK's dependencies importable by `python3` (the script adds `sdk/python` to its import path itself).
- The `docker` CLI and the gateway container `agent-identity-fabric-gateway-1`.
- A `tests/results/` directory. It is not in the repository and the script does not create it; without it the script prints its summary and then fails writing `tests/results/gateway-verify.json`.

### Run

```bash
mkdir -p tests/results
python3 tests/verify-gateway.py
```

`AIF_ROOT` overrides the repository root. The last line is `gateway: <n> passed, <m> failed`; the counts are also written to `tests/results/gateway-verify.json`. The decision record checks read the container's whole log, so records from earlier traffic can satisfy them.

## Fixture agents (`tests/agents`)

| File | Agent name | Scope and tools | Used by |
|---|---|---|---|
| [`agents/allow-agent.yaml`](agents/allow-agent.yaml) | `test-agent-allow` | `get_metrics`, `scale_service` | `verify-mtls.sh` case 3 (certificate only), `verify-gateway.py` |
| [`agents/deny-agent.yaml`](agents/deny-agent.yaml) | `test-agent-deny` | `read_docs`, `search_docs` | `verify-gateway.py` |
| [`agents/secondary-agent.yaml`](agents/secondary-agent.yaml) | `test-agent-secondary` | `get_metrics`, `list_services` | `verify-gateway.py` |

All three have owner addresses under `example.com`, `max_delegation_depth: 3` and `delegation_expires_hours: 24`. Their comments refer to `server_ops_app`, the tool server `verify-gateway.py` targets, which is not part of this repository.

### Provision the fixture agents

Provisioning reads manifests only from `agents/`. Copy each fixture there under its agent name, so the `aif` commands that take a file name find it, then provision:

```bash
cp tests/agents/allow-agent.yaml agents/test-agent-allow.yaml
make provision ARGS=--yes
```

For `verify-gateway.py`, also copy `deny-agent.yaml` to `agents/test-agent-deny.yaml` and `secondary-agent.yaml` to `agents/test-agent-secondary.yaml` before provisioning. `make provision` provisions every manifest in `agents/` and skips agents that are already active. Each fixture becomes a real identity on the ledger and a Keycloak client. To take one out again:

```bash
aif agent remove test-agent-allow
```

## Relation to the other tests

- `make e2e` runs `TestE2EGatewayMatrix` in [`scripts/e2e_gateway_test.go`](../scripts/e2e_gateway_test.go): three identities call `POST /example_tool` on the shipped stack and must get `200` (allowed), `403` (policy deny) and `401` (revoked on the ledger). It is the in-tree end-to-end test for the gateway. It needs the Keycloak fixture client secrets; see [scripts/README.md](../scripts/README.md).
- [`scripts/integration-test.sh`](../scripts/integration-test.sh) exercises all three chaincodes through the `cli` container with fixed IDs, so it runs once per network; see [chaincode/README.md](../chaincode/README.md).
- Unit tests run without a stack and are listed below.

## Every test command

Run each command from the repository root.

| Kind | Command | Needs | Tests |
|---|---|---|---|
| Unit | `cd gateway && go test ./...` | Go | 68 |
| Unit | `cd identity-service && go test ./...` | Go | 37 |
| Unit | `cd mcp-demo && go test ./...` | Go | 4 |
| Unit | `cd cmd/provision-agents && go test ./...` | Go | 3 |
| Unit | `cd cmd/aif && go test ./...` | Go | 1 (argument ordering) |
| Unit | `cd chaincode/agentregistry && go test ./...` | Go | 12 |
| Unit | `cd chaincode/delegationchain && go test ./...` | Go | 31 |
| Unit | `cd chaincode/revocationmgr && go test ./...` | Go | 9 |
| Unit | `cd sdk/python && python3 -m pytest -q` | Python 3.10+, SDK dependencies, `pytest` | 34 collected: 32 run, 2 skip without Keycloak |
| Unit | `cd sdk/typescript && npm install && npm test` | Node 18+ | 14 |
| Unit | `python3 scripts/test_validate_agents.py` | PyYAML | self-check, prints `OK` |
| Unit | `python3 scripts/test_policy_rules_to_rego.py` | PyYAML | self-check, prints `OK` |
| Static | `make validate-agents` | PyYAML | manifests against routes and policy |
| Static | `cd scripts && go vet -tags e2e ./...` | Go | compiles the e2e test without running it |
| Live | `make e2e` | `make up`, `E2E_ALLOW_SECRET`, `E2E_DENY_SCOPE_SECRET`, `E2E_REVOKED_SECRET` | 1 (three cases) |
| Live | `cd sdk/python && python3 -m pytest tests/test_integration_keycloak.py -v` | Keycloak, `AIF_KC_CLIENT`, `AIF_KC_SECRET` (and `AIF_KC_INTROSPECT_CLIENT`, `AIF_KC_INTROSPECT_SECRET` for the second test) | 2 |
| Live | `cd identity-service && WALLET_PASSPHRASE=devpass CA_TLS_CERT=$(cd .. && pwd)/network/organizations/fabric-ca/securityorg/ca-cert.pem go test -v -tags integration -run TestAgentLifecycle -timeout 120s` | Fabric network, `fabric-ca-client`; creates and revokes a real agent | 1 |
| Live | `bash scripts/integration-test.sh` | Fabric network; fixed IDs, once per network | 7 |
| Live | `./tests/verify-mtls.sh` | stack, Docker | 4 cases (1 skips without the fixture) |
| Live | `bash tests/verify-chaincode.sh` | Fabric network, GNU `date`; writes to the ledger | 13 |
| Live | `python3 tests/verify-gateway.py` | stack with `server_ops_app`, three fixtures, `tests/results/` | 13 |

`cd scripts && go test -tags oauth_test .` compiles only DPoP helper code and runs no tests. `cmd/revocation-service` has no tests. `go test` caches passing results; add `-count=1` to force a live test to run again.

## Troubleshooting

<details><summary><code>verify-mtls.sh</code> case 3 fails with <code>curl exit 58</code></summary>

curl could not read `agent.key`. The file is mode 0600 and owned by whoever provisioned the agent, and curl runs as your user. Run the suite as the user that ran `make provision`.

</details>

<details><summary><code>verify-mtls.sh</code> case 4 fails with <code>HTTP 000</code></summary>

The gateway's own certificate could not reach `mcp-demo`: the stack is down, the network `app_net` does not exist, or you did not run from the repository root, so the mounted certificate paths are wrong. Cases 1 and 2 still pass in that situation, because a failed connection also counts as a refusal. Start the stack with `make up` and run `./tests/verify-mtls.sh` from the root.

</details>

<details><summary><code>verify-chaincode.sh</code>: <code>date: invalid option</code>, or every case fails</summary>

A `date` error means a non-GNU `date` (macOS); run it on Linux. If every invoke fails, the Fabric network or the `cli` container is not running, or `make fabric-up` did not finish bootstrapping the provisioner.

</details>

<details><summary><code>verify-gateway.py</code> ends with <code>FileNotFoundError</code> for <code>tests/results/gateway-verify.json</code></summary>

Create the directory first: `mkdir -p tests/results`.

</details>

<details><summary><code>verify-gateway.py</code>: the <code>200</code> cases fail against the shipped stack</summary>

Expected. The shipped `mcp-demo` does not serve `get_metrics` or `scale_service`. The suite needs `server_ops_app`; use `make e2e` for the shipped stack.

</details>

## Related

- [scripts/README.md](../scripts/README.md): `make e2e` setup and the helper scripts
- [chaincode/README.md](../chaincode/README.md): the contracts `verify-chaincode.sh` checks
- [mcp-demo/README.md](../mcp-demo/README.md): the tool server `verify-mtls.sh` attacks
- [gateway/README.md](../gateway/README.md): the checks and decision records
- [agents/README.md](../agents/README.md): manifest format and provisioning
- [sdk/python/README.md](../sdk/python/README.md): SDK tests
- [docs/MTLS_SETUP.md](../docs/MTLS_SETUP.md): gateway to tool server mutual TLS

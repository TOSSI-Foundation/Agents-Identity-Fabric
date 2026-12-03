<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Contributing to Agent Identity Fabric

## Development setup

Install the prerequisites in [docs/QUICKSTART.md](docs/QUICKSTART.md#prerequisites) first. In short: Linux, or macOS with bash 4 or newer and GNU coreutils first on `PATH`; `make`, `git`, `curl`, `sudo`, `openssl`; Docker with Compose v2 and your user in the `docker` group; Go 1.26 or newer on `PATH`; Python 3.10 or newer with `venv` and PyYAML; `jq` and `bc`; Node 18 or newer for the TypeScript SDK. `make setup` installs Docker, Go, jq, OPA and the Fabric binaries, but not the rest.

```bash
git clone <repo-url>
cd <repo-directory>
make setup   # install prerequisites, configure secrets
make up      # start the full stack
```

Go versions differ per module:

| Module | `go.mod` |
|---|---|
| `gateway`, `identity-service`, `mcp-demo`, `cmd/provision-agents`, `cmd/revocation-service` | `go 1.26.4` |
| `cmd/aif` | `go 1.21.0` |
| `chaincode/agentregistry`, `chaincode/delegationchain`, `chaincode/revocationmgr`, `scripts` | `go 1.22`, `toolchain go1.24.1` |

The Fabric peers build the chaincode inside Fabric's chaincode build image, not with your host Go. The `make` targets add `~/fabric-tools/bin` to `PATH`; add it yourself only when you run Fabric scripts by hand.

## Project structure

Tracked top-level files: `README.md`, `CONTRIBUTING.md`, `LICENSE`, `Makefile`, `docker-compose.yml`, `.gitignore`.

| Folder | Contents | README |
|---|---|---|
| `agents/` | Agent manifest template; your `agents/<name>.yaml` files and `agents/provisioned/` are gitignored | [agents/README.md](agents/README.md) |
| `chaincode/` | Go chaincodes `agentregistry`, `delegationchain`, `revocationmgr` (one module each) | [chaincode/README.md](chaincode/README.md) |
| `cmd/aif/` | Go: the `aif` CLI | [cmd/aif/README.md](cmd/aif/README.md) |
| `cmd/provision-agents/` | Go: the provisioner behind `make provision`, and `tool-endpoints.yaml` | [cmd/provision-agents/README.md](cmd/provision-agents/README.md) |
| `cmd/revocation-service/` | Go: in-memory revocation baseline for `TRUST_ANCHOR=polled`, not part of the compose stack | [cmd/revocation-service/README.md](cmd/revocation-service/README.md) |
| `docs/` | QUICKSTART, DEPLOYMENT, AGENT_MANIFEST, AUTHORING_RULES, PROVIDER_SETUP, TOOL_SERVER_SPEC, MTLS_SETUP, THREAT_MODEL | [docs/README.md](docs/README.md) |
| `gateway/` | Go: the trust gateway (checks 1 to 5 plus binding, action, params, routing and signed decision records) | [gateway/README.md](gateway/README.md) |
| `identity-service/` | Go: control-plane API that enrolls agents with the Fabric CA and writes the ledger | [identity-service/README.md](identity-service/README.md) |
| `mcp-demo/` | Go: bundled tool server; checks the gateway headers and accepts only the gateway's client certificate | [mcp-demo/README.md](mcp-demo/README.md) |
| `monitoring/` | Prometheus configuration and Grafana dashboard and provisioning | [monitoring/README.md](monitoring/README.md) |
| `network/` | Fabric network: `configtx.yaml`, CA and peer compose files, `peercfg/`, `VERSIONS.md` | [network/README.md](network/README.md) |
| `oauth/` | Keycloak realm export, `.env.example`, `scripts/bootstrap-keycloak.sh` | [oauth/README.md](oauth/README.md) |
| `policy/` | `gateway.rego`, the OPA policy the gateway evaluates in check 5 | [policy/README.md](policy/README.md) |
| `scripts/` | Shell scripts behind the `make` targets, Python helpers, and the Go module with the e2e test | [scripts/README.md](scripts/README.md) |
| `sdk/` | Python SDK (`sdk/python`) and TypeScript SDK (`sdk/typescript`) | [sdk/README.md](sdk/README.md) |
| `tests/` | Live verification suites and fixture manifests (`tests/agents/`) | [tests/README.md](tests/README.md) |

There is no root `go.mod`. Run Go commands from inside each module directory.

## Making changes

**Gateway pipeline changes.** Every change to `gateway/` must:

1. Keep the pipeline fail-closed: an error denies, never allows.
2. Not add a path from a policy evaluation failure to an allow.
3. Pass the gateway unit tests and `make e2e` before you open a PR.

**Chaincode changes.** Run the module's unit tests first (`(cd chaincode/<name> && go test ./...)`). `make up` does not upgrade chaincode that is already deployed, and `scripts/deploy-cc.sh` is not re-runnable against committed chaincode. Either rebuild the network with `make down && make up` (this discards the ledger) or upgrade in place with a higher `CC_SEQUENCE`, as described in [chaincode/README.md](chaincode/README.md#upgrade-deployed-chaincode). Then run `bash tests/verify-chaincode.sh` and `make e2e`.

**Policy changes.** `policy/gateway.rego` has a `default allow := false` invariant. A new rule must default to `false` and allow only on an explicit pass, and `allow` must name it. Keep new rules and the `_param_limits` and `_delegate_allowlist` maps in `gateway.rego`: the gateway unit tests load only that file (through the symlink `gateway/testdata/policy/gateway.rego`), and a second definition of `_param_limits` with a different value in another file makes every request fail (a conflicting `_delegate_allowlist` fails requests that send `X-Delegated-By`). There are no `.rego` test files; run `(cd gateway && go test ./...)`, which evaluates the production policy. If you change the core rules, also update the fixture `gateway/testdata/policy_params/gateway.rego`. See [policy/README.md](policy/README.md#testing).

**SDK changes.** The Python and TypeScript SDKs implement the same DPoP proof and `agent.env` parsing, and their tests mirror each other. Change both, and run both test suites.

**Security-relevant changes.** Run `make e2e` and the gateway unit tests, including `audit_failclosed_test.go`, `pipeline_test.go`, `dpop_ath_test.go` and `decision_test.go`. Those tests state the invariants in code. Keep [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) in step with any change to what the gateway trusts, and update the folder README of the component you changed.

## Running tests

The complete list, with prerequisites and test counts, is in [tests/README.md](tests/README.md#every-test-command). Run the commands below from the repository root; the subshells keep each `cd` from affecting the next line.

### Unit tests (no live stack needed)

```bash
(cd gateway && go test ./...)
(cd identity-service && go test ./...)
(cd mcp-demo && go test ./...)
(cd cmd/aif && go test ./...)
(cd cmd/provision-agents && go test ./...)
(cd chaincode/agentregistry && go test ./...)
(cd chaincode/delegationchain && go test ./...)
(cd chaincode/revocationmgr && go test ./...)
python3 scripts/test_validate_agents.py        # needs PyYAML, prints OK
python3 scripts/test_policy_rules_to_rego.py   # needs PyYAML, prints OK
```

`cmd/revocation-service` has no tests.

Python SDK, inside a virtual environment:

```bash
cd sdk/python
python3 -m venv .venv
source .venv/bin/activate
pip install -e '.[dev]'
python3 -m pytest -q
```

Two tests in `tests/test_integration_keycloak.py` skip unless a live Keycloak and client credentials are set; see [sdk/python/README.md](sdk/python/README.md#tests).

TypeScript SDK (Node 18 or newer):

```bash
cd sdk/typescript
npm install
npm test
```

### Tests that need a live stack

These need `make up` first. Some write to the ledger on every run.

| Command | What it needs | Reference |
|---|---|---|
| `make e2e` | `E2E_ALLOW_SECRET`, `E2E_DENY_SCOPE_SECRET`, `E2E_REVOKED_SECRET` exported (see below) | [scripts/README.md](scripts/README.md#e2e_gateway_testgo) |
| `./tests/verify-mtls.sh` | Docker; case 3 skips unless the `test-agent-allow` fixture is provisioned | [tests/README.md](tests/README.md#verify-mtlssh) |
| `bash tests/verify-chaincode.sh` | Fabric network, GNU `date`; writes to the ledger | [tests/README.md](tests/README.md#verify-chaincodesh) |
| `bash scripts/integration-test.sh` | Fabric network; uses fixed IDs, so it runs once per network | [scripts/README.md](scripts/README.md) |
| identity-service integration test (build tag `integration`) | Fabric network, `fabric-ca-client`, `WALLET_PASSPHRASE` and an absolute `CA_TLS_CERT` (command below) | [identity-service/README.md](identity-service/README.md#tests) |
| `python3 tests/verify-gateway.py` | The external `server_ops_app` tool server, not in this repository | [tests/README.md](tests/README.md#verify-gatewaypy) |

`make e2e` drives the real gateway (mTLS, DPoP, token introspection, ledger, OPA) with its own fixture identities, independent of `agents/`, and covers the allow path and both deny paths (OPA scope mismatch, ledger revocation). It fails unless the fixture client secrets are exported:

```bash
set -a; . ./oauth/.env; set +a
bash oauth/scripts/bootstrap-keycloak.sh      # prints an export line per fixture client
export E2E_ALLOW_SECRET=<value>
export E2E_DENY_SCOPE_SECRET=<value>
export E2E_REVOKED_SECRET=<value>
make e2e
```

To run it again by hand without a cached result:

```bash
(cd scripts && go test -count=1 -v -tags e2e -run TestE2EGatewayMatrix -timeout 120s .)
```

identity-service integration test:

```bash
(cd identity-service && WALLET_PASSPHRASE=devpass \
  CA_TLS_CERT=$(cd .. && pwd)/network/organizations/fabric-ca/securityorg/ca-cert.pem \
  go test -v -tags integration -run TestAgentLifecycle -timeout 120s)
```

`go test -tags oauth_test .` in `scripts/` compiles DPoP helper code only and runs no tests.

## Clean / reset

```bash
make clean       # remove generated artifacts (prompts before removing the .env secrets)
make clean-hard  # same, without prompts
```

`make clean` keeps `identity-service/tls/` and `mcp-demo/tls/`. Full cycle from scratch (then export the e2e secrets as above before `make e2e`):

```bash
make clean-hard && make setup && make up
```

`make down`, `make reset` and `make clean` also remove Docker images and volumes by name pattern, which can affect other projects on the same host; see [scripts/README.md](scripts/README.md#teardown).

## Security issues

For security vulnerabilities, do not open a public issue. Report them privately to the maintainers; the repository does not publish a dedicated security contact yet. Include a reproduction case and the affected component.

## Commit style

`<type>: <short description>`, where type is one of `feat`, `fix`, `chore`, `docs`, `refactor`, `test`. A body is optional but encouraged for non-obvious changes. Keep commits atomic.

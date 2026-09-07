# Contributing to Agent Identity Fabric

## Development setup

```bash
git clone <repo-url>
cd agent-identity-fabric
make setup   # install prerequisites, generate secrets
make up      # start full stack
make e2e     # full 5-check gateway pipeline test
```

Requirements: Go 1.26+ (the gateway, identity-service, mcp-demo and both `cmd/` service modules declare `go 1.26.4`), Docker Desktop 4.x, Hyperledger Fabric tools 2.5.x + CA 1.5.x at `~/fabric-tools/bin`.

On macOS: add `~/fabric-tools/bin` to your PATH before running `make up`.

## Project structure

```
gateway/            Go: 5-check authorization pipeline (mTLS→DPoP→JWT→HLF→OPA)
identity-service/   Go: X.509 issuance + Fabric ledger writes via REST API
chaincode/          Go: AgentRegistry, DelegationChain, RevocationMgr chaincodes
policy/             Rego: gateway.rego — scope, depth, chain-TTL policy
mcp-demo/           Go: downstream MCP server (zero auth logic)
oauth/              Keycloak realm export + bootstrap scripts
network/            Hyperledger Fabric network config (configtx.yaml, the CA/peer compose files, peercfg/, VERSIONS.md)
scripts/            Shell: network-up, deploy-cc, bootstrap-provisioner, clean-all, etc.
docs/               QUICKSTART, DEPLOYMENT, AGENT_MANIFEST, AUTHORING_RULES, PROVIDER_SETUP, TOOL_SERVER_SPEC, MTLS_SETUP, THREAT_MODEL, ZERO_TRUST
```

## Making changes

**Gateway pipeline changes** — every change to `gateway/` must:
1. Keep the pipeline fail-closed (errors deny, never allow).
2. Not introduce new code paths from OPA failure to allow.
3. Pass `make e2e` before opening a PR.

**Chaincode changes** — test with `go test ./...` inside the chaincode directory first, then deploy against a live network with `make fabric-up` and verify via `make e2e`.

**Policy changes** — the OPA policy (`policy/gateway.rego`) has a `default allow := false` invariant. Any new rule must be allow-on-explicit-pass only. Run the OPA unit tests if present.

**Security-relevant changes** — run `make e2e`, then the gateway's fail-closed unit suites (`cd gateway && go test ./...`, which include `audit_failclosed_test.go`, `pipeline_test.go`, `dpop_ath_test.go` and `decision_test.go`). Those tests are the enforceable statement of the invariants; keep `docs/THREAT_MODEL.md` in step with any change to what the gateway trusts.

## Running tests

Every Go directory here is its own module (no root `go.mod` — see "Project
structure" above), so `go test ./...` is run **from inside each module
directory**, not from the repo root.

### Unit tests — no live stack needed, safe to run anytime

```bash
cd gateway                    && go test ./...
cd identity-service            && go test ./...
cd mcp-demo                     && go test ./...
cd chaincode/agentregistry           && go test ./...
cd chaincode/delegationchain         && go test ./...
cd chaincode/revocationmgr           && go test ./...
```
(`cmd/aif`, `cmd/provision-agents`, `cmd/revocation-service` have no test
files yet — a real gap, not an oversight in this list.)

### Tests that need a live stack — gated behind build tags so they can't run by accident

```bash
make e2e         # full 5-check pipeline; wraps the command below
cd scripts && go test -tags e2e -run TestE2EGatewayMatrix -timeout 120s .
```
The e2e test (`scripts/e2e_gateway_test.go`) drives the real gateway — mTLS, DPoP,
Keycloak introspection, Fabric ledger, OPA — end-to-end, using its own fixture
identities (independent of anything in `agents/*.yaml`) to exercise the allow
path and both deny paths (OPA scope mismatch, ledger revocation).

```bash
cd scripts && go test -tags oauth_test .           # live Keycloak DPoP token flow
cd identity-service && go test -tags integration . # live Fabric network (identity-service/integration_test.go)
```

### Python SDK tests (`sdk/python/`)

```bash
cd sdk/python
pytest                            # everything under tests/
pytest tests/test_client.py -v    # one file
```
All of these are self-contained unit tests (some spawn a real, local fixture
process rather than mocking — e.g. `test_mcp_adapter.py` — but none reach
outside the machine) except `test_integration_keycloak.py`, which needs a
live Keycloak and auto-skips itself when one isn't reachable:
```bash
export AIF_KC_URL=http://localhost:8080   # optional, this is the default
export AIF_KC_CLIENT=e2e-allow            # a client from the realm
                                           # (created by oauth/scripts/bootstrap-keycloak.sh)
export AIF_KC_SECRET=<secret>
pytest tests/test_integration_keycloak.py -v
```

## Clean / reset

```bash
make clean       # remove all generated artifacts (prompts before removing secrets)
make clean-hard  # same, non-interactive (CI-safe)
make clean && make setup && make up && make e2e   # full cycle from scratch
```

## Security issues

For security vulnerabilities, do not open a public issue. Email the maintainer directly (see repo metadata). Include a reproduction case and the affected component.

## Commit style

`<type>: <short description>` — type is one of `feat`, `fix`, `chore`, `docs`, `refactor`, `test`. Body is optional but encouraged for non-obvious changes. Keep commits atomic.

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / scripts

# scripts

This folder holds the shell scripts behind the `make` targets (prerequisites, secrets, Fabric network, provisioning, teardown), a few Python helpers for manifests, policy and load, and the Go module with the live end-to-end test. Operators run most of these through `make`; contributors run the helpers and tests directly. Many scripts change Docker state, delete generated files, or write secrets, so check the index below before you run one by hand.

Run every script from the repository root. The shipped scripts create development material: self-signed certificates, fixed Fabric CA passwords such as `adminpw`, and a provisioner enrollment secret that defaults to `provisionerpw`.

## At a glance

| Item | Value |
|---|---|
| Languages | bash (Linux, bash 4 or later, GNU coreutils), Python 3 with PyYAML, Go |
| Entry points | `make up`, `make down`, `make provision`, `make e2e`, `make validate-agents`, `make revoke-agent ID=...`, `make clean` |
| Go module | [`go.mod`](go.mod), test files only, build tags `e2e` and `oauth_test` |
| Needs | Docker with Compose, `openssl`, `curl`; Fabric binaries (`fabric-ca-client`, `configtxgen`) in `~/fabric-tools/bin`; `jq` and `bc` for `revoke-agent`; Go for provisioning and e2e |
| Installs prerequisites | `make setup` or `make check-prereqs` (read-only) |
| Related script outside this folder | [`oauth/scripts/bootstrap-keycloak.sh`](../oauth/scripts/bootstrap-keycloak.sh), see [oauth/README.md](../oauth/README.md) |

## What `make up` runs

`make up` runs `fabric-up` and then `app-up`. Any non-zero exit stops `make`.

```mermaid
flowchart TB
    subgraph fabric["make fabric-up"]
        A["network-up.sh<br/>CAs, crypto, genesis, orderer, peers"] --> B["create-channel.sh<br/>(called by network-up.sh)"]
        B --> C["deploy-cc.sh<br/>install, approve, commit 3 chaincodes"]
        C --> D["bootstrap-provisioner.sh<br/>system-provisioner cert and key"]
    end
    subgraph app["make app-up"]
        E["gen-secrets.sh<br/>.env files, dev TLS"] --> F["docker compose up -d --build keycloak"]
        F --> G["oauth/scripts/bootstrap-keycloak.sh<br/>(stdout discarded)"]
        G --> H["gen-gateway-secret.sh<br/>writes gateway/.env"]
        H --> I["docker compose up -d --build<br/>identity-service gateway mcp-demo"]
    end
    D --> E
```

`make fabric-up` prepends `~/fabric-tools/bin` to `PATH`. When you run a Fabric script by hand, do the same: `export PATH="$HOME/fabric-tools/bin:$PATH"`.

## Script index

"Re-run" says whether running the script again on a live stack is safe.

| File | Purpose | How to run | Prerequisites | Side effects | Re-run |
|---|---|---|---|---|---|
| [`install-prereqs.sh`](install-prereqs.sh) | Check and install Docker, Docker Compose, Go, git, curl, jq, OPA, Fabric binaries | `make setup`; `make check-prereqs` (`--check`, read-only) | sudo for installs | Installs packages, Go under `/usr/local`, OPA to `/usr/local/bin/opa`, Fabric binaries to `~/fabric-tools`, edits shell rc files; reads `network/VERSIONS.md` and `gateway/go.mod`. No checksum verification of downloads | Yes |
| [`configure-secrets.sh`](configure-secrets.sh) | Interactive `.env` setup | `make setup` or `bash scripts/configure-secrets.sh` | openssl, git, a terminal | Writes missing `oauth/.env` and `identity-service/.env` (0600) directly and asks before overwriting an existing one; refuses a path that is not gitignored; shows `gateway/.env` masked | Yes, but see [Rotate secrets](#rotate-secrets) |
| [`gen-secrets.sh`](gen-secrets.sh) | Non-interactive secrets and dev TLS | `make app-up` | openssl; Docker for the key group change | Creates missing `.env` files and TLS directories, see [Secret generation](#secret-generation) | Yes, never overwrites |
| [`gen-gateway-secret.sh`](gen-gateway-secret.sh) | Read the `gateway-introspect` secret from Keycloak | `make app-up` | Running `keycloak` container, `oauth/.env`, curl | Rewrites `gateway/.env` (0600); may regenerate the secret in Keycloak if it is the placeholder | Yes |
| [`gen-server-cert.sh`](gen-server-cert.sh) | Self-signed server cert for your own tool server | `scripts/gen-server-cert.sh <CN> <output-dir> [extra IP or host ...]` | openssl | Writes `<output-dir>/server.crt`, `server.key` (key 0644); prints `DOWNSTREAM_CA=<output-dir>/server.crt` | Yes, keeps an existing cert |
| [`network-up.sh`](network-up.sh) | Start CAs, enroll identities, generate genesis and channel artifacts, start orderer, peers, `cli`, create the channel | `make fabric-up` | Docker, `fabric-ca-client`, `configtxgen`; ports 7050, 7051, 9051, 11051, 7054, 8054, 9054, 9443 to 9446, 17054 to 19054 free | Deletes and regenerates `network/organizations/{peerOrganizations,ordererOrganizations,fabric-ca}`; creates `network/system-genesis-block`, `network/channel-artifacts`, network `fabric_test` | No, run `make down` first |
| [`create-channel.sh`](create-channel.sh) | Create `agent-trust-channel`, join three peers, set anchor peers | Called by `network-up.sh` | Running `cli` container | Copies `network/peercfg/core.yaml` into `cli`; ledger changes | No |
| [`deploy-cc.sh`](deploy-cc.sh) | Package, install, approve and commit `agentregistry`, `delegationchain`, `revocationmgr` | `make fabric-up` | bash 4, running network | Copies chaincode into `cli`; peers build chaincode images; version `1.0`, sequence `1` | No |
| [`bootstrap-provisioner.sh`](bootstrap-provisioner.sh) | Register and enroll `system-provisioner` on the SecurityOrg CA | `make fabric-up` | `fabric-ca-client`, openssl, Docker | Writes `identity-service/keystore/provisioner-cert.pem` and `provisioner-key.pem` (key 0640, group 65532) | Not recommended |
| [`lib-org-perms.sh`](lib-org-perms.sh) | Helper functions `normalize_org_perms`, `grant_container_group_read` | Sourced by other scripts | Docker; pulls `alpine:latest` if no helper image is local | Fixes ownership and modes through a throwaway container | n/a |
| [`network-status.sh`](network-status.sh) | Check the eight Fabric containers, channel membership, `/healthz` on 9443 to 9446 | `make status` | Docker, curl | None; exit 1 if a container or channel check fails | Yes |
| [`network-down.sh`](network-down.sh) | Remove the Fabric network | `make down` (errors hidden) | Docker | See [Teardown](#teardown) | Yes |
| [`down.sh`](down.sh) | Stop the application services | `make down` | Docker | `docker compose down -v`, or stop and remove app containers only when you keep monitoring | Yes |
| [`clean-all.sh`](clean-all.sh) | Remove generated artifacts | `make clean` (prompts), `make clean-hard` (`--confirm`), add `--images` by hand | bash 4, Docker, git | See [Teardown](#teardown) | Yes |
| [`provision.sh`](provision.sh) | Wrapper around `cmd/provision-agents` | `make provision`, `make provision-reprovision`; `ARGS=--yes` skips the prompt | bash 4, Go, curl, jq (display only); live stack | Keycloak scopes and clients, identity-service enrollments, `agents/provisioned/<name>/` | Yes, active agents are skipped |
| [`measure-revocation.sh`](measure-revocation.sh) | Revoke one agent and time ledger confirmation | `make revoke-agent ID=<agent-id>` | jq, bc, curl, GNU date | Permanent revocation on the ledger | Once per agent |
| [`integration-test.sh`](integration-test.sh) | 7 live chaincode tests through the `cli` container | `bash scripts/integration-test.sh` | Network, chaincode, `system-provisioner` enrolled | Permanent ledger writes with fixed IDs | No, same ledger |
| [`validate-agents.py`](validate-agents.py) | Cross-check manifests, tool routes and policy | `make validate-agents` or `aif validate` | python3, PyYAML | Opens TCP connections to route backends | Yes |
| [`test_validate_agents.py`](test_validate_agents.py) | Self-check for `validate-agents.py` | `python3 scripts/test_validate_agents.py` | python3, PyYAML | None; prints `OK` | Yes |
| [`policy_rules_to_rego.py`](policy_rules_to_rego.py) | Convert a rules YAML to a `_param_limits` block | `python3 scripts/policy_rules_to_rego.py <rules.yaml>` | python3, PyYAML | Prints only | Yes |
| [`test_policy_rules_to_rego.py`](test_policy_rules_to_rego.py) | Self-check for the converter | `python3 scripts/test_policy_rules_to_rego.py` | python3, PyYAML | None; prints `OK` | Yes |
| [`load-test-monitoring.py`](load-test-monitoring.py) | Traffic for the Grafana dashboard | `sdk/python/.venv/bin/python scripts/load-test-monitoring.py` | Live stack, provisioned agents, Python SDK dependencies | 25 new identities per run, half revoked | Yes, adds identities |
| [`e2e_gateway_test.go`](e2e_gateway_test.go) | `TestE2EGatewayMatrix`, live gateway test (tag `e2e`) | `make e2e` | Go, live stack, three `E2E_*_SECRET` variables | Enrolls three identities, revokes one | Yes, adds identities |
| [`test_oauth_dpop_test.go`](test_oauth_dpop_test.go) | DPoP and token helpers for the e2e test (tags `oauth_test` or `e2e`) | Compiled with `e2e_gateway_test.go` | Go | None | n/a |
| [`go.mod`](go.mod) | Module `github.com/TOSSI-Foundation/tossi-aif/scripts`, `go 1.22`, `toolchain go1.24.1` | | | | |

## Secret generation

### `gen-secrets.sh`

`make app-up` runs it first. It needs `openssl` and stops with an error if it is missing. It checks each output and creates only what is absent, so an existing file is never overwritten.

| Output | Content | Mode | Skipped when |
|---|---|---|---|
| `oauth/.env` | `KEYCLOAK_ADMIN=admin`, `KEYCLOAK_ADMIN_PASSWORD=<random>` | 0600 | the file exists |
| `identity-service/.env` | `WALLET_PASSPHRASE=<random>` | 0600 | the file exists |
| `gateway/tls/server.crt`, `server.key` | Self-signed P-256, CN `gateway-dev`, SAN `DNS:localhost`, `IP:127.0.0.1` and the first address from `hostname -I`, 365 days | key 0640, group 65532 (the gateway image's user) | both files exist |
| `mcp-demo/tls/server.crt`, `server.key` | Self-signed P-256, CN `mcp-demo`, SAN `DNS:mcp-demo`, `DNS:localhost`, `IP:127.0.0.1`, 365 days | key 0600 | both files exist |
| `identity-service/tls/client-ca.crt`, `client-ca.key` | Development CA, CN `identity-service-dev-ca`, 365 days | key 0600 | `server.crt` and `client.crt` exist |
| `identity-service/tls/server.crt`, `server.key` | CN `identity-service`, SAN `DNS:identity-service`, `DNS:localhost`, `IP:127.0.0.1`, server auth | key 0600 | same |
| `identity-service/tls/client.crt`, `client.key` | CN `system-provisioner`, client auth; used by `aif`, `provision-agents`, `provision.sh`, `measure-revocation.sh`, the e2e test, the load test | key 0600 | same |

Random values come from `openssl rand -base64 24` with `=`, `+`, `/` and newlines removed, and are never printed. The group change on the gateway key runs through a throwaway container; if Docker is not available the script only warns, and the gateway later cannot read its key. The script exits with an error if `oauth/.env` or `identity-service/.env` is tracked by git.

Because files are never overwritten, certificates are not renewed after 365 days, and the gateway certificate keeps the host address it was created with.

### `configure-secrets.sh`

The interactive alternative, run by `make setup`. For each file it shows existing values masked (first four characters) and asks whether to regenerate, default no. It writes `oauth/.env` with `KEYCLOAK_ADMIN`, a 32-character `KEYCLOAK_ADMIN_PASSWORD`, and `KEYCLOAK_CLIENT_SECRET_FINANCE`, `_RESEARCH`, `_OPS`, `_PARTNER`. Nothing in the repository reads those four client secret values; real agent secrets live in each `agents/provisioned/<name>/agent.env`. It writes `identity-service/.env` with a new `WALLET_PASSPHRASE`, and only displays `gateway/.env`.

### `gen-gateway-secret.sh`

Reads the secret of the introspection client from the running Keycloak and writes `KEYCLOAK_GATEWAY_SECRET=<secret>` to `gateway/.env` (0600), replacing the whole file every run. It regenerates the secret in Keycloak only when the stored value is empty or the import placeholder. Environment: `KEYCLOAK_CLIENT_ID` (default `gateway-introspect`), `KC_CONTAINER` (`keycloak`), `REALM` (`agent-identity`), `KC_URL_MGMT` (`http://localhost:9000`), `MAX_WAIT` (180 seconds). Details and the Keycloak side are in [oauth/README.md](../oauth/README.md).

Keys you add to `gateway/.env` by hand are lost on the next `make app-up`. Put gateway overrides that compose passes through in the root `.env`, or in `docker-compose.yml`.

### Rotate secrets

| Secret | Steps |
|---|---|
| Gateway TLS | `rm -rf gateway/tls`, `bash scripts/gen-secrets.sh`, `docker compose restart gateway`. Clients that trust `gateway/tls/server.crt` must reload it |
| mcp-demo TLS | `rm -rf mcp-demo/tls`, `bash scripts/gen-secrets.sh`, `docker compose restart mcp-demo gateway` |
| identity-service control-plane TLS | `rm -rf identity-service/tls`, `bash scripts/gen-secrets.sh` (CA, server and client are regenerated together), `docker compose restart identity-service` |
| `WALLET_PASSPHRASE` | Delete `identity-service/.env`, `bash scripts/gen-secrets.sh`, `docker compose up -d identity-service`. Wallet files encrypted with the old passphrase can no longer be decrypted |
| `KEYCLOAK_GATEWAY_SECRET` | Regenerate the client secret in Keycloak, then `set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh`, then `docker compose up -d gateway`. Deleting `gateway/.env` alone does not rotate it |
| Keycloak admin password | See [oauth/README.md](../oauth/README.md): the stored password does not follow `oauth/.env` after the first start |
| Agent client secrets and certificates | `make provision-reprovision` |
| `PROVISIONER_CA_SECRET` | `export PROVISIONER_CA_SECRET=<value>` before `make up` on a fresh network |

### `gen-server-cert.sh`

For a tool server you run yourself. SAN always contains `DNS:<CN>`, `DNS:localhost`, `IP:127.0.0.1`; each extra argument is added as `IP:` when it looks like an IPv4 address, else `DNS:`. If the directory already holds both files it leaves them and says so. The key is written 0644, and the output directory is not gitignored unless you choose an ignored path. Pass the printed `DOWNSTREAM_CA` value to the gateway (see [docs/DEPLOYMENT.md](../docs/DEPLOYMENT.md)).

## Fabric network scripts

These scripts build the development Fabric network described in [network/README.md](../network/README.md). All use `set -euo pipefail`, and all run `peer` commands inside the `cli` container, so the host needs only `fabric-ca-client` and `configtxgen`.

1. `network-up.sh` checks for `docker`, `docker-compose` or `docker compose`, `fabric-ca-client` and `configtxgen`. It deletes the CA homes and crypto under `network/organizations`, starts the three CAs from `network/docker-compose-ca.yml`, waits for each CA's `tls-cert.pem` (30 tries, 2 seconds apart), enrolls the CA admins and registers and enrolls peers, org admins, the orderer and its admin with fixed development passwords, generates the genesis block and channel artifacts, starts `network/docker-compose-net.yml`, runs `create-channel.sh`, and normalizes file permissions for the non-root containers.
2. `deploy-cc.sh` copies each chaincode directory into `cli`, packages it as `<name>_1.0`, installs it on all three peers, approves it for each org with sequence 1, and commits it. Install errors are filtered and do not stop the script. It has no upgrade mode.
3. `bootstrap-provisioner.sh` registers `system-provisioner` with attributes `role=system-provisioner`, `org=SecurityOrg`, `can_register=true` (all `:ecert`), enrolls it with `PROVISIONER_CA_SECRET` (default `provisionerpw`), copies the first certificate and key it finds to `identity-service/keystore/`, gives the key mode 0640 and group 65532, and prints the certificate fingerprint and subject. Every registration error is ignored, so running it again enrolls a second key, and the script may copy either one.
4. `network-status.sh` reports container state, `peer channel list` for each org, and the operations `/healthz` endpoints. `make status` hides its errors.

Re-running `make up` or `make fabric-up` on a running network deletes CA directories under running CA containers and fails. Run `make down` first. `deploy-cc.sh` cannot be re-run on a network where the chaincode is committed, because version and sequence are fixed; to change chaincode on a live network, see [chaincode/README.md](../chaincode/README.md).

### Teardown

`make down` runs `down.sh` and then `network-down.sh 2>/dev/null || true`, so errors from the Fabric teardown are not shown.

`down.sh` looks for running containers named `prometheus` or `grafana`. If they run and the shell has a terminal, it asks whether to stop them. On yes it runs `docker compose --profile monitoring down -v`. On no, or without a terminal, it stops and removes only `keycloak`, `gateway`, `identity-service` and `mcp-demo` and removes no volume. Without monitoring it runs `docker compose down -v`, which removes `keycloak_data`.

`network-down.sh` runs `down --volumes --remove-orphans` on both network compose files, deletes `network/organizations/{peerOrganizations,ordererOrganizations,fabric-ca}`, `network/system-genesis-block` and `network/channel-artifacts`, removes chaincode images, and removes the `fabric_test` network. It leaves `identity-service/keystore/`, `identity-service/wallet/`, `.env` files and TLS directories in place.

> [!CAUTION]
> `network-down.sh`, and therefore `make down` and `make reset`, force-removes every Docker image on the host whose repository name starts with `dev-peer`. That includes chaincode images of other Fabric projects on the same machine.

`clean-all.sh` removes everything generated, in seven steps:

1. `docker compose -f <file> down --volumes --remove-orphans` for `network/docker-compose-ca.yml`, `network/docker-compose-net.yml` and `docker-compose.yml` (without the monitoring profile).
2. `docker volume rm` for volumes named `agent-identity-fabric_keycloak_data` or matching `network_ca_*`, `network_orderer.*`, `network_peer0.*`.
3. With `--images` only: removes every image whose name starts with `hyperledger/fabric`, `quay.io/keycloak/keycloak` or `agent-identity-fabric`.
4. Deletes untracked files under `network/organizations`, plus `network/system-genesis-block`, `network/channel-artifacts`, `network/cc-packages`, `bin`, `config`, and stray `*.block` and `*.tx` files.
5. Deletes `identity-service/keystore`, `identity-service/wallet`, `agents/provisioned` and `gateway/tls`. It keeps `mcp-demo/tls` and `identity-service/tls`.
6. Deletes `oauth/.env`, `gateway/.env` and `identity-service/.env` after the prompt `Remove secrets? [y/N]`, or without asking under `--confirm`.
7. Deletes untracked Go binaries named after their module in `identity-service`, `gateway`, `mcp-demo`, `cmd/provision-agents` and the three chaincodes, LaTeX build files under `report/`, untracked `*.log` files, and on the host `/tmp/aif-*` and `/tmp/seed-demo-output.json`.

It then prints `git status --short` and a summary. Files that the root-running identity-service container wrote to `identity-service/wallet/` belong to root, so the delete in step 5 can fail for a normal user, which stops the script before steps 6 and 7.

> [!WARNING]
> Step 2 matches volume names, not this project. The Fabric compose files have no `name:`, so their project name defaults to `network`, and any other project on the host whose directory is called `network` produces volumes that match `network_ca_*`, `network_orderer.*` or `network_peer0.*`. Those volumes are deleted too. If you set `COMPOSE_PROJECT_NAME`, this step no longer matches this stack's own volumes.

## Provisioning and revocation

### `provision.sh`

`make provision` runs `bash scripts/provision.sh`; `make provision-reprovision` adds `--reprovision`. Flags: `--reprovision`, `--yes` or `-y`. Any other argument is an error.

1. Checks that `go` and `curl` exist.
2. Checks `identity-service` at `/health` (over mTLS with `identity-service/tls/` when `client.crt`, `client.key` and `client-ca.crt` exist, else plain HTTP on `http://localhost:8082`) and Keycloak at `${KC_URL_MGMT:-http://localhost:9000}/health/ready`.
3. Lists `agents/*.yaml` and asks `Proceed with provisioning? [y/N]` unless `--yes` is given.
4. Runs `go run . --agents-dir agents/ --root <repo> [--reprovision]` inside `cmd/provision-agents`, with `AIF_IDENTITY_URL`, `AIF_IDENTITY_CLIENT_CERT`, `AIF_IDENTITY_CLIENT_KEY` and `AIF_IDENTITY_CA` exported when the TLS files exist.
5. Prints a result box per agent from `agent.json` when `jq` is installed.

Agents that are already active with an `agent.env` are skipped unless `--reprovision` is given. What the provisioner creates is described in [cmd/provision-agents/README.md](../cmd/provision-agents/README.md).

### `measure-revocation.sh`

```bash
make revoke-agent ID=<agent-id>
```

`<agent-id>` is the `agent_id` in `agents/provisioned/<name>/agent.json`. The script:

1. Requires `jq`, `bc` and `curl`, and uses `date +%s%N` (GNU date).
2. Uses `https://localhost:8082` with the client certificate from `identity-service/tls/` when those files exist, else `http://localhost:8082`. `IDENTITY_SERVICE_URL` overrides the URL.
3. Warns if the agent is not `active`, then sends `POST /agents/<id>/revoke` with `{"reason": "<REVOKE_REASON>"}` (default `revocation-drill-<epoch seconds>`) and exits if the status is not 204.
4. Polls `GET /agents/<id>` every second, for up to 30 seconds, until `status` is `revoked`.
5. Reports the ledger confirmation time, adds `GATEWAY_CACHE_TTL_S` (default 25) as the gateway cache lifetime, and prints the sum as the worst-case propagation, with `[PASS]` if it is under 30 seconds or `[WARN]` and a suggested `HLF_CACHE_TTL` otherwise.

The script does not call the gateway. The cache figure is a fixed number you supply, not a measurement, and it is only correct when it equals the gateway's `HLF_CACHE_TTL` (compose default `25s`, overridable in the root `.env`):

```bash
GATEWAY_CACHE_TTL_S=10 make revoke-agent ID=<agent-id>
```

Revocation is permanent. Running the drill again on the same agent fails at the revoke request.

## Python helpers

All need Python 3 and PyYAML (`pip install pyyaml`).

### `validate-agents.py`

```bash
make validate-agents
```

Reads `agents/*.yaml` (skipping files ending in `_template.yaml`) and collects each manifest's `tools:` list, then runs two checks. `AIF_ROOT` overrides the repository root.

1. Routing: reads the `tools` map in `cmd/provision-agents/tool-endpoints.yaml`. If it is empty, it prints `(tool-endpoints.yaml is empty -- single-backend mode, routing check skipped)`. Otherwise every granted tool without a route is a `FAIL`, and every route URL gets a 2-second TCP connection from the host; an unreachable backend is a `WARN`. A URL without a port is probed on port 80, even for `https`. Container-only host names such as `mcp-demo` are unreachable from the host and show as warnings.
2. Policy: for each `policy/*.rego`, it reads the top-level keys of `_param_limits := {...}` and prints `WARN <path>: policy references '<action>', but no manifest grants it` for each key no manifest grants. Keys may contain letters of either case, digits, `_` and `.`, so dotted actions such as `k8s.get_pod_logs` are checked too. This is a warning only.

Exit status is 1 when any `FAIL` was printed (last line `validate-agents: <n> failed`), else 0 (`validate-agents: clean`). Warnings never change the exit status. Manifests under `agents/` are gitignored, so a fresh clone and a working tree can give different results.

### `policy_rules_to_rego.py`

```bash
python3 scripts/policy_rules_to_rego.py path/to/policy-rules.yaml
```

Input shape:

```yaml
rules:
  - permission: write_a1_policy      # action name, required
    agent: some-agent                # informational only
    params:
      window_minutes: {type: int, min: 1, max: 1440, required: true}
      steering_offset_db: {type: float, min: -3, max: 3, required: false}
```

Behavior:

- Only `min` and `max` are copied; `type` is ignored and values are printed without validation, so a non-numeric bound produces invalid Rego.
- A parameter with `required: false` is left out, with a warning, because a bounded parameter must always be present.
- A parameter with neither `min` nor `max` becomes `{}`.
- An action with no remaining parameters is left out.
- If the same action appears for two different agents, it warns, and the later rule's bounds replace the earlier ones.

It prints to standard output a comment and a complete `_param_limits := { ... }` block, and warnings to standard error. It does not edit any file. The block replaces the whole assignment in [`policy/gateway.rego`](../policy/gateway.rego), so copy over any existing entries you want to keep (the shipped file has two) before you paste. See [policy/README.md](../policy/README.md).

### `load-test-monitoring.py`

Generates gateway and identity-service traffic for the Grafana dashboard. It adds `sdk/python` to `sys.path`, so only the SDK's dependencies need to be installed. Details and cautions are in [monitoring/README.md](../monitoring/README.md#generate-load). `AIF_LOAD_TEST_REVOKED_AGENT=<provisioned directory name>` adds calls as an agent you already revoked.

### Self-checks

The two test scripts are plain Python, not pytest files. Run them directly; each prints `OK`:

```bash
python3 scripts/test_validate_agents.py
python3 scripts/test_policy_rules_to_rego.py
```

## Go test module

The module in this folder contains only test files, in package `scripts`. Without a build tag nothing compiles.

### `e2e_gateway_test.go`

`TestE2EGatewayMatrix` drives the real gateway with three fixture identities:

| Keycloak client | identity-service role and scope | Extra step | Call | Expected |
|---|---|---|---|---|
| `e2e-allow` | `e2e-allow`, `example_tool` | none | `POST /example_tool` | 200 |
| `e2e-deny-scope` | `e2e-deny-scope`, `other_scope` | none | `POST /example_tool` | 403 (check 5, OPA) |
| `e2e-revoked` | `e2e-revoked`, `example_tool` | revoked before the call | `POST /example_tool` | 401 (check 4, ledger) |

For each fixture it enrolls a new identity through identity-service, records a delegation from `<client>@example.test` with `max_depth` 3 that expires in 24 hours, requests a DPoP-bound token from Keycloak, and calls the gateway with the agent certificate and a fresh DPoP proof. Keys are kept in memory only.

Run it:

1. Bring the stack up:

   ```bash
   make up
   ```

2. Create the fixture clients and print their secrets. `make up` already ran this script but discarded its output:

   ```bash
   set -a; . ./oauth/.env; set +a
   bash oauth/scripts/bootstrap-keycloak.sh
   ```

3. Export the three `export` lines it printed:

   ```bash
   export E2E_ALLOW_SECRET=<value>
   export E2E_DENY_SCOPE_SECRET=<value>
   export E2E_REVOKED_SECRET=<value>
   ```

4. Run the test:

   ```bash
   make e2e
   ```

   `make e2e` runs `cd scripts && go test -v -tags e2e -run TestE2EGatewayMatrix -timeout 120s .`. When you run it again by hand, add `-count=1`, otherwise Go may print a cached pass without contacting the stack:

   ```bash
   cd scripts && go test -count=1 -v -tags e2e -run TestE2EGatewayMatrix -timeout 120s .
   ```

Environment variables:

| Variable | Default | Effect |
|---|---|---|
| `E2E_ALLOW_SECRET` | none | Secret of `e2e-allow`. Missing: the test fails with fix-up instructions |
| `E2E_DENY_SCOPE_SECRET` | none | Secret of `e2e-deny-scope`. Missing: failure |
| `E2E_REVOKED_SECRET` | none | Secret of `e2e-revoked`. Missing: failure |
| `GATEWAY_URL` | `https://localhost:9090` | Gateway address and DPoP `htu` prefix |
| `GATEWAY_SERVER_CA` | `../gateway/tls/server.crt` if it exists | CA file used to verify the gateway server certificate |
| `E2E_INSECURE` | unset | `1` skips gateway certificate verification, only when no CA file was found |
| `IDENTITY_SERVICE_URL` | `https://localhost:8082` when `../identity-service/tls/client.crt`, `client.key` and `client-ca.crt` exist, else `http://localhost:8082` | identity-service address; mTLS uses those files |
| `KEYCLOAK_URL` | `http://localhost:8080` | Token endpoint base; the realm `agent-identity` is fixed |

Every run leaves three new identities on the ledger (one revoked). A missing secret is detected only after the `e2e-allow` identity was enrolled. The delegation and revocation calls ignore their HTTP status, so a failure there shows up as a wrong status code in the matrix.

### `test_oauth_dpop_test.go`

Helpers only, with build tags `oauth_test || e2e`: `buildDPoPProof`, `requestDPoPToken`, `introspectToken`, `jwkThumbprint`, `decodeJWTPayload`. It defines no test functions, so `go test -tags oauth_test .` runs nothing. To type-check both tag sets:

```bash
cd scripts && go vet -tags e2e ./... && go vet -tags oauth_test ./...
```

## Platform notes

The scripts target Linux with bash 4 or later and GNU coreutils:

- bash 4 features: associative arrays in `oauth/scripts/bootstrap-keycloak.sh` and `deploy-cc.sh`, `mapfile` in `provision.sh`, `${var,,}` in `clean-all.sh`.
- GNU `date +%s%N` in `measure-revocation.sh`.
- `hostname -I` in `gen-secrets.sh`. Where it is missing, the gateway certificate covers only `localhost` and `127.0.0.1`, and the script prints a warning.

macOS ships bash 3.2. Install a newer bash and put it first on `PATH`, because `make` invokes `bash` from `PATH`; `measure-revocation.sh` also needs GNU `date` as `date`. `install-prereqs.sh` does not install either. The scripts include workarounds for Docker Desktop bind mounts on macOS; see [docs/QUICKSTART.md](../docs/QUICKSTART.md) for known issues.

## Change it for your deployment

| Knob | Where | How | What else must change or breaks |
|---|---|---|---|
| Provisioner enrollment secret | `PROVISIONER_CA_SECRET`, default `provisionerpw` in `bootstrap-provisioner.sh` | `export PROVISIONER_CA_SECRET=<value>` before `make up` on a fresh network | Changing it for an identity that is already registered makes the enroll step fail |
| Fabric CA admin password | `adminpw` in `network/docker-compose-ca.yml`, `network-up.sh`, `CA_ADMIN_SECRET` in `docker-compose.yml` | Edit all, then `make down` and `make up` | See [network/README.md](../network/README.md) |
| Gateway cache figure for the drill | `GATEWAY_CACHE_TTL_S`, default 25 | Environment variable | Must equal `HLF_CACHE_TTL`, else the reported worst case is wrong |
| Revocation drill URL and reason | `IDENTITY_SERVICE_URL`, `REVOKE_REASON` | Environment variables | Poll interval (1 s) and limit (30 s) are fixed in the script |
| Keycloak management URL | `KC_URL_MGMT`, default `http://localhost:9000` | Environment variable for `gen-gateway-secret.sh`, `provision.sh`, `bootstrap-keycloak.sh` | `aif doctor` still probes port 9000 |
| Keycloak wait | `MAX_WAIT` in `gen-gateway-secret.sh` (default 180) | Environment variable | `bootstrap-keycloak.sh` has a fixed 180 seconds |
| Keycloak container name | `KC_CONTAINER`, default `keycloak` | Environment variable | Must match `container_name` in `docker-compose.yml` |
| Certificate lifetime and names | `-days 365`, CNs and SANs in `gen-secrets.sh`, `gen-server-cert.sh` | Edit, delete the output directory, re-run | `tests/verify-gateway.py` expects CN `gateway-dev`; the `mcp-demo` SAN must match the `DOWNSTREAM_URL` host |
| Key group | `65532` in `gen-secrets.sh`, `bootstrap-provisioner.sh` | Edit | Must match the gateway image user, else the gateway cannot read its keys |
| Repository root for validation | `AIF_ROOT` | Environment variable | `validate-agents.py` only |

For production, replace the development certificates, the fixed Fabric passwords, and the development Keycloak mode; [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md) lists the gaps.

<details><summary>make app-up stops with "ERROR: 'openssl' is required"</summary>

Cause: `gen-secrets.sh` needs `openssl`, which `make setup` does not install.

Fix: install openssl with your package manager and run `make up` again.

</details>

<details><summary>make up fails at "Keycloak never became healthy or realm import failed"</summary>

Cause: the output of `bootstrap-keycloak.sh` is discarded. Common causes are CI variables, an admin password that differs from the one stored in `keycloak_data`, or a slow start.

Fix: run `set -a; . ./oauth/.env; set +a; bash oauth/scripts/bootstrap-keycloak.sh` to see the message. See [oauth/README.md](../oauth/README.md).

</details>

<details><summary>make up on a running stack times out waiting for a CA tls-cert.pem</summary>

Cause: `network-up.sh` deletes the CA directories while the CA containers keep running on the old mounts.

Fix: `make down`, then `make up`.

</details>

<details><summary>The gateway exits with "read provisioner key: permission denied"</summary>

Cause: the group change to 65532 on `identity-service/keystore/provisioner-key.pem` failed, usually because Docker or a helper image was not available. The script only printed a warning.

Fix: run the manual fix the warning printed (`sudo chgrp 65532 <file> && sudo chmod 640 <file>`), then `docker compose up -d gateway`.

</details>

<details><summary>make e2e fails with "E2E_ALLOW_SECRET is not set"</summary>

Cause: the fixture secrets were never exported.

Fix: follow steps 2 and 3 under [e2e_gateway_test.go](#e2e_gateway_testgo).

</details>

<details><summary>make e2e passes instantly without touching the stack</summary>

Cause: Go reused a cached test result.

Fix: run the command with `-count=1`.

</details>

<details><summary>make clean stops with "Permission denied" under identity-service/wallet</summary>

Cause: the identity-service container runs as root and wrote the wallet files as root.

Fix: `sudo rm -rf identity-service/wallet`, then run `make clean` again.

</details>

<details><summary>validate-agents warns that a backend is unreachable</summary>

Cause: probes run from the host. Container-only names such as `mcp-demo`, or `https` URLs without a port (probed on 80), cannot connect.

Fix: check the URL in `cmd/provision-agents/tool-endpoints.yaml`. A warning does not fail the run.

</details>

<details><summary>A script fails with "declare: -A: invalid option" or "bad substitution"</summary>

Cause: bash older than 4, for example the macOS system bash.

Fix: install bash 4 or later and put it first on `PATH`.

</details>

## Related

- [oauth/README.md](../oauth/README.md): Keycloak, `bootstrap-keycloak.sh`, the gateway secret
- [network/README.md](../network/README.md): Fabric topology and generated material
- [chaincode/README.md](../chaincode/README.md): contracts, deploy and upgrade
- [cmd/provision-agents/README.md](../cmd/provision-agents/README.md): what provisioning creates
- [policy/README.md](../policy/README.md): `_param_limits` and policy rules
- [monitoring/README.md](../monitoring/README.md): dashboard and load test
- [tests/README.md](../tests/README.md): other live test suites
- [docs/QUICKSTART.md](../docs/QUICKSTART.md): first run

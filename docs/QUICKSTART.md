<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Quickstart

This guide takes you from a fresh clone to a provisioned agent, an allowed and a denied tool call, the end-to-end test, and a revocation drill, on the development stack that ships with this repository. It uses `make` targets throughout.

The `aif` CLI wraps the same targets. If you prefer it, build it once with `make aif-build` (needs Go and `sudo`, see [cmd/aif/README.md](../cmd/aif/README.md)) and use these equivalents:

| This guide | `aif` equivalent |
|---|---|
| `make setup` | `aif setup` |
| `make up` | `aif up` |
| `make validate-agents` | `aif validate` |
| `make provision` | `aif agent agents/my-agent.yaml` |
| `make status` | `aif status` |
| `make down` | `aif down` |

`aif agent revoke my-agent` revokes an agent but does not time the propagation the way `make revoke-agent` does.

---

## What you will run

Every agent gets an X.509 certificate issued by the Fabric CA and a DPoP-bound OAuth client in Keycloak. Every agent request goes to the trust gateway, which runs five checks and several additional gates in order and stops at the first failure. Only a request that passes all of them reaches the tool server.

```mermaid
flowchart LR
    A["Agent<br/>(SDK or local proxy)"]
    K["Keycloak :8080"]
    G["gateway :9090"]
    F["Hyperledger Fabric"]
    M["mcp-demo<br/>(tool server)"]
    A -->|"(1) token request with DPoP proof"| K
    A -->|"(2) mTLS + DPoP + token (checks 1 and 2)"| G
    G -->|"(3) introspection (check 3)"| K
    G -->|"(4) ledger read (check 4)"| F
    G -->|"(5) policy (check 5), then allowed requests only"| M
```

Provisioning, once per agent (`make provision`):

```mermaid
flowchart LR
    P["make provision"]
    I["identity-service :8082"]
    F2["Hyperledger Fabric"]
    K2["Keycloak"]
    P -->|"(A) enroll, delegate"| I
    I -->|"(B) certificate and ledger writes"| F2
    P -->|"(C) OAuth client and scopes"| K2
```

| Stage | Refused with |
|---|---|
| Check 1 mTLS, check 2 DPoP, check 3 token introspection, check 4 ledger | 401 |
| Token issued to a different agent than the certificate (binding) | 403 |
| Path is not a valid action name | 403 |
| Query string present, or body not a JSON object or over 1 MiB | 400 |
| Check 5 OPA policy | 403 |
| Per-tool routing on and no route for the action | 502 |
| Allow decision record could not be signed | 503 |

The gateway runs OPA embedded in its own process. The full pipeline, log events and metrics are in [gateway/README.md](../gateway/README.md#the-request-pipeline).

---

## Prerequisites

`make setup` installs part of the toolchain, but not all of it, and it cannot fix Docker permissions. Put these in place first.

| Requirement | Why | Installed by `make setup`? |
|---|---|---|
| Linux, or macOS with bash 4 or newer and GNU coreutils first on `PATH` | The scripts use bash 4 features and GNU `date +%s%N`; macOS ships bash 3.2 ([scripts/README.md](../scripts/README.md#platform-notes)) | No |
| `make`, `git`, `curl`, `sudo`, `openssl` | `make` runs everything; `openssl` generates the development secrets and certificates | `git` and `curl` only |
| Docker Engine with Compose v2, daemon running, your user allowed to use it | Every service runs in a container | Docker is installed on supported distributions; the group membership is not set |
| Go 1.26 or newer on `PATH` in your current shell | `make provision` and `make e2e` run `go` on the host; the service modules declare `go 1.26.4` | Yes (see step 2 for `PATH`) |
| Python 3.10 or newer with `venv` | The Python SDK and the local proxy | No |
| PyYAML | `make validate-agents` | No |
| `jq` and `bc` | `make revoke-agent` | `jq` only |
| Node 18 or newer (optional) | The TypeScript SDK | No |

`make setup` also installs OPA and the Fabric binaries (`fabric-ca-client`, `configtxgen`, `peer`) into `~/fabric-tools/bin`.

On Linux, allow your user to run Docker without `sudo`, then start a new login session (log out and back in) so the group applies:

```bash
sudo usermod -aG docker $USER
```

Check it in the new session. The command must print a server version, not a permission error:

```bash
docker version --format '{{.Server.Version}}'
```

Without this step, `make setup` reports the Docker daemon as not running and stops before it writes any secret.

> [!NOTE]
> Windows: Hyperledger Fabric has no native Windows binaries. Install [WSL 2](https://learn.microsoft.com/en-us/windows/wsl/install) with Ubuntu, enable Docker Desktop's WSL integration, and follow this guide inside WSL.

---

## Step 1: Clone the repository

```bash
git clone <repo-url>
cd <repo-directory>
```

Run every command in this guide from the repository root.

---

## Step 2: Install prerequisites and configure secrets

```bash
make setup
```

This runs two scripts. Both prompt for input, and the installer asks for your `sudo` password when it installs something.

1. `scripts/install-prereqs.sh` checks Docker, Docker Compose, Go, git, curl, jq, OPA and the Fabric binaries, installs what is missing, and prints a summary. A tool that is already present shows as `✓  <tool>  <version>`. If any item is marked `✗` or `⚠`, the script exits with an error and `make setup` stops; fix the item and run `make setup` again.
2. `scripts/configure-secrets.sh` walks through three groups: `oauth/.env` (Keycloak admin credentials, plus four client secret placeholders that nothing reads), `identity-service/.env` (wallet passphrase), and `gateway/.env` (shown only; `make up` writes it). Missing files are generated with random values and mode 0600.

When it finishes it prints `Setup complete. Open a new shell, then run 'make up' to start the stack.`

Back up `oauth/.env` and `identity-service/.env`. They are gitignored, and wallet files encrypted with a lost passphrase cannot be decrypted.

On Debian and Ubuntu, Go is installed to `/usr/local/go` and added to `PATH` through `/etc/profile.d/golang.sh`, which only new login shells read. Load it in your current shell and check:

```bash
source /etc/profile.d/golang.sh
go version
```

The Fabric binaries are added to `~/.bashrc` (Linux) or `~/.zshrc` and `~/.bash_profile` (macOS). The `make` targets add `~/fabric-tools/bin` to `PATH` themselves, so you need that only when you run a Fabric script by hand.

---

## Step 3: Start the stack

```bash
make up
```

The first run pulls images and builds the chaincode and service images, so it takes several minutes. `make up` runs two stages and stops at the first error:

1. `make fabric-up`: `scripts/network-up.sh` starts the three Fabric CAs, enrolls the organization identities, generates the genesis block, starts the orderer and three peers, and creates the channel `agent-trust-channel`. `scripts/deploy-cc.sh` deploys the chaincodes `agentregistry`, `delegationchain` and `revocationmgr`. `scripts/bootstrap-provisioner.sh` enrolls the `system-provisioner` identity.
2. `make app-up`: `scripts/gen-secrets.sh` creates any missing `.env` files and development TLS certificates. Keycloak starts and imports the realm `agent-identity`, whose only client is `gateway-introspect`. `oauth/scripts/bootstrap-keycloak.sh` checks the realm, creates the e2e fixture clients and grants roles to `gateway-introspect` (its output is discarded here). `scripts/gen-gateway-secret.sh` writes `gateway/.env`. Then `identity-service`, `gateway` and `mcp-demo` start.

When it finishes it prints `Stack is up. Copy agents/_template.yaml to agents/<name>.yaml, then run 'make provision'.` (that is step 5).

Check the containers:

```bash
make status
```

`make up` is not re-runnable on a running stack: `network-up.sh` deletes the CA directories under the running CAs and fails. To start over, run `make down` first. Details: [scripts/README.md](../scripts/README.md#what-make-up-runs) and [network/README.md](../network/README.md).

---

## Step 4: Define your agent

```bash
cp agents/_template.yaml agents/my-agent.yaml
```

The template already works with the bundled tool server. The fields that matter first:

```yaml
name: my-agent          # Keycloak client ID, ledger role and output directory name
scope:
  - example_tool        # the action mcp-demo serves (POST /example_tool)
tools:
  - example_tool        # informational; used by make validate-agents
owner: you@example.com  # human owner recorded on the ledger
```

`scope` decides access. Each entry is an action name made of letters, digits, `_` and `.`. The gateway derives the action from the request: `POST /example_tool` is `example_tool`, `GET /records` is `read_records`, `DELETE /records` is `delete_records`. `make provision` creates the matching Keycloak client scopes and writes the scope to the ledger, so there is nothing to register by hand. `policy/gateway.rego` has no list of scope names to edit.

`model`, `tags` and `tools` do not affect authorization. `max_delegation_depth` defaults to 1 and `delegation_expires_hours` to 24 when omitted; the template sets 720. Field reference and naming rules: [agents/README.md](../agents/README.md). Limits: [AUTHORING_RULES.md](AUTHORING_RULES.md).

Optionally check the manifest against the tool routes and the policy (needs PyYAML):

```bash
make validate-agents
```

With the shipped empty routes file it skips the routing check. It warns that no manifest grants the two example `_param_limits` entries in `policy/gateway.rego`; warnings do not fail the check, and it ends with `validate-agents: clean` when nothing failed.

---

## Step 5: Provision your agent

```bash
make provision
```

The script checks that `go` and `curl` exist, that identity-service (`https://localhost:8082/health`, with the client certificate from `identity-service/tls/`) and Keycloak (`http://localhost:9000/health/ready`) are healthy, lists the manifests in `agents/`, and asks `Proceed with provisioning? [y/N]`. Use `make provision ARGS=--yes` to skip the prompt. Files whose name starts with `_` are never provisioned, and an agent that is already active and has an `agent.env` is skipped.

For each agent it enrolls a certificate through identity-service, records the root delegation edge on the ledger, creates the Keycloak client, and writes `agents/provisioned/<name>/`:

| File | Contents |
|---|---|
| `agent.crt` | X.509 certificate for mTLS |
| `agent.key` | Private key (mode 0600) |
| `agent.env` | Nine settings read by the SDKs: `AGENT_CLIENT_ID`, `AGENT_CLIENT_SECRET`, `KEYCLOAK_TOKEN_URL`, `IDENTITY_SERVICE_URL`, `AGENT_DID`, `AGENT_SCOPE`, `AGENT_CERT_PATH`, `AGENT_KEY_PATH`, `GATEWAY_URL` |
| `agent.json` | `name`, `display_name`, `agent_id`, `did`, `provider`, `scope`, `owner`, `max_delegation_depth`, `delegation_expires_hours`, `keycloak_client_id`, `provisioned_at` |

identity-service also keeps a copy of the private key, encrypted with age under `WALLET_PASSPHRASE` in `identity-service/wallet/`. That is development key custody, not an HSM. Anyone holding `agent.key` and `agent.env` can act as the agent. What the provisioner does step by step: [cmd/provision-agents/README.md](../cmd/provision-agents/README.md).

To revoke and re-issue every active agent in `agents/` (new DID, certificate and key), run:

```bash
make provision-reprovision
```

`make provision --reprovision` does not work, because `make` treats the flag as its own option.

---

## Step 6: Call a tool with the Python SDK

Passing the gateway needs mTLS, a DPoP-bound token and a fresh DPoP proof per request. Use an SDK instead of writing that yourself.

Install the Python SDK into a virtual environment:

```bash
python3 -m venv sdk/python/.venv
source sdk/python/.venv/bin/activate
pip install -e sdk/python
```

With the environment active, from the repository root:

```python
from aif_client import AIFAgent, PermissionDeniedError

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")

# In scope: POST /example_tool passes every stage and reaches mcp-demo
resp = agent.call("example_tool", {"query": "hello"})
print(resp.status_code, resp.json())   # 200 and the JSON body from mcp-demo

# Not in scope: refused by the OPA policy (check 5); the tool server is never reached
try:
    agent.call("not_a_granted_scope", {"query": "hello"})
except PermissionDeniedError as e:
    print(e.status_code)   # 403
```

`call(tool, body)` always sends `POST /<tool>` with a JSON body. The SDK handles the certificate, the token (cached and refreshed), a DPoP proof per request, and one retry with a fresh token on 401. API, errors and TypeScript: [sdk/README.md](../sdk/README.md).

For another language or `curl`, run the local proxy, which accepts plain HTTP on `127.0.0.1` and makes the authenticated call for you:

```bash
python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
```

In a second terminal:

```bash
curl -X POST http://127.0.0.1:4001/example_tool -d '{"query":"hello"}'
```

Without `--token`, any local process can call tools as the agent while the proxy runs. Per-provider wiring (Claude, OpenAI, Gemini): [PROVIDER_SETUP.md](PROVIDER_SETUP.md).

---

## Step 7: Run the end-to-end test

`make e2e` runs `TestE2EGatewayMatrix` against the live gateway with its own fixture identities, independent of `agents/`:

| Keycloak client | Scope | Call | Expected |
|---|---|---|---|
| `e2e-allow` | `example_tool` | `POST /example_tool` | 200 |
| `e2e-deny-scope` | `other_scope` | `POST /example_tool` | 403 (check 5, OPA) |
| `e2e-revoked` | `example_tool`, revoked first | `POST /example_tool` | 401 (check 4, ledger) |

The test reads the three client secrets from the environment and fails if one is missing. `make up` already created the clients but discarded the output that shows their secrets, so run the bootstrap script again and export what it prints:

```bash
set -a; . ./oauth/.env; set +a
bash oauth/scripts/bootstrap-keycloak.sh
```

The script prints an `export` line for each fixture client. Run those three lines in the same shell:

```bash
export E2E_ALLOW_SECRET=<value>
export E2E_DENY_SCOPE_SECRET=<value>
export E2E_REVOKED_SECRET=<value>
```

Then run the test:

```bash
make e2e
```

A pass ends with `--- PASS: TestE2EGatewayMatrix` and `PASS`. Each run enrolls three new identities on the ledger and revokes one. The bootstrap script refuses to run when `CI`, `GITHUB_ACTIONS`, `GITLAB_CI` or `JENKINS_URL` is set. More options: [scripts/README.md](../scripts/README.md#e2e_gateway_testgo). Every other test command: [tests/README.md](../tests/README.md).

---

## Step 8: Monitoring (optional)

Prometheus and Grafana are not started by `make up`.

```bash
make monitoring-up
```

Grafana is on `http://localhost:3000` (anonymous viewer, no login) and Prometheus on `http://localhost:9099`, both bound to `127.0.0.1`. Prometheus scrapes the gateway, Keycloak, and the Fabric orderer and peers. identity-service is not scraped, so its dashboard panels stay empty.

To generate traffic, with the SDK environment from step 6 active and at least one agent provisioned:

```bash
python3 scripts/load-test-monitoring.py
```

For each provisioned agent it sends `POST /example_tool` calls and calls to an action no agent holds, then creates 25 throwaway identities through identity-service and revokes every second one (each run adds them to the ledger for good). Calls as a revoked agent are added only when you set `AIF_LOAD_TEST_REVOKED_AGENT=<provisioned directory name>`.

```bash
make monitoring-down
```

Details: [monitoring/README.md](../monitoring/README.md).

---

## Step 9: Revoke an agent

```bash
AGENT_ID=$(jq -r '.agent_id' agents/provisioned/my-agent/agent.json)
make revoke-agent ID="$AGENT_ID"
```

`make revoke-agent` runs `scripts/measure-revocation.sh`, which:

1. sends `POST /agents/<id>/revoke` to identity-service,
2. polls identity-service (`GET /agents/<id>`, once a second, up to 30 seconds) until the ledger reports the agent as `revoked`,
3. prints that ledger confirmation time, adds `GATEWAY_CACHE_TTL_S` (default 25 seconds), and prints the sum as the worst-case propagation, with `[PASS]` when it is under 30 seconds.

It never calls the gateway. The cache figure is a number you supply, not a measurement, and it is only right when it equals the gateway's `HLF_CACHE_TTL` (compose default `25s`, overridable in the root `.env`). The results block looks like this:

```text
=== RESULTS ===
Ledger confirmation time : <seconds>s (<ms>ms)
Gateway cache TTL        : 25s (GATEWAY_CACHE_TTL_S; must match HLF_CACHE_TTL)
Worst-case propagation   : <seconds>s
```

The gateway caches ledger answers for `HLF_CACHE_TTL`. After the ledger commit, a request from the revoked agent can still pass until its cached entry expires; after that it is refused at check 4 with 401, even with a valid token. The revocation record is permanent: running the drill again on the same agent fails at the revoke request. The Keycloak client stays in place.

---

## Step 10: Tear down

| Command | What it does |
|---|---|
| `make down` | Stops and removes the application containers and the Fabric network, with their volumes. When you keep monitoring running, it removes only the four application containers and keeps the application volumes. Host files such as `identity-service/keystore/`, `identity-service/wallet/`, `agents/provisioned/`, the `.env` files and the TLS directories stay |
| `make reset` | `make down`, then `make up` |
| `make clean` | Removes generated artifacts and asks before deleting the `.env` files. Keeps `identity-service/tls/` and `mcp-demo/tls/` |
| `make clean-hard` | Same as `make clean` without prompts, including the `.env` files |

If Prometheus or Grafana are running, `make down` asks whether to stop them (in a terminal) or leaves them running (without one). When it leaves them running, it prints `make monitoring-down` as the command to stop them later.

> [!WARNING]
> `make down` and `make reset` remove every Docker image on the host whose name starts with `dev-peer`, including chaincode images of other Fabric projects. `make clean` removes Docker volumes by name pattern, which can match other projects. Read [scripts/README.md](../scripts/README.md#teardown) before you run them on a shared host.

Full clean start:

```bash
sudo rm -rf identity-service/wallet   # written by root inside the container
make clean-hard && make setup && make up && make provision
```

After a clean start, `agents/provisioned/` is gone, so provision again before step 6.

---

## Ports reference

Ports published by the shipped compose files. Ports on all interfaces are reachable from other machines unless a firewall blocks them.

| Port | Bind | Service |
|---|---|---|
| 9090 | all interfaces | gateway, mTLS required |
| 9091 | 127.0.0.1 | gateway metrics (`/metrics`, plain HTTP, no authentication) |
| 8082 | 127.0.0.1 | identity-service, HTTPS with a required client certificate |
| 8080 | all interfaces | Keycloak (admin console at `/admin`) |
| 9000 | all interfaces | Keycloak management (`/health/ready`, `/metrics`) |
| 7050, 9443 | all interfaces | Fabric orderer, orderer operations |
| 7051, 9444 | all interfaces | SecurityOrg peer0, operations |
| 9051, 9445 | all interfaces | BusinessOrg peer0, operations |
| 11051, 9446 | all interfaces | AuditOrg peer0, operations |
| 7054, 17054 | all interfaces | SecurityOrg CA, operations |
| 8054, 18054 | all interfaces | BusinessOrg CA, operations |
| 9054, 19054 | all interfaces | AuditOrg CA, operations |
| 9099 | 127.0.0.1 | Prometheus (after `make monitoring-up`) |
| 3000 | 127.0.0.1 | Grafana (after `make monitoring-up`) |

`mcp-demo` listens on 8181 inside the Docker network only; it is not published on the host.

---

## Troubleshooting

<details><summary>make setup stops and marks Docker Engine as installed but the daemon not running</summary>

Cause: your user cannot talk to the Docker daemon (not in the `docker` group), or the daemon is not started.

Fix: run `sudo usermod -aG docker $USER`, start a new login session, check `docker version --format '{{.Server.Version}}'`, then run `make setup` again. If the daemon is stopped, run `sudo systemctl start docker`. Do not run `make setup` with `sudo`: the `.env` files would be owned by root.

</details>

<details><summary>make provision or make e2e says go is not on PATH</summary>

Cause: Go was installed during `make setup`, but your shell started before `/etc/profile.d/golang.sh` existed.

Fix: `source /etc/profile.d/golang.sh` or open a new login shell, then check `go version`.

</details>

<details><summary>make up fails at "Keycloak never became healthy or realm import failed"</summary>

Cause: `bootstrap-keycloak.sh` failed and its output was discarded. It refuses to run when a CI variable (`CI`, `GITHUB_ACTIONS`, `GITLAB_CI`, `JENKINS_URL`) is set; other causes are a slow start or an admin password that differs from the one stored in the `keycloak_data` volume.

Fix: run `set -a; . ./oauth/.env; set +a; bash oauth/scripts/bootstrap-keycloak.sh` to see the message, and `docker compose logs keycloak`. See [oauth/README.md](../oauth/README.md).

</details>

<details><summary>make up on a running stack times out waiting for a CA certificate, or fails in chaincode deployment</summary>

Cause: `make up` and `make fabric-up` are not re-runnable on a live network.

Fix: `make down`, then `make up`. This discards the ledger, so provision your agents again.

</details>

<details><summary>make provision fails: identity-service or Keycloak is not healthy</summary>

Cause: the stack is not up, or Keycloak is still starting.

Fix: check the services, then run `make provision` again:

```bash
make status
curl --cacert identity-service/tls/client-ca.crt \
  --cert identity-service/tls/client.crt --key identity-service/tls/client.key \
  https://localhost:8082/health
curl http://localhost:9000/health/ready
docker compose logs keycloak | tail -20
```

If provisioning reaches identity-service and fails with a 500, the reason is in `docker compose logs identity-service`; see [identity-service/README.md](../identity-service/README.md).

</details>

<details><summary>make validate-agents fails with ModuleNotFoundError: No module named 'yaml'</summary>

Cause: PyYAML is not installed for the `python3` on `PATH`.

Fix: install it, for example with `pip install pyyaml` inside the virtual environment from step 6, and run the target with that environment active.

</details>

<details><summary>Every request returns 401</summary>

Cause: one of checks 1 to 4 failed; the response body does not say which. Read the log event with `docker compose logs gateway`: `check1_mtls_fail`, `check2_dpop_fail`, `check3_jwt_fail` or `check4_fabric_fail`.

Fix: for `check3_jwt_fail` on every request, the gateway's `KEYCLOAK_GATEWAY_SECRET` no longer matches Keycloak; run `set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh` and `docker compose up -d gateway`. For `check4_fabric_fail`, check that the agent is active and not expired, and that the SecurityOrg peer (`peer0.securityorg.example.com`) is up; the gateway reads the ledger only through that peer. More causes: [gateway/README.md](../gateway/README.md#outcomes).

</details>

<details><summary>400 Bad Request</summary>

Cause: the URL has a query string, or the body is not a single JSON object (or is over 1 MiB). The gateway refuses every query string, even on GET (log event `check5_params_fail`).

Fix: send parameters in a JSON object body and no query string. `agent.call(tool, {...})` does this.

</details>

<details><summary>403 and the gateway log shows check4_binding_fail</summary>

Cause: the token's `client_id` is not the ledger role of the certificate's agent, for example `agent.env` from one agent combined with the certificate of another, or a certificate issued under a different manifest name.

Fix: use the `agent.crt`, `agent.key` and `agent.env` from the same `agents/provisioned/<name>/` directory. If the manifest `name` changed, provision it as a new agent.

</details>

<details><summary>403 and the gateway log shows check5_action_invalid</summary>

Cause: the path is not a valid action name. It must be one segment of letters, digits, `_` and `.`, so paths with `-`, a second `/`, or `/` alone are refused.

Fix: rename the tool route, for example `/get_logs` instead of `/get-logs`, and use the derived action name in the manifest `scope`.

</details>

<details><summary>403 and the gateway log shows check5_opa_deny</summary>

Cause: the action is not in the token scope or the ledger scope, a bounded parameter is missing or out of range, or the request carries `X-Delegated-By` (refused by the shipped empty `_delegate_allowlist`).

Fix: add the derived action name to the manifest `scope:` and run `make provision-reprovision` (a plain `make provision` skips active agents). If you edited `policy/gateway.rego`, run `docker compose restart gateway`; the policy is read only at startup. See [policy/README.md](../policy/README.md).

</details>

<details><summary>502 and the gateway log shows check6_routing_deny</summary>

Cause: per-tool routing is active (`TOOL_ROUTES_PATH` is set and `cmd/provision-agents/tool-endpoints.yaml` has entries) and the action has no route.

Fix: add a route for every action your agents are granted, then `docker compose restart gateway`. A 502 with an empty body and `http: proxy error` in the log is different: the gateway allowed the call but could not reach the tool server. See [gateway/README.md](../gateway/README.md#forwarding).

</details>

<details><summary>503 and the gateway log shows allow_denied_unsigned_record</summary>

Cause: the gateway could not sign the allow decision record, so it refused the request.

Fix: check `docker compose logs gateway` and restart the gateway with `docker compose restart gateway`. See [gateway/README.md](../gateway/README.md#decision-records).

</details>

<details><summary>make revoke-agent fails or reports [WARN]</summary>

Cause: `bc`, `jq` or GNU `date` is missing; the agent is already revoked; or the ledger did not confirm within 30 seconds. A `[WARN]` means ledger time plus `GATEWAY_CACHE_TTL_S` is 30 seconds or more.

Fix: install the missing tool, provision a fresh agent for a new drill, or check `docker stats` and `docker compose logs identity-service` for a slow host. See [scripts/README.md](../scripts/README.md#measure-revocationsh).

</details>

<details><summary>Docker disk space after several make reset runs</summary>

Fix: `docker system prune` removes stopped containers and dangling images; `docker system prune -a` also removes all unused images.

</details>

<details><summary>macOS Docker Desktop: "resource deadlock avoided" in container logs</summary>

Cause: Docker Desktop's VirtioFS can return `EDEADLK` for bind-mounted files for several minutes.

Fix: wait. The gateway and identity-service retry reading their key and certificate files 60 times, 5 seconds apart. If the retries run out, replace the file with a new inode and restart:

```bash
cp gateway/tls/server.crt /tmp/vfs_tmp && mv /tmp/vfs_tmp gateway/tls/server.crt
cp gateway/tls/server.key /tmp/vfs_tmp && mv /tmp/vfs_tmp gateway/tls/server.key
docker compose restart gateway
```

</details>

---

## Key design decisions

**Why Hyperledger Fabric?** Ledger writes are endorsed by the organizations' peers and ordered into an append-only log, and the chaincode accepts writes only from a SecurityOrg identity carrying the attribute `role=system-provisioner`. Revocation records in `revocationmgr` have no reversal function, and check 4 reads them. The registry status in `agentregistry` is a separate record; see [chaincode/README.md](../chaincode/README.md) and [THREAT_MODEL.md](THREAT_MODEL.md).

**Why DPoP?** A plain bearer token can be stolen and replayed. DPoP ([RFC 9449](https://www.rfc-editor.org/rfc/rfc9449)) binds the token to a key: the agent signs a proof over the method, URL and time on every request, and the gateway checks that the token's key thumbprint matches the proof.

**Why OPA?** The policy lives in one Rego file, `policy/gateway.rego`, which can be reviewed, versioned and tested apart from the gateway code.

**Why fail-closed?** Any stage can fail for technical reasons (Keycloak down, the Fabric peer unreachable on a cache miss, a policy evaluation error). The gateway treats every such failure as a deny.

### Gateway to MCP mutual TLS

`make up` enables mutual TLS between the gateway and `mcp-demo` without extra configuration: the gateway presents the `system-provisioner` certificate, and `mcp-demo` accepts only that Common Name. This stops anything that can reach the tool server's port from bypassing the gateway. A tool server of your own must implement the same check; see [MTLS_SETUP.md](MTLS_SETUP.md).

Confirm it:

```bash
./tests/verify-mtls.sh          # 3 passed, 1 skipped by default
```

Two bypass attempts are refused and the gateway's own path works. The third case, a real Fabric-CA-issued agent certificate refused by the Common Name pin, is skipped unless `agents/provisioned/test-agent-allow/` exists. To run all four, provision that fixture first:

```bash
cp tests/agents/allow-agent.yaml agents/ && make provision
```

See [tests/README.md](../tests/README.md).

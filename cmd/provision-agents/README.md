<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../../README.md) / cmd / provision-agents

# provision-agents

`provision-agents` turns agent manifests (`agents/<name>.yaml`) into working agent identities. For
each manifest it asks [identity-service](../../identity-service/README.md) for a certificate and a
ledger registration, records the delegation edge from the human owner, creates a DPoP-bound
Keycloak client, and writes the credential bundle to `agents/provisioned/<name>/`. It runs on the
host. Operators normally reach it through `make provision` or [`aif agent`](../aif/README.md).
This folder also holds `tool-endpoints.yaml`, the per-tool routing table shared with the gateway.

```mermaid
sequenceDiagram
    participant P as provision-agents
    participant S as identity-service
    participant K as Keycloak admin API (realm agent-identity)
    participant F as agents/provisioned/NAME
    P->>S: POST /agents {role: name, scope, owner}
    S-->>P: 201 {agent_id, did, cert, key}
    P->>S: POST /delegations {agent_did, from_identity: owner, scope, max_depth, expires_at}
    S-->>P: 201 {depth, ...}
    P->>K: create each missing client scope (include.in.token.scope true)
    P->>K: create client (clientId = name, service account, dpop_bound_access_tokens true, fullScopeAllowed false)
    P->>K: add protocol mapper gateway-audience (audience gateway-introspect)
    P->>K: attach scopes as optional client scopes
    P->>K: GET client secret
    K-->>P: secret
    P->>F: write agent.crt, agent.key, agent.env, agent.json
```

## At a glance

| Item | Value |
|---|---|
| Language | Go (module in [`go.mod`](go.mod), declares `go 1.26.4`) |
| Entry point | [`main.go`](main.go) |
| Run | `make provision`, `make provision-reprovision`, or `aif agent ...` |
| Reads | `agents/*.yaml`, `oauth/.env`, `cmd/provision-agents/tool-endpoints.yaml` |
| Calls | identity-service at `https://localhost:8082` (or `http://`), Keycloak at `http://localhost:8080` |
| Writes | `agents/provisioned/<name>/{agent.crt,agent.key,agent.env,agent.json}` |
| Test | `cd cmd/provision-agents && go test -count=1 ./...` |
| Needs | `make up` done: identity-service, Keycloak with realm `agent-identity` |

## Run it

### With make (recommended)

1. Bring the stack up (`make up`) and write at least one manifest in `agents/`. See
   [agents/README.md](../../agents/README.md).
2. Provision:

   ```bash
   make provision
   ```

   `make provision` runs [`scripts/provision.sh`](../../scripts/provision.sh). The script checks
   that `go` and `curl` exist and that identity-service and Keycloak are healthy, shows a table of
   manifests, asks `[y/N]`, then runs this program. Skip the prompt with `make provision ARGS=--yes`.
   Without a terminal and without `--yes` it exits with an error before provisioning.
3. To revoke and re-issue every active agent, run `make provision-reprovision`
   (or `make provision ARGS=--reprovision`). `make provision --reprovision` does not work, because
   GNU Make treats `--reprovision` as its own option.

When `identity-service/tls/client.crt`, `client.key`, and `client-ca.crt` all exist, the script
exports the four `AIF_IDENTITY_*` variables shown below before it runs the program.

### By hand

There is no `go.mod` at the repository root, so run the program from inside its module. Give it
the control-plane client certificate, because it does not look in `identity-service/tls/` by itself:

```bash
ROOT="$(pwd)"                     # run from the repository root
export AIF_IDENTITY_URL=https://localhost:8082
export AIF_IDENTITY_CLIENT_CERT="$ROOT/identity-service/tls/client.crt"
export AIF_IDENTITY_CLIENT_KEY="$ROOT/identity-service/tls/client.key"
export AIF_IDENTITY_CA="$ROOT/identity-service/tls/client-ca.crt"
cd cmd/provision-agents && go run . --agents-dir agents/ --root "$ROOT"
```

Add `--reprovision` to revoke and re-issue active agents. Pass `--root` as an absolute path: the
default `.` would resolve against `cmd/provision-agents`.

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `--root` | `.` | Repository root. `oauth/.env`, the output directory, and `.gitignore` are resolved from it. |
| `--agents-dir` | `agents/` | Directory of manifests, joined onto `--root` (so pass it relative). |
| `--tool-endpoints` | `cmd/provision-agents/tool-endpoints.yaml` | Routing table, joined onto `--root`. |
| `--reprovision` | `false` | Revoke and recreate agents that are already active. |

There are no positional arguments. `--help` prints the flags and exits.

## Inputs

| Input | Detail |
|---|---|
| `oauth/.env` | `KEYCLOAK_ADMIN` (empty means `admin`) and `KEYCLOAK_ADMIN_PASSWORD` (required). Read from this file only; exported shell variables are ignored. Blank lines and `#` comments are skipped, one layer of quotes is stripped. |
| Keycloak | `http://localhost:8080`, realm `agent-identity`. Both are hard-coded. Admin token from the `master` realm with `admin-cli`; refreshed once and retried if a call returns `401`. |
| identity-service URL | `AIF_IDENTITY_URL` if set; else `https://localhost:8082` if `AIF_IDENTITY_CLIENT_CERT` is set; else `http://localhost:8082`. |
| identity-service client certificate | `AIF_IDENTITY_CLIENT_CERT`, `AIF_IDENTITY_CLIENT_KEY`, `AIF_IDENTITY_CA`. All three or none; a partial set or an unreadable file stops the run. The certificate's CN needs the write role, and the revoke role for `--reprovision`. |
| Manifests | Files in `--agents-dir` that end in `.yaml` and do not start with `_`. `.yml` is not read. `_template.yaml` is skipped. |

Preflight, in order: identity-service `GET /health` must return `200`; Keycloak
`GET /realms/agent-identity` must return `200`; admin login; list client scopes; load
`tool-endpoints.yaml` (a failure is only a warning); warn if `.gitignore` lacks `agents/provisioned`;
read the agents directory. HTTP calls time out after 30 seconds.

The manifest fields and their limits are in [agents/README.md](../../agents/README.md#manifest-fields).

## What happens to each manifest

### Skip and reprovision

If `agents/provisioned/<name>/agent.json` exists, the program asks identity-service for that
`agent_id` (`GET /agents/<agent_id>`) and decides:

| Ledger status | `agent.env` present | `--reprovision` | Action |
|---|---|---|---|
| request failed or unexpected response | any | any | Fail this manifest, to avoid a duplicate identity |
| `active` | yes | no | Skip (`Already provisioned ... skipping`) |
| `active` | yes | yes | Revoke (`{"reason":"reprovisioned"}`, must return `204`), delete the Keycloak client (a failure here is only a warning), then provision |
| `active` | no | any | Fail with `agent.json exists but agent.env is missing` |
| `revoked`, `suspended`, or not found | any | any | Provision a new identity and overwrite the files |

identity-service reports ledger errors on `GET /agents/{id}` as `404`, which this program treats as
not found. Without `agent.json` the manifest is always provisioned.

### Provisioning steps

1. `POST /agents` with `role` = `name`, `scope` = the scope list joined with spaces, `owner`. Must
   return `201` with an `agent_id` and a `key`.
2. `POST /delegations` with `agent_did`, `from_identity` = `owner`, the same scope,
   `max_depth` = `max_delegation_depth` (0 becomes 1), and `expires_at` = now plus
   `delegation_expires_hours` (0 becomes 24). Must return `201`.
3. For each scope, reuse the Keycloak client scope of that name or create it with
   `include.in.token.scope` set to `true`. Failures are warnings and skip that scope.
4. Create the client: `clientId` = `name`, `name` = `display_name`, confidential, service account
   on, standard, implicit, and direct access grant flows off, `fullScopeAllowed: false`,
   `dpop_bound_access_tokens: "true"`. A `409` reuses the existing client.
5. Add the `gateway-audience` mapper (`oidc-audience-mapper`, audience `gateway-introspect`, access
   token only). `409` is fine; other errors are warnings.
6. Attach each scope as an optional client scope. The token request must ask for the scopes, which
   the SDKs do from `AGENT_SCOPE`.
7. Read the client secret, then write the output files.

The run exits 1 with `N manifest(s) failed to provision` if any manifest failed. There is no
rollback: a failure after step 1 leaves an active ledger identity that nothing revokes, and the
next run creates another one because no `agent.json` was written.

## Output bundle

Written to `agents/provisioned/<name>/` (directory created with mode 0700). The directory is
gitignored; never commit it.

| File | Mode | Content |
|---|---|---|
| `agent.crt` | 0644 | Agent X.509 certificate (PEM), CN `agent-<uuid>` |
| `agent.key` | 0600 | Agent private key (PEM). The run aborts if the file's mode is not exactly 0600 after writing. |
| `agent.env` | 0600 | Connection settings and the Keycloak client secret |
| `agent.json` | 0644 | Non-secret metadata |

`agent.env` holds exactly these nine keys, in this order:

| Key | Value |
|---|---|
| `AGENT_CLIENT_ID` | Manifest `name` (the Keycloak `clientId`) |
| `AGENT_CLIENT_SECRET` | Keycloak client secret |
| `KEYCLOAK_TOKEN_URL` | `http://localhost:8080/realms/agent-identity/protocol/openid-connect/token` |
| `IDENTITY_SERVICE_URL` | The identity-service URL this run used (`https://localhost:8082` under `make provision` with the dev certificates) |
| `AGENT_DID` | `did:fabric:agent:<uuid>` |
| `AGENT_SCOPE` | Scopes separated by spaces, in double quotes |
| `AGENT_CERT_PATH` | Absolute path of `agent.crt`, in double quotes |
| `AGENT_KEY_PATH` | Absolute path of `agent.key`, in double quotes |
| `GATEWAY_URL` | `https://localhost:9090` |

Example:

```text
AGENT_CLIENT_ID=my-agent
AGENT_CLIENT_SECRET=<secret>
KEYCLOAK_TOKEN_URL=http://localhost:8080/realms/agent-identity/protocol/openid-connect/token
IDENTITY_SERVICE_URL=https://localhost:8082
AGENT_DID=did:fabric:agent:<uuid>
AGENT_SCOPE="example_tool other_tool"
AGENT_CERT_PATH="/path/to/repo/agents/provisioned/my-agent/agent.crt"
AGENT_KEY_PATH="/path/to/repo/agents/provisioned/my-agent/agent.key"
GATEWAY_URL=https://localhost:9090
```

The quoting makes the file valid bash, so `set -a; source agent.env; set +a` exports every key.
Both SDK parsers strip one layer of quotes. The SDKs do not read `IDENTITY_SERVICE_URL`.

`agent.json` holds eleven fields: `name`, `display_name`, `agent_id`, `did`, `provider`, `scope`
(array), `owner`, `max_delegation_depth`, `delegation_expires_hours` (both after the defaults
above), `keycloak_client_id`, and `provisioned_at` (RFC 3339, UTC). It does not store `model`,
`tags`, `tools`, the delegation id, or the expiry timestamp.

After each agent the program prints three ways to connect: `AIFAgent.from_env(...)` in Python,
`python3 -m aif_client.proxy --env agents/provisioned/<name>/agent.env --port 4001`, and
`python3 -m aif_client.mcp_bridge --env agents/provisioned/<name>/agent.env`.

## tool-endpoints.yaml

[`tool-endpoints.yaml`](tool-endpoints.yaml) maps an action name to the backend that serves it. It
ships empty (`tools: {}`), which means the gateway sends every action to its single
`DOWNSTREAM_URL` (the bundled mcp-demo).

```yaml
gateway_base_url: "https://localhost:9090"  # informational only; nothing reads it
tools:
  example_tool:
    url: "https://tools.internal:8443"      # base URL, no path; /example_tool is kept
    method: POST                            # informational
    description: "Example tool"             # informational
```

| Reader | Use |
|---|---|
| provision-agents | Prints "Gateway endpoints" for the manifest's `tools` that appear here. A load failure is a warning. |
| gateway | Mounted as `/app/tool-routes.yaml`. Used only when `TOOL_ROUTES_PATH=/app/tool-routes.yaml` (set it in the root `.env`, then `docker compose up -d gateway`; after later edits, `docker compose restart gateway`). Only `url` is read. Once active, a granted action with no entry gets `502`. |
| `aif tool` | Adds or replaces entries (replacing drops `method` and `description`). |
| `aif doctor` | Probes each distinct `url`. |
| `make validate-agents` | Fails if a granted tool has no route (skipped while the file has no tools). |

The file is tracked in git. See [gateway/README.md](../../gateway/README.md) for how routed requests
are forwarded and [docs/TOOL_SERVER_SPEC.md](../../docs/TOOL_SERVER_SPEC.md) for what a backend receives.

## Tests

```bash
cd cmd/provision-agents && go test -count=1 ./...
```

Three unit tests, no network needed: `health_test.go` checks the message for a plain-HTTP call to a
TLS listener, and `kcreq_test.go` checks that the admin token is refreshed once on `401` and not
otherwise.

## Change it for your deployment

| Knob | Where | How and what else must change |
|---|---|---|
| Keycloak URL and realm | `KeycloakURL` and `Realm` in `parseFlagsAndConfig` ([`main.go`](main.go)) | Hard-coded; edit and rebuild. The realm must match `oauth/realm-export.json` and the gateway's `KEYCLOAK_REALM`. |
| Token audience | `gateway-audience` mapper in [`main.go`](main.go) | `gateway-introspect` must equal the gateway's `KEYCLOAK_CLIENT_ID`, or the gateway rejects tokens. |
| URLs written to `agent.env` | `writeOutputFiles` in [`main.go`](main.go) | `KEYCLOAK_TOKEN_URL` and `GATEWAY_URL` are fixed to `localhost`. An agent in a container or on another host needs a copy of `agent.env` with reachable URLs. |
| identity-service URL and client certificate | `AIF_IDENTITY_URL`, `AIF_IDENTITY_CLIENT_CERT`, `AIF_IDENTITY_CLIENT_KEY`, `AIF_IDENTITY_CA` | The CN needs write, and revoke for `--reprovision`. See [identity-service/README.md](../../identity-service/README.md#authorization). |
| Keycloak admin credentials | `oauth/.env` | Keycloak applies them only when its data volume is new. Changing the file later without changing the admin password in Keycloak gives `Keycloak admin auth returned HTTP 401`. |
| Token lifetime | Keycloak realm (`accessTokenLifespan`) | Not set per client here. See [oauth/README.md](../../oauth/README.md). |

## Troubleshooting

<details><summary><code>identity service at http://localhost:8082 requires TLS, but was contacted over plain HTTP</code></summary>

You ran the program by hand without the certificate variables. Export all three `AIF_IDENTITY_*`
certificate variables as in "By hand", or use `make provision`.

</details>

<details><summary><code>cannot read .../oauth/.env</code> or <code>KEYCLOAK_ADMIN_PASSWORD not set</code></summary>

`--root` does not point at the repository root, or secrets were never generated. Pass an absolute
`--root`, or run `make app-up` (which runs `scripts/gen-secrets.sh`).

</details>

<details><summary><code>Keycloak admin auth returned HTTP 401</code></summary>

The password in `oauth/.env` does not match the Keycloak admin. This happens when `oauth/.env` was
regenerated while the `keycloak_data` volume kept the old admin. Restore the old password, or reset
Keycloak with `make down` and `make up`, then provision again.

</details>

<details><summary><code>agent.json exists but agent.env is missing</code></summary>

`--reprovision` does not fix this case. Revoke the old identity with `aif agent revoke <name>` (it
only needs `agent.json`), then run `make provision`; a revoked agent is provisioned afresh.

</details>

<details><summary><code>Delegation record failed</code></summary>

identity-service or the chaincode refused the edge. Common causes: `delegation_expires_hours` is
negative (`expiresAt must be in the future`), or `owner` is an agent DID without a valid edge of its
own. The agent identity from step 1 was already created and stays active on the ledger.

</details>

<details><summary><code>go run</code> fails because the Go version is too old</summary>

This module declares `go 1.26.4`. Install Go 1.26.4 or newer. `scripts/provision.sh` runs `go run` in this module.

</details>

## Related

- [agents/README.md](../../agents/README.md): manifest fields and using the bundle
- [identity-service/README.md](../../identity-service/README.md): the API this program calls
- [cmd/aif/README.md](../aif/README.md): `aif agent` and `aif tool`
- [oauth/README.md](../../oauth/README.md): the Keycloak realm
- [scripts/README.md](../../scripts/README.md): `provision.sh` and `validate-agents.py`
- [docs/AUTHORING_RULES.md](../../docs/AUTHORING_RULES.md): limits on manifests, scopes, and policy

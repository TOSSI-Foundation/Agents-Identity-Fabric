<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / oauth

# oauth

This folder holds the Keycloak side of AIF: the realm export that Keycloak imports on first start, a template for the Keycloak admin credentials, and `scripts/bootstrap-keycloak.sh`, which prepares the realm after start. Keycloak issues the DPoP-bound access tokens that agents present, and the gateway checks each token with Keycloak token introspection (check 3, `jwt`). You touch this folder when you change token lifetimes, Keycloak credentials, ports, or the introspection client, or when you debug a 401 at check 3.

The shipped setup is a development stack: Keycloak runs in `start-dev` mode over plain HTTP, and the realm file carries a public placeholder secret. See [Change it for your deployment](#change-it-for-your-deployment) before you expose it.

## At a glance

| Item | Value |
|---|---|
| Image | `quay.io/keycloak/keycloak:26.6.3` (service and container `keycloak` in [`docker-compose.yml`](../docker-compose.yml)) |
| Start command | `start-dev --import-realm` |
| Realm | `agent-identity` |
| Ports on the host | `8080` (OIDC, admin console, admin API), `9000` (management: `/health/*`, `/metrics`), both on all interfaces |
| Realm source | [`realm-export.json`](realm-export.json), imported only when the `keycloak_data` volume is new |
| Admin credentials | `oauth/.env` (`KEYCLOAK_ADMIN`, `KEYCLOAK_ADMIN_PASSWORD`), written by `scripts/gen-secrets.sh` if missing |
| Gateway client | `gateway-introspect`, secret written to `gateway/.env` as `KEYCLOAK_GATEWAY_SECRET` |
| Started by | `make up` or `make app-up` |
| Agent clients | created by `make provision` ([`cmd/provision-agents`](../cmd/provision-agents/README.md)), not by this folder |

## Files

| File | Tracked | Purpose |
|---|---|---|
| [`realm-export.json`](realm-export.json) | yes | Realm `agent-identity` with one client, `gateway-introspect` |
| [`.env.example`](.env.example) | yes | Template showing the two admin keys |
| `.env` | no (gitignored) | Real admin credentials, mode 0600 |
| [`scripts/bootstrap-keycloak.sh`](scripts/bootstrap-keycloak.sh) | yes | Post-start bootstrap: realm check, e2e fixture clients, role grants |

## What the realm export contains

[`realm-export.json`](realm-export.json) defines:

- Realm `agent-identity` with `sslRequired: external` (Keycloak allows plain HTTP from private addresses such as localhost) and brute-force protection on. Registration, email login, and password reset are off.
- `accessTokenLifespan: 300` (5 minutes). No client overrides it, so every token in this realm lives 300 seconds.
- Client scopes `openid`, `profile`, `roles`, `web-origins`, `acr`. The realm default scopes are `openid`, `web-origins`, `acr`.
- Exactly one client, `gateway-introspect`. It is confidential (`client-secret` authentication), has service accounts enabled, has every browser and password flow off, and has `fullScopeAllowed: false`. The gateway uses it to call the introspection endpoint with HTTP Basic.
- The secret of `gateway-introspect` is the placeholder `__REPLACE_ME_gateway-introspect__`. `scripts/gen-gateway-secret.sh` replaces it with a Keycloak-generated secret during `make app-up`.

The export has no agent clients, no users, and no realm roles. Agent clients come from `make provision`. The e2e fixture clients come from `scripts/bootstrap-keycloak.sh`.

## How Keycloak starts

The `keycloak` service in [`docker-compose.yml`](../docker-compose.yml):

- runs `start-dev --import-realm`. Keycloak's own documentation says development mode has insecure defaults and must not be used in production.
- mounts `realm-export.json` read-only into `/opt/keycloak/data/import/` and keeps all state in the named volume `keycloak_data`. No `KC_DB` is set, so Keycloak uses its development file database inside that volume.
- sets `KC_HEALTH_ENABLED=true`, `KC_METRICS_ENABLED=true`, and `KC_HOSTNAME=localhost`.
- reads `oauth/.env` through `env_file` (marked `required: false`, which needs Docker Compose 2.20.0 or later).
- publishes `8080:8080` and `9000:9000`. Port 9000 is the Keycloak management interface: `/health/ready` and `/metrics` live there, not on 8080.
- has a healthcheck that sends `GET /health/ready` to port 9000 with a bash `/dev/tcp` probe (the image has no curl), every 10 s, with `start_period: 45s` and `retries: 18`. `identity-service` and `gateway` wait for it with `condition: service_healthy`.

> [!IMPORTANT]
> Keycloak imports `realm-export.json` only when the realm does not exist yet. Once `keycloak_data` holds the realm, Keycloak skips the import, so edits to the file have no effect until you remove that volume (for example with `make down` while Prometheus and Grafana are stopped) or you make the same change on the live realm.

## Secret flow on `make up`

`make up` runs `fabric-up` and then `app-up`. The Keycloak part of `app-up` is:

```mermaid
sequenceDiagram
    participant M as make app-up
    participant GS as gen-secrets.sh
    participant KC as Keycloak container
    participant BK as bootstrap-keycloak.sh
    participant GG as gen-gateway-secret.sh
    M->>GS: bash scripts/gen-secrets.sh
    GS-->>M: writes oauth/.env (0600) only if missing
    M->>KC: docker compose up -d --build keycloak
    KC->>KC: import realm-export.json if keycloak_data is new
    M->>BK: source oauth/.env, run (stdout discarded)
    BK->>KC: wait for :9000/health/ready, kcadm login
    BK->>KC: create e2e scopes, clients, role grants
    M->>GG: source oauth/.env, run
    GG->>KC: kcadm login, read gateway-introspect secret
    alt secret empty or placeholder
        GG->>KC: create new client secret, read it again
    end
    GG-->>M: writes gateway/.env (0600), whole file
    M->>M: docker compose up -d --build identity-service gateway mcp-demo
```

Details:

1. `scripts/gen-secrets.sh` writes `oauth/.env` with `KEYCLOAK_ADMIN=admin` and a random `KEYCLOAK_ADMIN_PASSWORD` (`openssl rand -base64 24`, with `=`, `+`, `/` and newlines removed). If `oauth/.env` exists, it is left untouched. The password is never printed.
2. Compose starts Keycloak, which imports the realm on a fresh volume and creates the bootstrap admin from `oauth/.env` when the master realm does not exist yet.
3. `oauth/scripts/bootstrap-keycloak.sh` runs with `oauth/.env` exported. `make` sends its standard output to `/dev/null`.
4. `scripts/gen-gateway-secret.sh` logs in with `kcadm.sh`, finds the client named by `KEYCLOAK_CLIENT_ID` (default `gateway-introspect`), and reads its secret. If the secret is empty or equals `__REPLACE_ME_<client id>__`, it asks Keycloak to generate a new one and reads it back. It then writes `KEYCLOAK_GATEWAY_SECRET=<secret>` to `gateway/.env` with mode 0600, replacing the whole file on every run, and refuses to continue if `gateway/.env` is tracked by git. The secret is never printed.
5. Compose starts the gateway, which reads `KEYCLOAK_GATEWAY_SECRET` from `gateway/.env` and refuses to start without it.

Both kcadm scripts pipe the admin password into the container over standard input and delete the kcadm session file `/tmp/kcadm.config` inside the container on exit.

## What `bootstrap-keycloak.sh` does

Run it by hand when you need the e2e fixture secrets (`make` hides its output):

```bash
set -a; . ./oauth/.env; set +a
bash oauth/scripts/bootstrap-keycloak.sh
```

Requirements: bash 4 or later (it uses associative arrays), Docker, curl, the `keycloak` container running, and `KEYCLOAK_ADMIN_PASSWORD` in the environment. Run it from the repository root.

It performs six steps:

| Step | Action |
|---|---|
| CI guard | Exits 1 before anything else if any of `CI`, `GITHUB_ACTIONS`, `GITLAB_CI`, `JENKINS_URL` is non-empty, because it prints client secrets |
| [1/6] | Polls `${KC_URL_MGMT:-http://localhost:9000}/health/ready` every 5 s for up to 180 s |
| [2/6] | Logs `kcadm.sh` in to the master realm as `KEYCLOAK_ADMIN`. A failed login stops the script without an error message |
| [3/6] | Checks that realm `agent-identity` exists (exits 1 if not), prints its access token lifespan with `(expected: 300)`, and warns if `gateway-introspect` is missing |
| [4/6] | Creates, if absent, client scopes `example_tool` and `other_scope` (`include.in.token.scope: true`) and clients `e2e-allow`, `e2e-deny-scope`, `e2e-revoked` |
| [5/6] | Prints each fixture secret as `  <client>: <secret>` and `    export E2E_..._SECRET=<secret>` |
| [6/6] | Grants the `realm-management` roles `view-clients`, `view-realm`, `view-users`, `manage-clients`, `query-clients` to the service account `service-account-gateway-introspect` |

It ends by printing the admin console, discovery, token, and introspection URLs. The script is idempotent: existing scopes, clients and role grants are skipped.

The three fixture clients exist only for `make e2e` ([`scripts/e2e_gateway_test.go`](../scripts/e2e_gateway_test.go)):

| Client | Default client scope | Expected e2e result | Secret variable |
|---|---|---|---|
| `e2e-allow` | `example_tool` | 200 | `E2E_ALLOW_SECRET` |
| `e2e-deny-scope` | `other_scope` | 403 at check 5 (OPA) | `E2E_DENY_SCOPE_SECRET` |
| `e2e-revoked` | `example_tool` | 401 at check 4 (ledger) | `E2E_REVOKED_SECRET` |

Each fixture client is confidential with service accounts only, `fullScopeAllowed: false`, `dpop_bound_access_tokens: "true"`, `use.refresh.tokens: "false"`, and four protocol mappers: `human-sub-mapper` (user attribute `human_sub`), `actor-claim-mapper` (hard-coded `act` claim `{"sub":"<client id>"}`), `client-id-mapper` (claim `client_id`), and `gateway-audience` (adds `gateway-introspect` to `aud`).

Step 5 ends with a hint to regenerate a secret in the Admin Console (Clients, the client, Credentials, Regenerate) and re-run the script. On the command line, use the kcadm `create clients/<uuid>/client-secret` call that `scripts/gen-gateway-secret.sh` uses, or the admin console.

## Agent clients

`make provision` runs [`cmd/provision-agents`](../cmd/provision-agents/README.md), which talks to the Keycloak admin REST API at `http://localhost:8080`, realm `agent-identity` (both hard-coded), with a password grant for `admin-cli` on the master realm using `KEYCLOAK_ADMIN` and `KEYCLOAK_ADMIN_PASSWORD` read from `oauth/.env`. For each agent manifest it:

1. creates one client scope per manifest scope entry, with `include.in.token.scope: "true"`;
2. creates a client whose `clientId` is the manifest `name`, confidential, service accounts only, `fullScopeAllowed: false`, with the attribute `dpop_bound_access_tokens: "true"`, so every token request must carry a DPoP proof;
3. adds the `gateway-audience` protocol mapper (`oidc-audience-mapper`, `included.client.audience: gateway-introspect`, access token only);
4. assigns the scopes as optional client scopes, so a token carries them only when the token request asks for them with `scope=` (the SDKs send `AGENT_SCOPE` from `agent.env` for this);
5. reads the client secret back and writes it to `agents/provisioned/<name>/agent.env` as `AGENT_CLIENT_SECRET`.

With `--reprovision` (`make provision-reprovision`) it revokes the agent on the ledger and deletes the old Keycloak client before creating a new one.

Agent clients carry only the `gateway-audience` mapper. They do not get the `human_sub` or `act` mappers that the e2e fixtures have.

### Why the audience mapper is required

Keycloak 26.6.2 changed token introspection: the endpoint now checks that the authenticated client is in the token's `aud` claim, and answers `{"active": false}` otherwise (Keycloak Upgrading Guide, "Migrating to 26.6.2", "Token introspection now validates audience claim"). The gateway authenticates as `gateway-introspect`, so every agent token must list `gateway-introspect` in `aud`. The pinned image is 26.6.3, so the rule applies. A client you create by hand without this mapper gets a 401 at check 3 for every request.

## Claims the gateway reads

The gateway calls `POST {KEYCLOAK_URL}/realms/{KEYCLOAK_REALM}/protocol/openid-connect/token/introspect` with HTTP Basic `KEYCLOAK_CLIENT_ID:KEYCLOAK_GATEWAY_SECRET` and decodes these fields from the response:

| Field | Source | Gateway use |
|---|---|---|
| `active` | Keycloak | `false` denies (401) |
| `cnf.jkt` | Keycloak, for DPoP-bound tokens | Must be present and equal the thumbprint of the DPoP key from check 2, else 401 |
| `sub` | Keycloak | Fallback for the human subject |
| `scope` | Client scopes with `include.in.token.scope: "true"` | Agent scope |
| `client_id` | Keycloak introspection response (the e2e fixtures also have a mapper) | Must equal the ledger role, which is the manifest `name` |
| `human_sub` | Only the e2e fixture mapper; nothing in the repository sets the user attribute | Used when present, otherwise `sub` |

The gateway denies on a network error, a non-2xx status, `active:false`, or a missing or mismatched `cnf.jkt`. It does not read `aud` or `act` itself. See [gateway/README.md](../gateway/README.md) for the full pipeline.

## Change it for your deployment

### Admin password

- Where: `KEYCLOAK_ADMIN_PASSWORD` in `oauth/.env`.
- How: set it before the first start. Either let `scripts/gen-secrets.sh` generate it (it runs in `make app-up`), run `bash scripts/configure-secrets.sh` (interactive), or write the file yourself:

  ```bash
  ( umask 077; printf 'KEYCLOAK_ADMIN=admin\nKEYCLOAK_ADMIN_PASSWORD=%s\n' "<strong password>" > oauth/.env )
  ```

  Do not copy `.env.example` verbatim: its `<replace-with-strong-password>` value is kept as is by `gen-secrets.sh` and is a bash syntax error when `make` sources the file.
- What happens if you change it later: Keycloak creates the bootstrap admin only when the master realm does not exist. After the first start, a new value in `oauth/.env` does not change the password stored in `keycloak_data`. `bootstrap-keycloak.sh` then fails its kcadm login silently, and `make app-up` stops with `Keycloak never became healthy or realm import failed.`, which does not name the real cause. `cmd/provision-agents` also fails with `Keycloak admin auth returned HTTP <status> (check KEYCLOAK_ADMIN_PASSWORD)`.
- To rotate on a development stack: remove `keycloak_data` (`make down` with monitoring stopped), set the new value, run `make up`, then `make provision`. All Keycloak clients and secrets are recreated. On a stack you want to keep, change the admin password in Keycloak first, then write the same value to `oauth/.env`.
- What else must agree: the container environment (`env_file`), `Makefile` (`set -a; . ./oauth/.env`), `scripts/gen-gateway-secret.sh`, `oauth/scripts/bootstrap-keycloak.sh`, and `cmd/provision-agents`, which reads the file directly.

### Admin variable names

The repository uses `KEYCLOAK_ADMIN` and `KEYCLOAK_ADMIN_PASSWORD`. Keycloak 26 deprecated these names in favor of `KC_BOOTSTRAP_ADMIN_USERNAME` and `KC_BOOTSTRAP_ADMIN_PASSWORD` (Keycloak Upgrading Guide 26.0, "Admin Bootstrapping and Recovery"). The deprecated names still work on the pinned 26.6.3. If you switch Keycloak to the new names, keep `KEYCLOAK_ADMIN` and `KEYCLOAK_ADMIN_PASSWORD` in `oauth/.env` as well: `bootstrap-keycloak.sh` expands `KEYCLOAK_ADMIN` inside the container, and `gen-gateway-secret.sh` and `cmd/provision-agents` read only the old names.

### Access token lifespan

- Where: `"accessTokenLifespan": 300` in [`realm-export.json`](realm-export.json). It applies only when the realm is imported into a new `keycloak_data` volume.
- On a live realm: change "Access Token Lifespan" in the admin console (`http://localhost:8080/admin`, realm `agent-identity`, realm settings, tokens), or use kcadm:

  ```bash
  set -a; . ./oauth/.env; set +a
  printf '%s' "$KEYCLOAK_ADMIN_PASSWORD" | docker exec -i keycloak /bin/sh -c 'PASS=$(cat); /opt/keycloak/bin/kcadm.sh config credentials --server http://localhost:8080 --realm master --user "$KEYCLOAK_ADMIN" --password "$PASS" --config /tmp/kcadm.config'
  docker exec keycloak /opt/keycloak/bin/kcadm.sh update realms/agent-identity -s accessTokenLifespan=600 --config /tmp/kcadm.config
  docker exec keycloak rm -f /tmp/kcadm.config
  ```

- What else must change: `bootstrap-keycloak.sh` prints `(expected: 300)` as a fixed string. The export also sets `clientSessionIdleTimeout: 300` and `clientSessionMaxLifespan: 600`; review them when you raise the lifespan.

### Hostname

- Where: `KC_HOSTNAME: localhost` on the `keycloak` service.
- Behavior: when only a hostname is set, Keycloak takes the scheme, port and path from the request. Agents on the host request tokens from `http://localhost:8080` (`KEYCLOAK_TOKEN_URL` in `agent.env` is hard-coded to that URL by `cmd/provision-agents`), while the gateway introspects through `http://keycloak:8080` inside Docker. The fixed hostname keeps both on one issuer while both use port 8080.
- What breaks: agents on other machines cannot use `localhost`. If you change the hostname or the host port, update `KEYCLOAK_TOKEN_URL` in each `agent.env` and run `make e2e` to confirm introspection still returns an active token.

### Ports

| Port | Where | Also change |
|---|---|---|
| 8080 (host side) | `"8080:8080"` in `docker-compose.yml` | `KC_URL` default in `oauth/scripts/bootstrap-keycloak.sh` and `scripts/gen-gateway-secret.sh` (output URLs only); `KEYCLOAK_URL` in `scripts/provision.sh`; `KeycloakURL` and the `agent.env` token URL in `cmd/provision-agents/main.go`; `KEYCLOAK_URL` for `make e2e`; SDK integration tests. Keep `--server http://localhost:8080` inside the kcadm calls: that is the container port. |
| 9000 (host side) | `"9000:9000"` | Set `KC_URL_MGMT` for `bootstrap-keycloak.sh`, `gen-gateway-secret.sh` and `provision.sh`; `aif doctor` hard-codes `http://localhost:9000/health/ready`. The healthcheck and `monitoring/prometheus.yml` use the container port. |
| Container ports | `KEYCLOAK_URL: "http://keycloak:8080"` on the gateway, `keycloak:9000` in `monitoring/prometheus.yml`, the healthcheck | All of these together |

Both ports are published on every host interface in the shipped file. For anything beyond a single development machine, bind them to `127.0.0.1` or put Keycloak behind TLS, and run Keycloak in production mode with a real database.

### Introspection client id

The name `gateway-introspect` appears in several places that must change together:

- `clientId` and the placeholder `__REPLACE_ME_gateway-introspect__` in `realm-export.json` (the placeholder must become `__REPLACE_ME_<new id>__`, because `gen-gateway-secret.sh` compares against that pattern);
- `KEYCLOAK_CLIENT_ID` in the shell that runs `scripts/gen-gateway-secret.sh`;
- `KEYCLOAK_CLIENT_ID` for the gateway container. `gateway/.env` is rewritten on every `make app-up`, so add it to the `gateway` service `environment` in `docker-compose.yml`;
- `oauth/scripts/bootstrap-keycloak.sh`: the existence check, the `included.client.audience` value of the fixture mapper, and the role grant step (`service-account-gateway-introspect`), all hard-coded;
- `included.client.audience` in `addAudienceMapper` in `cmd/provision-agents/main.go`.

Then start from a new `keycloak_data` volume and run `make provision-reprovision` so every agent client gets the new audience. If the audience and the client id differ, every token is inactive at introspection.

### Introspection client privileges

`bootstrap-keycloak.sh` grants `manage-clients` and four view roles to the `gateway-introspect` service account. The gateway itself only calls the introspection endpoint. Review these grants before production.

<details><summary>Every request fails with 401, and the gateway log shows check3_jwt_fail</summary>

Cause: check 3 failed. Read the `error` field of the `check3_jwt_fail` log line (`docker compose logs gateway`):

- `token is not active`: see the next entry.
- `introspection returned HTTP 401`: the secret in `gateway/.env` does not match Keycloak. Run `set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh`, then `docker compose up -d gateway`. The gateway reads the secret only when the container is created.
- `token missing cnf.jkt` or `cnf.jkt mismatch`: the token was not requested with a DPoP proof from the same key. Check that the client has `dpop_bound_access_tokens` set and that the caller uses one key for the token request and the gateway call.

</details>

<details><summary>Introspection answers active:false for a token that was just issued</summary>

Cause: the token has no `gateway-introspect` entry in `aud`. Keycloak 26.6.2 and later reject introspection by a client that is not in the audience. This happens for clients created by hand, or when the audience mapper step printed `Audience mapper:` with an error during provisioning.

Fix: provision agents with `make provision` (or `make provision-reprovision`), which adds the `gateway-audience` mapper. For a hand-made client, add an audience mapper with included client audience `gateway-introspect`. Also check the token age: tokens expire after 300 seconds.

</details>

<details><summary>make up fails with "Keycloak never became healthy or realm import failed" in CI</summary>

Cause: `bootstrap-keycloak.sh` refuses to run when `CI`, `GITHUB_ACTIONS`, `GITLAB_CI` or `JENKINS_URL` is set. Its message goes to standard output, which `make app-up` sends to `/dev/null`, so only the generic error is shown.

Fix: run the script by hand to see the real message. The shipped `make up` flow cannot run in CI with those variables set.

</details>

<details><summary>make up fails with the same message outside CI</summary>

Causes, in order of likelihood:

- The admin password in `oauth/.env` differs from the one stored in `keycloak_data` (see [Admin password](#admin-password)). The kcadm login fails without output.
- Keycloak was not ready within 180 seconds.
- The realm import failed.

Fix: run `set -a; . ./oauth/.env; set +a; bash oauth/scripts/bootstrap-keycloak.sh` and read which step stops, and check `docker compose logs keycloak`.

</details>

<details><summary>Edits to realm-export.json have no effect</summary>

Cause: the realm already exists in `keycloak_data`, so Keycloak skips the import. `make down` keeps the volume when Prometheus and Grafana are running and you choose to keep them.

Fix: stop monitoring (`make monitoring-down`), run `make down`, then `make up` and `make provision`. Or apply the change to the live realm.

</details>

<details><summary>make e2e fails with "E2E_ALLOW_SECRET is not set"</summary>

Cause: `make app-up` discards the output of `bootstrap-keycloak.sh`, so the fixture secrets were never shown.

Fix: run `set -a; . ./oauth/.env; set +a; bash oauth/scripts/bootstrap-keycloak.sh`, export the three `export E2E_..._SECRET=...` lines it prints, and run `make e2e` again.

</details>

## Related

- [scripts/README.md](../scripts/README.md): `gen-secrets.sh`, `gen-gateway-secret.sh`, `configure-secrets.sh`, and `make e2e`
- [cmd/provision-agents/README.md](../cmd/provision-agents/README.md): how agent clients are created
- [gateway/README.md](../gateway/README.md): the check pipeline and gateway environment
- [monitoring/README.md](../monitoring/README.md): Keycloak metrics on port 9000
- [docs/QUICKSTART.md](../docs/QUICKSTART.md): first run
- [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md): production gaps

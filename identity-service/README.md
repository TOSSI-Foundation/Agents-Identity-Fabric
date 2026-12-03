<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / identity-service

# identity-service

identity-service is the control plane that issues agent identities. It registers and
enrolls an agent with the Fabric CA, writes the agent's DID and certificate hash to the
`agentregistry` chaincode, records the agent's delegation edge, and revokes agents on the
ledger. It holds the **system-provisioner identity**, which the chaincode requires for every
write. Only host-side tools call it: [`cmd/provision-agents`](../cmd/provision-agents/README.md),
[`cmd/aif`](../cmd/aif/README.md), and a few scripts. The gateway never calls it at request
time. Operators touch it when they rotate its secrets or change who may call it.

```mermaid
sequenceDiagram
    participant C as Caller (provision-agents, aif)
    participant S as identity-service
    participant CA as Fabric CA (ca-securityorg)
    participant L as Ledger (agentregistry)
    participant W as Wallet (WALLET_DIR)
    C->>S: POST /agents {role, scope, owner} over mTLS
    S->>S: new UUID, DID, P-256 key, CSR with CN agent-UUID
    S->>CA: register agent-UUID (fabric-ca-client, as CA admin)
    S->>CA: enroll with CSR (REST /api/v1/enroll)
    CA-->>S: X.509 certificate
    S->>L: RegisterAgent(did, certHash, role, scope, owner)
    L-->>S: committed, status active
    S->>W: store cert and key in AGENT_ID.age
    S-->>C: 201 {agent_id, did, cert, key}
```

The private key is returned once in that response and never again. The caller must store it.

```mermaid
sequenceDiagram
    participant C as Caller (provision-agents, aif, make revoke-agent)
    participant S as identity-service
    participant R as Ledger (revocationmgr)
    participant L as Ledger (agentregistry)
    C->>S: POST /agents/{id}/revoke {reason}
    S->>R: RevokeAgent(did, reason)
    R-->>S: committed (a second revoke of the same DID fails)
    S->>L: UpdateAgentStatus(did, "revoked")
    L-->>S: committed
    S-->>C: 204 No Content
```

Revocation writes `revocationmgr` first, then the registry. If the second write fails, the
agent is still revoked (the gateway checks `revocationmgr` itself), but the registry keeps
saying `active`. Revocation does not touch the agent's Keycloak client or its delegation edge.

## At a glance

| Item | Value |
|---|---|
| Language | Go (module in [`go.mod`](go.mod)), stdlib `net/http` router |
| Entry point | [`main.go`](main.go) |
| Image | [`Dockerfile`](Dockerfile): built with `golang:1.26.4-alpine`, runs on `hyperledger/fabric-ca:1.5.21` (it executes `fabric-ca-client`) |
| Listener | `LISTEN_ADDR`; compose sets `:8082`, published on the host as `127.0.0.1:8082` only |
| Transport | TLS 1.3 with a required client certificate and a Common Name allowlist (shipped compose) |
| Start | `make app-up` (part of `make up`) |
| Test | `cd identity-service && go test -count=1 ./...` |
| Depends on | Fabric CA `ca-securityorg`, peer `peer0.securityorg.example.com`, provisioner cert and key from `scripts/bootstrap-provisioner.sh`, `WALLET_PASSPHRASE` from `identity-service/.env` |

## Run it

identity-service runs as a compose service. It needs the Fabric network, the deployed
chaincode, and the provisioner identity first.

1. Start the Fabric network, deploy the chaincode, and bootstrap the provisioner identity:

   ```bash
   make fabric-up
   ```

2. Generate secrets (including `identity-service/.env` and the control-plane certificates in
   `identity-service/tls/`) and start the application services:

   ```bash
   make app-up
   ```

3. Check that it answers. `/health` sits behind the same mTLS listener as every other route,
   so present the dev client certificate:

   ```bash
   curl --cacert identity-service/tls/client-ca.crt \
        --cert identity-service/tls/client.crt \
        --key identity-service/tls/client.key \
        https://localhost:8082/health
   ```

   Expected output: `{"status":"ok"}`. `aif doctor` runs the same check.

4. Follow its logs:

   ```bash
   docker compose logs -f identity-service
   ```

The service exits at startup if the CA is unreachable, and compose sets no restart policy.
If the CA was down during `make app-up`, start it again with `docker compose up -d identity-service`.

## Revoke an agent by hand

The usual path is `aif agent revoke <name>` or `make revoke-agent ID=<agent_id>`. With curl,
use the bare `agent_id` UUID from `agents/provisioned/<name>/agent.json`, not the DID:

```bash
curl --cacert identity-service/tls/client-ca.crt \
     --cert identity-service/tls/client.crt \
     --key identity-service/tls/client.key \
     -X POST -H 'Content-Type: application/json' \
     -d '{"reason":"key compromise"}' \
     https://localhost:8082/agents/<agent_id>/revoke
```

A `204` means both ledger writes committed. The gateway can still serve a cached allow for up
to its ledger cache TTL (`HLF_CACHE_TTL`, default `25s`). See [gateway/README.md](../gateway/README.md).

## API reference

All request and response bodies are JSON. Errors are always `{"error":"<message>"}`.

| Method and path | Caller must be in | Request JSON | Success response | Other statuses |
|---|---|---|---|---|
| `GET /health` | transport allowlist only | none | `200 {"status":"ok"}` | none |
| `GET /metrics` | transport allowlist only | none | `200` Prometheus text | none |
| `POST /agents` | `IDENTITY_WRITE_CNS` | `{"role","scope","owner"}` (strings) | `201 {"agent_id","did","cert","key"}` | `400`, `403`, `500 "enrollment failed"` |
| `GET /agents/{id}` | transport allowlist only | none | `200 {"did","certHash","role","scope","owner","status","registeredAt","updatedAt"}` | `400` bad id, `404 "agent not found"` |
| `POST /agents/{id}/delegations` | `IDENTITY_WRITE_CNS` | `{"fromIdentity","scope","maxDepth","expiresAt"}` | `201 {"id","fromIdentity","toAgentDID","depth","maxDepth","issuedAt","expiresAt"}` | `400`, `403`, `500 "delegation failed"` |
| `POST /delegations` | `IDENTITY_WRITE_CNS` | `{"agent_did","from_identity","scope","max_depth","expires_at"}` | `201`, same body as the row above | `400`, `403`, `500 "delegation failed"` |
| `POST /agents/{id}/revoke` | `IDENTITY_REVOKE_CNS` | `{"reason"}` | `204`, empty body | `400`, `403`, `500 "revocation failed"` |

Field meanings and limits:

| Rule | Detail |
|---|---|
| `{id}` in a path | The bare agent UUID. 1 to 64 characters from `A-Z a-z 0-9 -`. A DID (it contains `:`) is rejected with `400`. |
| `role`, `owner` | Required, at most 256 characters. `role` is the manifest `name`. |
| `scope` | Required, space-separated action names, at most 4096 characters (the delegation routes only require at least one name). |
| `fromIdentity` / `from_identity` | Required, at most 256 characters. A value that does not start with `did:fabric:agent:` is a human root (depth 1). |
| `maxDepth` / `max_depth` | Integer, at least 1. No upper bound here. |
| `expiresAt` / `expires_at` | RFC 3339, must be in the future. |
| `reason` | Required, at most 256 characters. |
| `agent_did` | The service takes the text after the last `:` as the agent id. |
| Request body | At most 64 KiB. Unknown fields are rejected. Any decode error returns `400 "invalid request body"`. |
| Response `depth` | Derived by the `delegationchain` chaincode, not taken from the request. |

Behavior worth knowing:

- `GET /agents/{id}` returns `404 "agent not found"` for any ledger error, including an
  unreachable peer.
- Chaincode refusals return `500`, not `400`. Examples: a second active delegation edge for the
  same agent, a second revocation of the same agent, or a caller without the provisioner role.
- `POST /agents` does not roll back. If a later step fails, a CA registration (and possibly an
  active registry record) remains.
- There is no route that revokes a delegation edge.

## Authorization

Three layers decide whether a request runs. All three are on in the shipped compose file.

1. Transport. With `IDENTITY_TLS_CERT`, `IDENTITY_TLS_KEY`, and `IDENTITY_CLIENT_CA` set, the
   listener requires TLS 1.3 and a client certificate that chains to `IDENTITY_CLIENT_CA`. The
   leaf certificate's Subject Common Name must also be in `IDENTITY_ALLOWED_CLIENT_CNS` (exact,
   case-sensitive match), or the handshake fails. This applies to `/health` and `/metrics` too.
2. Per endpoint. `IDENTITY_WRITE_CNS` gates `POST /agents`, `POST /agents/{id}/delegations`, and
   `POST /delegations`. `IDENTITY_REVOKE_CNS` gates `POST /agents/{id}/revoke`. A CN outside the
   list gets `403 {"error":"not authorized for this endpoint"}`. Reads are never role-gated. An
   unset or empty role variable leaves that role ungated.
3. Ledger. Every chaincode write requires MSP `SecurityOrgMSP` and the certificate attribute
   `role=system-provisioner`. identity-service signs with the provisioner key, so this layer
   holds even if the first two are misconfigured. Agent certificates carry no such attribute.

Fail-closed startup rules (the process logs the error and exits 1):

| Condition | Error |
|---|---|
| One or two of the three TLS variables set | `IDENTITY_TLS_CERT, IDENTITY_TLS_KEY, and IDENTITY_CLIENT_CA must be set together (got N of 3)` |
| A role variable set without full mTLS | `IDENTITY_WRITE_CNS/IDENTITY_REVOKE_CNS require control-plane mTLS; ...` |
| A role variable that names no CN (for example `" , "`) | `IDENTITY_WRITE_CNS/IDENTITY_REVOKE_CNS must name at least one Common Name when set; ...` |
| `WALLET_PASSPHRASE` empty | `WALLET_PASSPHRASE env var is required` |
| Provisioner cert or key unreadable | `provisioner cert missing ...` / `provisioner key missing ...` |
| CA admin enrollment fails | `Fabric CA client init failed` |
| Peer TLS certificate or provisioner identity unreadable | `Fabric Gateway init failed` |
| Wallet directory cannot be created | `wallet init failed` |
| mTLS on with an empty `IDENTITY_ALLOWED_CLIENT_CNS` | `mTLS enabled but IDENTITY_ALLOWED_CLIENT_CNS is empty ...` |
| TLS files unreadable | `control-plane mTLS config failed` |

With none of the TLS variables set, the service serves plain HTTP with no caller
authentication and logs a warning. That mode is for a trusted loopback in development only.

> [!IMPORTANT]
> The control-plane certificates in `identity-service/tls/` come from a self-signed dev CA
> (`CN=identity-service-dev-ca`) made by `scripts/gen-secrets.sh`, valid for 365 days. Its
> `client-ca.key` can mint more `system-provisioner` client certificates. For production, issue
> these certificates from your own CA, keep the CA key off the host, and give write and revoke
> separate Common Names.

## The wallet

Every enrolled agent's certificate and private key are also stored encrypted on disk.

| Property | Value |
|---|---|
| Format | [age](https://age-encryption.org) with a scrypt passphrase recipient |
| Passphrase | `WALLET_PASSPHRASE`, generated into `identity-service/.env` (mode 0600) by `scripts/gen-secrets.sh` |
| Location | `WALLET_DIR`: `/app/wallet` in compose, bind-mounted from `identity-service/wallet/` |
| File per agent | `<agent_id>.age`, mode 0600, plaintext JSON `{"cert","key"}` |
| Read back | No API returns stored keys. Nothing in the service reads the wallet after writing. |

The wallet is development-grade key custody. The code says production must use an HSM or a
cloud KMS instead. Under compose the container runs as root, so the wallet files are root-owned
on the host. `make clean` deletes `identity-service/wallet/` and `identity-service/keystore/`.

## Environment

Under compose, every variable except `WALLET_PASSPHRASE` is set literally in the
`identity-service` block of [`docker-compose.yml`](../docker-compose.yml). Compose gives
`environment:` precedence over `env_file:`, so `identity-service/.env` cannot override those
values. Edit `docker-compose.yml` (or a Compose override file) instead.

| Variable | Code default | Shipped compose value | Purpose |
|---|---|---|---|
| `LISTEN_ADDR` | `:8080` | `:8082` | Listen address |
| `PROVISIONER_CERT_PATH` | `keystore/provisioner-cert.pem` | `/app/keystore/provisioner-cert.pem` | Provisioner certificate (Fabric identity) |
| `PROVISIONER_KEY_PATH` | `keystore/provisioner-key.pem` | `/app/keystore/provisioner-key.pem` | Provisioner key (SEC1 or PKCS#8 PEM) |
| `CA_URL` | `https://localhost:7054` | `https://ca.securityorg.example.com:7054` | Fabric CA base URL; must start with `https://` |
| `CA_NAME` | `ca-securityorg` | `ca-securityorg` | CA name sent to the CA |
| `CA_TLS_CERT` | `../network/organizations/fabric-ca/securityorg/ca-cert.pem` | `/app/ca/tls-cert.pem` | Trust root for the CA's TLS |
| `CA_ADMIN_SECRET` | `adminpw` | `adminpw` | Password of CA user `admin` (the registrar) |
| `PEER_ENDPOINT` | `localhost:7051` | `peer0.securityorg.example.com:7051` | Fabric peer gRPC endpoint |
| `PEER_TLS_CERT` | `../network/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt` | `/app/peer-tls/ca.crt` | Trust root for the peer's TLS |
| `MSP_ID` | `SecurityOrgMSP` | `SecurityOrgMSP` | MSP of the provisioner identity |
| `CHANNEL_NAME` | `agent-trust-channel` | `agent-trust-channel` | Fabric channel |
| `WALLET_DIR` | `keystore/agents` | `/app/wallet` | Wallet directory |
| `WALLET_PASSPHRASE` | none (required) | from `identity-service/.env` | Wallet passphrase |
| `IDENTITY_TLS_CERT` | none | `/app/tls/server.crt` | Server certificate |
| `IDENTITY_TLS_KEY` | none | `/app/tls/server.key` | Server key |
| `IDENTITY_CLIENT_CA` | none | `/app/tls/client-ca.crt` | CA for client certificates |
| `IDENTITY_ALLOWED_CLIENT_CNS` | none | `system-provisioner` | Transport CN allowlist (comma-separated) |
| `IDENTITY_WRITE_CNS` | none | `system-provisioner` | CNs allowed to create agents and delegations |
| `IDENTITY_REVOKE_CNS` | none | `system-provisioner` | CNs allowed to revoke |

Compose also sets `KEYCLOAK_URL`, which identity-service does not read. Fixed in code: CA admin
user `admin`, chaincode names `agentregistry`, `delegationchain`, `revocationmgr`, and the
field limits in the API reference.

## Networking

- Published on the host as `127.0.0.1:8082` only, never on other interfaces.
- Attached to the compose networks `app_net` and `fabric_test` (the second one to reach the CA
  and the peer by their Fabric host names).
- The server certificate's names are `identity-service`, `localhost`, and `127.0.0.1`.
- Host callers default to `https://localhost:8082`.

## Metrics

`GET /metrics` serves Prometheus metrics with the `aif_identity` prefix:

| Metric | Type | Labels |
|---|---|---|
| `aif_identity_http_request_duration_seconds` | histogram | `route`, `method`, `status` |
| `aif_identity_http_requests_total` | counter | `route`, `method`, `status` |
| `aif_identity_enroll_step_duration_seconds` | histogram | `step` (`ca_register`, `ca_enroll`, `ledger_register`, `wallet_store`) |
| `aif_identity_agents_enrolled_total` | counter | none |
| `aif_identity_agents_revoked_total` | counter | none |

The shipped Prometheus does not scrape identity-service, because `/metrics` needs an allowlisted
client certificate. The identity-service panels in the Grafana dashboard stay empty until you
add a scrape job with client certificate settings. See [monitoring/README.md](../monitoring/README.md).

## Tests

Unit tests use mock CA and ledger implementations and need no network (37 tests in
`handler_test.go`, `mtls_test.go`, `service_test.go`, `wallet_test.go`):

```bash
cd identity-service && go test -count=1 ./...
```

`integration_test.go` (build tag `integration`) creates and revokes a real agent on a live
network. It needs `make fabric-up` done, `fabric-ca-client` on `PATH`, the CA and peer reachable
at `localhost:7054` and `localhost:7051`, and an absolute `CA_TLS_CERT`:

```bash
cd identity-service
WALLET_PASSPHRASE=devpass \
CA_TLS_CERT=$(cd .. && pwd)/network/organizations/fabric-ca/securityorg/ca-cert.pem \
go test -v -tags integration -run TestAgentLifecycle -timeout 120s
```

It writes to `/tmp/ca-admin-msp` and `/tmp/fca-home` and leaves a revoked agent on the ledger.
`make e2e` also exercises identity-service over mTLS.

## Change it for your deployment

After editing the `identity-service` block of `docker-compose.yml`, recreate the container:
`docker compose up -d identity-service`.

### Allowed client Common Names

- Where: `IDENTITY_ALLOWED_CLIENT_CNS` in `docker-compose.yml`.
- How: list every CN that may connect, comma-separated.
- Also change: every CN in `IDENTITY_WRITE_CNS` or `IDENTITY_REVOKE_CNS` must also be here, or its
  handshake fails before the role check. Callers need a certificate with a listed CN, issued by
  `IDENTITY_CLIENT_CA`.
- If you forget: an empty value with mTLS on stops startup. An unlisted CN cannot reach any route,
  including `/health`.

### Write and revoke role lists

- Where: `IDENTITY_WRITE_CNS` and `IDENTITY_REVOKE_CNS` in `docker-compose.yml`.
- How: to separate the roles, issue a second client certificate with a new CN, add it to
  `IDENTITY_ALLOWED_CLIENT_CNS`, and put each CN in one role list. `scripts/gen-secrets.sh`
  issues only the `system-provisioner` certificate.
- Also change: callers. `cmd/provision-agents` needs write (and revoke for `--reprovision`).
  `aif agent revoke` and `aif agent remove`, `make revoke-agent`, and the `make e2e` test need
  revoke. `scripts/provision.sh` and `scripts/measure-revocation.sh` always use
  `identity-service/tls/client.crt`.
- If you forget: callers get `403 {"error":"not authorized for this endpoint"}`. Leaving a role
  variable unset means that role is not gated at all.

### Wallet passphrase

- Where: `WALLET_PASSPHRASE` in `identity-service/.env`.
- How: edit the file, or run `bash scripts/configure-secrets.sh` and accept regeneration, or delete
  the file and run `bash scripts/gen-secrets.sh`. Then recreate the container.
- What happens to existing wallet files: they stay on disk but can no longer be decrypted with the
  new passphrase. No tool re-encrypts them. The running system is unaffected, because nothing
  reads the wallet back and agents use their own `agent.key`. Remove the old `.age` files (they
  are root-owned) if you do not need them.
- If you forget: a missing or empty passphrase stops startup.

### Fabric CA admin secret

The shipped value `adminpw` is a development default. It is the bootstrap password of the CA
user `admin`, the registrar identity-service uses for every agent. Change it in every place,
in step:

1. `CA_ADMIN_SECRET` in `docker-compose.yml`.
2. The `-b admin:adminpw` bootstrap in `network/docker-compose-ca.yml` (the SecurityOrg CA; the
   BusinessOrg and AuditOrg CAs have their own copies).
3. The enroll URLs `https://admin:adminpw@localhost:7054` in `scripts/network-up.sh` (two for the
   SecurityOrg CA; the other CAs use ports 8054 and 9054).
4. Optionally the code default in [`config.go`](config.go).

Then rebuild the network, because the bootstrap password only applies to a new CA database:
`make down`, `make up`, `make provision`. If they disagree, identity-service fails at startup
with `Fabric CA client init failed`. The secret is set as the `CA_ADMIN_SECRET` environment
variable (visible with `docker inspect`) and passed on the `fabric-ca-client` command line (visible
in the container's process list).

### Provisioner certificate and key paths

- Where: `PROVISIONER_CERT_PATH`, `PROVISIONER_KEY_PATH`, and the `./identity-service/keystore`
  mount in `docker-compose.yml`. `scripts/bootstrap-provisioner.sh` writes the files.
- Also change: the gateway reads the same files (`PROVISIONER_CERT_PATH`, `PROVISIONER_KEY_PATH`,
  and the `DOWNSTREAM_CLIENT_CERT` and `DOWNSTREAM_CLIENT_KEY` defaults), and mcp-demo uses them
  for its health check (`MCP_HEALTH_CERT`, `MCP_HEALTH_KEY`).
- Requirements: the certificate must belong to `SecurityOrgMSP` and carry `role=system-provisioner`.
- If you forget: a missing file stops startup. A certificate without the role attribute makes every
  ledger write fail with `500`.

### Peer endpoint and MSP

- Where: `PEER_ENDPOINT`, `PEER_TLS_CERT`, `MSP_ID`, `CHANNEL_NAME` in `docker-compose.yml`.
- Also change: the gateway's own `PEER_ENDPOINT` and `PEER_TLS_CERT`. The endpoint host must match
  a name in the peer's TLS certificate. The chaincode hard-codes `SecurityOrgMSP` for every
  write, so changing `MSP_ID` also means changing and redeploying the chaincode and the network
  configuration. See [chaincode/README.md](../chaincode/README.md) and [network/README.md](../network/README.md).
- If you forget: a wrong `PEER_ENDPOINT` or `MSP_ID` still lets startup succeed (the peer
  connection is lazy); the first ledger call fails, and `GET /agents/{id}` reports that as `404`.
  An unreadable `PEER_TLS_CERT` stops startup with `Fabric Gateway init failed`.

### Listen port

- Where: `LISTEN_ADDR` and `ports` in `docker-compose.yml`.
- Also change: host callers assume `localhost:8082` (`cmd/aif`, `cmd/provision-agents`,
  `scripts/provision.sh`, `scripts/measure-revocation.sh`, the `make e2e` test). `aif` and a
  hand-run `provision-agents` accept `AIF_IDENTITY_URL`, but `scripts/provision.sh` sets it to
  `https://localhost:8082` itself; `make revoke-agent` and `make e2e` accept `IDENTITY_SERVICE_URL`.
  A host name other than `localhost`, `127.0.0.1`,
  or `identity-service` needs a reissued server certificate.

## Troubleshooting

<details><summary>Container exits right after <code>make app-up</code></summary>

Check `docker compose logs identity-service` for the first `ERROR` line and match it to the
fail-closed table above. The most common causes are a Fabric CA that is not up yet
(`Fabric CA client init failed`) and a missing provisioner identity (`provisioner cert missing`,
run `make fabric-up`). Fix the cause, then `docker compose up -d identity-service`.

</details>

<details><summary><code>curl</code> to port 8082 fails with a TLS or handshake error</summary>

The listener requires a client certificate from `identity-service/tls/client-ca.crt` whose CN is
allowlisted. Pass `--cacert`, `--cert`, and `--key` as in "Run it". A plain `http://` request gets
`400`. If the certificates are more than 365 days old, delete `identity-service/tls/`, run
`bash scripts/gen-secrets.sh`, and restart the service.

</details>

<details><summary><code>403 {"error":"not authorized for this endpoint"}</code></summary>

The client certificate passed the transport allowlist but its CN is not in `IDENTITY_WRITE_CNS`
(create routes) or `IDENTITY_REVOKE_CNS` (revoke). Add the CN or use the right certificate.

</details>

<details><summary><code>500 "enrollment failed"</code>, <code>"delegation failed"</code>, or <code>"revocation failed"</code></summary>

The detail is only in the service log. Run `docker compose logs identity-service`. Chaincode
refusals appear here: an agent that already has an active delegation edge, an agent that is
already revoked, or a provisioner certificate without `role=system-provisioner` (see
[chaincode/README.md](../chaincode/README.md)).

</details>

<details><summary><code>400 "agent id contains invalid character"</code> on revoke</summary>

The path takes the bare `agent_id` UUID, not the DID. Read `agent_id` from
`agents/provisioned/<name>/agent.json`.

</details>

<details><summary>Revoking returns 500 and the registry still says <code>active</code></summary>

A previous revoke wrote `revocationmgr` but failed on the registry update. The agent is revoked for
the gateway. Every retry fails because `revocationmgr` refuses a second revocation, so the
registry status cannot be repaired through this API.

</details>

## Related

- [cmd/provision-agents/README.md](../cmd/provision-agents/README.md): the main caller
- [cmd/aif/README.md](../cmd/aif/README.md): `aif agent revoke` and `aif doctor`
- [agents/README.md](../agents/README.md): manifests and provisioned output
- [chaincode/README.md](../chaincode/README.md): what the ledger enforces
- [monitoring/README.md](../monitoring/README.md): scraping and dashboards
- [scripts/README.md](../scripts/README.md): `gen-secrets.sh`, `bootstrap-provisioner.sh`, `measure-revocation.sh`
- [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md): control-plane threats and assumptions

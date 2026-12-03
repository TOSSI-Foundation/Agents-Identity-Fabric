<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../../README.md) / cmd / revocation-service

# revocation-service

`revocation-service` is an experimental baseline trust anchor. It keeps agent status in one
in-memory map and serves the whole map on `GET /status`. A gateway started with
`TRUST_ANCHOR=polled` polls that snapshot instead of querying the Fabric ledger, so the two
designs can be compared under the same gateway. It exists for that comparison only.

> [!CAUTION]
> This service has no authentication on any endpoint: anyone who can reach it can register,
> change, or revoke any agent. It has no persistence, so a restart forgets every agent. It is
> not part of the shipped stack: `docker-compose.yml` does not start it, the default gateway does
> not use it, and identity-service revocation never touches it. Do not use it in production.

```mermaid
flowchart LR
    op["experiment harness or operator"] -->|"POST /agents, POST /revoke"| rs["revocation-service<br/>in-memory map"]
    gw["gateway<br/>TRUST_ANCHOR=polled"] -->|"GET /status every REVOCATION_POLL_INTERVAL"| rs
```

## At a glance

| Item | Value |
|---|---|
| Language | Go, standard library only (module in [`go.mod`](go.mod), declares `go 1.26.4`) |
| Entry point | [`main.go`](main.go) |
| Listen address | `REVOCATION_LISTEN_ADDR`, default `:8183` (all interfaces), plain HTTP |
| State | In memory; lost on restart |
| Image | [`Dockerfile`](Dockerfile): built with `golang:1.26.4-alpine`, runs on `alpine:3.20` |
| Started by compose | No |
| Tests | None in this folder |

## How it relates to the shipped revocation path

| | Shipped stack (`TRUST_ANCHOR=fabric`, the default) | Baseline (`TRUST_ANCHOR=polled`) |
|---|---|---|
| Where revocation is written | identity-service `POST /agents/{id}/revoke` writes the `revocationmgr` and `agentregistry` chaincode | `POST /revoke` on this service; no ledger write |
| What the gateway reads | Ledger queries per request, cached for `HLF_CACHE_TTL` | A local copy of `GET /status`, refreshed every poll interval |
| Who may write | Ledger writes need the system-provisioner identity | Anyone who can reach the port |

Nothing in this repository copies agents from the ledger into this service. To use it, register
each agent yourself with `POST /agents`.

## API

Responses are JSON with `Content-Type: application/json`.

| Method and path | Request JSON | Response |
|---|---|---|
| `GET /status` | none | `200`, an object mapping each DID to its record |
| `POST /agents` | `{"did","status","depth","chain_expires_at","scope","role"}` | `201 {"did"}`; `400 {"error":"invalid JSON"}`; `400 {"error":"did is required"}` |
| `POST /revoke` | `{"did","reason"}` | `200 {"did","revoked_at"}`; `404 {"error":"unknown agent"}`; `400 {"error":"invalid JSON"}` |
| `GET /health` | none | `200 {"status":"ok"}` |

Record fields:

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `active` or `revoked`. An empty value on `POST /agents` becomes `active`. |
| `depth` | integer | Derived delegation depth, as the ledger would report it |
| `chain_expires_at` | string | RFC 3339 chain expiry, or empty for none |
| `scope` | array of strings | Effective scope. The gateway denies an agent whose scope is empty. |
| `role` | string | Manifest `name`. The gateway compares it with the token's `client_id`. |

Behavior:

- `POST /agents` replaces any existing record for that DID. Unknown JSON fields are ignored, and
  there is no body size limit.
- `POST /revoke` sets `status` to `revoked` and returns `revoked_at` (RFC 3339 with nanoseconds, UTC). Revoking an already revoked DID returns `200`
  again. `reason` is only logged.
- The server sets a 5 second header read timeout and logs JSON to stdout.

## Run it

1. Build the image from the repository root:

   ```bash
   docker build -t aif-revocation-service cmd/revocation-service
   ```

2. Start it on the compose network `app_net`, with the container name the gateway expects. The
   port is published on loopback only so you can call it from the host:

   ```bash
   docker run -d --name revocation-service --network app_net \
     -p 127.0.0.1:8183:8183 aif-revocation-service
   ```

   Or run it on the host for local testing:

   ```bash
   cd cmd/revocation-service && go run .
   ```

3. Register an agent. Use values that match the agent's `agent.env` and manifest:

   ```bash
   curl -X POST http://localhost:8183/agents -H 'Content-Type: application/json' -d '{
     "did": "did:fabric:agent:<uuid>",
     "status": "active",
     "depth": 1,
     "chain_expires_at": "2030-01-01T00:00:00Z",
     "scope": ["example_tool"],
     "role": "my-agent"
   }'
   ```

4. Revoke it:

   ```bash
   curl -X POST http://localhost:8183/revoke -H 'Content-Type: application/json' \
        -d '{"did":"did:fabric:agent:<uuid>","reason":"test"}'
   ```

## Point the gateway at it

The gateway reads these variables. The compose `gateway` block sets none of them, and
`gateway/.env` is rewritten by `make app-up`, so add them under `environment:` in the `gateway`
service of `docker-compose.yml`, then recreate the gateway.

| Variable | Default | Meaning |
|---|---|---|
| `TRUST_ANCHOR` | `fabric` | `fabric` or `polled`. Any other value stops the gateway at startup. |
| `REVOCATION_SERVICE_URL` | `http://revocation-service:8183` | Base URL; the gateway fetches `<url>/status`. |
| `REVOCATION_POLL_INTERVAL` | `5s` | Time between polls |
| `REVOCATION_MAX_STALENESS` | `30s` | Oldest snapshot the gateway will use |

```yaml
  gateway:
    environment:
      # ...existing entries...
      TRUST_ANCHOR: "polled"
      REVOCATION_SERVICE_URL: "http://revocation-service:8183"
```

```bash
docker compose up -d gateway
```

Remove the two lines and run the same command to return to `TRUST_ANCHOR=fabric`.

With `polled`, the gateway polls once at startup and then on every interval. It does not wait for
the first poll to start, and it keeps the last good snapshot when a poll fails. It denies the
request (at check 4, with `401`) when:

- no snapshot was ever fetched,
- the snapshot is older than `REVOCATION_MAX_STALENESS`,
- the DID is not in the snapshot,
- the record's `status` is not `active`, or
- the record's `scope` is empty.

The other gateway checks (mTLS, DPoP, token introspection, token binding to `role`, policy) still
run. `depth` and `chain_expires_at` feed the policy the same way ledger values do. Because this
service forgets everything on restart, a polled gateway denies every agent until you register them
again. See [gateway/README.md](../../gateway/README.md).

## Change it for your deployment

| Knob | Where | Notes |
|---|---|---|
| Listen address | `REVOCATION_LISTEN_ADDR` | Must match the port in the gateway's `REVOCATION_SERVICE_URL`. |
| Host name the gateway uses | `REVOCATION_SERVICE_URL` on the gateway | The default needs a container named `revocation-service` on a network the gateway shares. |
| Poll interval and staleness | `REVOCATION_POLL_INTERVAL`, `REVOCATION_MAX_STALENESS` on the gateway | A revoked agent can keep passing until the next successful poll. |

This service has no authentication, TLS, or persistence settings to change.

## Troubleshooting

<details><summary>Every request through a polled gateway is denied</summary>

Check the gateway log for the reason. `never populated` means the gateway cannot reach
`REVOCATION_SERVICE_URL`; check the container name and network. `stale` means polls have failed for
longer than `REVOCATION_MAX_STALENESS`. `not present in revocation service snapshot` means the DID
was never registered, or the service restarted.

</details>

<details><summary>The gateway exits with <code>TRUST_ANCHOR must be "fabric" or "polled"</code></summary>

Fix the value of `TRUST_ANCHOR` in the `gateway` service of `docker-compose.yml`.

</details>

<details><summary>Revoking on identity-service does not affect a polled gateway</summary>

Expected. identity-service writes the ledger, and a polled gateway does not read the ledger's
revocation state. Revoke through this service's `POST /revoke` instead.

</details>

## Related

- [gateway/README.md](../../gateway/README.md): trust anchors and the request checks
- [identity-service/README.md](../../identity-service/README.md): the shipped revocation path
- [chaincode/README.md](../../chaincode/README.md): `revocationmgr` and `agentregistry`

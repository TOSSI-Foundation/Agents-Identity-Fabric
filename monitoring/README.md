<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / monitoring

# monitoring

This folder configures the optional Prometheus and Grafana services: the Prometheus scrape configuration, the Grafana datasource and dashboard provisioning, and one overview dashboard (uid `aif-overview`). Both services sit behind a Docker Compose profile and never start with `make up`. Operators use them to watch the gateway pipeline, Keycloak, and the Fabric nodes while the stack runs.

The shipped setup is for development: Prometheus has no authentication and Grafana lets anyone who reaches it in as a viewer. Both are published on `127.0.0.1` only.

```mermaid
flowchart LR
    user["Browser on the host"] -->|"127.0.0.1:3000"| grafana["grafana"]
    user -->|"127.0.0.1:9099"| prom["prometheus"]
    grafana -->|"datasource prometheus:9090"| prom
    prom -->|"gateway:9091/metrics"| gw["gateway"]
    prom -->|"keycloak:9000/metrics"| kc["keycloak"]
    prom -->|"9443 to 9446 /metrics"| fab["orderer and 3 peers"]
    prom -.->|"not scraped (mTLS)"| ids["identity-service:8082"]
```

## At a glance

| Item | Value |
|---|---|
| Images | `prom/prometheus:v3.7.2`, `grafana/grafana:12.3.1` |
| Compose profile | `monitoring` (services `prometheus`, `grafana` in [`docker-compose.yml`](../docker-compose.yml)) |
| Start / stop | `make monitoring-up` / `make monitoring-down` |
| Grafana | `http://localhost:3000`, anonymous `Viewer`, login form disabled |
| Prometheus | `http://localhost:9099` (container port 9090), no authentication |
| Scrape interval | 10 s |
| Scraped | gateway, Keycloak, Fabric orderer and peers, Prometheus itself |
| Not scraped | identity-service |
| Data | named volumes `prometheus_data`, `grafana_data` |
| Depends on | a running stack; Prometheus joins the external `fabric_test` network, which `make up` creates |

## Files

| File | Mounted at | Purpose |
|---|---|---|
| [`prometheus.yml`](prometheus.yml) | `/etc/prometheus/prometheus.yml` (read-only) | Scrape jobs |
| [`grafana/provisioning/datasources/prometheus.yml`](grafana/provisioning/datasources/prometheus.yml) | `/etc/grafana/provisioning/datasources/` | Datasource `Prometheus`, uid `aif-prometheus`, URL `http://prometheus:9090`, default |
| [`grafana/provisioning/dashboards/dashboards.yml`](grafana/provisioning/dashboards/dashboards.yml) | `/etc/grafana/provisioning/dashboards/` | File provider `aif`, folder "Agent Identity Fabric", path `/var/lib/grafana/dashboards`, rescanned every 30 s |
| [`grafana/dashboards/aif-overview.json`](grafana/dashboards/aif-overview.json) | `/var/lib/grafana/dashboards/` (read-only) | Dashboard uid `aif-overview`, refresh 10 s, default range last hour |

## Enable and disable

1. Bring the stack up first, so the `fabric_test` network exists:

   ```bash
   make up
   ```

2. Start Prometheus and Grafana:

   ```bash
   make monitoring-up
   ```

   This runs `docker compose --profile monitoring up -d prometheus grafana`. The equivalent without make is `docker compose --profile monitoring up -d prometheus grafana`.

3. Open Grafana at `http://localhost:3000`. The dashboard is in the "Agent Identity Fabric" folder. Prometheus is at `http://localhost:9099`; its Status > Targets page shows which scrapes succeed.

4. Stop them, leaving the rest of the stack running:

   ```bash
   make monitoring-down
   ```

   This stops and removes the two containers. The volumes `prometheus_data` and `grafana_data` are kept, so history survives.

`make down` (and `aif down`, which runs it) checks for running containers named `prometheus` or `grafana`. In an interactive shell it asks `Prometheus + Grafana are running. Stop them too? [y/N]`:

- Yes: `docker compose --profile monitoring down -v`, which removes the monitoring containers and volumes along with the app services and their volumes.
- No, or a shell without a terminal: only `keycloak`, `gateway`, `identity-service` and `mcp-demo` are stopped and removed, and no volume is removed. That includes `keycloak_data`, so the old realm and secrets survive.

If monitoring is not running, `make down` runs `docker compose down -v`. In every case `make down` then tears down the Fabric network.

## Scrape targets

All jobs in [`prometheus.yml`](prometheus.yml) use plain HTTP with no TLS settings and no credentials.

| Job | Target | Path | Label | Source of the endpoint |
|---|---|---|---|---|
| `prometheus` | `localhost:9090` | `/metrics` | none | Prometheus itself |
| `gateway` | `gateway:9091` | `/metrics` | `service: gateway` | The gateway's separate plain-HTTP metrics listener (`METRICS_ADDR=:9091`). The pipeline listener on 9090 needs a client certificate |
| `keycloak` | `keycloak:9000` | `/metrics` | `service: keycloak` | Keycloak management interface, enabled by `KC_METRICS_ENABLED=true` |
| `fabric` | `orderer.example.com:9443`, `peer0.securityorg.example.com:9444`, `peer0.businessorg.example.com:9445`, `peer0.auditorg.example.com:9446` | `/metrics` | `service: fabric` | Fabric operations services with the Prometheus metrics provider, set in [`network/docker-compose-net.yml`](../network/docker-compose-net.yml) |

Prometheus is attached to `app_net` (gateway, Keycloak) and `fabric_test` (orderer and peers). Grafana is attached to `app_net` only.

### Why identity-service is not scraped

identity-service serves `/metrics` on the same listener as its control-plane API. That listener requires TLS 1.3 and a client certificate from the development CA in `identity-service/tls/client-ca.crt` whose CN is listed in `IDENTITY_ALLOWED_CLIENT_CNS`. A plain HTTP scrape can only show the target as down, so the job is left out, and the identity-service panels on the dashboard stay empty.

To collect its metrics, give Prometheus an HTTPS job with an allowed client certificate:

1. Mount the TLS material into the `prometheus` service in `docker-compose.yml`:

   ```yaml
   volumes:
     - ./identity-service/tls:/etc/prometheus/identity-tls:ro
   ```

2. Add a job to `prometheus.yml`:

   ```yaml
   - job_name: identity-service
     scheme: https
     tls_config:
       ca_file: /etc/prometheus/identity-tls/client-ca.crt
       cert_file: /etc/prometheus/identity-tls/client.crt
       key_file: /etc/prometheus/identity-tls/client.key
     static_configs:
       - targets: ["identity-service:8082"]
         labels: {service: identity-service}
   ```

   The server certificate from `scripts/gen-secrets.sh` includes `DNS:identity-service`, and Prometheus shares `app_net` with identity-service.

3. Recreate Prometheus: `docker compose --profile monitoring up -d prometheus`.

Two cautions. `scripts/gen-secrets.sh` writes `client.key` with mode 0600 for the user who ran it, so the user inside the Prometheus container must be able to read that file. And that client certificate has CN `system-provisioner`, which the shipped compose file also lists in `IDENTITY_WRITE_CNS` and `IDENTITY_REVOKE_CNS`: it can create and revoke agents. For anything beyond local development, issue a separate certificate from the same CA with its own CN and add that CN to `IDENTITY_ALLOWED_CLIENT_CNS` only. The other option, a second loopback-only metrics listener in identity-service like the gateway's 9091, needs a code change.

## Dashboard

The overview dashboard (uid `aif-overview`, file `aif-overview.json`) has four rows.

| Row | Panel | Type | Query (metric) |
|---|---|---|---|
| Trust gateway | Pipeline throughput (req/s, by outcome) | time series | `aif_gateway_requests_total` by `outcome` |
| | Pipeline latency p50 / p95 / p99 | time series | `aif_gateway_pipeline_duration_seconds_bucket` |
| | Denials by which check failed | time series | `aif_gateway_requests_total{outcome="deny"}` by `denied_check` |
| | Per-check latency p95 | time series | `aif_gateway_check_duration_seconds_bucket` by `check` |
| Identity-service | Agents enrolled (total) | stat | `aif_identity_agents_enrolled_total` |
| | Agents revoked (total) | stat | `aif_identity_agents_revoked_total` |
| | Enrollment latency p95, total | time series | `aif_identity_http_request_duration_seconds_bucket{route="/agents", method="POST"}` |
| | Enrollment latency p95 by sub-step | time series | `aif_identity_enroll_step_duration_seconds_bucket` by `step` |
| | identity-service HTTP requests/s by route and status | time series | `aif_identity_http_requests_total` |
| Keycloak | Keycloak HTTP request rate | time series | `http_server_requests_seconds_count{job="keycloak"}` |
| | Keycloak avg HTTP latency | time series | `http_server_requests_seconds_sum` / `_count` for `job="keycloak"` |
| Hyperledger Fabric | Fabric nodes up (orderer + 3 peers) | stat | `sum(up{job="fabric"})`, maximum 4 |
| | Peer ledger height, by channel | time series | `ledger_blockchain_height` |

Notes:

- The identity-service row has no data with the shipped scrape configuration (see above).
- The Keycloak panels depend on Keycloak exporting `http_server_requests_seconds_*`. The panel description itself says to verify the metric names; if the panels are empty, search for `http_server_requests` in the Prometheus UI.
- The gateway also exports `aif_gateway_anchor_queries_total`, which no panel uses. For metric names and labels, see [gateway/README.md](../gateway/README.md) and [identity-service/README.md](../identity-service/README.md).
- Grafana reloads the dashboard file from disk every 30 seconds.

## Generate load

[`scripts/load-test-monitoring.py`](../scripts/load-test-monitoring.py) sends real traffic so the panels have data. It needs a running stack, at least one provisioned agent under `agents/provisioned/`, and the Python SDK dependencies:

```bash
cd sdk/python && python3 -m venv .venv && .venv/bin/pip install -e . && cd ../..
sdk/python/.venv/bin/python scripts/load-test-monitoring.py
```

What it does:

- For every directory under `agents/provisioned/` that has an `agent.env`, it makes 40 `POST /example_tool` calls (200 if the agent has that scope, 403 otherwise) and 15 calls to the action `synthetic_denied_action` (expected 403), with 0.05 s between calls.
- If `AIF_LOAD_TEST_REVOKED_AGENT` names a provisioned agent directory whose agent you already revoked, it also makes 15 calls as that agent (expected 401 at check 4). Without the variable, no revoked traffic is sent.
- It creates 25 throwaway identities directly through identity-service (`POST /agents`, role `load-test-agent` or `load-test-reader`, scope `load_test_scope`) and revokes 13 of them (every even index). It uses mTLS with `identity-service/tls/` when those files exist.
- It prints a JSON summary of the gateway results and the identities created and revoked.

Every run adds 25 identities to the ledger for good. Any gateway or tool response of 400 or above other than 401 and 403, or a token error, stops the run.

## Change it for your deployment

| Knob | Where | How | Notes |
|---|---|---|---|
| Grafana authentication | `GF_AUTH_ANONYMOUS_ENABLED`, `GF_AUTH_ANONYMOUS_ORG_ROLE`, `GF_AUTH_DISABLE_LOGIN_FORM` on the `grafana` service | Set anonymous access to `"false"` and the login form flag to `"false"`, and set admin credentials | No admin credentials are set in the shipped file. Grafana stores users in `grafana_data`, so a value set later may not replace an existing one |
| Host ports | `"127.0.0.1:3000:3000"`, `"127.0.0.1:9099:9090"` | Edit the mapping | Also update the URLs echoed by `make monitoring-up` in the `Makefile`. Keep the `127.0.0.1` prefix unless you add authentication |
| Scrape interval | `global.scrape_interval` in `prometheus.yml` | Edit, then `docker compose --profile monitoring restart prometheus` | No reload endpoint is enabled; Prometheus reads the file at start or on SIGHUP (`docker compose kill -s HUP prometheus`) |
| Retention | Prometheus `command` in `docker-compose.yml` | Add `--storage.tsdb.retention.time=<duration>` | No retention flag is passed, so Prometheus uses its built-in default |
| Gateway metrics port | `METRICS_ADDR` and `"127.0.0.1:9091:9091"` on the gateway | Change both | Update the `gateway` target in `prometheus.yml` (container port) and note that `aif doctor` probes `http://localhost:9091/metrics` |
| Keycloak management port | `"9000:9000"` on `keycloak` | Edit | The `keycloak` target uses the container port 9000 |
| Fabric targets | `fabric` job in `prometheus.yml` | Edit the target list | Must match the operations listen addresses in `network/docker-compose-net.yml` |

The gateway metrics listener, the Keycloak management port and the Fabric operations ports carry no authentication. The Keycloak and Fabric ports are published on all host interfaces in the shipped compose files.

<details><summary>make monitoring-up fails with a network error for fabric_test</summary>

Cause: `fabric_test` is declared external, so Compose does not create it. `make down` removes it along with the Fabric network.

Fix: run `make up` first, then `make monitoring-up`.

</details>

<details><summary>The identity-service panels are empty</summary>

Cause: identity-service is not scraped (mTLS listener).

Fix: add the HTTPS job described in [Why identity-service is not scraped](#why-identity-service-is-not-scraped).

</details>

<details><summary>Fabric targets are down, or "Fabric nodes up" shows less than 4</summary>

Cause: the Fabric network is not running, or a node stopped.

Fix: run `make status`, which checks the eight Fabric containers, channel membership and the peer and orderer `/healthz` endpoints.

</details>

<details><summary>Gateway target is down</summary>

Cause: the gateway container is not running, or it failed at startup.

Fix: `docker compose ps` and `docker compose logs gateway`. From the host, `curl http://localhost:9091/metrics` should answer.

</details>

<details><summary>Edits to prometheus.yml have no effect</summary>

Cause: Prometheus reads the file at start or on SIGHUP, and no reload endpoint is enabled.

Fix: `docker compose --profile monitoring restart prometheus`.

</details>

<details><summary>make down left the Keycloak volume in place</summary>

Cause: monitoring was running and you answered no (or the shell had no terminal), so `make down` stopped only the app containers.

Fix: `make monitoring-down`, then `make down` again.

</details>

<details><summary>make monitoring-up fails because port 3000 or 9099 is in use</summary>

Cause: another process on the host already binds the port.

Fix: change the host side of the port mapping on the `grafana` or `prometheus` service.

</details>

## Related

- [gateway/README.md](../gateway/README.md): gateway metrics and the check labels
- [identity-service/README.md](../identity-service/README.md): identity-service metrics
- [oauth/README.md](../oauth/README.md): Keycloak ports and the management interface
- [network/README.md](../network/README.md): Fabric operations ports
- [scripts/README.md](../scripts/README.md): `load-test-monitoring.py` and `down.sh`
- [docs/QUICKSTART.md](../docs/QUICKSTART.md): first run

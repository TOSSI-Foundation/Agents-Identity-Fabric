<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / gateway

# gateway

The trust gateway is the policy enforcement point of AIF. It is a Go reverse proxy that sits in front of every tool server: an agent request is proxied only after the five checks and the binding, action-name, body, routing and signing gates pass, and every decision is written as a signed decision record. Read this if you run the stack, change gateway configuration, or build a tool server that sits behind it.

```mermaid
flowchart TB
    A["Agent request on :9090<br/>TLS 1.3 with a client certificate"] --> C1
    C1["Check 1: mTLS<br/>fail: 401 mtls"] --> C2["Check 2: DPoP proof<br/>fail: 401 dpop"]
    C2 --> C3["Check 3: token introspection<br/>fail: 401 jwt"]
    C3 --> C4["Check 4: trust anchor, fabric ledger or polled<br/>fail: 401 fabric"]
    C4 --> B["Token to certificate binding<br/>fail: 403 binding"]
    B --> AN["Action name rule<br/>fail: 403 action"]
    AN --> P["Body, params and query string<br/>fail: 400 params"]
    P --> C5["Check 5: OPA policy<br/>fail: 403 opa"]
    C5 --> R["Routing, only with tool routes<br/>fail: 502 routing"]
    R --> S["Sign the allow decision record<br/>fail: 503 audit"]
    S --> H["Remove and set headers"]
    H --> X["Reverse proxy to the tool server<br/>upstream failure: 502, empty body"]
```

## At a glance

| Item | Value |
|---|---|
| Language | Go (module `github.com/TOSSI-Foundation/tossi-aif/gateway`, Go 1.26.4) |
| Entry point | [`main.go`](main.go); the pipeline is `Pipeline.Run` in [`checker.go`](checker.go) |
| Pipeline listener | `:9090`, TLS 1.3, client certificate required; routes `/` (pipeline) and `/healthz` |
| Metrics listener | `:9091`, plain HTTP, no authentication; routes `/metrics` and `/healthz` |
| Compose service | `gateway` (container `agent-identity-fabric-gateway-1`) |
| Image | distroless `static-debian12:nonroot`, runs as uid/gid 65532, no shell |
| Start | `make up` (whole stack) or `make app-up` (application services) |
| Unit tests | `cd gateway && go test ./...` (68 tests, no live stack needed) |
| Depends on | Keycloak (introspection on every request), a Fabric peer or the polled revocation service, the policy in [`../policy`](../policy/README.md), a tool server such as [`mcp-demo`](../mcp-demo/README.md) |

## Run and observe it

The gateway runs as part of the compose stack. The Makefile builds and starts it.

1. Start the stack from the repository root:

   ```bash
   make up
   ```

   `make app-up` generates the dev TLS material, starts Keycloak, writes `gateway/.env` with the introspection secret, then runs `docker compose up -d --build identity-service gateway mcp-demo`.

2. Check liveness on the metrics listener (no client certificate needed):

   ```bash
   curl http://localhost:9091/healthz
   ```

   The response is `{"status":"ok"}`. `/healthz` on `:9090` returns the same body, but only after a TLS handshake with a Fabric-CA-issued client certificate. Neither `/healthz` runs the pipeline. `aif doctor` probes `http://localhost:9091/metrics`.

3. Follow the logs. Every decision appears as a `decision_record` line; each refusal also logs its own event (see [Outcomes](#outcomes)):

   ```bash
   docker compose logs -f gateway
   ```

4. Read the metrics:

   ```bash
   curl -s http://localhost:9091/metrics | grep aif_gateway
   ```

The gateway has no `restart:` policy and no compose healthcheck. If it exits at startup (for example because a key file is unreadable), it stays down; read `docker compose logs gateway` for the startup error.

At startup the gateway refuses to run (logs the error and exits 1) when: `TRUST_ANCHOR` is not `fabric` or `polled`; `KEYCLOAK_GATEWAY_SECRET` is empty; `KEYCLOAK_URL` uses `http://` to a host that is not internal; the Fabric CA file has no certificate; the fabric backend cannot load its peer TLS certificate or provisioner identity; the policy does not load or compile; `DOWNSTREAM_URL` does not parse, or configured downstream TLS material or the routes file does not load; the provisioner key is unreadable or not ECDSA; the server TLS pair does not load. It does not contact Keycloak, the peer, or the tool server at startup.

Without `GATEWAY_TLS_CERT` and `GATEWAY_TLS_KEY` the gateway starts on plain HTTP with the warning `no server TLS cert configured` and then answers 401 to every pipeline request, because check 1 needs a TLS connection. For the same reason it cannot sit behind a TLS-terminating proxy.

## The request pipeline

`Pipeline.Run` executes the stages below in this order and stops at the first failure. Before check 1 it derives the action name and the DPoP `htu` from the request; both are checked later. A TLS handshake that fails (no client certificate, or one the Fabric CA did not issue) never reaches `Run`, so it produces no decision record and no metric.

1. **Check 1, mTLS (`mtls`).** The connection must be TLS with a client certificate. The certificate is verified again against `FABRIC_CA_ROOT_CERT` with the client-auth key usage. There is no intermediates pool, so the CA file must contain any intermediate CA. No revocation checking happens here; revocation is check 4. The Common Name gives the agent DID: `agent-<uuid>` becomes `did:fabric:agent:<uuid>`, a CN starting with `did:fabric:` is used as is, anything else is refused.
2. **Check 2, DPoP (`dpop`).** The proof in the `DPoP` header is verified as described in [DPoP rules](#dpop-rules). The check returns the JWK thumbprint (`jkt`) of the proof key.
3. **Check 3, token introspection (`jwt`).** The access token comes from `Authorization: DPoP <token>` or `Authorization: Bearer <token>` (both prefixes are case-sensitive). The gateway POSTs `token=<token>` to `<KEYCLOAK_URL>/realms/<KEYCLOAK_REALM>/protocol/openid-connect/token/introspect` with HTTP Basic `KEYCLOAK_CLIENT_ID:KEYCLOAK_GATEWAY_SECRET` and a 10 s timeout. It refuses on a transport error, a non-2xx status, unparseable JSON, `active: false`, a missing `cnf.jkt`, or a `cnf.jkt` different from the thumbprint from check 2. It does not check `aud`, `iss` or `token_type`, and it does not cache: Keycloak is called on every request that passes check 2. A request with no token at all is already refused in check 2.
4. **Check 4, trust anchor (`fabric`).** The selected backend confirms the agent and returns its delegation depth, chain expiry, effective scope (`ledger_scope`) and role. See [Trust anchors](#trust-anchors). The label is `fabric` in both backend modes.
5. **Token to certificate binding (`binding`).** The token's `client_id` must equal the role from check 4. The provisioner registers the role as the manifest `name` and creates the Keycloak client with the same `clientId`, so this proves the token and the certificate belong to the same agent.
6. **Action name (`action`).** The URL path, with leading and trailing `/` removed, must be one segment made only of letters, digits, `_` and `.`. See [Action names](#action-names).
7. **Body, params and query string (`params`).** The body is read and decoded (see [Request body](#request-body)). Any query string is refused, even `?a=1` on a GET, with the logged error `query string present; parameters are read only from the body`.
8. **Check 5, OPA (`opa`).** The embedded OPA engine evaluates `data.gateway.allow` against the [input document](#opa-input). An evaluation error, an undefined result or any value other than `true` is a refusal.
9. **Routing (`routing`).** Only when per-tool routing is active: the action must have an entry in the routes file. See [Forwarding](#forwarding).
10. **Signed allow record (`audit`).** The allow decision record must be signed. If signing fails the request is refused with 503. See [Decision records](#decision-records).
11. **Headers.** Credentials and client-supplied trust headers are removed, and the gateway's identity headers are set.
12. **Proxy.** `httputil.ReverseProxy` forwards the request. The allow record and allow metric are already written at this point, so an allow does not mean the tool call succeeded.

### Outcomes

Refusals use `http.Error` with a plain-text body (`Unauthorized`, `Forbidden`, `Bad Request`, `Bad Gateway`, `Service Unavailable`), so the client never learns which stage failed. The label is the `failed_check` field of the decision record and the `denied_check` label of `aif_gateway_requests_total`.

| Stage | Label | HTTP | Log event | Typical cause |
|---|---|---|---|---|
| Check 1 mTLS | `mtls` | 401 | `check1_mtls_fail` | Gateway on plain HTTP (no TLS pair configured); certificate CN not `agent-<uuid>` or `did:fabric:...` |
| Check 2 DPoP | `dpop` | 401 | `check2_dpop_fail` | Missing or reused proof; `htu` signed for another host, port or scheme; clock skew over `DPOP_MAX_AGE`; no access token |
| Check 3 missing token | `jwt` | 401 | `check3_jwt_missing_token` | Not reachable in practice (check 2 refuses first) |
| Check 3 introspection | `jwt` | 401 | `check3_jwt_fail` | Wrong gateway secret; expired token; Keycloak down or slow; token not DPoP-bound to this key |
| Check 4 trust anchor | `fabric` | 401 | `check4_fabric_fail` | Agent revoked or not active; no valid delegation chain; chain deeper than the ceiling; peer unreachable on a cache miss |
| Binding | `binding` | 403 | `check4_binding_fail` | Token issued to a different agent than the certificate |
| Action name | `action` | 403 | `check5_action_invalid` | Path with `/`, `-` or other characters; `GET /` |
| Body or query | `params` | 400 | `check5_params_fail` | Query string present; body over 1 MiB; body not a JSON object |
| Check 5 OPA | `opa` | 403 | `check5_opa_deny` | Action not in token scope or ledger scope; bounded parameter missing or out of range; `X-Delegated-By` not allowed |
| Routing | `routing` | 502 | `check6_routing_deny` | Routing active and no route for this action |
| Allow record unsigned | `audit` (metrics only) | 503 | `allow_denied_unsigned_record` | Signing fault; no decision record is written |
| Allow | empty | tool server status | `pipeline_allow` | All stages passed |
| Proxy failure after allow | none | 502, empty body | `http: proxy error: ...` | Tool server down; certificate SAN does not match the `DOWNSTREAM_URL` host; bad route URL |

### DPoP rules

Check 2 verifies the proof in this order ([`dpop.go`](dpop.go)):

1. Exactly one `DPoP` header.
2. JOSE header `typ` is the string `dpop+jwt`.
3. `jwk` is present, is a JSON object, and carries no private member (`d`, `p`, `q`, `dp`, `dq`, `qi`, `oth`, `k`).
4. `alg` (from the header, or from the JWK when the header has none) is one of `ES256`, `ES384`, `ES512`, `RS256`, `RS384`, `RS512`, `PS256`, `PS384`, `PS512`.
5. The signature verifies with the embedded key.
6. `htm` equals the request method exactly.
7. `htu` equals `https://` (or `http://` without TLS) plus the request `Host` header plus the path. There is no query string and no fragment. The client must sign the exact `host:port` it sends.
8. `iat` is present and within `DPOP_MAX_AGE` (default 60 s) of the gateway clock, in either direction. There is no separate clock-skew allowance.
9. `jti` is present and has not been seen before in the replay cache. The `jti` is stored at this point, so a proof that fails the next step still uses up its `jti`.
10. An access token is present, `ath` is present, and `ath` equals base64url(SHA-256(token)), compared in constant time.

`exp`, `nbf` and `nonce` are not checked, and the gateway never sends `DPoP-Nonce`.

**Replay cache.** The cache is an in-memory map in each gateway process, keyed by the `jti` string alone. Each entry lives for 2 x `DPOP_MAX_AGE` and a sweeper removes expired entries every minute. Replicas do not share it: a proof replayed to a second gateway instance is not detected.

### Action names

The action that OPA authorizes, that routes are keyed by, and that must appear in the agent's scope is derived from the method and the path:

| Method | Path `/x` becomes |
|---|---|
| `GET`, `HEAD` | `read_x` |
| `POST`, `PUT`, `PATCH` | `x` |
| `DELETE` | `delete_x` |
| any other, for example `OPTIONS` | `options_x` (lowercased method, `_`, path) |

The path is percent-decoded first, so `/a%2Fb` is refused. `/x/` derives `x` but is proxied as `/x/`. Paths such as `//x` or `/./x` are redirected (307) by Go's router before they reach the pipeline. A tool named `healthz` cannot be reached, because `/healthz` never enters the pipeline.

### Request body

The body is read after checks 1 to 4, binding and action, then restored so the tool server receives it unchanged with a matching `Content-Length`.

- No body, an empty body, whitespace, or JSON `null` gives an empty params object.
- A body over `MaxBodyBytes` (1 MiB) is refused, never truncated.
- Anything that is not a single JSON object (an array, a scalar, two objects) is refused.
- Bodies of GET requests are read too.
- Decoding uses Go's `encoding/json`: for duplicate keys the last value wins, and numbers become float64 (integers above 2^53 are rounded).

### Trust anchors

`TRUST_ANCHOR` selects the backend for check 4. Both return the same result shape, so the rest of the pipeline is identical.

**`fabric` (default).** For each request, [`fabric.go`](fabric.go) first looks in the ledger cache. On a miss it runs three evaluate calls against `PEER_ENDPOINT`, each pinned to endorsement by `MSP_ID`, with one 8 s deadline shared by the three:

1. `agentregistry.GetAgent(did)`: status must be `active`.
2. `revocationmgr.CheckRevocationStatus(did)`: `true` refuses, whatever the registry says.
3. `delegationchain.GetChainInfo(did, "<MaxDelegationDepth>")`: the chain must be `valid` and its effective scope non-empty. The gateway also refuses a depth above `MaxDelegationDepth`.

The role comes from the registry record.

**Ledger cache.** Each gateway process keeps an in-memory map keyed by agent DID. Only full successes are stored, for `HLF_CACHE_TTL` (default 25 s). A cache hit skips all three queries, including revocation. The worst-case revocation delay is therefore ledger commit time plus `HLF_CACHE_TTL`. Expired entries are removed only when looked up; there is no size bound. Refusals are never cached. If the peer is down, a live entry still answers until it expires, and a miss is refused (no stale fallback). Chain expiry is still checked on every request by OPA, from the cached expiry time. `HLF_CACHE_TTL=0s` (or any value of zero or below) disables the cache. The gateway uses a single peer; other organizations' peers do not affect check 4.

**`polled` (baseline for comparison, not for production).** The gateway polls `GET <REVOCATION_SERVICE_URL>/status` right away and then every `REVOCATION_POLL_INTERVAL` (5 s), with a 5 s timeout, and replaces its snapshot on each HTTP 200 with a valid JSON body. A failed poll keeps the previous snapshot. Check 4 makes no network call; it refuses when the snapshot was never populated, is older than `REVOCATION_MAX_STALENESS` (30 s), lacks the DID, has a status other than `active`, or has an empty scope. This mode has no depth check of its own (OPA's `depth_ok` is the only one), and `X-HLF-Verified: true` is still sent. The counterpart service is [`cmd/revocation-service`](../cmd/revocation-service/README.md); it is not in `docker-compose.yml` and has no authentication. `REVOCATION_POLL_INTERVAL` must be above zero: a zero or negative value crashes the poller.

### OPA input

The policy is loaded once at startup from `OPA_BUNDLE_PATH` (compose: `/app/policy`, the read-only mount of [`../policy`](../policy/README.md)). When the path is a directory, every `.rego` file directly inside it is loaded; subdirectories and other files are ignored. There is no bundle format, no data document, no signature check and no reload: a policy edit needs a gateway restart. The query is `data.gateway.allow`.

[`opa.go`](opa.go) builds the input document by hand, so a new field in the `OPAInput` struct is not visible to the policy until it is added there too.

| `input` field | Source | Sent |
|---|---|---|
| `agent_did` | DID from check 1 | always |
| `agent_name` | introspection `client_id` | always, may be `""` |
| `scope` | introspection `scope` string (space separated) | always |
| `ledger_scope` | effective scope from check 4 | always, `[]` when empty |
| `requested_action` | derived action name | always |
| `params` | decoded JSON body | always, `{}` when empty |
| `delegation_depth` | depth from check 4 | always |
| `max_delegation_depth` | `MaxDelegationDepth` (3) | only when above 0 |
| `chain_expires_at` | chain expiry from check 4, RFC 3339 | only when not empty |
| `human_sub` | raw `human_sub` claim (no fallback to `sub`) | always, may be `""` |
| `delegated_by` | first `X-Delegated-By` request header value | only when not empty |

The rules that use these fields are described in [`policy/README.md`](../policy/README.md).

### Forwarding

**Target.** Without per-tool routing, every allowed request goes to `DOWNSTREAM_URL`. Per-tool routing is active only when `TOOL_ROUTES_PATH` is set and the file has at least one entry under `tools:`. The file format is `tools: {<action>: {url: "<base url>"}}`; only `url` is read, and keys are derived action names (`GET /tool_a` uses `read_tool_a`). A path in the route URL is prepended to the request path. Once routing is active, an action without a route is refused with 502 and is never sent to `DOWNSTREAM_URL`. The shipped routes file is [`cmd/provision-agents/tool-endpoints.yaml`](../cmd/provision-agents/tool-endpoints.yaml), mounted at `/app/tool-routes.yaml`, and it ships with `tools: {}`.

**Downstream mutual TLS.** When `DOWNSTREAM_CLIENT_CERT` is not empty, the gateway loads that certificate and `DOWNSTREAM_CLIENT_KEY` as its client identity, requires TLS 1.3, and trusts `DOWNSTREAM_CA` (system roots when empty) for the server certificate. All routes share this transport. The server certificate must name the URL host. When `DOWNSTREAM_CLIENT_CERT` is empty, the key and CA are ignored and the Go default transport is used.

**Headers.** On the forwarded copy of the request the gateway:

- removes `Authorization`, `DPoP`, `Connection`, every `X-Forwarded-*` header, and any client-supplied `X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`, `X-HLF-Verified`, `X-Delegated-By`;
- sets the five identity headers:

| Header | Value |
|---|---|
| `X-Human-Sub` | `human_sub` claim, or the token `sub` when absent |
| `X-Agent-DID` | DID from check 1 |
| `X-Agent-Scope` | the token scope string (not the ledger effective scope) |
| `X-Delegation-Depth` | depth from check 4, decimal |
| `X-HLF-Verified` | `true` (in both trust anchor modes) |

The reverse proxy then adds its own `X-Forwarded-For` with the client address the gateway saw. Other client headers, including `Forwarded`, `X-Real-IP` and `Cookie`, pass through unchanged, and `Host` stays the host the client sent to the gateway. Tool servers should trust only the five headers above; see [`docs/TOOL_SERVER_SPEC.md`](../docs/TOOL_SERVER_SPEC.md). The status and body from the tool server are returned unchanged. The server `WriteTimeout` of 60 s bounds the whole exchange, including slow tool responses.

### Decision records

Every decision that reaches `Run` produces one record, written to stdout as a JSON log line with `"msg":"decision_record"` and the record as a JSON string in the `record` field. Records are not written to the ledger.

| Field | Content |
|---|---|
| `ts` | gateway UTC time, RFC 3339 with nanoseconds |
| `agent_did` | DID from check 1; empty for `mtls` refusals |
| `human_sub` | empty for `mtls`, `dpop` and `jwt` refusals; from check 4 onward the `human_sub` claim or the token `sub` |
| `action` | derived action name; empty when the path is not a valid action |
| `decision` | `allow` or `deny` |
| `failed_check` | the label; omitted on allow |
| `key_id` | base64url of the first 8 bytes of SHA-256 over the JSON `{"X":"<decimal>","Y":"<decimal>"}` of the public key (11 characters) |
| `sig` | standard base64 of an ASN.1 ECDSA signature over SHA-256 of the record serialized with `sig` omitted |

The signing key is the provisioner private key at `PROVISIONER_KEY_PATH`, the same key the fabric backend uses. It is required in both trust anchor modes. The gateway logs `decision signer ready` with the `key_id` at startup.

- **Allow is fail-closed.** If the allow record cannot be signed, the request is refused with 503, counted as `deny` with label `audit`, and no record line is written.
- **Deny is best effort.** If a deny record cannot be signed, the gateway logs `decision_record_sign_failed` and writes the record unsigned.

To verify a record: JSON-decode the log line, take the `record` string, remove its final `,"sig":"..."` member, compute SHA-256 over the remaining bytes, and verify the base64-decoded `sig` against the public key in `identity-service/keystore/provisioner-cert.pem`. `verifyRecord` in [`decision_test.go`](decision_test.go) does the same in Go.

### Metrics

Served at `http://localhost:9091/metrics` from the default Prometheus registry (Go and process collectors are included). Prometheus in the `monitoring` profile scrapes `gateway:9091`; see [`monitoring/README.md`](../monitoring/README.md).

| Metric | Type | Labels |
|---|---|---|
| `aif_gateway_check_duration_seconds` | histogram | `check` (`mtls`, `dpop`, `jwt`, `fabric`, `opa`), `trust_anchor` |
| `aif_gateway_pipeline_duration_seconds` | histogram | `outcome` (`allow`, `deny`), `trust_anchor`; measured up to the decision, the proxy hop is not included |
| `aif_gateway_anchor_queries_total` | counter | `trust_anchor`, `result` (`hit`, `miss`; polled mode counts `hit` on success only) |
| `aif_gateway_requests_total` | counter | `outcome`, `denied_check` (empty on allow, else one of the labels in [Outcomes](#outcomes)) |

Histogram buckets run from 0.0001 s to 10 s (16 bounds). `trust_anchor` is `fabric` or `polled`.

## Configuration reference

### Environment variables

An empty value counts as unset. Duration variables take Go durations (`25s`, `500ms`); an unparseable value, including a bare number such as `60`, falls back to the default with the warning `ignoring unparseable duration env var`. Code defaults are paths relative to the `gateway/` directory; the shipped compose file sets container paths.

| Variable | Code default | Shipped `docker-compose.yml` | Effect |
|---|---|---|---|
| `LISTEN_ADDR` | `:9090` | `":9090"` | Pipeline listener |
| `METRICS_ADDR` | `:9091` | `":9091"` | Metrics and health listener (a listen failure is only logged) |
| `DOWNSTREAM_URL` | `http://localhost:8181` | `"${DOWNSTREAM_URL:-https://mcp-demo:8181}"` | Single-backend proxy target |
| `DOWNSTREAM_CLIENT_CERT` | empty | `"${DOWNSTREAM_CLIENT_CERT-/app/keystore/provisioner-cert.pem}"` | Not empty: enables downstream mTLS with this client certificate |
| `DOWNSTREAM_CLIENT_KEY` | empty | `"${DOWNSTREAM_CLIENT_KEY-/app/keystore/provisioner-key.pem}"` | Key for the client certificate |
| `DOWNSTREAM_CA` | empty (system roots) | `"${DOWNSTREAM_CA-/app/mcp-ca/server.crt}"` | Trusted CA for the tool server certificate |
| `TOOL_ROUTES_PATH` | empty | `"${TOOL_ROUTES_PATH-}"` | Routes file; set `/app/tool-routes.yaml` to use the mounted file |
| `FABRIC_CA_ROOT_CERT` | `../network/organizations/fabric-ca/securityorg/ca-cert.pem` | `"/app/ca/ca-cert.pem"` | Client certificate trust anchor (TLS and check 1) |
| `PROVISIONER_CERT_PATH` | `../identity-service/keystore/provisioner-cert.pem` | `"/app/keystore/provisioner-cert.pem"` | Fabric identity certificate (fabric mode) |
| `PROVISIONER_KEY_PATH` | `../identity-service/keystore/provisioner-key.pem` | `"/app/keystore/provisioner-key.pem"` | Fabric signer and decision record key (both modes) |
| `PEER_ENDPOINT` | `localhost:7051` | `"peer0.securityorg.example.com:7051"` | Peer gRPC address (not contacted at startup) |
| `PEER_TLS_CERT` | `../network/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt` | `"/app/peer-tls/ca.crt"` | Peer TLS root |
| `MSP_ID` | `SecurityOrgMSP` | not set | Identity MSP and endorsement pin for the three queries |
| `CHANNEL_NAME` | `agent-trust-channel` | not set | Fabric channel |
| `KEYCLOAK_URL` | `http://localhost:8080` | `"http://keycloak:8080"` | Introspection base URL, no trailing `/`. `http://` is accepted only for an empty host, `localhost`, loopback, private or link-local IPs, and names without a dot |
| `KEYCLOAK_REALM` | `agent-identity` | not set | Realm in the introspection path |
| `KEYCLOAK_CLIENT_ID` | `gateway-introspect` | not set | HTTP Basic user for introspection |
| `KEYCLOAK_GATEWAY_SECRET` | none, required | from `env_file: gateway/.env` | HTTP Basic password; never logged |
| `OPA_BUNDLE_PATH` | `../policy` | `"/app/policy"` | Policy directory or single `.rego` file |
| `HLF_CACHE_TTL` | `25s` | `"${HLF_CACHE_TTL-25s}"` | Ledger cache lifetime; zero or below disables it |
| `DPOP_MAX_AGE` | `60s` | not set | Allowed distance of `iat` from now; replay cache keeps entries twice as long; `0s` refuses every proof |
| `TRUST_ANCHOR` | `fabric` | not set | `fabric` or `polled` (case-sensitive) |
| `REVOCATION_SERVICE_URL` | `http://revocation-service:8183` | not set | Polled mode base URL |
| `REVOCATION_POLL_INTERVAL` | `5s` | not set | Polled mode period; must be above zero |
| `REVOCATION_MAX_STALENESS` | `30s` | not set | Polled mode snapshot age limit |
| `GATEWAY_TLS_CERT` | empty | `"/app/tls/server.crt"` | Server certificate; with the key, enables TLS |
| `GATEWAY_TLS_KEY` | empty | `"/app/tls/server.key"` | Server key |

The compose service also mounts, all read-only: `./network/organizations/fabric-ca/securityorg` at `/app/ca`, `./identity-service/keystore` at `/app/keystore`, the `peer0.securityorg` TLS directory at `/app/peer-tls`, `./policy` at `/app/policy`, `./gateway/tls` at `/app/tls`, `./mcp-demo/tls` at `/app/mcp-ca`, and `./cmd/provision-agents/tool-endpoints.yaml` at `/app/tool-routes.yaml`. A file path you configure must be inside one of these mounts. The service joins `app_net` and `fabric_test`, publishes `9090:9090` on all host interfaces and `127.0.0.1:9091:9091` on loopback only, and waits for Keycloak to be healthy.

### Compiled-in values

These are not configurable by environment. Change the source and rebuild.

| Value | Where | Default |
|---|---|---|
| Delegation depth ceiling | `MaxDelegationDepth` in [`config.go`](config.go) | `3` |
| Body cap | `MaxBodyBytes` in [`config.go`](config.go) | `1 << 20` (1 MiB) |
| DPoP algorithms | `allowedDPoPAlgs` in [`dpop.go`](dpop.go) | ES256/384/512, RS256/384/512, PS256/384/512 |
| Replay cache sweep | `cleanupLoop` in [`dpop.go`](dpop.go) | every minute |
| Introspection timeout | `newJWTChecker` in [`jwt.go`](jwt.go) | 10 s |
| Ledger query deadline | `Check` in [`fabric.go`](fabric.go) | 8 s shared by three queries |
| Chaincode names | `newFabricChecker` in [`fabric.go`](fabric.go) | `agentregistry`, `delegationchain`, `revocationmgr` |
| Polled request timeout | `newPolledAnchor` in [`polledanchor.go`](polledanchor.go) | 5 s |
| Minimum TLS version | [`mtls.go`](mtls.go), `downstreamTLS` in [`checker.go`](checker.go) | TLS 1.3 inbound and downstream |
| Policy query | [`opa.go`](opa.go) | `data.gateway.allow` |
| Server timeouts | [`main.go`](main.go) | read 30 s, write 60 s, idle 120 s; shutdown 30 s |
| Startup file retries | `readFileRetry` in [`fabric.go`](fabric.go) | 60 attempts, 5 s apart, for the provisioner files, TLS pair and policy files in a directory; only when a read returns EDEADLK or hangs for 8 s, other errors fail at once |

### How to apply a change

Where a value lives decides how you change it and what restarts it.

| What you change | Where | Apply with |
|---|---|---|
| `DOWNSTREAM_URL`, `DOWNSTREAM_CLIENT_CERT`, `DOWNSTREAM_CLIENT_KEY`, `DOWNSTREAM_CA`, `TOOL_ROUTES_PATH`, `HLF_CACHE_TTL` | root `.env` (compose reads it and substitutes these six) | `docker compose up -d gateway` |
| Any other variable | the gateway `environment:` block in `docker-compose.yml`, or a Compose override file | `docker compose up -d gateway` |
| Policy, routes file content, certificates and keys | the mounted files | `docker compose restart gateway` |
| Compiled-in values | the Go source | `docker compose up -d --build gateway` |

> [!IMPORTANT]
> Do not put settings in `gateway/.env`. `scripts/gen-gateway-secret.sh` overwrites it with the single line `KEYCLOAK_GATEWAY_SECRET=...` on every `make app-up`, which also runs inside `make up` and `aif up`.

In a root `.env`, the `${VAR-default}` form keeps an explicitly empty value, so `DOWNSTREAM_CLIENT_CERT=` really blanks it. `DOWNSTREAM_URL` uses `${VAR:-default}`, so an empty value falls back to `https://mcp-demo:8181`.

## Tests

```bash
cd gateway && go test ./...
```

The unit tests need no live stack and no build tags. There are 68 top-level tests (`go test -list . | grep -c '^Test'`) in six files:

| File | Tests | Covers |
|---|---|---|
| `audit_failclosed_test.go` | 2 | An unsignable allow record gives 503 and the tool server is not reached |
| `decision_test.go` | 5 | Sign and verify, tamper detection, wrong key, bad key, nil signer |
| `dpop_ath_test.go` | 6 | The real DPoP check: `ath`, no token, two headers, private JWK, `DPoP` scheme, `jti` retention |
| `fabric_test.go` | 6 | Fabric check with stub chaincode: revocation wins, errors, depth and role flow, endorsement pin |
| `pipeline_test.go` | 39 | Pipeline with mocks, header handling, body and query rules, OPA with the production and fixture policies, action and `htu` derivation |
| `polledanchor_test.go` | 10 | Polled anchor happy path and every refusal |

`testdata/policy/gateway.rego` is a symlink to [`../policy/gateway.rego`](../policy/gateway.rego), so the tests run the production policy. `testdata/policy_params/gateway.rego` is a separate fixture with test-only `_param_limits` and `_delegate_allowlist` entries. Not covered by unit tests: `jwt.go`, `mtls.go`, `config.go`, routing, downstream TLS, `metrics.go` and `main.go`.

Live checks against a running stack: `make e2e` (200, 403 and 401 against mcp-demo's `/example_tool`) and `./tests/verify-mtls.sh`. See [`tests/README.md`](../tests/README.md).

## Change it for your deployment

Every item lists where the value lives, how to change it, what must change with it, and what breaks if you forget.

### Delegation depth ceiling (for example, depth 5)

Where: `MaxDelegationDepth: 3` in [`config.go`](config.go). The gateway passes it to `GetChainInfo`, uses it in its own depth guard, and sends it to OPA as `max_delegation_depth`.

How:

1. Edit `gateway/config.go` to `MaxDelegationDepth: 5,` and rebuild:

   ```bash
   docker compose up -d --build gateway
   ```

2. Mint the root delegation of each chain with a ceiling of at least 5. The root edge is the one whose `from_identity` is the human owner; it takes its ceiling from the manifest field `max_delegation_depth: 5`, from `aif agent add <name> --tools <a,b> --owner <email> --max-depth 5`, or from `max_depth: 5` in an identity-service `POST /delegations`. Sub-delegations inherit the root ceiling and ignore their own value. A chain already minted under a smaller ceiling cannot grow: revoke it and provision it again (`make provision-reprovision` or `aif agent <file> --reprovision`).
3. The chaincode needs no change. It has no compiled hop limit; it enforces the ceiling stored on the root edge and the `maxAllowedDepth` the gateway passes.
4. The policy needs no change, because `depth_ok` compares against `input.max_delegation_depth`. Optionally set `_default_max_depth := 5` in [`policy/gateway.rego`](../policy/gateway.rego) (and in `testdata/policy_params/gateway.rego`) so the fallback matches.

Also change: [`docs/AUTHORING_RULES.md`](../docs/AUTHORING_RULES.md) and [`docs/THREAT_MODEL.md`](../docs/THREAT_MODEL.md) state the ceiling as 3. The unit tests build their own config with 3 and keep passing.

If you forget: a chain deeper than the gateway constant is refused at check 4 (401, "no valid active delegation chain") even when its manifest allowed it. Lowering the constant below existing chains turns those agents into 401s as soon as the rebuilt gateway starts. Do not set the constant to 0: the fabric backend would pass `0` to `GetChainInfo`, which rejects it, and every request would fail check 4. In polled mode OPA is the only depth check.

### Ledger cache TTL

Where: `HLF_CACHE_TTL` (default `25s`), passed through from the root `.env`.

How: add `HLF_CACHE_TTL=10s` to the root `.env`, then `docker compose up -d gateway`.

Also change: `scripts/measure-revocation.sh` adds a fixed cache figure, `GATEWAY_CACHE_TTL_S` (default 25); set it to the same number of seconds. The 25 s figure also appears in [`docs/THREAT_MODEL.md`](../docs/THREAT_MODEL.md) and [`docs/QUICKSTART.md`](../docs/QUICKSTART.md).

If you forget: revocation takes up to ledger commit time plus the TTL to reach the gateway. A value without a unit (`10`) keeps 25 s with only a startup warning. `0s` means three ledger queries on every request. There is no upper bound. The setting has no effect in polled mode.

### DPoP proof max age

Where: `DPOP_MAX_AGE` (default `60s`). Compose does not pass it.

How: add `DPOP_MAX_AGE: "120s"` to the gateway `environment:` block in `docker-compose.yml`, then `docker compose up -d gateway`.

Also change: the Python SDK error hint (`sdk/python/aif_client/errors.py`) and [`docs/PROVIDER_SETUP.md`](../docs/PROVIDER_SETUP.md), [`docs/AUTHORING_RULES.md`](../docs/AUTHORING_RULES.md), [`docs/THREAT_MODEL.md`](../docs/THREAT_MODEL.md) mention 60 s. The SDKs set `iat` to the current time on every request, so they need no change.

If you forget: a larger value widens the window for replaying a proof against another replica and makes the replay cache hold entries longer. `0s` or a negative value refuses every proof.

### Body cap

Where: `MaxBodyBytes: 1 << 20` in [`config.go`](config.go).

How: edit the value and run `docker compose up -d --build gateway`.

Also change: [`docs/TOOL_SERVER_SPEC.md`](../docs/TOOL_SERVER_SPEC.md) (body limit) and [`docs/AUTHORING_RULES.md`](../docs/AUTHORING_RULES.md). The 30 s read timeout in [`main.go`](main.go) also limits large uploads.

If you forget: larger bodies are refused with 400 `params` after checks 1 to 4.

### Allowed DPoP algorithms

Where: `allowedDPoPAlgs` in [`dpop.go`](dpop.go). The refusal message is built from the list.

How: edit the list and run `docker compose up -d --build gateway`.

Also change: [`docs/PROVIDER_SETUP.md`](../docs/PROVIDER_SETUP.md). Both SDKs sign proofs with ES256 only.

If you forget: removing ES256 breaks every shipped client with 401 `dpop`. This list does not govern the proofs Keycloak checks at its token endpoint.

### Listen and metrics addresses

Where: `LISTEN_ADDR` and `METRICS_ADDR` in the gateway `environment:` block, plus the `ports:` mappings `"9090:9090"` and `"127.0.0.1:9091:9091"`.

How: to move only the host port, change the left side of the `ports:` mapping; to move the container port, change the variable and the right side together. Then `docker compose up -d gateway`.

Also change: `monitoring/prometheus.yml` (target `gateway:9091`); `cmd/aif/doctor.go` (probes `http://localhost:9091/metrics`); `cmd/provision-agents/main.go` (writes `GATEWAY_URL=https://localhost:9090` into every `agent.env`); the SDK defaults in `sdk/python/aif_client/config.py` and `sdk/typescript/src/config.ts`; the `GATEWAY_URL` default in `scripts/e2e_gateway_test.go`; the ports tables in [`docs/QUICKSTART.md`](../docs/QUICKSTART.md).

If you forget: clients reach the wrong port. The DPoP `htu` includes the `Host` header with its port, so clients must sign the exact `host:port` they connect to. Keep `9091` on loopback: it has no authentication and no timeouts. Port 9090 is published on all interfaces in the dev stack; restrict it with a host firewall, or with a host IP in `ports:` such as `"127.0.0.1:9090:9090"` to keep it local.

### Downstream URL and TLS material

Where: `DOWNSTREAM_URL`, `DOWNSTREAM_CLIENT_CERT`, `DOWNSTREAM_CLIENT_KEY`, `DOWNSTREAM_CA` in the root `.env`. Shipped defaults: `https://mcp-demo:8181`, the provisioner certificate and key, and `/app/mcp-ca/server.crt`.

How:

1. Give the tool server a certificate whose SAN matches the host in `DOWNSTREAM_URL`. `scripts/gen-server-cert.sh <CN> <output-dir> [extra-IP-or-host ...]` creates a self-signed one and prints a `DOWNSTREAM_CA=` line with the host path; use the matching path under the gateway's mount (step 2) instead.
2. Put the CA file inside a mounted directory (for example `./mcp-demo/tls`, seen as `/app/mcp-ca`), or add a mount.
3. Configure the tool server to require client certificates from the Fabric CA and to accept only the CN of `DOWNSTREAM_CLIENT_CERT`, which is `system-provisioner` for the shipped provisioner certificate. mcp-demo does this with `MCP_ALLOWED_CLIENT_CN`; see [`docs/MTLS_SETUP.md`](../docs/MTLS_SETUP.md).
4. Set the variables in the root `.env`, for example `DOWNSTREAM_URL=https://tools.internal:8443` and `DOWNSTREAM_CA=/app/mcp-ca/tools-ca.crt`, then `docker compose up -d gateway`.

To drop downstream mTLS (not recommended), set `DOWNSTREAM_CLIENT_CERT=` empty in the root `.env`; the key and CA are then ignored. For a tool server on the Docker host, use `http://host.docker.internal:<port>`; compose maps that name for the gateway.

Also change: if you use a client certificate with a different CN, update the tool server's CN pin (for mcp-demo also `MCP_HEALTH_CERT`, see [`mcp-demo/README.md`](../mcp-demo/README.md)). `make e2e` and `tests/verify-mtls.sh` assume mcp-demo.

If you forget: a SAN mismatch or unreachable server makes every allowed call a 502 with an empty body. Unloadable client material stops the gateway at startup. `DOWNSTREAM_CA` without `DOWNSTREAM_CLIENT_CERT` does nothing. A schemeless URL such as `localhost:1` passes startup and fails every request with 502.

### Tool routes

Where: `TOOL_ROUTES_PATH` in the root `.env`; route entries in `cmd/provision-agents/tool-endpoints.yaml`.

How: add entries (by hand or with `aif tool add`), set `TOOL_ROUTES_PATH=/app/tool-routes.yaml` in the root `.env`, then `docker compose up -d gateway`. Later edits to the file need only `docker compose restart gateway`.

Also change: every action any agent is granted needs a route once routing is active. Keys are derived action names (`read_x` for `GET /x`). `aif validate` checks manifest `tools` against route keys but does not apply the method prefixes.

If you forget: `aif tool` writes the file but does not set the variable, so routing stays off. With routing on, a missing route is a 502 `routing`.

### Keycloak client id, secret, realm and URL

Where: `KEYCLOAK_CLIENT_ID` (default `gateway-introspect`) and `KEYCLOAK_REALM` (default `agent-identity`) are not in compose. `KEYCLOAK_GATEWAY_SECRET` comes from `gateway/.env`. `KEYCLOAK_URL` is `http://keycloak:8080` in compose.

How to rotate the secret: regenerate the client secret in Keycloak (Admin Console, client credentials), then from the repository root:

```bash
set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh
docker compose up -d gateway
```

The script reads the current secret from Keycloak (it generates a new one only when the secret is missing or still the import placeholder) and rewrites `gateway/.env`.

How to change the client id: add `KEYCLOAK_CLIENT_ID` to the gateway `environment:` block and run `docker compose up -d gateway`. Also change, in step: the client and its placeholder secret in `oauth/realm-export.json`; `oauth/scripts/bootstrap-keycloak.sh` (existence check, audience mapper for fixtures, realm-management role grants to the service account); the `gateway-introspect` audience mapper that `cmd/provision-agents/main.go` adds to each agent client; and `KEYCLOAK_CLIENT_ID` in the environment of `scripts/gen-gateway-secret.sh`, which otherwise fetches the secret of `gateway-introspect`; the placeholder secret in the export must read `__REPLACE_ME_<new id>__`. The export is imported only into a new `keycloak_data` volume, so start from a new volume (or create the client on the live realm), then run `make provision-reprovision` so every agent client gets the new audience.

How to change the realm: `KEYCLOAK_REALM` in the gateway `environment:` block, plus `oauth/realm-export.json`, `REALM` for `scripts/gen-gateway-secret.sh` and `oauth/scripts/bootstrap-keycloak.sh` (whose realm check also hard-codes `agent-identity`), `Realm` and the token URL in `cmd/provision-agents/main.go`, and the `realm` constant in `scripts/test_oauth_dpop_test.go`. Then start from a new `keycloak_data` volume and run `make provision`.

If you forget: a wrong secret, client id or realm makes every request 401 at check 3. Copying `gateway/.env.example` verbatim gives the literal secret `<replace-with-client-secret>`, which passes startup and fails every introspection. `KEYCLOAK_URL` must use `https://` unless the host is internal; `http://keycloak.internal` (a dotted name) is refused at startup. Do not add a trailing `/`.

The `gateway-introspect` service account is granted realm-management roles, including `manage-clients`, by `oauth/scripts/bootstrap-keycloak.sh`, so treat this secret as more than an introspection credential.

### Trust anchor selection

Where: `TRUST_ANCHOR`, `REVOCATION_SERVICE_URL`, `REVOCATION_POLL_INTERVAL`, `REVOCATION_MAX_STALENESS`. None are in compose.

How: to try the polled baseline, run [`cmd/revocation-service`](../cmd/revocation-service/README.md) where the gateway can reach it, register every agent with `POST /agents` (`did`, `status`, `depth`, `chain_expires_at`, `scope`, `role` = manifest name), add `TRUST_ANCHOR: "polled"` and `REVOCATION_SERVICE_URL` to the gateway `environment:` block, and run `docker compose up -d gateway`.

Also change: nothing for the fabric settings; they are unused in polled mode, but `PROVISIONER_KEY_PATH` is still required for decision records.

If you forget: with the default URL and no service, every request is refused (`never populated`). The revocation service has no authentication, so do not use polled mode in production. `REVOCATION_POLL_INTERVAL=0s` crashes the gateway.

### Production notes

The shipped stack is a development setup.

- [ ] Replace the self-signed `gateway/tls` certificate (CN `gateway-dev`, 365 days, never regenerated while the files exist) with one from your CA, and plan its renewal.
- [ ] Decide which networks may reach port 9090; the dev stack publishes it on all interfaces.
- [ ] Keep port 9091 on loopback or behind authentication.
- [ ] Run more than one replica only if you accept that the replay cache and ledger cache are per process.
- [ ] Ship decision record log lines to storage the gateway host cannot rewrite.
- [ ] Note that the gateway mounts the whole Fabric CA home directory and mcp-demo's TLS directory (including its private key); narrow these mounts to the files it needs.

## Troubleshooting

<details><summary>Every request returns 401 and the log shows <code>check1_mtls_fail</code> with <code>no TLS connection</code></summary>

The gateway started without `GATEWAY_TLS_CERT` and `GATEWAY_TLS_KEY` and is serving plain HTTP (startup warning `no server TLS cert configured`). Set both variables to readable files (compose: `/app/tls/server.crt` and `/app/tls/server.key`, generated by `scripts/gen-secrets.sh`) and run `docker compose up -d gateway`.

</details>

<details><summary>The gateway exits at startup with <code>KEYCLOAK_GATEWAY_SECRET env var is required</code></summary>

`gateway/.env` is missing or empty. Run `make app-up`, which writes it, or run `set -a; . ./oauth/.env; set +a; bash scripts/gen-gateway-secret.sh` and then `docker compose up -d gateway`.

</details>

<details><summary>Every request returns 401 and the log shows <code>check3_jwt_fail</code> with <code>introspection returned HTTP 401</code></summary>

The gateway's secret does not match the `gateway-introspect` client in Keycloak, for example after Keycloak data was reset. Run `scripts/gen-gateway-secret.sh` as above, then `docker compose up -d gateway` (a restart does not reload `env_file`).

</details>

<details><summary>401 with <code>check2_dpop_fail</code> and <code>DPoP htu ... does not match request URL</code></summary>

The client signed a different URL than the one the gateway rebuilds: scheme `https`, the `Host` header exactly as sent (with port), and the path without query. Sign the URL you actually call, with the same host spelling and port.

</details>

<details><summary>The gateway exits at startup with <code>read provisioner key: open ...: permission denied</code></summary>

The gateway runs as uid/gid 65532 and cannot read `identity-service/keystore/provisioner-key.pem`. The file must be mode 0640 with group 65532, which `scripts/bootstrap-provisioner.sh` sets. Do not make it world-readable.

</details>

<details><summary>Every request returns 403 <code>opa</code> after a policy edit</summary>

The policy compiled but every evaluation fails: typically a second `.rego` file that gives `_param_limits` a different value, or a change of `package gateway` in `gateway.rego` itself (an extra file in another package is ignored). Read the `check5_opa_deny` error in the log and see [`policy/README.md`](../policy/README.md).

</details>

<details><summary>403 for a request that carries <code>X-Delegated-By</code></summary>

The shipped `_delegate_allowlist` is empty, so any request with that header is refused by OPA. Remove the header or add the delegator to the allowlist in [`policy/gateway.rego`](../policy/gateway.rego).

</details>

<details><summary>400 for a GET request</summary>

The request has a query string. The gateway refuses every query string; send parameters in a JSON body.

</details>

<details><summary>502 with an empty body although the decision record says <code>allow</code></summary>

The proxy could not reach the tool server or the TLS handshake failed; the log shows `http: proxy error`. Check that the tool server is up, that its certificate SAN matches the `DOWNSTREAM_URL` host, that `DOWNSTREAM_CA` verifies it, and that it accepts the gateway's client certificate CN. A 502 with body `Bad Gateway` and `check6_routing_deny` is instead a missing route.

</details>

<details><summary>503 <code>Service Unavailable</code> with <code>allow_denied_unsigned_record</code></summary>

The allow record could not be signed, so the request was refused. The key was valid at startup, so this is a runtime fault; restart the gateway with `docker compose restart gateway` and check the log.

</details>

## Related

- [Root README](../README.md) and [docs index](../docs/README.md)
- [`policy/README.md`](../policy/README.md): the rules check 5 evaluates
- [`mcp-demo/README.md`](../mcp-demo/README.md): the bundled tool server
- [`docs/TOOL_SERVER_SPEC.md`](../docs/TOOL_SERVER_SPEC.md): what a tool server receives
- [`docs/MTLS_SETUP.md`](../docs/MTLS_SETUP.md): gateway to tool server mutual TLS
- [`docs/THREAT_MODEL.md`](../docs/THREAT_MODEL.md): security model and trust boundaries
- [`cmd/revocation-service/README.md`](../cmd/revocation-service/README.md): the polled trust anchor baseline
- [`chaincode/README.md`](../chaincode/README.md): the contracts check 4 queries
- [`oauth/README.md`](../oauth/README.md): Keycloak realm and the introspection client
- [`monitoring/README.md`](../monitoring/README.md): Prometheus and Grafana

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Threat Model

> [!NOTE]
> The central deployment assumption in §3, "the tool server accepts connections only
> from the gateway", is enforced by the bundled tool server. `mcp-demo` requires
> mutual TLS with a client certificate issued by the SecurityOrg Fabric CA and pins
> the certificate's Common Name to `system-provisioner`, the identity the gateway
> presents. `tests/verify-mtls.sh` checks this against a running stack (its third
> case, a valid agent certificate, is skipped unless `test-agent-allow` has been
> provisioned). Configuration: [`MTLS_SETUP.md`](MTLS_SETUP.md). A third-party tool
> server must implement the same check; the network-policy examples in §3 remain
> useful as defense in depth.

This document answers the question a security reviewer asks first about a
fail-closed system: closed against what, and where is the boundary? It does
not re-derive the pipeline; see [`README.md`](../README.md) for the 5-check
overview and the git history (`git log`) for how the controls below were built.
This document's job is narrower: state what the system trusts, what it does not,
what the deployment must guarantee for the fail-closed claim to mean anything,
and where that claim currently ends.

The structure follows the split used by SEB (arXiv:2606.20520v2) §3 and §9.2:
trusted components, untrusted components, and explicit deployment assumptions,
stated as requirements rather than guarantees the code provides on its own.

No formal threat model, red-team exercise or penetration test has been done on
this system: the architecture has been reasoned about and unit and integration
tested, not attacked. This document is that first pass. The
[Verification status](#verification-status) section names the tests that back
each claim and the claims no test covers.

Code is cited by file and function, type or setting name.

## Table of contents

- [1. Trusted components](#1-trusted-components)
- [2. Untrusted components](#2-untrusted-components)
- [3. Deployment assumptions](#3-deployment-assumptions)
- [4. Threats addressed](#4-threats-addressed)
- [5. Threats NOT addressed](#5-threats-not-addressed)
- [6. What an attacker gains](#6-what-an-attacker-gains)
- [Verification status](#verification-status)

---

## 1. Trusted components

Everything below is taken on faith by the pipeline. None of it is verified
at request time; it is the foundation the 5 checks are built on. If any one
of these is compromised, the corresponding check stops meaning anything, no
matter how correctly the gateway code itself runs.

**Fabric CA and its root key.** Loaded as the mTLS trust anchor by
`newMTLSChecker` in `gateway/mtls.go` from `FABRIC_CA_ROOT_CERT` (default
`../network/organizations/fabric-ca/securityorg/ca-cert.pem` in
`gateway/config.go`; `/app/ca/ca-cert.pem` in `docker-compose.yml`). Check 1
(`mTLSCheck.Check`) verifies every client certificate against this one root, for
client authentication, with no CRL or OCSP check. If the CA's signing key is
compromised, an attacker mints a certificate with any Common Name they like, and
Check 1 accepts it: mTLS becomes decorative and every downstream check inherits a
forged agent DID. The same CA certificate is `mcp-demo`'s `MCP_CLIENT_CA`, so the
same key can also mint a certificate that passes the tool server's CN pin.

**The Keycloak realm and its introspection answers.** Check 3 asks Keycloak
whether a token is active, what scope it carries, and what key it is bound to
(`jwtCheck.Check` in `gateway/jwt.go`, which calls the realm's
`/protocol/openid-connect/token/introspect` endpoint). If Keycloak itself (or
its backing data or admin credentials) is compromised, an attacker can mint
tokens with arbitrary `scope`, `human_sub`, `client_id` and `cnf.jkt` claims, and
Check 3 passes with claims of the attacker's choosing.

**The system-provisioner identity.** The only identity every write-gated
chaincode function accepts: a client of the `SecurityOrgMSP` MSP whose certificate
carries the attribute `role=system-provisioner`. Each of these checks both the MSP
ID and the attribute (`AssertAttributeValue("role", "system-provisioner")`):

- `RegisterAgent` and `UpdateAgentStatus` in `chaincode/agentregistry/agentregistry.go`
- `RevokeAgent` and `RevokeDelegation` in `chaincode/revocationmgr/revocationmgr.go`
- `RecordDelegation` and `RevokeDelegation` in `chaincode/delegationchain/delegationchain.go`

Agents are `SecurityOrgMSP` clients too, but identity-service registers them
with no custom attributes (`fabricCA.Register` in `identity-service/ca.go`), so an
agent's own key cannot write.

Whoever holds this identity can register a bogus agent as `active`, set an
agent's registry status back to `active` after a revocation, mint delegation
edges, and revoke legitimate agents and edges at will. Two limits apply. First,
a RevocationMgr record cannot be removed through the chaincode API (no function
deletes it), and Check 4 denies on it whatever the registry status says. Second,
the chaincode still enforces its invariants on every write: a sub-delegation's
depth is derived from its parent and its scope must be a subset of the parent's.
The holder cannot forge those properties, but a root edge from a human carries
whatever scope and ceiling the holder writes. The ledger's authority rests on
this one identity being held only by trusted operators.

**The provisioner keypair, as deployed.** The gateway does not have a separate,
read-only identity. `ProvisionerCertPath` and `ProvisionerKeyPath` in both
`gateway/config.go` and `identity-service/config.go` default to the same keypair
(`identity-service/keystore/provisioner-{cert,key}.pem`), and `docker-compose.yml`
mounts that host directory read-only (`./identity-service/keystore:/app/keystore:ro`)
into three containers:

| Container | Uses the keypair for |
|---|---|
| `identity-service` | Ledger writes (register, revoke, delegate) |
| `gateway` | Ledger queries in Check 4, signing decision records, and the client certificate for gateway to `mcp-demo` mTLS (`DOWNSTREAM_CLIENT_CERT`, `DOWNSTREAM_CLIENT_KEY`) |
| `mcp-demo` | Its container healthcheck (`MCP_HEALTH_CERT`, `MCP_HEALTH_KEY`, read by `selfCheck` in `mcp-demo/main.go`), which dials `/health` over the same mTLS path |

The gateway code only calls `EvaluateWithContext`, never a submit, for
`GetAgent`, `CheckRevocationStatus` and `GetChainInfo` (`fabricCheck.Check` and
`fabricCheck.queryChainInfo` in `gateway/fabric.go`), and it pins each query to
its own organization's peers with `client.WithEndorsingOrganizations(MSPID)`.
That restraint is a client-side choice, not a permission the peer enforces: the
chaincode checks the MSP and the role attribute, not which service is calling or
whether the call is an evaluate or a submit. **A compromised `gateway` or
`mcp-demo` container has the same ledger-write power as identity-service**
(register, revoke, reactivate registry status), not merely read access. For
`mcp-demo` this matters twice, because §2 treats the tool server's own logic as
untrusted: compromising the tool server yields the ledger-write key. Enrolling
the gateway and the healthcheck under separate identities without the role
attribute would leave them read-only, since the role is what every write checks.

**The OPA policy bundle.** Loaded once at startup from `OPA_BUNDLE_PATH`
(`newOPAChecker` in `gateway/opa.go` reads every `.rego` file in the directory;
`docker-compose.yml` mounts `./policy:/app/policy:ro`) and reused as a prepared
query for every request. Nothing checks the bundle's integrity when it loads. If
the bundle on disk is swapped (for example `default allow := false` in
`policy/gateway.rego` replaced with `true`), Check 5 passes unconditionally
regardless of scope, ledger scope, depth or chain expiry, for every request that
survived checks 1 to 4.

**The ordering service.** `network/configtx.yaml` configures an `etcdraft`
orderer with a single consenter (`orderer.example.com`). A single Raft node
tolerates no crash: if it is down, no ledger write (register, revoke, delegate)
commits. If it is compromised (not just down), it can reorder or refuse to
sequence transactions, which could delay a revocation's effect on the ledger
indefinitely, on top of the cache delay described in §5. Raft is crash fault
tolerant, not Byzantine fault tolerant, even with more consenters.

---

## 2. Untrusted components

Everything else is adversarial input. The pipeline's job is to authenticate
and authorize it, not to trust it.

**The agent itself, and the agent's host.** No assumption of good behavior.
An agent is exactly as trustworthy as the identity, DPoP key, token, and
ledger state it can currently produce, nothing more.

**All inbound request content, including the body.** The pipeline
(`Pipeline.Run` in `gateway/checker.go`) authenticates and authorizes the request.
It decodes the JSON body only to hand it to OPA as `params` (`readParams`, capped
at `MaxBodyBytes`, 1 MiB) and refuses a query string; it does not otherwise inspect
or sanitize the body. That is out of scope for an authorization gateway; see §5 on
semantic safety.

**All inbound headers.** In `Pipeline.Run`, immediately before injecting the
gateway-verified identity headers, the code removes `Authorization`, `DPoP`,
`Connection` and every `X-Forwarded-*` header, then `Del`s six header names from
the forwarded request: the five it is about to set (`X-Human-Sub`,
`X-Agent-DID`, `X-Agent-Scope`, `X-Delegation-Depth`, `X-HLF-Verified`) plus
`X-Delegated-By`, which is consumed by the policy and never forwarded:

```go
// Explicitly delete any incoming spoofed gateway trust headers before setting
// our own. Header.Set replaces, but explicit Del is defensively clearer and
// prevents any multi-value header confusion.
for _, h := range []string{"X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth", "X-HLF-Verified", "X-Delegated-By"} {
    forwardReq.Header.Del(h)
}
```

The `Header.Set` calls that follow would already overwrite the five it sets; the
`Del` is defense in depth against a refactor that reorders them. Nothing that
arrives on the wire under these names is trusted; only values the gateway itself
derived from checks 1 to 5 are forwarded.

**The downstream tool server's own logic.** `mcp-demo` has no scope or grant
logic. At the transport it requires the gateway's client certificate (`mtlsConfig`
in `mcp-demo/main.go`); at the application layer it only checks that the gateway
headers are present and that `X-HLF-Verified` is `true` (`checkGatewayHeaders`).
It does not re-verify the DPoP proof, the token, or ledger state. That trust is
warranted only under the deployment assumption in §3.

---

## 3. Deployment assumptions

Everything in this section is a requirement the *deployment* must enforce. The
gateway is a reverse proxy that agents are expected to route through, not an
inline mandatory enforcement point the way SEB's broker is. The gateway code by
itself does not stop an agent from reaching a tool server directly; the bundled
tool server does, through mutual TLS.

> **The tool server accepts connections only from the gateway.**

This is the load-bearing assumption. Every threat this pipeline claims to
address in §4 is bounded by it. If it does not hold, an agent (or anything else
on the reachable network) skips all 5 checks by construction.

**How the shipped `docker-compose.yml` meets it, and the residual gap.**

- `mcp-demo` publishes no host port (its service block has no `ports:` entry), so
  nothing outside the Docker networks can reach it.
- Anything that does reach it must complete a TLS 1.3 handshake with a client
  certificate issued by the SecurityOrg Fabric CA whose Common Name is
  `MCP_ALLOWED_CLIENT_CN` (`system-provisioner`, checked by `mtlsConfig` in
  `mcp-demo/main.go`). A network path alone is not enough. See
  [`MTLS_SETUP.md`](MTLS_SETUP.md).
- If any of `MCP_TLS_CERT`, `MCP_TLS_KEY` or `MCP_CLIENT_CA` is unset, `mcp-demo`
  serves plain HTTP and logs a warning; then only the network keeps callers out.
- Residual gap: `mcp-demo` is on `app_net` with `keycloak`, `identity-service`,
  `gateway`, and (under the `monitoring` profile) `prometheus`. Any of those
  containers, if compromised, can open a connection to `mcp-demo:8181`. The mTLS
  pin still refuses to turn that reachability into access, unless the attacker
  also holds the provisioner keypair (§1). A deployment that wants defense in
  depth against a misconfigured or disabled mTLS layer should isolate it; see the
  examples below.

**Other requirements a deployment must enforce:**

- **Only the gateway holds the credentials the tool server accepts, and only
  trusted operators hold the provisioner credentials.** Today three containers
  hold the same provisioner keypair (§1). A real deployment should enroll the
  gateway and the tool server's healthcheck as separate identities, so a
  credential compromise is at least attributable, and, because every chaincode
  write requires the provisioner's role attribute, an identity enrolled without it
  would be read-only.
- **Keycloak and the Fabric network are reachable only by the parties that need
  them.** Agents need Keycloak's token endpoint (`provision-agents` writes
  `KEYCLOAK_TOKEN_URL=http://localhost:8080/...` into each `agent.env`). Nothing
  else about Keycloak or Fabric needs to be reachable from agent or tool networks.
  The shipped compose files do not meet this: Keycloak publishes 8080 and 9000 on
  every host interface (`docker-compose.yml`), and the orderer, peer, operations
  and CA ports are published on every host interface
  (`network/docker-compose-net.yml`, `network/docker-compose-ca.yml`). Inside
  Docker, `keycloak` shares `app_net` with `mcp-demo`.
- **identity-service is reachable only from the host and trusted services.**
  Compose publishes it on `127.0.0.1:8082` only, for the host-side provisioning
  tools. The gateway never calls it. Inside Docker it is on both `app_net` and
  `fabric_test`, so every container on those networks can open a connection;
  control-plane mTLS (§5) is what refuses them.
- **The Fabric peers hold the host's Docker socket.** `network/docker-compose-net.yml`
  bind-mounts `/var/run/docker.sock` into all three peer containers
  (`peer0.securityorg`, `peer0.businessorg`, `peer0.auditorg`) and the `cli`
  container. The peer uses it to build and launch each chaincode as its own
  Docker container, but access to that socket is root-equivalent on the host.
  The Fabric network is a §1 trusted component; a deployment that cannot accept
  host-root-equivalent peers should run Fabric with an external chaincode builder
  instead of the Docker one.
- **TLS 1.3 is the floor for inbound mTLS.** Enforced in code:
  `mTLSCheck.tlsConfig` in `gateway/mtls.go` sets `MinVersion: tls.VersionTLS13`,
  because the hybrid ML-KEM key agreement Go 1.24 and later negotiate by default
  is TLS 1.3 only, and a 1.2 floor would let a client negotiate it away.
  `mtlsConfig` in `mcp-demo/main.go` sets the same floor. This one *is* a code
  guarantee; see [Verification status](#verification-status) for what tests
  cover.

### Enforcing it: Docker Compose

Example: give `mcp-demo` its own network that only the `gateway` is on.

```yaml
networks:
  fabric_test:
    external: true
  app_net:
    name: app_net
  mcp_net:            # NEW: the only network mcp-demo is attached to
    name: mcp_net
    internal: true    # no route out to the host or the internet, not just "no published ports"

services:
  gateway:
    networks:
      - app_net        # keycloak
      - fabric_test    # Fabric peer
      - mcp_net        # the ONLY path to mcp-demo
    # unchanged: still publishes 9090 (agent traffic) and 127.0.0.1:9091 (metrics)

  mcp-demo:
    networks:
      - mcp_net        # ONLY this network: no app_net, no fabric_test
    # no `ports:` block: nothing published to the host at all;
    # the gateway container is the only thing that can reach mcp-demo:8181
```

### Enforcing it: Kubernetes NetworkPolicy

Example for a Kubernetes deployment (the repository ships no Kubernetes
manifests). Deny all ingress to the tool server pod except from pods labeled as
the gateway:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: mcp-demo-ingress-gateway-only
  namespace: agent-identity-fabric
spec:
  podSelector:
    matchLabels:
      app: mcp-demo
  policyTypes:
    - Ingress
  ingress:
    - from:
        - podSelector:
            matchLabels:
              app: gateway
      ports:
        - protocol: TCP
          port: 8181
---
# Belt-and-suspenders: default-deny all other ingress in the namespace,
# so a pod that forgets to declare its own NetworkPolicy fails closed
# instead of being reachable by default.
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny-ingress
  namespace: agent-identity-fabric
spec:
  podSelector: {}
  policyTypes:
    - Ingress
```

---

## 4. Threats addressed

Each row names the specific check and code path that closes it, not the
pipeline in general. All functions named in `gateway/` are called from
`Pipeline.Run` in `gateway/checker.go`.

| Threat | Addressed by |
|---|---|
| Stolen bearer token without the DPoP key | Check 2 (`dpopCheck.Check` in `gateway/dpop.go`) verifies the DPoP proof's signature against its embedded JWK; Check 3 (`jwtCheck.Check` in `gateway/jwt.go`) then requires that key's thumbprint to equal the token's `cnf.jkt`. Holding the token alone does not produce a valid proof, and a proof signed with a *different* key fails the `cnf.jkt` match. Check 2 also requires the proof's `ath` claim to equal the SHA-256 of the presented token (RFC 9449 §4.2), so a captured proof cannot be re-presented with a *different* token bound to the same key, the case `cnf.jkt` alone cannot catch. |
| Token issued to one agent, presented over another agent's certificate | After Check 4, `Pipeline.Run` requires the token's `client_id` to equal the `role` the ledger holds for the certificate's agent (`FabricResult.Role`, set from `GetAgent` in `fabricCheck.Check`). The role is the manifest name the provisioner also used as the Keycloak clientId. Both identities are confirmed and disagree, so the answer is 403 with a signed `binding` deny record, before OPA and before anything is proxied. |
| A path that maps to another tool's action name | The action OPA evaluates is the path itself: after trimming leading and trailing `/`, it must be one segment of `[A-Za-z0-9_.]` (`deriveAction` and `isActionName` in `gateway/checker.go`). `GET` and `HEAD` prefix `read_`, `DELETE` prefixes `delete_`, `POST`, `PUT` and `PATCH` use the name as is. A path with any other character, including `/` and `-` and their percent-encoded forms, derives no action and is refused with 403 (`action` deny record) before Check 5, so a grant for one tool cannot authorize a differently spelled path that the backend would route elsewhere. |
| Replayed DPoP proof | Check 2 records each proof's `jti` in the replay cache (`jtiCache.add`, called from `dpopCheck.Check`) and rejects any `jti` already present. Entries are kept for twice `DPoPMaxAge` (`newDPoPChecker`), longer than the window in which a proof's `iat` is accepted. The cache belongs to one gateway process; see §5. |
| Certificate without ledger registration | Check 4 calls `agentregistry` `GetAgent` (`fabricCheck.Check` in `gateway/fabric.go`); an unregistered DID returns `agent %s not found` (`GetAgent` in `chaincode/agentregistry/agentregistry.go`), which becomes a Check 4 error and a 401 deny. |
| Forged delegation depth | `RecordDelegation` in `chaincode/delegationchain/delegationchain.go` takes no depth parameter. It derives the depth when the edge is minted (1 for a human root, the parent's stored depth plus one for an agent parent) and stores it on the edge; `DelegationEdge.Depth` is documented "DERIVED on-chain. Never accepted from the caller." `GetChainInfo` (`resolveChain`) returns that stored depth, walks at most the `maxAllowedDepth` hops the caller passes (the gateway passes `MaxDelegationDepth`, 3), and returns an error instead of looping on a cycle. The gateway forwards only what `GetChainInfo` returns and denies a depth above `MaxDelegationDepth` (`fabricCheck.Check`); it never uses a client-supplied number. |
| Scope escalation via sub-delegation | Enforced twice. At mint, `RecordDelegation` rejects a child scope that is not a subset of the parent's (`isSubset`). At verification, `resolveChain` intersects scope along the whole chain on every `GetChainInfo` call (`intersect`), so a parent's narrower grant is inherited immediately. The gateway denies an empty effective scope (`fabricCheck.queryChainInfo`), and OPA's `ledger_scope_match` rule in `policy/gateway.rego` requires the action in the ledger-derived scope independently of the token's own `scope` claim, with no absent-field bypass. |
| Revoked agent still holding a valid (unexpired, active) token | Check 4 queries `revocationmgr` `CheckRevocationStatus` independently of the registry status field (`fabricCheck.Check`), after Check 3's introspection already said the token is active. A still-active token cannot get past a RevocationMgr revocation once the gateway's cache entry for that agent has expired (§5). |
| The partial-write race between RevocationMgr and agentregistry | `Service.RevokeAgent` in `identity-service/service.go` commits `RevokeAgent` to RevocationMgr first and then `UpdateAgentStatus` to set the registry status to `revoked`; if that second write fails, the registry still reads `active`. Check 4 queries RevocationMgr regardless of the registry status, so the authoritative record wins even mid-race. |
| Inbound `X-Agent-DID` (and sibling header) spoofing | `Pipeline.Run` explicitly `Del`s all six trust headers from the forwarded request before it sets the five it forwards from verified pipeline state only. See §2. |

---

## 5. Threats NOT addressed

This section is more useful than §4. Be skeptical of any fail-closed claim
that does not have one of these.

**Unauthenticated identity-service control plane (mitigated, not eliminated).**
identity-service is the most privileged component in the system: its
`POST /agents`, `POST /agents/{id}/revoke`, `POST /delegations` and
`POST /agents/{id}/delegations` endpoints mint agent identities, record delegation
edges, and revoke any agent (`newRouter` in `identity-service/handler.go`). The
application handlers validate request *shape*; the caller's *identity* is
established at the transport by the CN pin and checked per endpoint by the role
allowlists (controls 2 and 3 below). Neither is on unless configured (the shipped
compose configures both), and without them anything that can open a connection to
the listener can provision or revoke at will; unauthenticated write access here is
a fleet-wide compromise and denial-of-service primitive.

Three controls bound this, and a deployment must keep all three:

1. **Loopback-only host exposure.** `docker-compose.yml` publishes identity-service
   as `127.0.0.1:8082:8082`, for the host-side provisioning tools (`aif`,
   `provision-agents`, `make provision`). The gateway never calls it. Any host
   binding must stay on loopback, never `0.0.0.0`. Inside Docker it remains
   reachable from containers on `app_net` and `fabric_test` (§3), which is why
   controls 2 and 3 matter.
2. **Control-plane mTLS with a CN allowlist.** When `IDENTITY_TLS_CERT`,
   `IDENTITY_TLS_KEY` and `IDENTITY_CLIENT_CA` are set (they are, in the shipped
   compose), the listener requires a client certificate from the configured CA
   whose Subject CN is in `IDENTITY_ALLOWED_CLIENT_CNS` (`serverTLSConfig` in
   `identity-service/mtls.go`). In the shipped setup that CA is a self-signed
   control-plane development CA created by `scripts/gen-secrets.sh`
   (`identity-service/tls/client-ca.crt`), not the Fabric CA, so an **agent**
   certificate is not accepted at all. The configuration is fail-closed: partial
   TLS material (`loadConfig` in `identity-service/config.go`) or mTLS with an empty
   allowlist (`serverTLSConfig`) is a fatal startup error, and the service logs a
   warning if it starts over plain HTTP (`identity-service/main.go`).
3. **Per-endpoint authorization over the client certificate CN.**
   `IDENTITY_WRITE_CNS` gates `POST /agents`, `POST /delegations` and
   `POST /agents/{id}/delegations`; `IDENTITY_REVOKE_CNS` gates
   `POST /agents/{id}/revoke` (`requireCN` in `identity-service/handler.go`).
   `GET /agents/{id}` has no role gate, only control 2. Control 2 answers *is this
   the control plane?*; this one answers *may this control-plane identity do
   THIS?*. Revocation is separated from the additive operations because it is the
   fleet-wide kill switch: registering an agent leaves it bounded by the ledger
   and the policy, revoking one withdraws authority outright. Fail-closed in the
   same shape as control 2: setting either variable without control-plane mTLS,
   or to a value that names no CN, is a fatal startup error (`loadConfig`),
   because over plain HTTP there is no client identity to authorize against. An
   *unset* variable leaves that role ungated, which is why the shipped compose
   sets both.

**Residual gap:** the shipped compose grants both roles to the same identity
(`system-provisioner`), so in the deployment as shipped one certificate still
reaches every write endpoint. That is a *configuration* choice rather than a
property of the code (separating register from revoke is a one-line compose change
plus a second client certificate with a different CN, with no code change), but it
is not separated here: in this deployment no caller may register without also being
able to revoke. On a compromise of the control-plane client key, or if mTLS is left
disabled on a shared network, the primitive above is fully available. Separately
enrolled tooling identities remain future work.

**Direct-to-tool-server bypass if the network assumption in §3 is violated.**
With gateway to `mcp-demo` mutual TLS and the shipped `docker-compose.yml` (which
publishes no port for `mcp-demo`), this is not the repository's default posture;
see §3. It remains a real threat in two cases: (1) a deployment that re-publishes
`mcp-demo`'s port, runs it on a shared or public network, or unsets
`MCP_TLS_CERT`, `MCP_TLS_KEY` or `MCP_CLIENT_CA`
([`MTLS_SETUP.md`](MTLS_SETUP.md), "Turning it off"), and (2) a third-party tool
server that does not implement the same mTLS and CN-pin check `mcp-demo` does;
nothing in this codebase enforces that on a tool server it does not ship. In
either case, anything that can reach the port skips every one of the 5 checks.
The CN pin also accepts anyone holding the provisioner keypair (§1).

**DPoP replay across gateway processes.** The `jti` replay cache is an in-memory
`sync.Map` inside one gateway process:

```go
// jtiCache in gateway/dpop.go
type jtiCache struct {
    m   sync.Map
    ttl time.Duration
}
```

It is populated and read only by the gateway process that handled the original
request. A captured `(token, DPoP proof)` pair that is rejected as a replay by the
process that first saw it will succeed against a *different* gateway replica, or
against the same gateway after a restart, while the proof's `iat` is still inside
the `DPoPMaxAge` window. **Replay resistance holds within one gateway process and
does not extend across a horizontally scaled deployment or a restart.** The shipped
compose runs one gateway container (see below), so the replica case is latent
today, but adding replicas makes it worse, not better.

**Revocation is not instantaneous.** `aif agent revoke` (and
`POST /agents/{id}/revoke`, which it calls) takes effect after the ledger commit
plus up to the gateway's cache lifetime. `fabricCheck.Check` in `gateway/fabric.go`
returns a cached `FabricResult` on a cache hit, skipping all three ledger queries,
including the RevocationMgr check:

```go
// fabricCheck.Check in gateway/fabric.go (comment trimmed)
func (f *fabricCheck) Check(ctx context.Context, agentDID string) (*FabricResult, error) {
    if res, ok := f.cache.get(agentDID); ok {
        observeAnchorQuery("hit")
        return res, nil
    }
```

The cache lifetime is `HLFCacheTTL` in `gateway/config.go`: 25 seconds by
default, set per deployment with `HLF_CACHE_TTL` (`docker-compose.yml` passes
`HLF_CACHE_TTL: "${HLF_CACHE_TTL-25s}"`). `0s` disables the cache and queries the
ledger on every request. Only successful results are cached, so a denied agent is
not held in the cache. The worst case for a revocation is therefore
**ledger-commit time plus up to `HLF_CACHE_TTL`**, and each gateway process runs
its own cache. This describes the default trust anchor (`TRUST_ANCHOR=fabric`);
the `polled` anchor has its own staleness bound (see
[`gateway/README.md`](../gateway/README.md)).

The AIMS reference model (draft-ietf-wimse-aims-00, §11) says cached
authorization must not be used once a revocation is signalled. AIF meets that only
up to this cache window, because nothing pushes a revocation to the gateway; the
[root README](../README.md#standards-alignment) lists revocation push as open
alignment work.

**Long-lived agent credentials.** A credential bundle is issued once and has no
automatic rotation. The agent certificate is valid for one year (the Fabric CA
default), and `AGENT_CLIENT_SECRET` in `agent.env` is a static Keycloak client
secret. Access tokens last 5 minutes and are DPoP-bound, but the bundle can mint
new ones for as long as it stays valid. No posture or attestation evidence about
the agent's runtime is checked when the bundle is issued. AIMS (§7, §8) prefers
short-lived credentials with automatic rotation and posture assessment at
issuance; the [root README](../README.md#standards-alignment) lists both as open
alignment work.

**Semantic safety of what the agent actually asks for.** Out of scope by
design. This is an authorization boundary (is this agent allowed to call this
action, with these parameter bounds), not an alignment or content-safety one. An
agent correctly authorized for a tool can still make a harmful or wrong request
within its granted scope and parameter limits; the pipeline has no opinion on that.
Per §2, the body is given to OPA as structured input and not inspected for
anything else.

**Compromise of any trusted component in §1.** By construction, none of
these are checked at request time; that is what "trusted" means here. A
compromised Fabric CA, Keycloak realm, system-provisioner identity (or any of the
three containers holding its keypair), OPA bundle, or ordering service defeats
the corresponding check(s) outright, and the pipeline has no way to detect that
from inside the request path.

**The gateway is single-instance; HA is not built.** The shipped compose runs one
`gateway` container. This is why the replay-across-replicas item above is latent
rather than observed. It also means the single gateway process is a single point
of failure for availability (fail-closed correctly denies when it is down, but
"denies everything" is still an outage) and a natural denial-of-service target.

---

## 6. What an attacker gains

One line per threat in §5: the realistic consequence, not the worst
theoretical one.

| Threat not addressed | Realistic consequence |
|---|---|
| Unauthenticated or over-privileged identity-service control plane | With the control-plane client key (or with mTLS disabled on a reachable network): register agents, record delegation edges, and revoke any agent. In the shipped configuration one certificate does all three. |
| Direct-to-tool-server bypass | Full access to every tool the server exposes, with **no** identity attribution: no scope limit, and no trustworthy `X-Human-Sub` or `X-Agent-DID` (the tool server trusts whatever headers arrive, per §2). |
| DPoP replay across gateway processes | One extra authenticated call per additional replica (or per gateway restart), per captured `(token, proof)` pair, until the proof's `iat` falls outside `DPoPMaxAge` (60 s default, `DPOP_MAX_AGE`, in `gateway/config.go`). Bounded, but it scales with replica count. |
| Revocation not instantaneous | Continued access for up to ledger-commit time plus `HLF_CACHE_TTL` (25 s default) after an operator revokes an agent. Bounded, not zero, and each gateway process has its own cache window. |
| Long-lived agent credentials | A copied bundle (`agent.key`, `agent.crt` and the client secret in `agent.env`) works from any host that can reach the gateway until an operator revokes the agent, its root delegation edge expires (`delegation_expires_hours`, 720 in the template) or the certificate expires, whichever comes first. |
| Semantic safety out of scope | An in-scope, correctly authorized agent can still request something harmful or wrong within its limits; the gateway allows it, because authorization is not the same guarantee as safety. |
| Compromise of any §1 trusted component | Full, targeted bypass of whatever that component backs. For example: Fabric CA compromise mints any identity; OPA bundle compromise skips Check 5 outright; system-provisioner identity compromise (including of the `gateway` or `mcp-demo` container) registers agents, reactivates registry status, mints and revokes delegation edges, and records revocations directly on the ledger, within the chaincode's invariants. It cannot remove an existing RevocationMgr record through the chaincode API. |
| Single-instance gateway, no HA | No additional authorization bypass, but an availability risk: the one gateway process is both a single point of failure and a single target; its outage (or a targeted denial of service) denies every agent, correctly but completely. |

---

## Verification status

What the repository's tests show today, and what they do not.

**Unit tests (no running stack).**

| Claim | Tests |
|---|---|
| Token bound to the DPoP key and to the proof (`cnf.jkt`, `ath`) | `TestDPoP_AthBindsProofToToken`, `TestDPoP_NoBearerRejected` (`gateway/dpop_ath_test.go`) |
| Replay cache rejects a repeated `jti` and outlives the acceptance window | `TestJTICache_ReplayProtection` (`gateway/pipeline_test.go`), `TestDPoP_ReplayRetentionCoversAcceptanceWindow` (`gateway/dpop_ath_test.go`) |
| Token `client_id` bound to the certificate's ledger role | `TestPipeline_TokenNotBoundToCertificate_403`, `TestPipeline_TokenBoundToCertificate_200` (`gateway/pipeline_test.go`) |
| Paths that are not a single action name are refused | `TestPipeline_MultiSegmentPath_403`, `TestDeriveAction_PathMustBeOneActionName` (`gateway/pipeline_test.go`) |
| Trust headers set only from verified state | `TestPipeline_HeadersForwarded`, `TestPipeline_ConnectionHeaderCannotStripTrustHeaders` (`gateway/pipeline_test.go`) |
| RevocationMgr wins over registry status; ledger errors deny; queries pinned to the gateway's own MSP | `TestFabricCheck_RevocationMgrRevoked_DeniesEvenIfRegistryActive`, `TestFabricCheck_RevocationMgrError_FailsClosed`, `TestFabricCheck_QueriesArePinnedToOwnOrganization` (`gateway/fabric_test.go`) |
| Ledger scope narrows the token and an empty ledger scope denies | `TestOPAPolicy_LedgerScopeNarrowsToken`, `TestOPAPolicy_EmptyLedgerScopeDenies` (`gateway/pipeline_test.go`) |
| An allow whose decision record cannot be signed is refused; records verify and detect tampering | `TestAllowPathDeniesWhenRecordCannotBeSigned` (`gateway/audit_failclosed_test.go`), `TestDecisionRecord_SignVerifyRoundTrip`, `TestDecisionRecord_TamperDetected` (`gateway/decision_test.go`) |
| Every chaincode write requires the provisioner role | `TestRegisterAgent_RequiresProvisionerRole`, `TestUpdateAgentStatus_RequiresProvisionerRole`, `TestRevokeAgent_RequiresProvisionerRole`, `TestRevokeDelegation_RequiresProvisionerRole`, `TestRecordDelegation_RequiresProvisionerRole` (`chaincode/*/*_test.go`) |
| Depth derived at mint, scope attenuation, intersection, transitive revocation | `TestRecordDelegation_DepthIsDerivedNotAsserted`, `TestRecordDelegation_ScopeEscalationRejected`, `TestGetChainInfo_EffectiveScopeIsIntersection`, `TestRevokeDelegation_IsTransitive` (`chaincode/delegationchain/delegationchain_test.go`) |
| Control-plane mTLS and per-endpoint roles | `TestControlPlaneMTLS_AllowlistedCN_Accepted`, `TestControlPlaneMTLS_NoClientCert_Rejected`, `TestControlPlaneMTLS_WrongCN_Rejected`, `TestServerTLSConfig_EmptyAllowlist_FailsClosed`, `TestRolesRequireMTLS`, `TestRoleWithNoCNs_FailsClosed` (`identity-service/mtls_test.go`); `TestRequireCN`, `TestRouter_WriteAndRevokeRolesAreWiredSeparately` (`identity-service/handler_test.go`) |
| `mcp-demo` refuses requests without the gateway headers | `TestExampleTool_MissingHumanSub`, `TestExampleTool_HLFVerifiedNotTrue` (`mcp-demo/mcp_demo_test.go`) |

The chaincode tests run against a mock stub, and the gateway tests use mock
checkers for the stages they do not exercise.

**Tests that need a running stack.**

- `make e2e` runs `TestE2EGatewayMatrix` (`scripts/e2e_gateway_test.go`): an
  in-scope call returns 200, an out-of-scope call returns 403, and a call from an
  agent revoked before its first request returns 401.
- `tests/verify-mtls.sh`: plain HTTP with forged headers is refused, HTTPS without
  a client certificate fails the handshake, a valid agent certificate is refused by
  the CN pin (skipped unless `test-agent-allow` is provisioned), and the gateway's
  identity still reaches `/health`.
- `tests/verify-chaincode.sh`: against the live peers (writes endorsed by the
  SecurityOrg and BusinessOrg peers), depth derivation, orphan-parent and
  scope-escalation rejection, the single active edge, intersection, transitive
  revocation, refusal of a BusinessOrg caller and of a SecurityOrgMSP caller
  without the provisioner role, and identical `GetChainInfo` answers from two
  peers.
- `tests/verify-gateway.py` was written against a tool server that is not part of
  this repository; it does not run against the shipped `mcp-demo`.

**Not covered by any test in the repository.** The TLS 1.3 floor against a live
handshake; `mcp-demo`'s CN pin at unit level (only `tests/verify-mtls.sh` covers
it); replay across gateway replicas or restarts; the revocation cache window
end to end (the e2e revoked agent is revoked before its first call);
reactivation of a revoked registry status; the Docker Compose and Kubernetes
isolation examples in §3; behavior under load or concurrency; and any
adversarial test suite. Treat this document as a reviewed and tested architecture,
not an attacked one.

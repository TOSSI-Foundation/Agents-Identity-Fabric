# Threat Model

> **UPDATE 2026-08-04 — the central deployment assumption in §3 is now ENFORCED.**
> Gateway→MCP mutual TLS means the tool server refuses any connection not presenting
> the gateway's Fabric-issued certificate, with the CN pinned. What §3 describes as a
> requirement the deployment must satisfy is now a property the software provides;
> the network-policy manifests remain valid defence in depth. Verified by
> `tests/verify-mtls.sh` — including that a valid agent certificate is refused
> (that third case is skipped unless `test-agent-allow` has been provisioned;
> see docs/QUICKSTART.md).
> Configuration: [`MTLS_SETUP.md`](MTLS_SETUP.md). The direct-to-MCP bypass listed
> under "threats NOT addressed" is closed for the tool server shipped here; a
> third-party MCP server must implement the same check.

This document answers the question a security reviewer asks first about a
fail-closed system: closed against what, and where is the boundary? It does
not re-derive the pipeline — see [`README.md`](../README.md) for the 5-check
overview and [`CHANGELOG.md`](../CHANGELOG.md) for build history and open
gaps. This document's job is narrower: state what the system
trusts, what it doesn't, what the deployment must guarantee for the
fail-closed claim to mean anything, and where that claim currently ends.

The structure mirrors SEB (arXiv:2606.20520v2) §3 and §9.2: trusted
components, untrusted components, and explicit deployment assumptions, stated
as requirements rather than guarantees the code provides on its own.

No formal threat model, red-team exercise or pentest has been done on this
system: the architecture has been reasoned about, not attacked. This document
is that first pass. It is a paper exercise — nothing in it was
validated against a running stack (see the note at the end of §3 and the
[Verification status](#verification-status) section).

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
at request time — it's the foundation the 5 checks are built on. If any one
of these is compromised, the corresponding check stops meaning anything, no
matter how correctly the gateway code itself runs.

**Fabric CA and its root key.** Loaded as the mTLS trust anchor
(`gateway/mtls.go:25-35`, default path
`network/organizations/fabric-ca/securityorg/ca-cert.pem`). Check 1 verifies
every client certificate against this one root (`gateway/mtls.go:71-77`). If
the CA's signing key is compromised, an attacker mints a certificate with any
CN they like, and Check 1 accepts it — mTLS becomes decorative and every
downstream check inherits a forged `agentDID`.

**The Keycloak realm and its signing/introspection trust.** Check 3 asks
Keycloak whether a token is active, what scope it carries, and what key it's
bound to (`gateway/jwt.go:66-122`, calling the realm's
`/protocol/openid-connect/token/introspect` endpoint). If Keycloak itself (or
its backing database/admin credentials) is compromised, an attacker can mint
tokens with arbitrary `scope`, `human_sub`, and `cnf.jkt` claims — Check 3
passes on request, with claims of the attacker's choosing.

**The system-provisioner identity.** The only identity every write-gated
chaincode function accepts: a `SecurityOrgMSP` certificate that carries the
`role=system-provisioner` attribute. `RegisterAgent` and `UpdateAgentStatus`
(`chaincode/agentregistry/agentregistry.go:50-55,127-132`), `RevokeAgent` and
`RevokeDelegation` on RevocationMgr
(`chaincode/revocationmgr/revocationmgr.go:37-42,87-92`), and both
`RecordDelegation`
(`chaincode/delegationchain/delegationchain.go:205-210`) and
`RevokeDelegation`
(`chaincode/delegationchain/delegationchain.go:313-318`) on DelegationChain
check both. Agents are `SecurityOrgMSP` clients too, but their certificates
carry no custom attributes (`identity-service/ca.go:97-99`), so an agent's own
key cannot write.
`RecordDelegation` was the one ungated entry point until the check was added;
before that, any organization able to write to the channel could mint a root
delegation edge, and the on-chain invariants constrained only what such an edge
could *say*, never who could create one. Whoever holds this identity can
register a bogus agent as `active`, un-revoke a revoked one, mint a delegation
edge, or revoke a legitimate one at will. The entire ledger's authority rests on
this one identity being held only by trusted operators.

**The provisioner identity the gateway uses to query the ledger.** This is
the same SecurityOrgMSP identity above, not a separately-scoped one. As
deployed, `gateway/config.go:97-100` and `identity-service/config.go:63-64`
default to the identical keypair
(`identity-service/keystore/provisioner-{cert,key}.pem`), and
`docker-compose.yml` mounts that same host directory read-only into both the
`identity-service` and `gateway` containers (`./identity-service/keystore:/app/keystore:ro`
in each service's `volumes:`). The gateway code only
ever calls `EvaluateWithContext` — never `Submit` — for `GetAgent`,
`CheckRevocationStatus`, and `GetChainInfo`
(`gateway/fabric.go:237,258,314`). But that restraint is a client-side
choice, not a permission the peer enforces separately from MSP membership:
Fabric's chaincode checks the MSP and the provisioner role attribute, not
which service is calling or whether the call is Evaluate or Submit. **A compromised gateway container has the same
ledger-write power as identity-service** — register, revoke, un-revoke —
not merely read access. Enrolling the gateway as a separate identity without the role attribute
would leave it read-only, since the role is what every write checks.

**The OPA policy bundle.** Loaded once at startup from `OPA_BUNDLE_PATH`
(`gateway/opa.go:28-73`, mounted read-only by the gateway service's
`./policy:/app/policy:ro` volume in `docker-compose.yml`) and
reused as a `PreparedEvalQuery` for every request. If the bundle on disk is
swapped — e.g., `default allow := false` in `policy/gateway.rego:6` replaced
with `true` — Check 5 passes unconditionally regardless of scope, ledger
scope, depth, or chain expiry, for every request that survived checks 1–4.

**The ordering service.** Per `README.md`'s Production Gaps: "Raft
consensus — single-node, crash-fault-tolerant only; not Byzantine fault
tolerant." A single-node orderer is a single point of failure for every
ledger write (register, revoke, delegate) — if it's down, none of those
commit. If it's compromised (not just down), it can reorder or refuse to
sequence transactions, which could delay a revocation's effect on the ledger
indefinitely, on top of the cache-TTL delay described in §5.

---

## 2. Untrusted components

Everything else is adversarial input. The pipeline's job is to authenticate
and authorize it, not to trust it.

**The agent itself, and the agent's host.** No assumption of good behavior.
An agent is exactly as trustworthy as the identity, DPoP key, token, and
ledger state it can currently produce — nothing more.

**All inbound request content, including the body.** The pipeline
(`gateway/checker.go`) authenticates and authorizes the request; it does not
inspect or sanitize the body. That is out of scope for an authorization
gateway — see §5 on semantic safety.

**All inbound headers.** Made explicit by `gateway/checker.go:511-515`:
immediately before injecting the gateway-verified identity headers, the code
`Del`s six header names from the *inbound* request first — the five it is
about to set (`X-Human-Sub`, `X-Agent-DID`, `X-Agent-Scope`,
`X-Delegation-Depth`, `X-HLF-Verified`) plus `X-Delegated-By`, which is
consumed by the policy and never forwarded:

```go
// Explicitly delete any incoming spoofed gateway trust headers before setting
// our own. Header.Set replaces, but explicit Del is defensively clearer and
// prevents any multi-value header confusion.
for _, h := range []string{"X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth", "X-HLF-Verified", "X-Delegated-By"} {
    forwardReq.Header.Del(h)
}
```

`Header.Set` a few lines later would already overwrite the five it sets — the `Del` is
defense in depth against a bug or refactor reordering that overwrite away.
Nothing that arrives on the wire under these names is trusted; only the
values the gateway itself derived from checks 1–5 are forwarded
(`checker.go:521-525`).

**The downstream MCP server's own logic.** `README.md` states mcp-demo
"contains zero auth logic." It reads the forwarded headers and trusts them
completely — it does not re-verify the mTLS cert, the DPoP proof, or Fabric
state itself. That trust is only warranted under the deployment assumption
in §3; if that assumption doesn't hold, mcp-demo has nothing to fall back on.

---

## 3. Deployment assumptions

Everything in this section is a requirement the *deployment* must enforce.
None of it is something the gateway code guarantees by itself — the gateway
is a reverse proxy that agents are expected to route through, not an inline
mandatory enforcement point the way SEB's broker is. **Nothing in this
codebase prevents an agent from reaching the MCP server directly if the
network permits it.**

> **The MCP server accepts connections only from the gateway.**

This is the load-bearing assumption. Every threat this pipeline claims to
address in §4 is bounded by it. If it doesn't hold, an agent (or anything
else on the reachable network) skips all 5 checks by construction — there is
no code path in `mcp-demo` that would notice or object.

**This assumption holds today in the repo's own `docker-compose.yml`, with
one residual gap.** `mcp-demo` publishes no port to the host — there is no
`ports:` entry for it (the `mcp-demo` service block in `docker-compose.yml`), and the comment
directly above the service block states why: publishing 8181 "would let
anything that can reach this machine skip all 5 gateway checks." So on a
default `make up`, nothing outside the Docker network can reach `mcp-demo`
at all, and anything that does reach it must also present a
Fabric-CA-issued client certificate pinned to the `system-provisioner` CN
(§1, and [`MTLS_SETUP.md`](MTLS_SETUP.md)) — a plain network path is not
enough to pass. The residual gap: `mcp-demo` is attached to `app_net`
(its `networks:` list in `docker-compose.yml`), the same network as `keycloak` and
`identity-service`, so either of those containers, if compromised, has
network reachability to `mcp-demo:8181` — reachability the mTLS + CN pin
above still refuses to turn into access, but a deployment that wants
defense in depth against a misconfigured or disabled mTLS layer should
still close it. See the snippets below.

**Other requirements a deployment must enforce:**

- **The gateway is the only holder of the provisioner credentials.** Stated
  as a requirement, but see §1: today `identity-service` holds an *identical*
  copy of the same keypair by necessity (it performs the writes the gateway
  never does). A real deployment should issue the gateway a separately
  enrolled identity so credential compromise is at least attributable —
  and, since every chaincode write requires the provisioner's role attribute, a
  separate identity enrolled without it would be read-only.
- **Keycloak and the Fabric peer are reachable only from trusted-tier
  services (the gateway and identity-service), never from agent-facing or
  downstream-tool networks.** In the current compose file this is only
  partially true: `keycloak` sits on `app_net` alongside `mcp-demo`
  (both services' `networks:` lists in `docker-compose.yml`), so an agent-facing/downstream
  compromise has a network path to Keycloak that this requirement is meant
  to close.
- **The Fabric peers hold the host's Docker socket.** `network/docker-compose-net.yml`
  bind-mounts `/var/run/docker.sock` into all three peer containers and the
  `cli` container (lines 97, 146, 195, 236). This is a Hyperledger Fabric
  requirement — the peer builds and launches each chaincode as its own Docker
  container — but access to that socket is root-equivalent on the host. It sits
  outside AIF's trust boundary: the Fabric network is a §1 trusted component,
  and a deployment that cannot accept host-root-equivalent peers should run
  Fabric with an external chaincode builder instead of the Docker one.
- **TLS 1.3 is the floor for inbound mTLS.** Enforced in code —
  `gateway/mtls.go:45` sets `MinVersion: tls.VersionTLS13` specifically
  because the hybrid ML-KEM key agreement Go 1.24+ negotiates by default is
  TLS 1.3-only; a 1.2 floor would let a client downgrade away from it. This
  one *is* a code guarantee, not just a deployment expectation, and is
  included here because it's the one component of "the boundary" that's
  fully verifiable by reading `gateway/mtls.go` — see
  [Verification status](#verification-status) for what has and hasn't been
  confirmed against a live handshake.

### Enforcing it: Docker Compose

The real fix for the network-isolation gap above — giving `mcp-demo` its own
network that only the `gateway` is on, and dropping its host port publish:

```yaml
networks:
  fabric_test:
    external: true
  app_net:
    name: app_net
  mcp_net:            # NEW — the only network mcp-demo is attached to
    name: mcp_net
    internal: true    # no route out to the host or the internet, not just "no published ports"

services:
  gateway:
    networks:
      - app_net        # keycloak, identity-service
      - fabric_test    # Fabric peer
      - mcp_net        # the ONLY path to mcp-demo
    # unchanged: still publishes 9090/9091 to the host — that's the agent-facing side

  mcp-demo:
    networks:
      - mcp_net        # ONLY this network — no app_net, no fabric_test
    # no `ports:` block — nothing published to the host at all;
    # the gateway container is the only thing that can reach mcp-demo:8181
```

### Enforcing it: Kubernetes NetworkPolicy

Same rule, cluster-native — deny all ingress to the MCP server pod except
from pods labeled as the gateway:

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

Each row names the specific check and code path that closes it — not the
pipeline in general.

| Threat | Addressed by |
|---|---|
| Stolen bearer token without the DPoP key | Check 2 verifies the DPoP proof's signature against its embedded JWK (`gateway/dpop.go:114-123`); Check 3 then requires that key's thumbprint to match the token's `cnf.jkt` (`gateway/jwt.go:108-115`). Holding the token alone doesn't produce a valid proof, and a proof signed with a *different* key fails the `cnf.jkt` match even if forged. Check 2 also requires the proof's `ath` claim to equal the SHA-256 of the presented token (`gateway/dpop.go:185-197`, RFC 9449 §4.2), so a captured proof cannot be re-presented with a *different* token bound to the same key — the case `cnf.jkt` alone cannot catch. |
| Token issued to one agent, presented over another agent's certificate | After Check 4 the token's `client_id` must equal the `role` the ledger holds for the certificate's agent (`gateway/checker.go:385-395`); the role is the manifest name the provisioner also used as the Keycloak clientId. Both identities are confirmed and disagree, so the answer is 403 with a signed `binding` deny record, before OPA and before anything is proxied. |
| A path that maps to another tool's action name | The action OPA evaluates is the path itself, one segment of `[A-Za-z0-9_.]`, with the method class prefixed (`gateway/checker.go:553-585`). A path with any other character, including `/` and `-` and their percent-encoded forms, derives no action and is refused with 403 (`action` deny record) before Check 5, so a grant for one tool cannot authorize a differently spelled path that the backend would route elsewhere. |
| Replayed DPoP proof | Check 2's `jti` uniqueness check: `gateway/dpop.go:167-171` rejects any `jti` already present in the replay cache. Scoped to a single instance — see §5. |
| Certificate without ledger registration | Check 4 calls `agentregistry.GetAgent` (`gateway/fabric.go:233-240`); an unregistered DID returns `"agent %s not found"` (`chaincode/agentregistry/agentregistry.go:98-100`), which propagates as a Check 4 error and denies (`gateway/checker.go:365-374`). |
| Forged delegation depth | `RecordDelegation` takes no `depth` parameter at all — depth is the *return value*, derived from the parent edge or rooted at 1 for a human (`chaincode/delegationchain/delegationchain.go:173,234-261`). `DelegationEdge.Depth` is documented as "DERIVED on-chain. Never accepted from the caller." (`delegationchain.go:35`). The gateway forwards only what `GetChainInfo` recomputes on every call (`gateway/fabric.go:298-308`), never a client-supplied number. |
| Scope escalation via sub-delegation | Enforced twice: at mint, `isSubset(scopeTokens, parent.Scope)` rejects a child requesting more than its parent holds (`delegationchain.go:247-250`); at verify time, `resolveChain` re-intersects scope down the whole chain on every call (`delegationchain.go:404`), so a parent's later narrowing is inherited immediately. OPA's `ledger_scope_match` rule then requires the ledger-derived scope independently of the token's own `scope` claim, with no absent-field bypass (`policy/gateway.rego:47-50`). |
| Revoked agent still holding a valid (unexpired, active) token | Check 4 queries `RevocationMgr.CheckRevocationStatus` independently of `agentregistry`'s status field (`gateway/fabric.go:251-275`) — this runs *after* Check 3's introspection already said the token is active. A still-active token cannot get past a `RevocationMgr` revocation. |
| The partial-write race between RevocationMgr and agentregistry | Documented and handled at `gateway/fabric.go:251-256`: `RevokeAgent` commits to RevocationMgr first, then `UpdateAgentStatus` flips `agentregistry` to `"revoked"` second; if that second write fails, `agentregistry` still reads `"active"`. Check 4 queries RevocationMgr regardless of what `agentregistry` says (`fabric.go:257-275`), so the authoritative source wins even mid-race. |
| Inbound `X-Agent-DID` (and sibling header) spoofing | `gateway/checker.go:511-515` explicitly `Del`s all six trust headers from the inbound request before `checker.go:521-525` sets the five it forwards from verified pipeline state only. See §2 for the full explanation of why the `Del` exists even though `Set` would already overwrite. |

---

## 5. Threats NOT addressed

This section is more useful than §4. Be skeptical of any fail-closed claim
that doesn't have one of these.

**Unauthenticated identity-service control plane (mitigated, not eliminated).**
identity-service is the most privileged component in the system: its
`POST /agents`, `POST /agents/{id}/revoke`, and `POST /delegations` endpoints
mint agent identities, record delegation edges, and revoke any agent
(`identity-service/handler.go`). The application handlers validate request
*shape*; the caller's *identity* is established at the transport by the CN pin
and checked per endpoint by the role allowlists — controls 2 and 3 below.
Neither is on unless configured — the shipped compose configures both — and
without them anything that can open a connection to the listener can provision
or revoke at will; unauthenticated write access here is a fleet-wide
compromise-and-DoS primitive.

Three controls bound this, and a deployment must keep all three:

1. **No host exposure.** `docker-compose.yml` publishes no host port for
   identity-service (`expose: 8082` only); it is reachable solely on `app_net`
   by the gateway and provisioning tools. Any host-side access must be a
   loopback-only binding (`127.0.0.1:8082:8082`), never `0.0.0.0`.
2. **Control-plane mTLS with a CN allowlist.** When `IDENTITY_TLS_CERT`,
   `IDENTITY_TLS_KEY`, and `IDENTITY_CLIENT_CA` are set (they are, in the
   shipped compose), the listener requires a client certificate from the
   configured CA whose Subject CN is in `IDENTITY_ALLOWED_CLIENT_CNS`
   (`identity-service/mtls.go`). A valid **agent** cert from the same CA is
   *not* accepted — only the allowlisted control-plane CN(s). The config is
   fail-closed: partial TLS material, or mTLS enabled with an empty allowlist,
   is a fatal startup error, and the service logs a loud warning if it starts
   over plain HTTP.
3. **Per-endpoint authorization over the client certificate CN.**
   `IDENTITY_WRITE_CNS` gates `POST /agents`, `POST /delegations` and
   `POST /agents/{id}/delegations`; `IDENTITY_REVOKE_CNS` gates
   `POST /agents/{id}/revoke` (`identity-service/handler.go`, `requireCN`).
   Control 2 answers *is this the control plane?*; this one answers *may this
   control-plane identity do THIS?*. Revocation is separated from the additive
   operations because it is the fleet-wide kill switch: registering an agent
   leaves it bounded by the ledger and the policy, revoking one withdraws
   authority outright. Fail-closed in the same shape as control 2 — setting
   either variable without control-plane mTLS is a fatal startup error
   (`identity-service/config.go`), because over plain HTTP there is no client
   identity to authorize against and "roles configured" would otherwise mean
   "every request arrives anonymous". An *unset* variable leaves that role
   ungated, which is the pre-fix behaviour and why the shipped compose sets
   both: an upgrade must not 403 a deployment that has not opted in.

**Residual gap:** the shipped compose grants both roles to the same identity
(`system-provisioner`), so in the deployment as shipped one certificate still
reaches every write endpoint. That is now a *configuration* choice rather than
a property of the code — separating register from revoke is a one-line compose
change plus a second enrolled CN, with no code change — but it is not separated
here, and the sentence "there is no caller that may register without also being
able to revoke" is still true of this deployment. On a compromise of the
provisioner cert, or if mTLS is left disabled on a shared network, the primitive
above is fully available. Separately-enrolled tooling identities remain future
work.

**Direct-to-MCP bypass if the network assumption in §3 is violated.** As of
the 2026-08-04 gateway→MCP mTLS fix and the current `docker-compose.yml`
(which publishes no port for `mcp-demo`), this is no longer the repo's
default posture — see §3. It remains a real threat in two cases this
document should not let a reader forget: (1) a deployment that re-publishes
`mcp-demo`'s port, runs it on a shared/public network, or disables
`MCP_TLS_CERT`/`MCP_TLS_KEY`/`MCP_CLIENT_CA` (`MTLS_SETUP.md` §"Turning it
off"), and (2) a third-party MCP server that doesn't implement the same
mTLS + CN-pin check `mcp-demo` does — nothing in this codebase enforces that
on a tool server it doesn't ship. In either case, anything that can reach
the port skips every one of the 5 checks.

**DPoP replay across gateway replicas.** The `jti` replay cache is an
in-memory `sync.Map`, scoped to a single process:

```go
// gateway/dpop.go:274-277
type jtiCache struct {
    m   sync.Map
    ttl time.Duration
}
```

It is populated and read only by the gateway instance that handled the
original request. A captured `(token, DPoP proof)` pair that's rejected as a
replay on the instance that first saw it will succeed against a *different*
replica, because that replica's cache never saw the `jti`. **Replay
resistance is correct at one instance and does not extend across a
horizontally-scaled deployment.** The gateway is currently single-instance
(see below), so this is latent rather than active today, but it is not fixed
by adding replicas later — it gets worse.

**Revocation is not instantaneous.** `gateway/fabric.go:221-224` returns a
cached `FabricResult` on a cache hit, skipping all three ledger queries —
including the RevocationMgr check — entirely:

```go
// gateway/fabric.go:215-224
func (f *fabricCheck) Check(ctx context.Context, agentDID string) (*FabricResult, error) {
    // ── Cache hit path (TTL not expired) ─────────────────────────────────────
    if res, ok := f.cache.get(agentDID); ok {
        observeAnchorQuery("hit")
        return res, nil
    }
```

The cache TTL is `HLFCacheTTL`, which defaults to 25 seconds and is
overridable per deployment via the `HLF_CACHE_TTL` environment variable
(`gateway/config.go:118`: `HLFCacheTTL: envDuration("HLF_CACHE_TTL", 25*time.Second)`;
`docker-compose.yml` wires it through as `HLF_CACHE_TTL: "${HLF_CACHE_TTL-25s}"`).
Setting it to `0s` disables the cache entirely and queries the ledger on every
request. Worst-case propagation for a revocation
already committed to the ledger is therefore **ledger-confirmation time plus
up to 25 seconds** before every gateway instance's cache reflects it. This
matches the number `README.md` states ("targeting under 30 seconds total")
— it is not a discrepancy, just worth restating precisely as a bound, not a
guarantee of instant effect.

**Semantic safety of what the agent actually asks for.** Out of scope by
design. This is an authorization boundary — is this agent allowed to call
this action — not an alignment or content-safety one. An agent correctly
authorized for `approve_payment` can still request a harmful or wrong
payment; the pipeline has no opinion on that, and per §2, the request body
is never inspected for anything beyond what OPA is given as structured
input.

**Compromise of any trusted component in §1.** By construction, none of
these are checked at request time — that's what "trusted" means here. A
compromised Fabric CA, Keycloak realm, SecurityOrgMSP identity, OPA bundle,
or ordering service defeats the corresponding check(s) outright, and the
pipeline has no way to detect that from inside the request path.

**The gateway is currently single-instance; HA is not built.** Per
`README.md`'s Production Gaps: "Gateway HA — single instance; needs a
cluster for real load." This is why the DPoP-replay-across-replicas item
above is latent rather than observed — there's only one replica to be
consistent with itself. It also means the single gateway process is a single
point of failure for availability (fail-closed correctly denies when it's
down, but "denies everything" is still an outage) and a natural DoS target.

---

## 6. What an attacker gains

One line per threat in §5 — the realistic consequence, not the worst
theoretical one.

| Threat not addressed | Realistic consequence |
|---|---|
| Direct-to-MCP bypass | Full access to every tool `mcp-demo` exposes, with **no** identity attribution at all — worse than a mis-scoped agent, since there is no scope limitation and no `X-Human-Sub`/`X-Agent-DID` audit trail (`mcp-demo` trusts whatever headers arrive, per §2). |
| DPoP replay across gateway replicas | One extra authenticated call per additional replica, per captured `(token, proof)` pair, until the proof ages past `DPoPMaxAge` (60s default, `gateway/config.go:119`). Bounded, but real, and it scales with replica count — the opposite of what adding replicas is supposed to do for reliability. |
| Revocation not instantaneous | Continued access for up to ledger-confirm time + 25s after an operator revokes an agent. A bounded window, not indefinite — but not zero, and every gateway instance independently re-derives its own 25s window from its own cache. |
| Semantic safety out of scope | An in-scope, correctly-authorized agent can still request something harmful or wrong; the gateway allows it, because authorization is not the same guarantee as safety. |
| Compromise of any §1 trusted component | Full, targeted bypass of whatever that component backs — e.g., Fabric CA compromise mints any identity; OPA bundle compromise skips Check 5 outright; SecurityOrgMSP compromise rewrites ledger truth (register, revoke, un-revoke) directly. |
| Single-instance gateway, no HA | No additional authorization bypass, but an availability risk: the one gateway process is both a single point of failure and a single target — its outage (or targeted DoS) denies every agent, correctly but completely. |

---

## Verification status

> **UPDATE 2026-08-11 — the pipeline itself has since been run live,
> repeatedly, against a real independent multi-agent system, not just the
> in-repo test suites.** All 5 checks fired for real: mTLS, DPoP, JWT
> (Keycloak introspection), Fabric ledger, and OPA. Two of the specific
> negative claims in §4 were exercised directly, not just read from source —
> a request from an agent whose scope genuinely excludes the requested
> action was refused (403, `check5_opa_deny`), and separately a request with
> an in-scope action but an out-of-bounds parameter was also refused, from
> a *different* agent that does hold the scope — confirming the deny was
> about the value, not the identity. Real delegation chains (depth > 1,
> `_delegate_allowlist`-restricted) and a real agent revocation
> (`check4_fabric_fail` denial on the next call) were also exercised.
> Beyond reading the log lines, one signed decision record was independently
> verified cryptographically: its signature was checked against the
> gateway's actual public certificate (`identity-service/keystore/
> provisioner-cert.pem`) using standard ECDSA, confirming the record was
> genuinely produced by the gateway's own key and unaltered — not just
> that the log line looked right.
>
> **What this does and does not change below.** It closes the "nothing was
> ever run" gap for the pipeline's core behavior. It does **not** verify
> concurrent replicas, an adversarial suite at scale
> (≥8-classes-×-≥1,000-cases target), or anything
> about load — those remain exactly as open as stated in the paragraph
> below, which is otherwise left as written since it's still an accurate
> record of what was true when it was written.

Nothing in this document was confirmed against a running stack. No Docker was
available in the environment this document was written in, so neither `make
e2e` nor a live TLS 1.3 handshake had been run at the time of writing. Every file:line reference above was
checked by reading the source directly; every behavioral claim about what
the code does (not what it will do under load, under a live network, or
under concurrent replicas) is grounded in that reading, not in a test run.
Treat this as a reviewed architecture, not an attacked one — which is
exactly the gap named at the top of this document.

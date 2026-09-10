# Zero Trust positioning

Where this system sits against NIST SP 800-207, what it does that the reference
architecture does not, and — stated first, because it is the part a reviewer will
test — where the Zero Trust claim ends.

Written to be lifted into the paper. Every code reference was checked against
source. Nothing here has been validated against a running deployment; see
[`THREAT_MODEL.md`](THREAT_MODEL.md) for the deployment assumptions this rests on.

## Table of contents

- [1. The claim, precisely](#1-the-claim-precisely)
- [2. Tenet-by-tenet mapping](#2-tenet-by-tenet-mapping)
- [3. Component mapping](#3-component-mapping)
- [4. Where this exceeds the reference architecture](#4-where-this-exceeds-the-reference-architecture)
- [5. Where the claim ends](#5-where-the-claim-ends)
- [6. Suggested paper wording](#6-suggested-paper-wording)

---

## 1. The claim, precisely

> This is a Zero Trust Architecture for the **agent-to-tool authorization plane**.

Three words in that sentence are load-bearing and all three are defensive.

**"Architecture," not "deployment."** SP 800-207 §3 is explicit that ZTA is a plan
and a set of components; whether a given deployment realises it depends on
controls outside the software. One of this system's tenets — that the enforcement
point cannot be bypassed — is currently a deployment obligation rather than a
software guarantee (§5.1 below). Claiming "a Zero Trust deployment" would be false.

**"Agent-to-tool authorization plane."** The scope is one subject class (autonomous
agents), one resource class (MCP tool servers), and one decision (may this call
proceed). It is not an enterprise ZTA. It does not cover user access, device
onboarding, or network admission, and it should not be described as if it does.

**"Zero Trust."** Earned on the strong reading: no request is trusted because of
where it came from, every request is independently verified before access, and no
prior decision is carried forward — modulo one cache window, stated in §5.2.

## 2. Tenet-by-tenet mapping

Against the seven tenets of SP 800-207 §2.1.

| # | Tenet | Verdict | Basis |
|---|---|---|---|
| 1 | All data sources and computing services are treated as resources | **Met** | The MCP tool server is the protected resource, and since 2026-08-04 it refuses any connection not presenting the gateway's Fabric-issued certificate. See §5.1 |
| 2 | All communication is secured regardless of network location | **Met** | mTLS with `RequireAndVerifyClientCert` (`gateway/mtls.go:41`), TLS 1.3 floor (`:45`), full chain verification against the Fabric CA root (`:75`), DPoP sender-constrained tokens (RFC 9449). No path grants trust by network position |
| 3 | Access granted on a per-session basis | **Exceeded** | Verification is per-**request**, not per-session. Every call re-runs all five checks (`gateway/checker.go:300`). There is no session object to reuse |
| 4 | Access determined by dynamic policy including observable state | **Partial** | Policy consumes identity, token entitlement, ledger-derived delegation depth and effective scope, chain expiry, and request parameters (`gateway/checker.go:430-447`). It consumes no behavioural, environmental, or asset-state attributes. See §5.3 |
| 5 | The enterprise monitors the integrity and security posture of all assets | **Not met** | There is no attestation of the agent runtime or its host. A certificate proves identity, never health. See §5.4 |
| 6 | Authentication and authorization are dynamic and strictly enforced before access | **Partial** | Strictly enforced and fail-closed — every error path returns before the proxy call, and `default allow := false` (`policy/gateway.rego:6`) means an undefined rule denies. But a cache hit (`gateway/fabric.go:221`) skips the revocation query for up to `HLFCacheTTL`. See §5.2 |
| 7 | Collect state and use it to improve security posture | **Partial** | Per-check latency histograms, outcome counters, and ECDSA-signed decision records on every allow and deny (`gateway/decision.go:116`); an allow whose record cannot be signed is refused rather than proxied (`gateway/checker.go:481-491`). Nothing yet consumes them to adapt policy — the loop is open |

**Score: 5½ of 7**, with the two clean misses (5, and the enforcement half of 1)
both traceable to named, specific causes rather than to hand-waving. (Tenet 1 was
upgraded from Partial to Met when gateway→MCP mTLS closed the bypass — see §5.1.)

## 3. Component mapping

SP 800-207 §3.1's logical components, mapped to what actually exists:

| SP 800-207 component | This system | Notes |
|---|---|---|
| Policy Enforcement Point (PEP) | The trust gateway | Reverse proxy, but the tool server now rejects non-gateway principals — §5.1 |
| Policy Engine (PE) | OPA | `policy/gateway.rego`; six required rules under a default-deny |
| Policy Administrator (PA) | The gateway's proxy stage | Establishes the connection only after the PE allows |
| PKI | Fabric CA | Issues every agent certificate; the sole mTLS trust anchor |
| ID management | Keycloak | OAuth 2.0 / OIDC, DPoP-bound tokens, introspection |
| Data access policy | Rego + the ledger | Rules are local; **the inputs are consensus-backed** — §4 |
| Activity logs | Signed decision records | Every allow and every deny, tamper-evident; an unsignable allow is refused, so no action executes without a signed record |
| CDM (asset posture) | **Absent** | §5.4 |
| Threat intelligence feed | **Absent** | §5.3 |

Six of eight reference components are present and one — data access policy — is
implemented in a stronger form than the model requires.

## 4. Where this exceeds the reference architecture

This is the contribution, and it is a direct answer to a threat SP 800-207 names
about itself.

**SP 800-207 §5.1, *Subversion of the ZTA Decision Process*,** observes that the
Policy Engine and Policy Administrator are prime targets: an attacker who can
alter policy configuration, or the state the PE reads, obtains access without ever
defeating a single check. The document's mitigation is conventional — restrict and
audit access to those components. The PDP remains **trusted by assumption**.

Every comparable agent-enforcement system inherits that assumption. SEB
(arXiv:2606.20520v2) §9.2 lists its global Revocation Epoch Service as a trusted
component explicitly, and its §10.2 defers distributed consistency of that state to
future work: a single-writer, non-replicated root of trust for the entire
enforcement boundary.

This system removes the assumption for the decision **inputs**:

- Delegation depth is **derived on-chain** by walking to a human root, never
  accepted from the caller (`chaincode/delegationchain/delegationchain.go:173`).
- Effective scope is **recomputed** as the intersection along that chain on every
  verification (`:366`), not read from a token.
- Revocation of any edge invalidates every delegation beneath it transitively,
  with no writes to the descendants.
- All of it is anchored in a multi-organization ordered ledger under an
  endorsement policy, so **no single member can unilaterally rewrite it**.

The policy rule that makes this bite is `ledger_scope_match`
(`policy/gateway.rego:47`), which — unlike the optional chain-expiry rule — has no
"field absent, skip the check" branch. An absent or empty ledger scope denies. A
skip branch there would make the ledger's authority optional and silently void the
property.

The consequence worth stating in one sentence:

> A token cannot assert a capability the ledger did not grant, and revoking an edge
> narrows its descendants' authority without reissuing or invalidating anything.

That is a Zero Trust decision process whose inputs survive the compromise of any
single participant — which SP 800-207's own §5.1 identifies as a gap and does not
close.

**The honest limit on the same claim:** the PE's *rules* remain single-authority.
The Rego bundle loads from local disk, with no integrity check at load time —
nothing detects or prevents a swapped bundle, and nothing distributes trust in
it. **Inputs are consensus-backed; policy is not.** Anchoring the bundle hash on-chain is the
obvious extension and is not built.

## 5. Where the claim ends

Stated as limitations, in descending order of how much a reviewer will care.

### 5.1 The PEP is not mandatory — CLOSED 2026-08-04

SP 800-207 defines the PEP as the component that enables, monitors, and terminates
connections between subject and resource. That presumes it cannot be routed around.

Here it once could be. The gateway is a reverse proxy in front of the MCP
server, and `mcp-demo` used to listen with a plain `ListenAndServe` — no TLS,
no client authentication — granting access to anything that sent
`X-HLF-Verified: true` (the check is still at `mcp-demo/main.go:194`; what
changed is who can reach it). The gateway strips and re-sets those headers on
every forwarded request (`gateway/checker.go:511-525`) so a *client* could never
spoof them through the gateway, but that defence was irrelevant to a caller that
never used the gateway at all.

Access to the resource was therefore restricted by network topology — precisely
the location-based trust Zero Trust exists to eliminate. Compose did not publish
the port, but "the firewall prevents it" is a deployment control standing in for
an architectural one.

Contrast SEB, whose Theorem 1 requires bypass-impossibility and obtains it from
SCPs, permission boundaries, and admission webhooks: target APIs *reject
non-broker principals*. That is a stronger enforcement position and the paper
should say so plainly rather than let a reviewer discover it.

**FIXED.** Gateway→MCP mutual TLS is now implemented and on by default —
`mcp-demo/main.go:308` serves with `ListenAndServeTLS`, and the plain
`ListenAndServe` at `:318` survives only as the fallback when no TLS material is
configured. The tool server requires a client certificate issued by the Fabric CA
*and* pins the CN to the gateway's identity — chain verification alone would admit every agent
certificate. Bypass is cryptographically prevented rather than firewall-prevented,
and the deployment assumption in `THREAT_MODEL.md` §3 is now an enforced property.

Verified on the live stack (`tests/verify-mtls.sh`): the plain-HTTP forged-header
request that previously returned **HTTP 200** is refused; an HTTPS connection with no
client certificate fails the handshake; and a genuine, currently-valid agent
certificate is refused because its CN is not the gateway's (that third case runs
only once the `test-agent-allow` fixture has been provisioned; otherwise the
script reports it as a skip). Configuration:
[`MTLS_SETUP.md`](MTLS_SETUP.md).

Tenet 1 and the enforcement half of tenet 6 therefore now hold at the software layer.
The residual limitation is narrower: this is enforced by the tool server we ship, so a
*third-party* MCP server still has to implement the same check (see
`MTLS_SETUP.md` § "Using your own MCP server").

### 5.2 Cached decisions weaken continuous verification

Tenet 6 requires authorization to be dynamic. A cache hit (`gateway/fabric.go:221`)
returns without querying the ledger — including without querying revocation.
Worst-case propagation is ledger-confirm time **plus** `HLFCacheTTL`, 25 s by
default (`gateway/config.go:118`).

For that window the system trusts a previous decision, which is the thing Zero
Trust says not to do. The trade-off is deliberate and measured rather than hidden:
the TTL is now environment-configurable so the staleness/latency curve can be swept,
and `0s` disables caching entirely.

**The fix, not built:** the Fabric Gateway SDK in use (v1.7.0) exposes
`ChaincodeEvents`. Subscribing to revocation events and invalidating the affected
cache entry on commit would give near-zero staleness without a per-request ledger
query — and would add a third arm to the revocation experiment that no comparable
system reports: event-driven versus polled versus TTL-bounded.

### 5.3 Policy is static, not risk-adaptive

Tenet 4 anticipates behavioural and environmental attributes. The policy is a set
of fixed Rego rules. There is no trust score, no anomaly signal, no step-up
authentication, no threat-intelligence input. An agent behaving anomalously within
its granted scope is indistinguishable from one behaving normally.

This is a genuine deviation from mature commercial ZTA and should be Future Work.
Adding a token-bucket counter and calling it "risk-adaptive" would be worse than
the admitted gap.

### 5.4 No asset posture or attestation — tenet 5 is simply not met

There is no measurement of the agent's runtime, host, model version, or tool
inventory. A certificate attests identity, never integrity. SP 800-207's reference
architecture assumes a CDM system feeding the PE; there is no equivalent here.

State this as unmet. There is no honest way to attest an agent runtime in this
design, and a self-reported posture field would be security theatre — it would
report exactly what a compromised agent chose to report.

### 5.5 Replay resistance is scoped to a single instance

The DPoP `jti` cache is in-memory per gateway process (`gateway/dpop.go:30,274-277`).
Correct at one instance; under HA the same proof replays successfully against a
different replica. Tenet 3's per-request guarantee holds only for the
single-instance deployment. Do not claim replay resistance unqualified.

### 5.6 No microsegmentation between supporting services

Keycloak, identity-service, and the MCP server share one Docker network. Tenet 2
in its stronger reading wants per-resource segmentation. The current topology is
one flat trusted segment behind the PEP.

## 6. Suggested paper wording

For the positioning paragraph:

> We present a Zero Trust Architecture for the agent-to-tool authorization plane,
> implementing the NIST SP 800-207 PEP/PE/PA pattern with per-request rather than
> per-session verification. The architecture departs from the reference model in
> one respect: SP 800-207 §5.1 identifies subversion of the decision process as a
> primary threat and mitigates it administratively, leaving the Policy Decision
> Point trusted by assumption — as does every comparable agent-enforcement system,
> SEB explicitly so. We replace that assumption for the decision inputs with a
> multi-organization ordered ledger under an endorsement policy, so that delegation
> depth, effective scope, and revocation state are recomputed from consensus-backed
> state on every verification and cannot be unilaterally rewritten by any single
> participant. We measure what that costs.

For the limitations section — do not omit these; they are the first things a
reviewer will look for, and stating them is cheaper than being caught by them:

> Our enforcement point is a reverse proxy rather than a cloud-control-plane
> interceptor; bypass-resistance is enforced by mutual TLS between the gateway and
> the tool server, which requires the tool server to participate — weaker than broker
> designs that obtain it from the platform itself (SCPs, admission webhooks). We do
> not implement asset
> posture assessment (SP 800-207 tenet 5) and make no claim to it. Policy is static
> rather than risk-adaptive. Cached authorization decisions bound revocation
> propagation from below, and replay resistance is scoped to a single gateway
> instance.

---

## Summary

| | |
|---|---|
| **Can you call it ZTA?** | Yes — for the agent-to-tool authorization plane, as an architecture |
| **Tenets met** | 5½ of 7 |
| **Stronger than the reference model at** | Decision-input integrity (SP 800-207 §5.1) |
| **Weaker at** | Asset posture (§5.4), risk-adaptive policy (§5.3) |
| **Do not claim** | Enterprise ZTA · device posture · risk-adaptive policy · unqualified replay resistance · bypass-impossibility |

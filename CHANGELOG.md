# Changelog

## 2026-09-03 — Close the two authorization gaps the paper names, and the docs that disagree with it

The paper's §5.3 and §5.4 each name a defect in this tree and say plainly that it
was unfixed in the system measured. §5.7 is about documentation that contradicts
the code. This batch closes both defects and the three documentation claims,
before the arXiv version goes out. Nothing here touches the request path, so no
figure in §8 depends on which version was running — the argument for that is in
each bullet.

- **`chaincode/delegationchain/`** — `RecordDelegation` now requires
  `SecurityOrgMSP`, matching `RevokeDelegation` beside it and the three entry
  points in `agentregistry` and `revocationmgr`. It was the one ungated write on
  the ledger: the on-chain invariants constrained what a delegation edge could
  *say* — derived depth, monotonic scope attenuation, inherited ceiling, one
  active edge per agent — but nothing constrained *who could mint one*, so any
  organization able to write to the channel could create a root edge and name its
  own scope. Splitting authorization across two enforcement surfaces is what
  produced it: Rego is default-deny and every rule was written on purpose, while
  Fabric chaincode access control is default-allow and each check has to be
  remembered one function at a time. The gateway calls only `GetAgent`,
  `CheckRevocationStatus` and `GetChainInfo`, all via `EvaluateWithContext` and never
  `Submit` — all reads, none gated — so this cannot move a measured number.

  The unit suite paid for this. 23 call sites seeded state through
  `newMockCtx("AnyOrgMSP")`; a blanket rename to `SecurityOrgMSP` would have
  silently deleted the suite's only evidence that *reads* stay open to every org.
  Two tests now encode that property on purpose instead of by accident, by seeding
  under `SecurityOrgMSP` and flipping `ctx.identity.mspID` before the read. The
  new `TestRecordDelegation_NonSecurityOrgRejected` covers the gate itself.

- **`tests/verify-chaincode.sh`** — two live assertions, because a mock stub
  cannot tell you which layer refused a write. A `BusinessOrgMSP` invoke of
  `RecordDelegation` must fail *with the chaincode's own error text*, and the
  target DID must still resolve to no valid chain afterwards. Asserting only
  "the invoke failed" would be satisfied by an endorsement-policy invalidation —
  which is exactly the trap §5.5 of the paper documents, where an invoke returns
  success and never commits. The new `invoke_as_business()` helper applies the
  four `-e CORE_PEER_*` overrides the Phase A cross-peer query already used, to a
  write instead of a query.

- **`identity-service/`** — per-endpoint authorization over the client
  certificate CN. The CN allowlist in `mtls.go` answers *is this the control
  plane?*; the new `requireCN` in `handler.go` answers *may this control-plane
  identity do THIS?*. Two roles, not three: `IDENTITY_WRITE_CNS` for the additive
  endpoints and `IDENTITY_REVOKE_CNS` for the kill switch. The paper names exactly
  one asymmetry — *"there is no caller that may register without also being able
  to revoke"* — and two roles close exactly that. Three would be an unrequested
  abstraction defended by prose.

  No new crypto and no new identities are *required*: `VerifyPeerCertificate`
  already proves the CN, and `r.TLS.PeerCertificates[0].Subject.CommonName` hands
  it to any handler for free, so this is a map lookup on a value the process
  already holds. What it buys is that separate identities become a deployment
  choice rather than a code change. The parser is `allowedClientCNs` from
  `mtls.go` — same package, not a second one.

  **FAIL-CLOSED where it matters, and deliberately not where it does not.**
  Setting either variable without control-plane mTLS is a fatal startup error:
  over plain HTTP there is no client identity to authorize against, so
  "roles configured" would otherwise mean "every request arrives anonymous". That
  guard is the load-bearing half; the handler wrapper is the easy half. A role set
  to something that names no CN at all (`" "`, `","`) is also a startup error: on an
  empty allowlist `requireCN` returns the handler unwrapped, so without that second
  guard the variable would read as authorization-on to the operator and be
  authorization-off in the router — silently. `serverTLSConfig` refuses the identical
  footgun for `IDENTITY_ALLOWED_CLIENT_CNS`, and it is refused here the same way.

  An *unset* variable, by contrast, leaves that role ungated — the pre-existing
  behaviour — because making it fail-closed by default would turn a security
  improvement into an upgrade break for every deployment already running, for no
  gain over an explicit config. Unset disables a role; empty-but-set is a mistake.

- **`docker-compose.yml`** — sets both role variables to `system-provisioner`.
  Without this the change is inert: `requireCN` returns the handler unwrapped on
  an empty allowlist. The shipped deployment therefore behaves exactly as before,
  and the honest claim it supports is *the control plane distinguishes write from
  revoke, and this deployment grants both to one identity* — which is a materially
  different sentence from *any allowlisted certificate can call every write
  endpoint*, and separating the two is now one line here plus a second enrolled CN.

  Three existing callers reach these endpoints over plain HTTP with no client
  certificate, so they already could not work against the shipped mTLS compose and
  now also fail the role check: `scripts/measure-revocation.sh` (bare `curl` to
  `POST /agents/{id}/revoke`), `scripts/load-test-monitoring.py` (`POST /agents`
  and `POST /agents/{id}/revoke` against `http://localhost:8082`), and
  `scripts/e2e_gateway_test.go`'s `provisionAgent`, which is behind the `e2e` build
  tag. All three are unchanged here — the failure is pre-existing and its cause is
  the transport, not the role — but each needs the mTLS client material before it
  will run against the shipped compose again.

- **`policy/gateway.rego`** — the header comment said `allow` is reached when
  "all three rules pass" while the rule below it conjoins six: `scope_match`,
  `ledger_scope_match`, `params_ok`, `depth_ok`, `chain_valid`, `delegation_ok`.
  Comment only; no rule changed, so the 201-line / 75-rule figures do not move.
  `gateway/testdata/policy/gateway.rego` is a symlink to this file and inherits the
  fix, which is the point of it being a symlink. The separate *"FAIL-CLOSED in
  three ways at once"* comment further down is about the parameter bound check and
  is correct — left alone. `docs/AUTHORING_RULES.md` already said "All six must
  pass" and was likewise left alone.

- **`README.md`, `docs/QUICKSTART.md`** — two claims that were simply untrue. The
  DID is not in a Subject Alternative Name; no SAN is set, and `ca.go`'s `Register`
  deliberately omits the `did` attribute from the certificate entirely. What the
  Subject Common Name actually carries is the Fabric CA **enrollment ID**,
  `agent-<uuid>` — `service.go` builds `did` and `enrollmentID` as separate strings
  and passes the latter to `buildCSR`. Check 1 reconstructs the DID by swapping the
  `agent-` prefix (`gateway/mtls.go` documents exactly this). Saying "the DID is in
  the CN" is a near-miss worth getting right, because it is the difference between a
  reader expecting to find the DID in the certificate and finding a derived form of
  it. And the private
  key is *not* "never stored by the service": `service.go` writes it to the wallet,
  encrypted at rest with age-scrypt under `WALLET_PASSPHRASE`. The second one
  mattered most — a reader who believed it would size their key-custody risk
  wrongly, and the wallet is dev-grade custody, not an HSM.

- **`docs/THREAT_MODEL.md`, `docs/ZERO_TRUST.md`** — the two fixes above falsified
  four passages. §1's trusted-components list enumerated the write-gated chaincode
  functions and omitted `RecordDelegation`. §5 said the identity-service handlers
  perform no caller authentication, and its **Residual gap** paragraph stated
  verbatim the thing `requireCN` closes. The residual gap is now the narrower and
  still-true one: both roles are held by one certificate *in this deployment*, by
  configuration rather than by the shape of the code. Line-number citations into
  `delegationchain.go` were re-derived against the shifted file rather than left to
  rot — this document is in the same category as the §5.7 defects above.

**Deliberately not done.** Two further defects are known and stay open, on
purpose, because both sit inside the binary that produced §8 and re-measuring was
not on the table for this window:

- The DPoP proof still carries no `ath` claim (RFC 9449 §4.2), so it binds to the
  key through `cnf.jkt` and to the request through `htm`/`htu`, but not to the
  token. Replay resistance rests entirely on `jti` uniqueness.
- Audit signing on the allow path is still best-effort: a signing failure is
  logged at ERROR and the request proceeds.

Also not built, and not wanted: a shared replay store, a Redis cache, a Fabric
event listener for cache invalidation, and a signed `X-AIF-Decision` header. The
last of those would put verification logic in the tool server, which is precisely
the property the paper measures the absence of.

## 2026-09-03 — Upstream defect fixes from a live integration

Five defects reported against this repo after an integration on a live stack
(Fabric 2.5.16, Keycloak 26.6.3, OPA 1.17.1). Each was reproduced there and
verified against source before any change.

- **`cmd/provision-agents/`** ⚠️ **stranded agents** — the Keycloak admin token was
  fetched once at startup and threaded through the entire provisioning loop. On
  Keycloak's default 60s master-realm `accessTokenLifespan`, a multi-agent run
  outlives its own token and every admin call after that point 401s. With
  `--reprovision` — which revokes before it recreates — a 401 landing in between
  left the agent revoked with no credential; three of nine agents were stranded
  that way. Admin calls now go through `kcReq`/`kcJSONReq`, which refresh the token
  once on a 401 and retry (replaying the request body). The `token` parameter is
  gone from all nine Keycloak admin helpers, so there is no longer a stale copy to
  thread. This removes the `accessTokenLifespan` dependency entirely rather than
  widening the window from the deployment side.

- **`docker-compose.yml`** — the gateway service now declares
  `HLF_CACHE_TTL: "${HLF_CACHE_TTL-25s}"`. `gateway/config.go` has read this env
  var since 2026-08-01, but compose never passed it through, so setting
  `HLF_CACHE_TTL=0s` in the root `.env` silently left the container on the
  compiled 25s default. That invalidates any cached-vs-uncached measurement
  without showing it: the "uncached" run produces a file that differs from the
  cached one, so a hash comparison still passes while both runs measured the
  cached configuration. The startup log of the effective `hlf_cache_ttl`
  (`gateway/main.go`) is unchanged — it is how the setting is confirmed to have
  taken.

- **`policy/gateway.rego`** — documented, next to `_param_limits`, that adding a
  parameter bound is a paired change. `_param_within` denies a bounded parameter
  that is absent from the request and cannot distinguish "omitted" from "omitted
  to take the tool's default", so adding a bound to a parameter the tool declares
  optional-with-a-default 403s every existing caller from the next policy reload.
  The other half is marking that parameter mandatory in the tool's own input
  schema. Documentation only — no rule changed. String-valued bounds (the
  `namespace`-allowlist case) remain unsupported; a shape for them is proposed
  separately and deliberately not guessed at here.

- **`gateway/dpop.go`** — the DPoP rejection message said
  `(must be ES256 or RS256)` while `isAllowedDPoPAlg` accepted all nine of
  ES/RS/PS 256/384/512. A reviewer read the string instead of the function and
  filed the paper as overstating the implementation; the implementation was
  right. The accepted set is now a single `allowedDPoPAlgs` list that both the
  check and the message read from, so they cannot drift again. The set itself is
  unchanged — message only.

- **`cmd/provision-agents/`** — the preflight health check discarded the
  identity-service response body, so contacting a TLS-only identity-service over
  plain HTTP (which happens whenever none of `AIF_IDENTITY_CLIENT_CERT`,
  `AIF_IDENTITY_CLIENT_KEY`, `AIF_IDENTITY_CA` is set, since `identityBaseURL()`
  then defaults to `http://localhost:8082`) reported only
  `identity service returned HTTP 400 — expected 200`. Go's
  `Client sent an HTTP request to an HTTPS server` body was never shown. That
  response is now recognised and the message names the three env vars to set.
  Message only — the fail-closed behaviour on a partial cert triple is unchanged.

## 2026-08-08 — Per-tool routing, MCP bridge, tool-server spec, validate-agents

- **`gateway/`** — `TOOL_ROUTES_PATH` (env, default empty): optional per-action
  routing table (`cmd/provision-agents/tool-endpoints.yaml`'s `url` field is now
  load-bearing, not just a printed summary). Empty = unchanged single-backend
  behavior via `DOWNSTREAM_URL`. Non-empty = fail-closed: an action with no route
  gets 502 + a signed `"routing"` decision record, never a silent fall-through.
- **`sdk/python/aif_client/mcp_bridge.py`** (new) — real stdio MCP server (`mcp`
  package), so Claude Desktop/Cursor/Continue can connect at all. Previous
  `docs/PROVIDER_SETUP.md` config pointed an MCP host at the plain-HTTP proxy
  sidecar, which cannot speak the JSON-RPC these hosts require — fixed. Never
  caches an agent's credentials/scope: rebuilds fresh every call, so
  `make provision --reprovision` takes effect on the bridge's next request with
  no restart.
- **`docs/TOOL_SERVER_SPEC.md`** (new) — the gateway↔tool-server header contract,
  written down once with a runnable ~20-line example, so a new tool server
  doesn't require reading Go source.
- **`make validate-agents`** (new, `scripts/validate-agents.py`) — cross-checks
  manifest scope ↔ tool routing ↔ backend reachability ↔ policy references
  before you provision, instead of finding a mismatch as a runtime 403/502.

## 2026-08-01 — Pre-paper hardening (Phases A–D)

Response to an external review of the repo against **SEB** — *Sovereign Execution
Broker: Enforcing Certificate-Bound Authority in Agentic Control Planes*
(arXiv:2606.20520v2). Every finding in that review was verified against source before
any code was changed; all seven were accurate.

The through-line: the project's one architectural claim that PEDIGREE and AIP do not
have is **ledger-authoritative delegation**, and in the code that claim was false.
It is now true, and there are tests that fail if it stops being true.

> **Nothing in this release was run against a live stack.** The environment had no
> Docker. Every module compiles and its unit tests pass; `make up`, `make e2e`, and
> the Fabric network are unverified. Run them before trusting any of this.

---

### Phase A — determinism and transport

- **`gateway/mtls.go`** — mTLS floor raised TLS 1.2 → **TLS 1.3**. Hybrid ML-KEM key
  agreement (X25519MLKEM768, default in Go 1.24+) is TLS 1.3-only; the 1.2 floor let
  a client negotiate away post-quantum key exchange the build already provided.
- **`chaincode/delegationchain`** — `time.Now()` → `ctx.GetStub().GetTxTimestamp()`.
  Chaincode must be deterministic across endorsing peers. This was safe only because
  the gateway used single-peer `Evaluate`; it would have broken the moment multi-org
  endorsement was used, which is the entire point of a 3-org network.
- The test mock's `TxTimestamp` was pinned to a fixed 2025 date while the test
  helpers were relative to `time.Now()`. Left as-is, the expiry test would have
  silently inverted — a "past" edge reading as still-valid.

**Not done, deliberately:** the review's `SigAlg` field for future PQC migration. Its
stated justification (avoiding a schema break) is wrong — ledger state is JSON, so a
field added later unmarshals as the zero value on old records.

### Phase B — delegation becomes a real chain ⚠️ **breaking**

Before this, `RecordDelegation` accepted `depth` as a caller parameter and never
checked that a parent existed; `findValidEdge` returned the *first* matching edge and
never followed `FromIdentity`; and `DelegationEdge` had no scope field at all, so
monotonic attenuation was not representable, let alone enforced. The ledger was a
notary for a number the identity service made up. Separately confirmed:
`cmd/provision-agents` hardcoded `"depth": 1`, and manifests' `max_delegation_depth`
never became `depth` — so depth was fiction end to end.

**Chaincode (`chaincode/delegationchain`)**

- `RecordDelegation` signature changed — **`depth` removed as an input**, `scope`
  added, derived depth returned:
  ```
  - (ctx, id, fromIdentity, toAgentDID string, depth, maxDepth int, issuedAt, expiresAt string) error
  + (ctx, id, fromIdentity, toAgentDID string, maxDepth int, scope, issuedAt, expiresAt string) (int, error)
  ```
- Depth is derived: a `did:fabric:agent:` parent must itself hold a valid unexpired
  edge (else reject), and depth becomes `parent.Depth + 1`. A non-DID `fromIdentity`
  is a human root at depth 1.
- `Scope []string` on the edge, with `child ⊆ parent` enforced at mint.
- **Ceiling inheritance** — a sub-delegation inherits `parent.MaxDepth` and the
  caller's `maxDepth` is ignored. Same escalation class as scope, refused the same way.
- **Single-active-edge invariant** — an agent holds at most one unexpired active
  edge. Expired/revoked edges remain replaceable.
- `RevokeDelegation(id, reason)` added, SecurityOrgMSP-gated. `Status` was previously
  dead code — nothing ever set it.
- `GetChainInfo` now walks agent → human root on every verification and returns
  derived depth, the **earliest** expiry in the chain, and effective scope (the
  intersection along it).

**Gateway and policy**

- `FabricResult`/`OPAInput` gained `LedgerScope`; `chainInfo` mirrors the chaincode.
- `policy/gateway.rego` — new required rule `ledger_scope_match`. Effective authority
  is the **intersection** of what Keycloak issued and what the ledger grants. Unlike
  `chain_valid`, it has **no "field absent → skip" branch**: an absent or empty
  `ledger_scope` denies.
- A valid chain with empty effective scope fails closed at the gateway — otherwise
  the policy's subset check would be vacuous.
- `gateway/opa.go` builds its Rego input map **by hand**, so a new `OPAInput` field
  is not automatically visible to the policy. A comment now warns about this; the
  failure mode is asymmetric (a rule on a never-sent field denies silently, which is
  safe but invisible; a rule that *skips* on an absent field would silently allow).

**Design deviations from the review, with reasons**

- Review item 1.2 asked for "max depth across qualifying edges." Not implemented —
  the problem was removed instead. Two concurrent active edges is an ill-defined
  state, and once scope exists, "max depth" does not answer which scope applies.
  Rejecting a second active edge (~5 lines vs ~30) yields a stronger stated
  invariant, and makes the delegation graph a **forest** — which is what makes O(1)
  depth derivation sound and cycles structurally impossible.
- Review item 1.1 asked for a walk to the human root *at mint*. Not needed there:
  the parent's depth was itself derived by this contract, so one lookup is
  inductively correct. The walk moved to **verify** time, where it buys three
  properties a stored-depth read cannot: transitive revocation, transitive expiry,
  and re-verified attenuation. Bounded by the chain ceiling (≤3).

**Migration required.** `DelegationEdge` gained a field and `RecordDelegation`
changed arity. Edges written by the old chaincode have no scope and will be denied by
the empty-scope guard. **Re-mint all delegations after upgrading.** This is correct
fail-closed behaviour, not a bug.

### Phase C — parameter authorization, signed audit, threat model

- **Parameter-level authorization.** `deriveAction()` mapped method+path to a string
  and the body was never read, so `POST /approve_payment {"amount": 1000000000}`
  passed all five checks for any agent holding `approve_payment`. Authorization
  covered the verb only. New `readParams()` decodes the JSON body into `OPAInput`,
  and `policy/gateway.rego` gained a required `params_ok` rule with per-action
  numeric ceilings. Three fail-closed properties, each tested: an oversized body is
  **rejected, not truncated** (truncation is how a constraint gets bypassed by
  padding); a present-but-unparseable body errors rather than becoming `{}`; and an
  absent or non-numeric constrained parameter denies — the `is_number` guard is what
  stops the string `"1e9"` from dodging a numeric comparison.
- **Signed decision records** (`gateway/decision.go`). Every allow and deny is
  emitted as an ECDSA-signed record, using the provisioner key the gateway already
  loads — no new secret. The gateway **refuses to start** if the signer cannot be
  built: running while silently emitting unsigned records is a downgrade nobody would
  notice. Deliberately *not* ledger-written — a write per request would put consensus
  latency in the request path and cap throughput at the ordering service's rate,
  which is the cost this project exists to measure, not to pay.
- **`docs/THREAT_MODEL.md`** (new) — trusted components, untrusted components, and
  deployment assumptions stated as *requirements*, mirroring SEB §3/§9.2. States
  plainly that the gateway is a reverse proxy, **not** an inline mandatory
  enforcement point, and that the whole fail-closed guarantee is bounded by "the MCP
  server accepts connections only from the gateway." Includes Compose and Kubernetes
  NetworkPolicy manifests, and a §5 that is blunt about what is *not* covered.
- **Closed a real bypass the threat model exposed.** `docker-compose.yml` published
  `mcp-demo` on `8181:8181` across all host interfaces — the repo's own compose file
  violated the assumption its security rests on. `ports:` removed; new
  `docker-compose.demo.yml` republishes on loopback only for the demo; new
  `make up-demo`. `make up` stays secure by default.

**Not done, deliberately:** the review's shared DPoP replay store. A ledger write per
request destroys the throughput number; Redis is a container to operate and defend.
The claim was scoped instead — `THREAT_MODEL.md` §5 states that replay resistance
holds at N=1 and **breaks under HA**, rather than claiming it unqualified.

### Phase D — second trust anchor and experiment apparatus

- **`gateway/polledanchor.go`** (new) — a second implementation of the *existing*
  `fabricChecker` interface: a single trusted service, polled, answered from memory.
  This is SEB's design, configured with SEB's numbers (5 s poll, 5 s TTL) so the
  baseline is fair rather than a strawman. It fails closed as strictly as the ledger
  backend — a baseline that stayed available while serving stale revocation state
  would flatter itself on latency by giving up the property being measured.
  `var _ fabricChecker = (*polledAnchor)(nil)` fails the build if the two drift.
- **`cmd/revocation-service/`** (new module, stdlib only) — the baseline service.
  `POST /revoke` returns `revoked_at` as t0 for propagation measurement. Smoke-tested
  live end to end.
- **`TRUST_ANCHOR=fabric|polled`** selects the backend; an unrecognised value is a
  **startup error**, so a typo in a sweep script cannot silently produce results
  attributed to the wrong backend.
- **Measurement-resolution fix the review did not catch.** `metrics.go` used
  `prometheus.DefBuckets`, whose smallest bucket is 5 ms — but local crypto
  verification runs in hundreds of microseconds (SEB measures 0.25 ms). All of mTLS,
  DPoP and OPA landed in one bucket and their percentiles collapsed to the same
  interpolated number. **Any per-check latency table built on the old buckets is
  invalid at the fast end.** Replaced with a range starting at 100 µs, plus a
  `trust_anchor` label and a hit/miss counter (without which the TTL sweep is
  uninterpretable — a lower p50 could mean a faster backend or just a higher hit rate).
- `HLF_CACHE_TTL` / `DPOP_MAX_AGE` are now env-configurable, so the TTL sweep is a
  restart rather than a rebuild. `0s` is meaningful and distinct from unset.
- **`docs/EXPERIMENTS.md`** (new) — protocol for five experiments mirroring SEB's
  methodology (100 warm-up + 5,000 trials, percentiles never means, per-check
  attribution, explicit simulation boundary), empty result tables with SEB's numbers
  as the bar, a 13-class adversarial suite, and a threats-to-validity section stating
  that single-host deployment *understates* the ledger's real cost.

**Not done, deliberately:** the third backend (signed Merkle log with SCITT receipts).
It is a from-scratch transparency log, not a two-day item. Two points on the
revocation-authority spectrum already make the argument.

---

### Verification

| Module | Result |
|---|---|
| `chaincode/delegationchain` | **27/27 pass** (was 11) |
| `chaincode/agentregistry`, `chaincode/revocationmgr` | pass |
| `gateway` | **48/48 pass** (was 22) |
| `identity-service` | **26/26 pass** |
| `mcp-demo` | pass |
| `cmd/provision-agents`, `cmd/revocation-service` | build clean |
| `scripts` (`-tags e2e`) | `go vet` clean |

`go vet` clean everywhere. `gateway/testdata/policy/gateway.rego` is a symlink to
`policy/gateway.rego`, so the Go tests execute the **production** policy — the Rego
changes are genuinely covered despite no `opa` binary being available.

### Known gaps

1. **Nothing was run live.** No Docker. The chaincode argument-order and
   return-value changes are exactly what unit tests cannot catch. Run
   `make up && make e2e` first.
2. **Chaincode upgrade + delegation re-mint required** (see Phase B).
3. **No experiment has been run.** Every number in `EXPERIMENTS.md` is an empty slot.
4. `scripts/load-test-monitoring.py` lacks `--warmup`/`--trials`; a prerequisite for
   Experiment 1. `measure-revocation.sh` measures one revocation, not a distribution.
5. `revocation-service` is not in `docker-compose.yml` and has **no authentication**
   on any endpoint. Experimental baseline only — never deploy it.
6. `docs/QUICKSTART.md` still lists 8181 as published; not updated.
7. Pre-existing, unrelated: `identity-service/integration_test.go` does not compile
   under `-tags integration` (`newFabricCA` arity and missing config fields). Predates
   this work; excluded from the default test run by its build tag.
8. `_param_limits` constrains only `approve_payment.amount` — a demonstration of the
   mechanism, not a complete per-tool policy. Numeric ceilings only.
9. Decision records go to stdout. The signature proves integrity, not availability —
   nothing collects or anchors them, so a deleted record is simply gone.
10. `revocationmgr.RevokeDelegation` and `delegationchain`'s own `Status` are now
    parallel revocation paths for delegations, not reconciled.

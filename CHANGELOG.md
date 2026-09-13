# Changelog

## 2026-09-13 — Chaincode writes need the provisioner's role; DPoP and forwarding hardening

- **Chaincode writes.** Every write function checked only the caller's MSP, and
  agents are enrolled as `SecurityOrgMSP` clients, so an agent's own certificate
  key could register, revoke, or mint a root edge directly on the peers. All six
  writes now also require the `role=system-provisioner` attribute that
  `bootstrap-provisioner.sh` places in the provisioner's enrollment certificate;
  agent certificates carry no custom attributes. `tests/verify-chaincode.sh`
  writes as the provisioner, whose MSP now receives the organization's NodeOU
  `config.yaml` from `bootstrap-provisioner.sh` so the peer CLI can load it, and
  asserts that SecurityOrg's admin, which lacks the role, is refused. Deployed chaincode must be upgraded to take effect.
- **Ledger reads.** Check 4's three queries pass
  `WithEndorsingOrganizations(MSP_ID)`, so the Fabric Gateway service fails
  them rather than evaluate them on another organization's peer.
- **DPoP.** A request with more than one `DPoP` header is refused, as is a proof
  whose `jwk` carries private key members (RFC 9449 §4.3). The token is read
  under the `DPoP` scheme as well as `Bearer`. `jti` retention is twice
  `DPOP_MAX_AGE`, the span over which a proof is accepted, instead of a fixed
  two minutes.
- **Forwarding.** The client's `Connection` header is deleted before the trust
  headers are written, so it can no longer name them for the reverse proxy to
  remove. A request with a query string is refused with 400 (`params` record),
  since the policy evaluates only the body.
- **Deny records.** Once check 3 has verified the token, a denial records the
  token's `human_sub`, or its `sub` when it has none, as allow records do.

## 2026-09-09 — Bind the token to the certificate identity; strict action names

Two bindings the pipeline did not make, found by the paper's final review and
now enforced in `gateway/checker.go`.

- **Token ↔ certificate.** Check 3 proved the token was live and bound to the
  DPoP key; check 4 proved the certificate's agent was active on the ledger.
  Nothing said they were the same agent, so a token issued to one agent,
  presented with its DPoP key over another agent's certificate, passed both.
  The ledger record's `role` is the manifest name, which the provisioner also
  uses as the Keycloak clientId, so after check 4 the token's `client_id` must
  equal it. A mismatch is 403 with a signed `binding` deny record. The polled
  trust anchor's records carry `role` for the same comparison.
- **Action names.** `deriveAction` folded `/` and `-` into `_`, so `/a/b`,
  `/a-b` and `/a_b` (and `%2F`) were one action to the policy while the original
  path was proxied. The path must now be a single segment of `[A-Za-z0-9_.]`;
  anything else derives no action and is refused with 403 (`action` deny
  record) before OPA. The measured deployment's names (`deploy.list_runs`,
  `k8s.get_pod_logs`) and the bundled `example_tool` already had that shape.

## 2026-09-08 — Release hygiene

Pre-publication pass over the tree as an outside reader would see it, plus one
defect that pass found by running the documented path on a fresh stack.

- **`oauth/scripts/bootstrap-keycloak.sh`** — the client-UUID lookup matched
  the `d` in `"id"` before the UUID, so every `client-secret` request went to
  a malformed path and the script printed `COULD_NOT_RETRIEVE` for the three
  e2e fixture clients; `make e2e` could not obtain a token. The lookup now
  requires a full 36-character UUID. Nothing else below changes behaviour.
- `gofmt` applied to the three files that were not clean
  (`chaincode/revocationmgr/revocationmgr.go`, `cmd/aif/idclient.go`,
  `cmd/provision-agents/main.go`); whitespace and doc-comment layout only.
- References to the internal development workflow removed from comments and
  from `.gitignore`, which also pointed at a crypto script that does not exist
  (the network is enrolled by `scripts/network-up.sh`).
- `cmd/provision-agents` documented a `--tool-endpoints` default the flag never
  had; the comment now matches the flag.
- `tests/verify-gateway.py` states the tool server it was written against; the
  bundled `mcp-demo` does not serve those routes, and `make e2e` is the
  in-tree equivalent.
- The empty macOS `.metadata_never_index` marker is no longer tracked.

## 2026-09-08 — Review-driven corrections

Findings from a third-party review of the paper against this tree. None of these
changes an authorization decision; each exists so that a sentence in the paper is
true of the code it describes.

- **`gateway/dpop.go`** — the `ath` comparison is `subtle.ConstantTimeCompare`.
  Nothing secret is compared today: the expected value is derived from the token
  the caller itself presented. But the paper states the compare is constant-time,
  and a comparison in an authorization path should be the thing the paper says it
  is rather than a `!=` that a later call site inherits.

- **`gateway/checker.go`** — `X-Delegated-By` is stripped before proxying. The
  gateway reads it from the client as the attribution the policy's delegation rule
  checks, and it was the one client-asserted header still reaching the tool server.
  With the delegator allowlist empty, as shipped, the rule passes on its absence.

- **`chaincode/delegationchain/`**, **`policy/gateway.rego`** — two comments
  corrected. The MSP gate on `RecordDelegation` matches four sibling entry points
  across `agentregistry` and `revocationmgr`, not three; and the parameter-bound
  map is not empty in the shipped file, which carries the two bounds the measured
  deployment ran with.

## 2026-09-05 — Bind DPoP proofs to their token, fail closed on unsigned allow records, ship the measured policy

The previous entry deliberately left two defects open because both sit inside the
binary that produced the paper's §8 and re-measuring was not on the table. It is
now: the paper's own harness (the UNMS sibling repo) was run against this tree on
a full local stack — three-org Fabric, Keycloak, identity-service, gateway, and the
UNMS tool server — so both are closed here and §8 is re-measured on the binary
being published. Every result below was produced by that harness, not asserted.

- **`gateway/dpop.go`** — check 2 now verifies `ath`, the access-token hash claim
  of RFC 9449 §4.2. `cnf.jkt` binds the *token* to a key; `ath` binds the *proof*
  to that token. Without it a proof minted for one token is usable with any other
  token bound to the same key — the case `cnf.jkt` alone cannot catch, and the one
  that opens the moment a deployment issues two differently-scoped tokens to one
  key (token exchange, scope narrowing). The token hashed is read from the same
  request with the same helper check 3 uses to introspect it, so the value verified
  and the value introspected cannot diverge. A proof presented with no bearer is
  refused at check 2; it was already going to be refused at check 3, so this is
  RFC-correct and one check earlier — the only visible change is `failed_check`
  in the signed record reading `dpop` instead of `jwt` for that case.

  `dpop.go` had no unit tests at all and every pipeline test injects `mockDPoP`, so
  a green suite after this change would have proved nothing about it.
  `dpop_ath_test.go` drives the real `dpopCheck`; the case worth naming is *a proof
  for token A replayed with token B*, same key — the one `ath` adds rather than
  restates.

- **`sdk/python/`, `sdk/typescript/`** — `proof()` takes the access token and adds
  `ath` on every gateway call. The token-endpoint proof is unchanged: there is no
  access token yet to hash. Both suites assert the same fixed vector verbatim
  (`sha256("tok")`, base64url), because if the two SDKs ever disagree on `ath` one
  of them 401s at the gateway and nothing else in the system says which. The
  TypeScript `npm test` script also passed a bare directory to `node --test`, which
  Node 22+ rejects; it is a shell glob now.

- **`gateway/decision.go`, `gateway/checker.go`** — audit signing fails closed on
  the allow path. An unsigned deny record is a lost signature on an action that did
  not happen; an unsigned *allow* record is an executed action with no
  non-repudiable trace. So `emitDecision` returns the signing error, the allow path
  refuses with 503 rather than proxying, and the outcome is counted as
  `deny/audit` — never as an allow — because the Prometheus counters now record
  after signing, not before. Denies stay best-effort. The availability argument the
  old comment made ("an audit fault must not become an outage") did not survive the
  code: the signer is an in-process ECDSA over a key parsed and validated at
  startup, with no network call, no external service and no token to expire, so a
  runtime signing failure means a memory or crypto fault in a process already
  serving requests. The trade was never real. `audit_failclosed_test.go` proves an
  unsignable record 503s with the downstream never reached, and its control proves
  a signable one proceeds — so the test measures the signature, not the mocks.

- **`policy/gateway.rego`** — ships the `k8s.get_pod_logs.tailLines ∈ [1, 2000]`
  bound the measured UNMS deployment ran with. This resolves the paper's
  Appendix C.1 figure of "203 lines" that matched no commit: it was the deployed
  copy, which was this file plus that bound. Without it the release cannot
  reproduce §8.2's five parameter-bound assertions. The bound is safe only because
  `k8s.get_pod_logs` declares `tailLines` in its `required[]` on the tool server —
  `_param_within` denies an absent bounded parameter — and the comment says so.
  `policy/gateway.rego` is now 214 lines, 76 of them non-comment and non-blank;
  the six-rule conjunction under `allow` is unchanged.

- **`scripts/provision.sh`, `scripts/e2e_gateway_test.go`,
  `scripts/measure-revocation.sh`, `scripts/load-test-monitoring.py`** — all four
  spoke plain HTTP to identity-service, which the shipped compose puts behind
  control-plane mTLS, and got a bare `HTTP 400` for it. `make provision` could not
  pass its own preflight against the compose it ships with, while its Go step three
  lines later already switched to mTLS correctly. Each now uses the client material
  `gen-secrets.sh` writes to `identity-service/tls/` when it is present, and falls
  back to plain HTTP when it is not (development without mTLS). The e2e test also
  trusts the gateway's dev server certificate in `gateway/tls/` by default — the
  same script writes it — so `make e2e` passes on a fresh `make up` once
  `oauth/scripts/bootstrap-keycloak.sh` has created the three fixture clients and
  their secrets are exported as `E2E_ALLOW_SECRET`, `E2E_DENY_SCOPE_SECRET` and
  `E2E_REVOKED_SECRET` (docs/QUICKSTART.md Step 6). Without them the test hard-fails
  by design rather than reporting a zero-assertion pass.

- **`docs/`** — `dpop.go` and `decision.go` line citations re-derived;
  THREAT_MODEL's stolen-token row states what `ath` adds; ZERO_TRUST's tenet-7 row
  and activity-log row state the fail-closed allow; PROVIDER_SETUP lists an `ath`
  mismatch among the 401 causes (a hand-rolled client that minted its proof before
  refreshing its token — both SDKs mint per request and never hit it).

**Verified against the live stack.** Release suites: chaincode 11/11 (three real
peers), gateway→MCP boundary 3/3 plus one skip, `make e2e` 3/3 (allow, out-of-scope
deny, revoked deny — with `ath` proofs, through mTLS provisioning). Paper harness: preflight clean,
ledger 9/9, tool-server boundary 9 enforced / 0 failed / 2 exposed, portal auth
6/0 with the operator-password path unexercised, transitive revocation proven,
gateway 18/22 — the four failures are `rapp.list` and `k8s.get_pod_logs` reaching a
rappmanager and a Kubernetes API that exist only on the original host; the gateway
*allowed* each and the tool server returned 500, and all 21 decision records were
signed with denies naming their check. Latency, overhead, throughput and revocation
were re-measured on this binary; the figures are in the sibling harness's
`results/` and in the paper checklist.

**Deliberately not done.** No shared `jti` store, no Redis, no Fabric event
listener for cache invalidation, no signed `X-AIF-Decision` header — the last would
put verification logic in the tool server, which is the property the paper measures
the absence of. Replay resistance remains a single-instance property and is stated
as one.

**Migration required.** The gateway refuses any DPoP proof without `ath` from the
moment it restarts. Every client must be rebuilt against the updated SDKs, or carry
the equivalent change if it mints its own proofs. There is no compatibility flag: a
`DPOP_REQUIRE_ATH=false` escape hatch would be a permanent hole with a friendly name.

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
  Comment only; no rule changed, so the file's line and rule counts do not move.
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
  `make provision-reprovision` takes effect on the bridge's next request with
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
  violated the assumption its security rests on. `ports:` removed, so `mcp-demo` is reachable only
  from inside the Compose network. `make up` stays secure by default.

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
- **Experiment protocol** — the metrics and env knobs above were added to support a
  five-experiment protocol mirroring SEB's methodology (100 warm-up + 5,000 trials,
  percentiles never means, per-check attribution, explicit simulation boundary) and a
  13-class adversarial suite. The protocol document itself is not part of this
  repository.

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
3. **No experiment has been run.** The metrics and env knobs exist; no results do.
4. `scripts/load-test-monitoring.py` lacks `--warmup`/`--trials`; a prerequisite for
   Experiment 1. `measure-revocation.sh` measures one revocation, not a distribution.
5. `revocation-service` is not in `docker-compose.yml` and has **no authentication**
   on any endpoint. Experimental baseline only — never deploy it.
6. `_param_limits` ships with two worked entries — `k8s.get_pod_logs.tailLines`
   (1–2000) and `scale_service.replicas` (1–8) — as demonstrations of the mechanism,
   not a complete per-tool policy. Numeric ceilings only, and an action absent from
   the map has no parameter constraint at all.
7. Decision records go to stdout. The signature proves integrity, not availability —
   nothing collects or anchors them, so a deleted record is simply gone.
8. `revocationmgr.RevokeDelegation` and `delegationchain`'s own `Status` are now
   parallel revocation paths for delegations, not reconciled.

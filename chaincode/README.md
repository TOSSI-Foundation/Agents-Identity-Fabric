<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / chaincode

# Chaincode

This folder holds the three Go chaincodes (Fabric smart contracts) that make the ledger the record of truth for agents, delegations and revocations. `identity-service` writes to them, and the trust gateway reads them in check 4 on every uncached request. Read this page if you change a contract, deploy or upgrade chaincode, or need to know exactly what the ledger answers.

| Chaincode | Contract type | What it stores |
|---|---|---|
| `agentregistry` | `AgentRegistryContract` | One record per agent: certificate hash, role, scope, owner, status |
| `delegationchain` | `DelegationChainContract` | Delegation edges from a human or a parent agent to an agent |
| `revocationmgr` | `RevocationMgrContract` | Append-only revocation records for agents and delegation IDs |

## How a delegation chain works

A delegation edge links a grantor (`fromIdentity`) to an agent (`toAgentDID`). If `fromIdentity` starts with `did:fabric:agent:`, the grantor is a parent agent. Otherwise the grantor is a human and the edge is a chain root. The chaincode derives depth and the ceiling itself; the caller cannot set them for a child edge.

```mermaid
flowchart LR
  H["alice (human owner)"]
  A["agent A<br/>did:fabric:agent:A"]
  B["agent B<br/>did:fabric:agent:B"]
  H -- "edge d1: root<br/>depth 1, maxDepth 3<br/>scope read_invoices approve_payment" --> A
  A -- "edge d2: child<br/>depth 2 (parent depth + 1)<br/>maxDepth 3 (inherited)<br/>scope read_invoices (must be a subset)" --> B
  B -.-> R["GetChainInfo(B, 3)<br/>valid true, depth 2<br/>scope = intersection along chain<br/>expiresAt = earliest expiry"]
```

Revoking an edge writes only that edge. Descendants become invalid on their next query because `GetChainInfo` walks every ancestor and requires each one to hold an active, unexpired edge.

```mermaid
flowchart LR
  RV["RevokeDelegation(d1)"] --> D1["edge d1<br/>status revoked"]
  D1 --> QA["GetChainInfo(A)<br/>no active edge: valid false"]
  D1 --> QB["GetChainInfo(B)<br/>edge d2 still active, but<br/>parent A has no active edge:<br/>valid false"]
  QB --> GW["gateway denies A and B"]
  RA["RevokeAgent(A)"] --> RR["REVOKED_AGENT_did:fabric:agent:A<br/>(revocationmgr)"]
  RR --> GWA["gateway denies A only"]
```

`RevokeAgent` affects only the named agent: the gateway checks revocationmgr by the agent's own DID and does not consult it for ancestors. To cut off a whole subtree, revoke the delegation edge.

## At a glance

| Item | Value |
|---|---|
| Language | Go, `go 1.22` with `toolchain go1.24.1` in each `go.mod` |
| Libraries | `fabric-contract-api-go` v1.2.2, `fabric-chaincode-go` |
| Entry points | `main.go` in each folder (`contractapi.NewChaincode(...)`, `cc.Start()`) |
| Channel | `agent-trust-channel` |
| Deploy | `scripts/deploy-cc.sh` (run by `make fabric-up`), version `1.0`, sequence `1` |
| Endorsement | Channel default `MAJORITY Endorsement` (2 of 3 organizations) |
| Write gate | MSP `SecurityOrgMSP` and certificate attribute `role=system-provisioner` |
| Unit tests | `go test -count=1 ./...` in each folder: 12, 31 and 9 tests |
| Live tests | `bash tests/verify-chaincode.sh`, `bash scripts/integration-test.sh` |
| Callers | `identity-service` (writes and `GetAgent`), gateway (three reads) |

## Build and run the unit tests

Unit tests use a mock stub and a mock client identity, so they need no network. Run them per module, because each chaincode is its own Go module.

1. Run the tests for all three modules.

   ```bash
   for cc in agentregistry delegationchain revocationmgr; do
     (cd chaincode/$cc && go test -count=1 ./...)
   done
   ```

2. Count the tests in one module (optional).

   ```bash
   cd chaincode/delegationchain && go test -list . | grep -c '^Test'
   ```

| Module | Tests | Covers |
|---|---|---|
| `agentregistry` | 12 | register, duplicate, empty DID, status values, MSP and role refusals, `IsAgentActive` |
| `delegationchain` | 31 | derived depth, orphan and revoked parents, one active edge, attenuation, intersection, ceiling, expiry, transitive revocation, timezone offsets, MSP and role refusals |
| `revocationmgr` | 9 | agent and delegation revocation, status lookups, MSP and role refusals |

The unit tests call contract methods directly. They do not exercise the contract API dispatcher, real certificate attributes, or the revocation-revival, cycle and stale-depth cases described in [Known limitations](#known-limitations).

To compile a module on its own (for example to check it builds), run `go build` in its folder. The output binary is gitignored. Delete it before deploying, because `deploy-cc.sh` copies the whole folder into the `cli` container.

```bash
cd chaincode/agentregistry && go build && rm agentregistry
```

## Deploy

`make fabric-up` runs `scripts/network-up.sh`, then `scripts/deploy-cc.sh`, then `scripts/bootstrap-provisioner.sh`. See [network/README.md](../network/README.md) for the network part.

`scripts/deploy-cc.sh` does the following for each of `agentregistry`, `delegationchain` and `revocationmgr`:

1. Copies the chaincode folder into the `cli` container at `/tmp/chaincode/<name>` with `docker cp`.
2. Packages it inside `cli` as `/tmp/cc-packages/<name>_1.0.tar.gz` with label `<name>_1.0`, unless that file already exists.
3. Installs the package on `peer0` of SecurityOrg, BusinessOrg and AuditOrg, as each organization's admin. Install output is filtered, so an install error does not stop the script.
4. Reads the package ID from `queryinstalled` on the SecurityOrg peer.
5. Runs `approveformyorg` for all three organizations with `--version 1.0 --sequence 1`.
6. Runs `checkcommitreadiness`, then `commit` with endorsements from all three peers.
7. At the end, prints `querycommitted` for the channel.

The script passes no `--signature-policy` and no `--channel-config-policy`, so every chaincode uses the channel's `/Channel/Application/Endorsement` policy: `MAJORITY Endorsement`, which with three organizations means peers of two organizations must endorse each write. There is no `Init` function and no private data collection. See [Fabric endorsement policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/endorsement-policies.html).

> [!IMPORTANT]
> `scripts/deploy-cc.sh` is not re-runnable on a channel that already has the chaincode committed. `CC_VERSION="1.0"` and `CC_SEQUENCE=1` are fixed, a second `commit` at the same sequence fails, packaging is skipped when the old package file exists, and a second `docker cp` copies into the existing `/tmp/chaincode/<name>` folder instead of replacing it. Its header comment says so. Use the upgrade procedure below.

## Upgrade deployed chaincode

Fabric requires a new chaincode definition with the sequence increased by one, approved by a majority of organizations (`LifecycleEndorsement` is `MAJORITY Endorsement`), then committed. See [Fabric chaincode lifecycle](https://hyperledger-fabric.readthedocs.io/en/release-2.5/chaincode_lifecycle.html).

The role-attribute write gate (`role=system-provisioner`) was added to the source after earlier deployments. A network whose chaincode was deployed before that change still runs the old code, which checks only the MSP, until you upgrade it or rebuild the network.

Choose one route.

Route A, rebuild (loses all ledger data):

1. Stop everything and delete the network: `make down`. Read the caution in [network/README.md](../network/README.md#tear-down) first.
2. Bring it back: `make up`. This deploys the current source at sequence 1.
3. Provision agents again: `make provision`.

Route B, upgrade in place (keeps ledger data):

1. Delete the local build outputs so they are not copied into the package.

   ```bash
   rm -f chaincode/agentregistry/agentregistry chaincode/delegationchain/delegationchain chaincode/revocationmgr/revocationmgr
   ```

2. Clear the copies that the last run left in the `cli` container.

   ```bash
   docker exec cli rm -rf /tmp/chaincode /tmp/cc-packages
   ```

3. In `scripts/deploy-cc.sh`, set `CC_VERSION` to a new value (for example `"1.1"`) and `CC_SEQUENCE` to the committed sequence plus one (for example `2`). Changing the version gives the package a new label, so `queryinstalled` finds the new package and not the old one.
4. Run the deployment.

   ```bash
   bash scripts/deploy-cc.sh
   ```

5. Confirm the result with the live suite: `bash tests/verify-chaincode.sh`.
6. Before the next rebuild from scratch (`make down`, `make up`), set `CC_VERSION` back to `"1.0"` and `CC_SEQUENCE` back to `1`, because a new channel starts at sequence 1.

The script upgrades all three chaincodes at once. Upgrading an unchanged chaincode is harmless.

## Contract API

Function names are unqualified: `DelegationChainContract:GetChainInfo` and `GetChainInfo` both work, because each chaincode has a single contract. Integer arguments are passed as decimal strings. A function that returns only an error returns an empty payload on success; `int` and `bool` results are returned as text (`"2"`, `"true"`); struct results are JSON.

"Write gate" below means: the caller's MSP ID must be `SecurityOrgMSP`, then the caller's certificate must carry the attribute `role` with value `system-provisioner`. Argument validation runs before the gate, and the MSP check runs before the role check. "Any organization" means any identity the channel allows to send proposals (an admin or client of SecurityOrg, BusinessOrg or AuditOrg, under Fabric's default ACLs, since `network/configtx.yaml` defines none).

### agentregistry

| Function | R/W | Who may call | Arguments | Returns | Errors |
|---|---|---|---|---|---|
| `RegisterAgent` | W | Write gate | `did`, `certHash`, `role`, `scope` (space separated), `owner` (human subject) | nothing | any argument empty; `only SecurityOrgMSP may register agents, got <msp>`; `only the system-provisioner identity may register agents: ...`; `agent already registered: <did>` |
| `GetAgent` | R | Any organization | `did` | `Agent` JSON | `did must not be empty`; `agent <did> not found` |
| `UpdateAgentStatus` | W | Write gate | `did`, `status` (`active`, `suspended` or `revoked`) | nothing | `invalid status "<s>": valid values are active, suspended, revoked`; `only SecurityOrgMSP may update agent status, got <msp>`; `only the system-provisioner identity may update agent status: ...`; `agent <did> not found` |
| `IsAgentActive` | R | Any organization | `did` | `true` or `false` | read or decode errors only; an unknown DID returns `false` |

`RegisterAgent` does not validate the DID format and sets `status` to `active`. `UpdateAgentStatus` has no transition rules: `revoked` can be set back to `active`. Timestamps (`registeredAt`, `updatedAt`) come from the transaction timestamp, in UTC with second precision.

### revocationmgr

| Function | R/W | Who may call | Arguments | Returns | Errors |
|---|---|---|---|---|---|
| `RevokeAgent` | W | Write gate | `did`, `reason` | nothing | `did must not be empty`; `reason must not be empty`; `only SecurityOrgMSP may revoke agents, got <msp>`; `only the system-provisioner identity may revoke agents: ...`; `agent <did> already revoked` |
| `RevokeDelegation` | W | Write gate | `delegationID`, `reason` | nothing | `delegationID must not be empty`; `reason must not be empty`; `only SecurityOrgMSP may revoke delegations, got <msp>`; `only the system-provisioner identity may revoke delegations: ...`; `delegation <id> already revoked` |
| `CheckRevocationStatus` | R | Any organization | `targetID` | `true` if an agent or delegation record exists for it, else `false` | `targetID must not be empty` |

No function removes or reverses a revocation record. `RevokeAgent` does not check that the agent exists in `agentregistry`. `revocationmgr.RevokeDelegation` writes only a record in `revocationmgr`; it does not change the edge in `delegationchain`, and `delegationchain` never reads it. To invalidate a chain, use `delegationchain.RevokeDelegation`.

### delegationchain

| Function | R/W | Who may call | Arguments | Returns | Errors |
|---|---|---|---|---|---|
| `RecordDelegation` | W | Write gate | `id`, `fromIdentity`, `toAgentDID`, `maxDepth` (int), `scope` (space separated), `issuedAt`, `expiresAt` (RFC 3339) | derived depth (int) | see the ordered checks below |
| `RevokeDelegation` | W | Write gate | `id`, `reason` | nothing | `id must not be empty`; `reason must not be empty`; `only SecurityOrgMSP may revoke delegations, got <msp>`; `only the system-provisioner identity may revoke delegations: ...`; `delegation <id> not found`; `delegation <id> already revoked` |
| `ValidateChain` | R | Any organization | `agentDID`, `maxAllowedDepth` (int, at least 1) | `true` or `false` | `agentDID must not be empty`; `maxAllowedDepth must be >= 1, got <n>`; `delegation chain for <did> exceeds <n> hops; possible cycle` |
| `GetChainInfo` | R | Any organization | `agentDID`, `maxAllowedDepth` (int, at least 1) | `ChainInfo` JSON | same as `ValidateChain` |

`ChainInfo` has four fields: `valid`, `depth`, `expiresAt` (the earliest expiry along the chain) and `scope` (the intersection of scopes along the chain). An invalid result is `{"valid":false,"depth":0,"expiresAt":"","scope":[]}`.

`RecordDelegation` runs these checks in order and stops at the first failure:

1. `id`, `fromIdentity`, `toAgentDID`, `issuedAt` and `expiresAt` must be non-empty.
2. `expiresAt` must parse as RFC 3339 (`expiresAt "<v>" is not RFC3339: ...`). `issuedAt` is stored as given and not parsed. An `expiresAt` in the past is accepted.
3. `fromIdentity` must differ from `toAgentDID` (`self-delegation is not permitted: <did>`).
4. Write gate (`only SecurityOrgMSP may record delegations, got <msp>`, then `only the system-provisioner identity may record delegations: ...`).
5. `id` must never have been used, even by a revoked edge (`delegation id already used: <id>`).
6. `toAgentDID` must not already hold an active, unexpired edge (`agent <did> already holds an active delegation (<id>); revoke it before re-delegating`).
7. If `fromIdentity` starts with `did:fabric:agent:` (exact, case sensitive), the parent must hold an active, unexpired edge (`parent agent <did> holds no valid delegation; cannot delegate to <did>`), and every scope token must be in the parent's scope (`scope [...] exceeds parent <did> scope [...]; delegation may only attenuate`). Depth becomes the parent's depth plus one and the ceiling becomes the parent's `maxDepth`; the `maxDepth` argument is ignored.
8. Otherwise (human root), `maxDepth` must be at least 1 (`maxDepth must be >= 1 for a root delegation, got <n>`), and depth is 1.
9. Depth must not exceed the ceiling (`derived depth <d> exceeds chain ceiling <c>`).

## World-state keys

Each chaincode has its own namespace, so the same key string in two chaincodes does not collide.

| Chaincode | Key | Value |
|---|---|---|
| `agentregistry` | `AGENT_<did>` | `Agent` JSON: `did`, `certHash`, `role`, `scope`, `owner`, `status`, `registeredAt`, `updatedAt` |
| `revocationmgr` | `REVOKED_AGENT_<did>` | `RevocationRecord` JSON: `type` (`agent`), `targetId`, `revokedAt`, `reason` |
| `revocationmgr` | `REVOKED_DELEG_<delegationID>` | `RevocationRecord` JSON with `type` `delegation` |
| `delegationchain` | `DELEG_<id>` | `DelegationEdge` JSON: `id`, `fromIdentity`, `toAgentDID`, `depth`, `maxDepth`, `scope` (array), `issuedAt`, `expiresAt`, `status` (`active` or `revoked`) |
| `delegationchain` | composite key `toAgent~id` over (`toAgentDID`, `id`) | one byte `0x00`; an index used to find an agent's edges. Entries are never removed. |

No chaincode deletes state, emits events, calls another chaincode, or uses private data.

## Delegation invariants

These hold for every edge written by `RecordDelegation`:

- **Derived depth.** A root edge has depth 1. A child edge has its parent's depth plus one. The caller never supplies depth.
- **Inherited ceiling.** A root edge's ceiling is the caller's `maxDepth`. A child inherits its parent's ceiling and cannot raise it. An edge whose depth would exceed the ceiling is refused.
- **Attenuation.** A child's scope must be a subset of its parent's scope at mint time. At query time the effective scope is intersected again along the whole chain.
- **One active edge per agent.** An agent can hold at most one active, unexpired edge. Revoked or expired edges do not block a new one.
- **Unique IDs.** An edge ID is never reused, across all agents.
- **Transaction time.** All time comparisons use the transaction timestamp, which is the same on every endorsing peer. The chaincode never reads the wall clock. The submitting client chooses that timestamp.
- **Transitive revocation and expiry.** `GetChainInfo` and `ValidateChain` require every ancestor edge to be active and unexpired, report the earliest expiry along the chain, and fail closed on a missing, revoked, expired or unparseable ancestor.

## What the gateway and identity-service call

The trust gateway runs three Evaluate (read-only) calls in check 4, pinned with `WithEndorsingOrganizations(MSP_ID)` to its own organization's peer (`MSP_ID` defaults to `SecurityOrgMSP` in `gateway/config.go`). It uses the provisioner certificate as its Fabric identity.

| Order | Call | Gateway denies when |
|---|---|---|
| 1 | `agentregistry.GetAgent(agentDID)` | error, or `status` is not `active` |
| 2 | `revocationmgr.CheckRevocationStatus(agentDID)` | error, or `true` |
| 3 | `delegationchain.GetChainInfo(agentDID, "3")` | error, `valid` false, empty `scope`, or `depth` above 3 |

The `3` is `MaxDelegationDepth` in `gateway/config.go`, compiled in with no environment variable. A successful result is cached for `HLF_CACHE_TTL` (default 25 s), so a revocation can take up to that long to reach the gateway after it commits. See [gateway/README.md](../gateway/README.md).

`identity-service` submits `RegisterAgent`, `UpdateAgentStatus`, `RecordDelegation` and `RevokeAgent`, and evaluates `GetAgent`. Its agent revoke route (`POST /agents/{id}/revoke`) calls `revocationmgr.RevokeAgent` and then `agentregistry.UpdateAgentStatus(did, "revoked")`. It exposes no route that calls either `RevokeDelegation`. Nothing in the services calls `ValidateChain` or `IsAgentActive`; only the live test scripts do. See [identity-service/README.md](../identity-service/README.md).

## Known limitations

These behaviors follow from the current code. The gateway fails closed in each case where the chaincode returns an error.

- **Re-delegating a revoked parent revives its descendants.** A child edge stores only the parent's identity, not the parent's edge ID. If A's edge is revoked, B (delegated by A) is invalid; if A then receives a new active edge, B resolves as valid again. To remove B for good, revoke B's own edge too.
- **Revoke plus re-delegate can create a cycle.** After revoking A's edge, a descendant of A can delegate back to A, because the checks look only at currently active edges. Resolving a chain that contains the cycle returns the error `delegation chain for <did> exceeds <n> hops; possible cycle`, so the gateway denies those agents.
- **Reported depth is the depth stored at mint time.** `GetChainInfo` returns the agent's own stored `depth`, not the number of hops it walked. After a revoke and re-delegate higher in the chain, the walk can be longer than the reported depth. The walk itself is bounded only by the `maxAllowedDepth` the caller passes (at most `maxAllowedDepth + 1` parent lookups before the error), not by the edge's stored ceiling.
- **An agent whose chain is dead can still mint children** if its own edge is still active, because `RecordDelegation` checks only the parent's own edge. Those children resolve as invalid.
- **Root detection is by prefix.** Any `fromIdentity` without the exact prefix `did:fabric:agent:` is treated as a human root. An empty scope at the root is accepted (the gateway denies an empty effective scope, and `identity-service` rejects an empty scope).
- **Status can be reversed.** `UpdateAgentStatus` can set `revoked` back to `active`. A `revocationmgr` record cannot be removed, and the gateway denies on it regardless of status.
- **Only the MSP ID and the `role` attribute are checked.** The `org` and `can_register` attributes on the provisioner certificate are not checked by the chaincode. The chaincode cannot tell which service holds the provisioner key.

For the trust assumptions around the provisioner key and the ledger, see [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md#1-trusted-components).

## Live test suites

Both suites need the network up, the chaincode deployed from the current source, and `scripts/bootstrap-provisioner.sh` run, because they write as `system-provisioner` through the `cli` container.

| Command | Checks | Re-runnable | Leaves on the ledger |
|---|---|---|---|
| `bash tests/verify-chaincode.sh` | 13 assertions: derived depth, orphan parent, attenuation, one active edge, intersected scope, transitive revocation, BusinessOrg refusal, SecurityOrg admin (no role) refusal, same answer from two peers | Yes, IDs carry a random suffix (a repeated suffix fails the first checks) | two edges and one revocation per run |
| `bash scripts/integration-test.sh` | 7 tests: register, get, active, record delegation, validate, revoke agent, revocation status | No, IDs are fixed (`did:fabric:test-agent-001`, `deleg-001`), so a second run on the same ledger fails | one agent, one edge, one revocation |

`scripts/integration-test.sh` uses an edge that expires on 2027-06-19, so its validate test fails after that date. `tests/verify-chaincode.sh` sends writes to two peers and needs GNU `date`. See [tests/README.md](../tests/README.md) and [scripts/README.md](../scripts/README.md).

## Change it for your deployment

### Allow longer delegation chains

No chaincode change or redeploy is needed. The chaincode has no depth constant: the root edge's `maxDepth` sets the ceiling for its chain, and the reader passes `maxAllowedDepth`.

1. Gateway ceiling: set `MaxDelegationDepth` in `gateway/config.go` to the new length, then rebuild and restart the gateway (`docker compose up -d --build gateway`). Optionally set `_default_max_depth` in `policy/gateway.rego` to match (the gateway always sends its own value, so the default is used only if it does not). Update the gateway tests that assume 3.
2. Root edge ceiling: set `max_delegation_depth` in the agent manifests that should sub-delegate deeper, then re-provision them (`make provision-reprovision`). A root edge's ceiling is fixed when it is minted, and a second active edge is refused, so existing agents need a new edge. See [agents/README.md](../agents/README.md).

If you forget step 2, chains stay limited by their old ceilings. If you forget step 1, the gateway still denies any agent with a reported depth above 3. Each extra hop adds one index scan per query.

### Move write authority to another organization or identity

The organization and identity are hard-coded. Change all of these together:

1. Chaincode: the MSP literal `"SecurityOrgMSP"` and the role literal `"system-provisioner"`, with their error messages, in six functions: `RegisterAgent` and `UpdateAgentStatus` (`agentregistry.go`), `RevokeAgent` and `RevokeDelegation` (`revocationmgr.go`), `RecordDelegation` and `RevokeDelegation` (`delegationchain.go`).
2. Unit tests: the default role in `newMockCtx` and the `SecurityOrgMSP` and `system-provisioner` assertions in all three `*_test.go` files. Run the unit tests.
3. `scripts/bootstrap-provisioner.sh`: the CA TLS path, the registrar home and admin MSP (`securityorg.example.com`), `--caname ca-securityorg`, the enroll URL (`localhost:7054`), `--id.name system-provisioner`, the attribute `--id.attrs "role=system-provisioner:ecert,..."`, the provisioner home under `users/`, and the source of the NodeOU `config.yaml`.
4. `docker-compose.yml`: `identity-service` `MSP_ID`, `CA_URL`, `CA_NAME`, `CA_ADMIN_SECRET`, the CA and peer TLS mounts and `PEER_ENDPOINT`; the gateway `MSP_ID` (not set in compose, so the `SecurityOrgMSP` default in `gateway/config.go` applies), `PEER_ENDPOINT` and `FABRIC_CA_ROOT_CERT` mount if agents move to another CA; `MCP_ALLOWED_CLIENT_CN` for `mcp-demo`, which must equal the new provisioner certificate's Common Name.
5. Defaults in code: `MSP_ID` in `identity-service/config.go` and `gateway/config.go`.
6. Live tests: the provisioner MSP path in `tests/verify-chaincode.sh` and `scripts/integration-test.sh` (they rely on the `cli` default `CORE_PEER_LOCALMSPID=SecurityOrgMSP`), and the expected refusal texts in `tests/verify-chaincode.sh`.
7. Deploy with the upgrade procedure above (Route B) or rebuild (Route A), then run `make provision` or restart the app tier (`make app-up`).

The control-plane client certificate Common Name `system-provisioner` (`IDENTITY_WRITE_CNS` and related settings) comes from a separate development CA and needs to change only if you rename that Common Name. If you change the chaincode but not the provisioner certificate, every write is refused. If you change the certificate but not the chaincode, the same happens.

### Add a chaincode-level endorsement policy

By default every chaincode follows the channel `Endorsement` policy. To give the chaincodes their own policy:

1. In `scripts/deploy-cc.sh`, add the same flag to `approveformyorg`, `checkcommitreadiness` and `commit`, because every organization must approve an identical definition. For example, SecurityOrg plus one other organization:

   ```bash
   --signature-policy "AND('SecurityOrgMSP.peer', OR('BusinessOrgMSP.peer','AuditOrgMSP.peer'))"
   ```

2. On a running network, keep `CC_VERSION` and raise `CC_SEQUENCE` by one (the version needs to change only when the code changes). Remove the source copies with `docker exec cli rm -rf /tmp/chaincode`, keep `/tmp/cc-packages` so the same package is reused, and run `bash scripts/deploy-cc.sh`. On a new network, keep sequence 1.
3. Make sure clients collect enough endorsements. The gateway and `identity-service` use the Fabric Gateway service, which plans endorsements for you. `tests/verify-chaincode.sh` sends writes to SecurityOrg and BusinessOrg peers only; add the AuditOrg peer if your policy needs it.

A policy that names a specific organization makes every write, including revocation, unavailable while that organization's peer is down. A policy that lists organizations must be edited when organizations join or leave. To change the channel-wide default instead, see [network/README.md](../network/README.md#change-the-endorsement-policy).

## Troubleshooting

<details><summary>A write fails with "only SecurityOrgMSP may ..."</summary>

The caller's MSP ID is not `SecurityOrgMSP`. Submit as the `system-provisioner` identity, which `identity-service` uses from `identity-service/keystore/`. In the `cli` container, set `CORE_PEER_MSPCONFIGPATH` to `.../users/system-provisioner@securityorg.example.com/msp` and keep `CORE_PEER_LOCALMSPID=SecurityOrgMSP`.

</details>

<details><summary>A write fails with "only the system-provisioner identity may ..."</summary>

The caller is in SecurityOrg but its certificate lacks `role=system-provisioner` (for example the SecurityOrg admin, or an agent certificate). Use the provisioner certificate from `scripts/bootstrap-provisioner.sh`. If the attribute is missing from that certificate, re-run the enrollment as described in [network/README.md](../network/README.md#change-the-ca-admin-password-and-the-provisioner-secret).

</details>

<details><summary>Agents that were denied after a revocation are allowed again</summary>

An ancestor agent received a new delegation edge, which revives descendants that still hold active edges (see [Known limitations](#known-limitations)). Revoke the descendants' own edges with `delegationchain.RevokeDelegation`, or revoke the agents with `RevokeAgent`.

</details>

<details><summary>GetChainInfo returns "exceeds N hops; possible cycle"</summary>

Either the chain contains a cycle created by revoke and re-delegate, or it is longer than the `maxAllowedDepth` you passed. The gateway denies the agent in both cases. Revoke the edges that form the cycle and mint a new chain from a human root.

</details>

<details><summary>deploy-cc.sh fails on a second run</summary>

The chaincode is already committed at sequence 1, or old copies exist in `/tmp/chaincode` inside `cli`. Follow [Upgrade deployed chaincode](#upgrade-deployed-chaincode).

</details>

<details><summary>tests/verify-chaincode.sh or integration-test.sh cannot find the provisioner MSP</summary>

`scripts/bootstrap-provisioner.sh` has not run on this network, so `users/system-provisioner@securityorg.example.com/msp` does not exist. Run `bash scripts/bootstrap-provisioner.sh` (or `make fabric-up` on a new network).

</details>

## Related

- [network/README.md](../network/README.md): the Fabric network, policies, identities and lifecycle scripts
- [gateway/README.md](../gateway/README.md): check 4 and the ledger cache
- [identity-service/README.md](../identity-service/README.md): the API that writes to the ledger
- [agents/README.md](../agents/README.md): manifests and `max_delegation_depth`
- [tests/README.md](../tests/README.md) and [scripts/README.md](../scripts/README.md): live suites and scripts
- [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md): trust assumptions
- [Fabric chaincode lifecycle](https://hyperledger-fabric.readthedocs.io/en/release-2.5/chaincode_lifecycle.html) and [endorsement policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/endorsement-policies.html)

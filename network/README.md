<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / network

# Network

This folder defines the development Hyperledger Fabric network that stores AIF's ledger: three application organizations with one peer each, a single-node Raft orderer, three Fabric CAs and a `cli` tools container. The scripts in [`scripts/`](../scripts/README.md) generate the crypto material, start the containers, create the channel and deploy the chaincode. Read this page if you bring the network up or down, or change organizations, policies, ports, passwords or names.

This network is a development setup. It runs one orderer (no fault tolerance), publishes every Fabric port on all host interfaces, uses fixed development passwords, and mounts the Docker socket (root-equivalent access to the host) into the three peers and `cli`. Do not use it as shipped for production.

```mermaid
flowchart LR
  subgraph FT["Docker network fabric_test"]
    O["orderer.example.com<br/>OrdererMSP, :7050"]
    subgraph SO["SecurityOrg"]
      P1["peer0.securityorg.example.com<br/>:7051"]
      C1["ca_securityorg<br/>:7054"]
    end
    subgraph BO["BusinessOrg"]
      P2["peer0.businessorg.example.com<br/>:9051"]
      C2["ca_businessorg<br/>:8054"]
    end
    subgraph AO["AuditOrg"]
      P3["peer0.auditorg.example.com<br/>:11051"]
      C3["ca_auditorg<br/>:9054"]
    end
    CLI["cli<br/>(fabric-tools)"]
  end
  P1 & P2 & P3 --> O
  CLI --> P1 & P2 & P3
  IS["identity-service"] --> P1
  IS --> C1
  GW["gateway"] --> P1
  PR["prometheus<br/>(monitoring profile)"] -.-> O
```

`identity-service` and `gateway` join `fabric_test` and talk to `peer0.securityorg.example.com:7051`; `identity-service` also registers and enrolls agents at `ca.securityorg.example.com:7054`. Prometheus (profile `monitoring`) joins `fabric_test` to scrape the orderer and peer operations ports. `keycloak`, `mcp-demo` and `grafana` are not on `fabric_test`.

## At a glance

| Item | Value |
|---|---|
| Fabric images | `hyperledger/fabric-peer`, `fabric-orderer`, `fabric-tools` at `2.5.16`; `hyperledger/fabric-ca` at `1.5.21` |
| Organizations | SecurityOrg (`SecurityOrgMSP`), BusinessOrg (`BusinessOrgMSP`), AuditOrg (`AuditOrgMSP`), OrdererOrg (`OrdererMSP`) |
| Channel | `agent-trust-channel`, created through the legacy system channel `system-channel` |
| Ordering | `etcdraft` with one consenter |
| Endorsement | `MAJORITY Endorsement` (2 of 3 organizations) |
| State database | LevelDB (`goleveldb`) |
| Bring up | `make fabric-up` (network, chaincode, provisioner) |
| Status | `make status` or `bash scripts/network-status.sh` |
| Tear down | `make down` |
| Host tools needed | Docker with Compose, `fabric-ca-client`, `configtxgen` (the Makefile adds `$HOME/fabric-tools/bin` to `PATH`) |

## Ports

Host port equals container port. All ports below are published on all host interfaces (`"7050:7050"` style mappings in the compose files), not only on loopback. On any machine other than a single-user development box, block them with a host firewall and allow only what the app tier needs.

| Port | Service | Protocol | Purpose |
|---|---|---|---|
| 7050 | `orderer.example.com` | gRPC, TLS | ordering |
| 9443 | `orderer.example.com` | HTTP, no TLS | operations: `/healthz`, `/metrics` |
| 7051 | `peer0.securityorg.example.com` | gRPC, TLS | peer and Fabric Gateway service |
| 9444 | `peer0.securityorg.example.com` | HTTP, no TLS | operations |
| 9051 | `peer0.businessorg.example.com` | gRPC, TLS | peer |
| 9445 | `peer0.businessorg.example.com` | HTTP, no TLS | operations |
| 11051 | `peer0.auditorg.example.com` | gRPC, TLS | peer |
| 9446 | `peer0.auditorg.example.com` | HTTP, no TLS | operations |
| 7054 | `ca_securityorg` | HTTPS | CA API (`ca-securityorg`) |
| 17054 | `ca_securityorg` | HTTP | CA operations |
| 8054 | `ca_businessorg` | HTTPS | CA API (`ca-businessorg`) |
| 18054 | `ca_businessorg` | HTTP | CA operations |
| 9054 | `ca_auditorg` | HTTPS | CA API (`ca-auditorg`) |
| 19054 | `ca_auditorg` | HTTP | CA operations |

Chaincode ports 7052, 9052 and 11052 are used inside `fabric_test` only. The `cli` container publishes nothing. Container names are fixed (`container_name`), so two copies of this network cannot run on one host.

## Files

| Path | Tracked | What it is |
|---|---|---|
| `configtx.yaml` | yes | Organizations, policies, capabilities (`V2_0`), orderer settings, profiles `AgentTrustGenesis` and `AgentTrustChannel` |
| `docker-compose-ca.yml` | yes | The three CA servers and volumes `ca_securityorg`, `ca_businessorg`, `ca_auditorg` |
| `docker-compose-net.yml` | yes | Orderer, three peers, `cli`, network `fabric_test`, one named volume per node |
| `peercfg/core.yaml` | yes | Peer configuration read only by the `cli` container (it sets `FABRIC_CFG_PATH=/etc/hyperledger/peercfg`). The running peers use the `core.yaml` in their image plus the `CORE_*` variables in `docker-compose-net.yml`. |
| `VERSIONS.md` | yes | Image and binary versions. `scripts/install-prereqs.sh` reads the fabric-peer and fabric-ca rows, so keep their table format. |
| `organizations/` | no (gitignored) | Generated: `fabric-ca/<org>/` (CA home, root certificate, TLS certificate, registry database), `peerOrganizations/`, `ordererOrganizations/` (MSPs, TLS files, admin and provisioner identities) |
| `system-genesis-block/` | no (gitignored) | Generated: `genesis.block` for the orderer |
| `channel-artifacts/` | no (gitignored) | Generated: `agent-trust-channel.tx`, the channel block, `<Org>MSPanchors.tx` files |
| `.env` | no (gitignored) | Optional, host-local; for example `COMPOSE_PROJECT_NAME=...` |

`scripts/network-up.sh` deletes and regenerates `organizations/peerOrganizations`, `organizations/ordererOrganizations` and `organizations/fabric-ca`. `scripts/network-down.sh` deletes those three plus `system-genesis-block/` and `channel-artifacts/`. Neither touches `identity-service/keystore/` or `identity-service/wallet/`.

The `cli` container bind-mounts `organizations/`, `channel-artifacts/`, `peercfg/` and `../chaincode`. The peers mount only their own MSP and TLS folders.

## Identities and development passwords

Every secret below is a development default committed to the repository. Replace them before any shared or non-development use (see [Change the CA admin password and the provisioner secret](#change-the-ca-admin-password-and-the-provisioner-secret)).

| Identity | CA | Type | Password | Set in |
|---|---|---|---|---|
| `admin` (CA bootstrap admin) | all three CAs | registrar | `adminpw` | `network/docker-compose-ca.yml` (`-b admin:adminpw`, three times); `scripts/network-up.sh` (four enroll URLs); `docker-compose.yml` (`identity-service` `CA_ADMIN_SECRET`); `identity-service/config.go` (default of `CA_ADMIN_SECRET`); user name `admin` in `identity-service/ca.go` |
| `peer0` | each organization's CA | `peer` | `peer0pw` | `scripts/network-up.sh` |
| `securityorgadmin`, `businessorgadmin`, `auditorgadmin` | own organization's CA | `admin` | `securityorgadminpw`, `businessorgadminpw`, `auditorgadminpw` | `scripts/network-up.sh` |
| `orderer` | `ca-securityorg` | `orderer` | `ordererpw` | `scripts/network-up.sh` |
| `ordereradmin` | `ca-securityorg` | `admin` | `ordereradminpw` | `scripts/network-up.sh` |
| `system-provisioner` | `ca-securityorg` | `client` | `provisionerpw` (default of `PROVISIONER_CA_SECRET`) | `scripts/bootstrap-provisioner.sh` |

- The organization admins are enrolled to `organizations/peerOrganizations/<org>.example.com/users/Admin@<org>.example.com/msp` and the orderer admin to `organizations/ordererOrganizations/example.com/users/Admin@example.com/msp`.
- The orderer organization is enrolled from the SecurityOrg CA, so the SecurityOrg CA is also the root of trust for `OrdererMSP`.
- Each MSP gets a NodeOU `config.yaml` that maps the CA identity type to the `client`, `peer`, `admin` and `orderer` roles used in the policies.
- `system-provisioner` is registered with the attributes `role=system-provisioner:ecert,org=SecurityOrg:ecert,can_register=true:ecert`, so `role=system-provisioner` is written into its enrollment certificate. The chaincode write gate checks that attribute (see [chaincode/README.md](../chaincode/README.md)). Its MSP is at `organizations/peerOrganizations/securityorg.example.com/users/system-provisioner@securityorg.example.com/msp`, and its certificate and key are copied to `identity-service/keystore/provisioner-cert.pem` and `provisioner-key.pem`, which `identity-service`, `gateway` and `mcp-demo` mount.

## Policies

All policies are in `configtx.yaml`. In plain words:

| Scope | Policy | Meaning |
|---|---|---|
| Each application org | `Readers` | an admin, peer or client of that organization |
| Each application org | `Writers` | an admin or client of that organization (peers cannot send proposals) |
| Each application org | `Admins` | an admin of that organization |
| Each application org | `Endorsement` | a peer of that organization |
| OrdererOrg | `Readers`, `Writers` | any member of `OrdererMSP` |
| OrdererOrg | `Admins` | an admin of `OrdererMSP` |
| Channel, Application, Orderer | `Readers`, `Writers` | any one organization's `Readers` or `Writers` policy |
| Channel, Application, Orderer | `Admins` | a majority of the organizations' `Admins` policies |
| Application | `Endorsement` | `MAJORITY Endorsement`: peers of a majority of organizations must endorse a transaction |
| Application | `LifecycleEndorsement` | `MAJORITY Endorsement`: a majority of organizations must approve a chaincode definition |
| Orderer | `BlockValidation` | any orderer-group writer signs blocks |

There is no `ACLs` section, so Fabric's default ACLs apply. See [Fabric policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/policies/policies.html) and [channel policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/create_channel/channel_policies.html).

What `MAJORITY` means with three organizations: two of the three. `scripts/deploy-cc.sh` sets no chaincode policy, so every chaincode uses the channel `Endorsement` policy, and every write needs matching endorsements from peers of two different organizations. If you add a fourth organization, the majority becomes three of four.

What it prevents: one organization alone, including SecurityOrg, cannot commit a valid state change, even by running modified chaincode on its own peer.

What it does not prevent:

- It says nothing about who submits the transaction. The chaincode restricts writers (MSP `SecurityOrgMSP` and attribute `role=system-provisioner`); honest peers of two organizations endorse any write made with the provisioner key.
- Two organizations acting together can commit any write, and can approve and commit a new chaincode definition without the third.
- Reads are not endorsed. An Evaluate call runs on one peer. The gateway sends its three check 4 reads to its own organization's peer, so that one peer's answer is trusted.
- Availability: if peers of two organizations are unreachable, no write commits, including revocations.
- Ordering: the single orderer can delay or drop transactions, and one Raft consenter tolerates no failures. See [the ordering service](https://hyperledger-fabric.readthedocs.io/en/release-2.5/orderer/ordering_service.html).

## Bring up

1. Install the prerequisites once: `make setup` (see [docs/QUICKSTART.md](../docs/QUICKSTART.md)). The network scripts need `docker`, Compose (`docker-compose` or `docker compose`), `fabric-ca-client` and `configtxgen` on `PATH`.
2. Make sure the ports in [Ports](#ports) are free and no other container uses the fixed names.
3. Start the network, deploy the chaincode and enroll the provisioner.

   ```bash
   make fabric-up
   ```

   This runs, in order:

   | Step | Script | What it does |
   |---|---|---|
   | 1 | `scripts/network-up.sh` | Deletes old crypto, starts the CAs, enrolls the CA admins, registers and enrolls `peer0`, org admins, `orderer` and `ordereradmin`, writes NodeOU `config.yaml` files, runs `configtxgen` for the genesis block, channel transaction and anchor peer updates, starts the orderer, peers and `cli`, then calls `scripts/create-channel.sh` |
   | 1a | `scripts/create-channel.sh` | Copies `peercfg/core.yaml` into `cli`, creates `agent-trust-channel`, joins all three peers, and submits the three anchor peer updates |
   | 2 | `scripts/deploy-cc.sh` | Packages, installs, approves and commits the three chaincodes (see [chaincode/README.md](../chaincode/README.md#deploy)) |
   | 3 | `scripts/bootstrap-provisioner.sh` | Registers and enrolls `system-provisioner` and copies its certificate and key to `identity-service/keystore/` |

4. Check the network.

   ```bash
   bash scripts/network-status.sh
   ```

   It checks that the eight containers run, that each organization's peer lists `agent-trust-channel`, and queries `http://localhost:9443` to `9446` `/healthz`. It exits 0 only when the container and channel checks pass.

5. Start the application tier with `make app-up` (or use `make up` for both). The app compose file declares `fabric_test` as an external network, so it must exist first.

Do not run `make fabric-up` or `scripts/network-up.sh` again on a running network. The script deletes the CA home folders while the CA containers still use them, and `scripts/deploy-cc.sh` cannot commit the same sequence twice. Tear down first.

## Tear down

> [!CAUTION]
> `make down` and `scripts/network-down.sh` force-remove every Docker image whose name starts with `dev-peer` on the host (`docker rmi -f`), including chaincode images that belong to other Fabric projects. On a shared host, back up or retag those images before tearing down.

```bash
make down
```

`make down` runs `scripts/down.sh` (the application tier) and then `scripts/network-down.sh`, with all network-down errors hidden. `scripts/network-down.sh` does this:

1. `down --volumes --remove-orphans` for `docker-compose-net.yml`, then for `docker-compose-ca.yml`.
2. Deletes `organizations/peerOrganizations`, `organizations/ordererOrganizations`, `organizations/fabric-ca`, `system-genesis-block/` and `channel-artifacts/` (after fixing file ownership with a helper container).
3. Runs `docker rmi -f` on every image whose repository starts with `dev-peer`, host-wide.
4. Removes the `fabric_test` network. This fails silently while any container, such as Prometheus, is still attached.

All ledger data, CA registries and certificates are gone afterwards. After `make up`, provision agents again with `make provision`.

`make clean` and `make clean-hard` run `scripts/clean-all.sh`, which also removes Docker volumes by name pattern.

> [!WARNING]
> `scripts/clean-all.sh` removes every volume named `network_ca_*`, `network_orderer.*` or `network_peer0.*`. Those are the names this network's volumes get when the Compose project name defaults to the folder name `network`, which is also the default for any other Fabric project kept in a folder named `network` on the same host. If you set `COMPOSE_PROJECT_NAME` (in the shell or `network/.env`), this network's volumes are named after that project and the pattern misses them while still matching the other project's volumes. Check `docker volume ls` before running `make clean` on a shared host.

## Change it for your deployment

Most changes below are applied by a full rebuild: `make down`, then `make up`, then `make provision`. The rebuild recreates the ledger, CA registries and all certificates, so existing agent bundles stop working. Where Fabric supports a change on a live channel, the step lists it, but this repository has no tooling for channel configuration updates.

### Add a fourth organization

Example values: `NewOrg`, MSP `NewOrgMSP`, domain `neworg.example.com`, peer port 13051, chaincode port 13052, peer operations 9447, CA port 10054, CA operations 20054.

1. `network/configtx.yaml`: copy the `&AuditOrg` block as `&NewOrg`, with `Name` and `ID` `NewOrgMSP`, `MSPDir: ./organizations/peerOrganizations/neworg.example.com/msp`, the four policies using `NewOrgMSP`, and anchor peer `peer0.neworg.example.com` port 13051. Add `- *NewOrg` to the consortium in `AgentTrustGenesis` and to the application organizations in `AgentTrustChannel`.
2. `network/docker-compose-ca.yml`: add volume `ca_neworg` and a `ca_neworg` service copied from `ca_auditorg`, with `FABRIC_CA_SERVER_CA_NAME=ca-neworg`, `FABRIC_CA_SERVER_PORT=10054`, CSR hosts `ca.neworg.example.com,ca_neworg,localhost,127.0.0.1`, operations `0.0.0.0:20054`, ports 10054 and 20054, bind mount `./organizations/fabric-ca/neworg`, and healthcheck URL `https://localhost:10054`.
3. `network/docker-compose-net.yml`: add volume `peer0.neworg.example.com` and a peer service copied from `peer0.auditorg.example.com` with every `auditorg` replaced, ports and addresses changed to 13051, 13052 and 9447, and `CORE_PEER_LOCALMSPID=NewOrgMSP`. Keep `CORE_CHAINCODE_KEEPALIVE=30` and `CORE_VM_DOCKER_HOSTCONFIG_NETWORKMODE=fabric_test`. Add the peer to `cli` `depends_on`.
4. `scripts/network-up.sh`: add `organizations/fabric-ca/neworg` to the `mkdir -p` list; copy the AuditOrg enrollment block with `neworg` names, port 10054, `--caname ca-neworg`, the NodeOU certificate name `cacerts/localhost-10054-ca-neworg.pem`, and identities `peer0` and `neworgadmin`; add a `configtxgen ... -outputAnchorPeersUpdate .../NewOrgMSPanchors.tx -channelID agent-trust-channel -asOrg NewOrgMSP` call.
5. `scripts/create-channel.sh`: copy one join block and one anchor update block for `NewOrgMSP`, `peer0.neworg.example.com:13051`, its TLS files and `Admin@neworg.example.com/msp`.
6. `scripts/deploy-cc.sh`: add a `PEER_ORGS` entry for `neworg.example.com NewOrgMSP 13051 <tls ca.crt> <Admin msp>`. The install and approve loops pick it up; also add the new peer's `--peerAddresses` and `--tlsRootCertFiles` pair to the `commit` command.
7. `scripts/network-status.sh`: add container checks for `ca_neworg` and `peer0.neworg.example.com`, a channel check and an operations check on 9447. Optionally add a Prometheus target in `monitoring/prometheus.yml`.
8. `tests/verify-chaincode.sh`: `invoke()` sends writes to two peers. With four organizations a majority is three, so add a third `--peerAddresses` with its `--tlsRootCertFiles`, or its writes fail validation. `scripts/integration-test.sh` already uses three peers.
9. Full rebuild, then `bash tests/verify-chaincode.sh`.

No chaincode, gateway or `identity-service` change is needed: the Fabric Gateway service plans endorsements through discovery. On a live channel you can instead follow [Adding an org to a channel](https://hyperledger-fabric.readthedocs.io/en/release-2.5/channel_update_tutorial.html); the update needs signatures from two of the three current organization admins, and the new organization then installs the chaincodes and approves the committed definitions at their current sequence.

### Add a second peer to an organization

Example: `peer1.businessorg.example.com`, ports 10051 and 10052, operations 9448.

1. `scripts/network-up.sh`, BusinessOrg block: register `peer1` (type `peer`), enroll its MSP to `peers/peer1.businessorg.example.com/msp` with `--csr.hosts peer1.businessorg.example.com` and copy `config.yaml`, enroll its TLS with `--enrollment.profile tls --csr.hosts peer1.businessorg.example.com --csr.hosts localhost` and copy the files to `server.crt`, `server.key` and `ca.crt` as for `peer0`.
2. `network/docker-compose-net.yml`: add a volume and a service copied from `peer0.businessorg.example.com` with ID and address `peer1.businessorg.example.com:10051`, chaincode address port 10052, `CORE_PEER_GOSSIP_BOOTSTRAP=peer0.businessorg.example.com:9051`, `CORE_PEER_GOSSIP_EXTERNALENDPOINT=peer1.businessorg.example.com:10051`, operations port 9448, ports 10051 and 9448, and peer1 MSP and TLS mounts.
3. `scripts/create-channel.sh`: add a join for `peer1.businessorg.example.com:10051` with its TLS root certificate, as the BusinessOrg admin. The anchor peer can stay `peer0`.
4. `scripts/deploy-cc.sh`: `run_as_org` always targets `peer0`, so add an explicit `peer lifecycle chaincode install` for peer1 through `docker exec cli env CORE_PEER_ADDRESS=peer1.businessorg.example.com:10051 ...` after the install loop. Approval is per organization, so nothing else changes.
5. `scripts/network-status.sh`: add the container, channel and operations checks for peer1.
6. Full rebuild.

The endorsement requirement does not change: `MAJORITY` counts organizations, and either BusinessOrg peer satisfies `OR('BusinessOrgMSP.peer')`.

### Change the endorsement policy

Channel level (every chaincode that uses the default):

1. In `network/configtx.yaml`, change the `Endorsement` rule under `Application`, for example to `"ALL Endorsement"`. Each organization's own `Endorsement` sub-policy defines what one organization's endorsement is. `LifecycleEndorsement` is separate and governs chaincode definition approvals only.
2. Full rebuild. `scripts/deploy-cc.sh` needs no change, because the chaincode definitions refer to the channel policy.
3. On a live channel, update the policy with a channel configuration update signed by a majority of organization admins (two of three).

Chaincode level (one definition): add `--signature-policy "<expression>"` (or `--channel-config-policy`) to `approveformyorg`, `checkcommitreadiness` and `commit` in `scripts/deploy-cc.sh`, then commit with a higher sequence. See [chaincode/README.md](../chaincode/README.md#add-a-chaincode-level-endorsement-policy).

With either change, check that `tests/verify-chaincode.sh`, which sends writes to two peers, still collects enough endorsements. A policy that requires a specific organization blocks every write, including revocation, while that organization's peer is down.

### Change the orderer batch timeout and size

The values are under `Orderer` in `network/configtx.yaml`: `BatchTimeout: 2s`, and `BatchSize` with `MaxMessageCount: 10`, `AbsoluteMaxBytes: 99 MB`, `PreferredMaxBytes: 512 KB`. The orderer cuts a block when either the timeout or a size limit is reached, so under light traffic each write waits up to `BatchTimeout` before its block is cut. Reads do not go through the orderer.

1. Edit the values. Keep `BatchTimeout` well below client commit timeouts (`identity-service` waits up to 5 s to submit and 60 s for commit status).
2. Full rebuild. `scripts/network-up.sh` regenerates the genesis block, and the channel takes its orderer values from it. Editing `configtx.yaml` has no effect on an existing channel.
3. On a live channel, change `BatchTimeout` and `BatchSize` with a configuration update signed by an `OrdererMSP` admin (`organizations/ordererOrganizations/example.com/users/Admin@example.com/msp`). See [Updating a channel configuration](https://hyperledger-fabric.readthedocs.io/en/release-2.5/config_update.html).

### Change the CA admin password and the provisioner secret

A Fabric CA reads its bootstrap identity (`-b user:password`) only when it creates its database. Changing `-b` on a CA whose database already exists does nothing. The shipped scripts delete the CA homes (and so the databases) on every bring-up and tear-down, so a full rebuild applies a new value.

CA bootstrap admin password (`adminpw`), every place:

1. `network/docker-compose-ca.yml`: the three `-b admin:adminpw` values.
2. `scripts/network-up.sh`: the four `https://admin:adminpw@localhost:<port>` enroll URLs (7054, 8054, 9054, and 7054 again for the orderer organization).
3. `docker-compose.yml`: `CA_ADMIN_SECRET` for `identity-service`. It must equal the SecurityOrg CA password. Optionally change the default in `identity-service/config.go`.
4. Full rebuild, which also recreates `identity-service` with the new environment.

For a running CA, change the password with `fabric-ca-client identity modify admin --secret <new>` as that CA's admin (see the [Fabric CA user guide](https://hyperledger-fabric-ca.readthedocs.io/en/latest/users-guide.html)), then make steps 1 to 3 match and recreate `identity-service` (`make app-up`).

The `peer0`, organization admin, `orderer` and `ordereradmin` passwords appear only in `scripts/network-up.sh` (register and enroll lines); change them there and rebuild.

Provisioner enrollment secret (`provisionerpw`): the only place is `PROVISIONER_CA_SECRET` in `scripts/bootstrap-provisioner.sh`, which you can override from the environment. Nothing else reads it.

1. New network: export it before bring-up.

   ```bash
   export PROVISIONER_CA_SECRET='<new secret>'
   make fabric-up
   ```

2. Existing network where `system-provisioner` is already registered: the script ignores register errors, and enrolling with a new secret fails. First change the registered secret as the CA admin.

   ```bash
   export FABRIC_CA_CLIENT_HOME=network/organizations/peerOrganizations/securityorg.example.com
   fabric-ca-client identity modify system-provisioner --secret '<new secret>' \
     -u https://localhost:7054 --caname ca-securityorg \
     --tls.certfiles network/organizations/fabric-ca/securityorg/tls-cert.pem
   ```

3. Delete the old provisioner MSP so the script cannot pick an old key, then enroll again and restart the services that use the key.

   ```bash
   rm -rf network/organizations/peerOrganizations/securityorg.example.com/users/system-provisioner@securityorg.example.com
   PROVISIONER_CA_SECRET='<new secret>' bash scripts/bootstrap-provisioner.sh
   docker compose restart identity-service gateway mcp-demo
   ```

### Change channel or chaincode names

Channel `agent-trust-channel` appears in: `scripts/network-up.sh` (channel transaction file name and `-channelID` values), `scripts/create-channel.sh`, `scripts/deploy-cc.sh`, `scripts/network-status.sh`, `scripts/integration-test.sh`, `tests/verify-chaincode.sh`, `CHANNEL_NAME` for `identity-service` in `docker-compose.yml`, and the `CHANNEL_NAME` defaults in `gateway/config.go` and `identity-service/config.go` (compose sets no `CHANNEL_NAME` for the gateway, so add one or change the default). Keep it different from the system channel `system-channel`. A channel name uses lowercase letters, digits, dots and dashes and starts with a letter. Apply with a full rebuild.

Chaincode names `agentregistry`, `delegationchain` and `revocationmgr` appear in: `CC_NAMES` and the three `docker cp` lines in `scripts/deploy-cc.sh` (the name is also the source folder, package file and label); `GetContract` calls in `gateway/fabric.go` and `identity-service/gateway.go` (rebuild both images); the `-n` values in `scripts/integration-test.sh` and `tests/verify-chaincode.sh`; and folder-based entries in `.gitignore` and `scripts/clean-all.sh`. Renaming a folder also calls for a matching module path in its `go.mod`. Apply with a full rebuild.

Renaming a contract function breaks the gateway, `identity-service` and both test scripts, which call functions by name.

## Troubleshooting

<details><summary>network-up.sh stops with "fabric-ca-client not found" or "configtxgen not found"</summary>

The Fabric binaries are not on `PATH`. The Makefile adds `$HOME/fabric-tools/bin`; when you run a script directly, add it yourself (`export PATH="$HOME/fabric-tools/bin:$PATH"`) or install the tools with `make setup`.

</details>

<details><summary>Bring-up fails with "Identity 'peer0' is already registered"</summary>

A CA started with an old registry database. Run `make down` (which deletes `organizations/fabric-ca`), then `make up`.

</details>

<details><summary>Bring-up waits for the CA TLS certificate and times out</summary>

The network was already running: `network-up.sh` deleted the CA home folders while the CA containers kept their old mounts. Run `make down`, then `make up`.

</details>

<details><summary>Permission denied on files under network/organizations</summary>

The CA containers write files as root. The scripts fix ownership with a helper container (`alpine:latest`, `busybox:latest` or `hyperledger/fabric-ca:1.5.21`) and only warn if that fails. Run `sudo chown -R "$(id -u):$(id -g)" network/organizations`, then retry.

</details>

<details><summary>The gateway exits with "read provisioner key: permission denied"</summary>

`scripts/bootstrap-provisioner.sh` could not give `identity-service/keystore/provisioner-key.pem` group 65532, which the gateway runs as. Re-run `bash scripts/bootstrap-provisioner.sh` with Docker available and check its warnings.

</details>

<details><summary>make app-up or make monitoring-up fails because network fabric_test does not exist</summary>

The Fabric network is down, and `fabric_test` is created by the network compose files. Run `make fabric-up` first.

</details>

<details><summary>fabric_test is still there after make down</summary>

A container is still attached, usually Prometheus left running by `scripts/down.sh`. Run `make monitoring-down`, then `docker network rm fabric_test`.

</details>

## Related

- [chaincode/README.md](../chaincode/README.md): contracts, write gate, deployment and upgrades
- [scripts/README.md](../scripts/README.md): every script and its side effects
- [monitoring/README.md](../monitoring/README.md): Prometheus scraping of the operations ports
- [identity-service/README.md](../identity-service/README.md) and [gateway/README.md](../gateway/README.md): the Fabric clients
- [docs/QUICKSTART.md](../docs/QUICKSTART.md) and [docs/DEPLOYMENT.md](../docs/DEPLOYMENT.md)
- [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md): trust assumptions, including the Docker socket mounts
- Fabric 2.5 docs: [policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/policies/policies.html), [endorsement policies](https://hyperledger-fabric.readthedocs.io/en/release-2.5/endorsement-policies.html), [configtxgen](https://hyperledger-fabric.readthedocs.io/en/release-2.5/commands/configtxgen.html), [operations service](https://hyperledger-fabric.readthedocs.io/en/release-2.5/operations_service.html)

<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Agent Identity Fabric: Pinned Component Versions

> [!IMPORTANT]
> Parts of this file are machine-read by `scripts/install-prereqs.sh`. It takes the
> Fabric version from the `fabric-peer` table row, the Fabric CA version from the
> `fabric-ca` table row, and the minimum host Go version from the first
> major.minor.x value in the file (the Compatibility Matrix cell). Keep those rows
> in their table format, and do not add a major.minor.x value above that cell.

## Hyperledger Fabric

| Component            | Version  | Docker Image Tag                         | Verified Via                        | Release Date  |
|----------------------|----------|------------------------------------------|-------------------------------------|---------------|
| fabric-peer          | 2.5.16   | hyperledger/fabric-peer:2.5.16           | `docker pull` / Docker Hub manifest | not recorded  |
| fabric-orderer       | 2.5.16   | hyperledger/fabric-orderer:2.5.16        | `docker pull` / Docker Hub manifest | not recorded  |
| fabric-tools         | 2.5.16   | hyperledger/fabric-tools:2.5.16          | `docker pull` / Docker Hub manifest | not recorded  |
| fabric-ca            | 1.5.21   | hyperledger/fabric-ca:1.5.21             | `docker pull` / Docker Hub manifest | not recorded  |

These tags are used by `network/docker-compose-net.yml` (orderer, three peers,
`cli`) and `network/docker-compose-ca.yml` (three CAs). The identity-service
runtime image is also built `FROM hyperledger/fabric-ca:1.5.21`
(`identity-service/Dockerfile`).

## Verification Commands

```bash
# Pull and confirm digests
docker pull hyperledger/fabric-peer:2.5.16
docker pull hyperledger/fabric-orderer:2.5.16
docker pull hyperledger/fabric-tools:2.5.16
docker pull hyperledger/fabric-ca:1.5.21

# Confirm binary versions in container
docker run --rm hyperledger/fabric-peer:2.5.16 peer version
docker run --rm hyperledger/fabric-orderer:2.5.16 orderer version
docker run --rm hyperledger/fabric-ca:1.5.21 fabric-ca-server version
```

## Fabric CA Client (Host Binary)

| Binary              | Version  | Source                                                                  |
|---------------------|----------|-------------------------------------------------------------------------|
| fabric-ca-client    | 1.5.21   | https://github.com/hyperledger/fabric-ca/releases/tag/v1.5.21           |

`scripts/install-prereqs.sh` downloads the archive for the host's OS and
architecture into `~/fabric-tools`. Examples:

Download for darwin/amd64:
```text
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-darwin-amd64-1.5.21.tar.gz
```

Download for darwin/arm64 (Apple Silicon):
```text
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-darwin-arm64-1.5.21.tar.gz
```

Download for linux/amd64:
```text
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-linux-amd64-1.5.21.tar.gz
```

## configtxgen Binary (Host)

Bundled in the `fabric-tools` Docker image (v2.5.16). To install it (with `peer`)
on the host, use the Fabric release archive, which `scripts/install-prereqs.sh`
also downloads into `~/fabric-tools`:
```text
https://github.com/hyperledger/fabric/releases/tag/v2.5.16
```

## Network Topology Notes

- Orderer type: **single-node Raft** (`etcdraft` with one consenter in
  `network/configtx.yaml`). This is a dev/test simplification: one node tolerates
  no failure, and a three-consenter cluster is needed to survive the loss of one.
- Channel capabilities: V2_0 across Channel, Orderer, and Application.
- Endorsement policy: `MAJORITY Endorsement` (two of the three organizations), the
  channel default in `network/configtx.yaml`. `scripts/deploy-cc.sh` does not set
  a policy of its own.

## Compatibility Matrix

| Fabric Version | Fabric CA Version | Host Go (service modules) |
|----------------|--------------------|-------------------------|
| 2.5.16         | 1.5.21             | 1.26.x                  |

The Go cell is the minimum host Go version `scripts/install-prereqs.sh` checks
for and installs. The `gateway`, `identity-service`, `mcp-demo`,
`cmd/provision-agents` and `cmd/revocation-service` modules declare `go 1.26.4` in
their `go.mod`, and their Dockerfiles build with `golang:1.26.4-alpine`.
`cmd/aif` declares `go 1.21.0`.

The chaincode modules (`chaincode/*/go.mod`) declare `go 1.22` with
`toolchain go1.24.1`. Chaincode is not built with the host Go: the peers build it
inside Fabric's chaincode build image when `scripts/deploy-cc.sh` installs it.

## Other Pinned Images and Libraries

| Component | Version | Where it is pinned |
|---|---|---|
| Keycloak | `quay.io/keycloak/keycloak:26.6.3` | `docker-compose.yml` |
| Prometheus (monitoring profile) | `prom/prometheus:v3.7.2` | `docker-compose.yml` |
| Grafana (monitoring profile) | `grafana/grafana:12.3.1` | `docker-compose.yml` |
| gateway runtime image | `gcr.io/distroless/static-debian12:nonroot` | `gateway/Dockerfile` |
| mcp-demo and revocation-service runtime image | `alpine:3.20` | `mcp-demo/Dockerfile`, `cmd/revocation-service/Dockerfile` |
| Fabric Gateway client library | `github.com/hyperledger/fabric-gateway v1.7.0` | `gateway/go.mod`, `identity-service/go.mod` |
| OPA library | `github.com/open-policy-agent/opa v1.17.1` | `gateway/go.mod` (`scripts/install-prereqs.sh` installs the matching `opa` CLI) |

The Fabric images come from Docker Hub under the `hyperledger` namespace.

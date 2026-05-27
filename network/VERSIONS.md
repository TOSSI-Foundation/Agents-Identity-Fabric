# Agent Identity Fabric — Verified Component Versions

## Hyperledger Fabric

| Component            | Version  | Docker Image Tag                         | Verified Via                        | Release Date  |
|----------------------|----------|------------------------------------------|-------------------------------------|---------------|
| fabric-peer          | 2.5.16   | hyperledger/fabric-peer:2.5.16           | `docker pull` / Docker Hub manifest | 2024-12-05    |
| fabric-orderer       | 2.5.16   | hyperledger/fabric-orderer:2.5.16        | `docker pull` / Docker Hub manifest | 2024-12-05    |
| fabric-tools         | 2.5.16   | hyperledger/fabric-tools:2.5.16          | `docker pull` / Docker Hub manifest | 2024-12-05    |
| fabric-ca            | 1.5.21   | hyperledger/fabric-ca:1.5.21             | `docker pull` / Docker Hub manifest | 2024-12-05    |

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

Download for darwin/amd64:
```
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-darwin-amd64-1.5.21.tar.gz
```

Download for darwin/arm64 (Apple Silicon):
```
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-darwin-arm64-1.5.21.tar.gz
```

Download for linux/amd64:
```
https://github.com/hyperledger/fabric-ca/releases/download/v1.5.21/hyperledger-fabric-ca-linux-amd64-1.5.21.tar.gz
```

## configtxgen Binary (Host)

Bundled in the `fabric-tools` Docker image (v2.5.16).
To install on host:
```
https://github.com/hyperledger/fabric/releases/tag/v2.5.16
```

## Network Topology Notes

- Orderer type: **Single-node Raft** — dev/test simplification; production requires ≥3 consenters
- Channel capabilities: V2_0 across Channel, Orderer, and Application
- Endorsement policy: MAJORITY of org peers required

## Compatibility Matrix

| Fabric Version | Fabric CA Version | Go Version (chaincode) |
|----------------|--------------------|-------------------------|
| 2.5.16         | 1.5.21             | 1.21.x                  |

All images are from Docker Hub under the `hyperledger` namespace.
Alpine-based; no additional OS packages required beyond what's in the official images.

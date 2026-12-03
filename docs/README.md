<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / docs

# Documentation

These guides cover tasks that span several components. Each component folder has its own README for reference detail; the [root README](../README.md#repository-map) lists them.

```mermaid
flowchart LR
    NEW["New to AIF"] --> QS["QUICKSTART"]
    QS --> OPS["Running it for real"]
    QS --> DEV["Writing agents"]
    QS --> TOOLS["Serving tools"]
    QS --> SEC["Reviewing security"]
    OPS --> DEP["DEPLOYMENT"]
    DEV --> MAN["AGENT_MANIFEST<br/>AUTHORING_RULES<br/>PROVIDER_SETUP"]
    TOOLS --> SPEC["TOOL_SERVER_SPEC<br/>MTLS_SETUP"]
    SEC --> TM["THREAT_MODEL"]
```

## Learn by doing

| Document | Read it when |
|---|---|
| [QUICKSTART.md](QUICKSTART.md) | You want the stack running on one machine and a first agent calling a tool, step by step, with troubleshooting. |

## Get a task done

| Document | Read it when |
|---|---|
| [DEPLOYMENT.md](DEPLOYMENT.md) | You are bringing your own agents and tool servers: routing, policy constraints, provisioning, connecting agents, known gotchas. |
| [PROVIDER_SETUP.md](PROVIDER_SETUP.md) | You are wiring an agent built on Claude, OpenAI, Gemini or your own loop to the gateway through an SDK, the local proxy or the MCP bridge. |
| [MTLS_SETUP.md](MTLS_SETUP.md) | You are putting your own tool server behind the gateway and want only the gateway to be able to reach it. |

## Look something up

| Document | Covers |
|---|---|
| [TOOL_SERVER_SPEC.md](TOOL_SERVER_SPEC.md) | The contract a tool server must meet: headers it receives, routes, body limit, mutual TLS. |
| [AGENT_MANIFEST.md](AGENT_MANIFEST.md) | Agent manifest fields, scope naming, provisioning output, routing and policy for new scopes. |
| [AUTHORING_RULES.md](AUTHORING_RULES.md) | Every enforced limit on manifests and the policy, and the rules that must not be weakened. |

## Understand the security model

| Document | Covers |
|---|---|
| [THREAT_MODEL.md](THREAT_MODEL.md) | What AIF trusts, what it does not, the threats it addresses and those it leaves open, and the deployment assumptions behind them. |
| [Standards alignment](../README.md#standards-alignment) | How each layer of the IETF AIMS reference model (draft-ietf-wimse-aims-00) maps to AIF, where AIF is partial, and the open alignment work. |

## Component reference

The folder READMEs hold the settings tables, APIs and "change it for your deployment" guides:
[gateway](../gateway/README.md), [policy](../policy/README.md), [chaincode](../chaincode/README.md), [network](../network/README.md), [identity-service](../identity-service/README.md), [oauth](../oauth/README.md), [agents](../agents/README.md), [aif CLI](../cmd/aif/README.md), [provision-agents](../cmd/provision-agents/README.md), [revocation-service](../cmd/revocation-service/README.md), [mcp-demo](../mcp-demo/README.md), [SDKs](../sdk/README.md), [scripts](../scripts/README.md), [tests](../tests/README.md), [monitoring](../monitoring/README.md).

Contributors start with [CONTRIBUTING.md](../CONTRIBUTING.md).

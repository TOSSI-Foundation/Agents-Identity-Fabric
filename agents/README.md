<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../README.md) / agents

# agents

This folder holds agent manifests, one YAML file per agent, and the credentials generated from
them. A manifest names the agent, lists the actions it may call, and names the human who owns it.
Provisioning turns each manifest into a Fabric identity, a ledger registration with a delegation
edge from the owner, and a DPoP-bound Keycloak client. Agent developers and operators edit files
here; [`cmd/provision-agents`](../cmd/provision-agents/README.md) reads them.

```mermaid
flowchart LR
    m["agents/NAME.yaml"] --> p["make provision<br/>or aif agent"]
    p --> ids["identity-service<br/>certificate, ledger record,<br/>delegation edge"]
    p --> kc["Keycloak<br/>client NAME"]
    p --> out["agents/provisioned/NAME/<br/>agent.crt agent.key<br/>agent.env agent.json"]
    out --> sdk["SDK, proxy, or MCP bridge"]
```

## At a glance

| Item | Value |
|---|---|
| Tracked file | [`_template.yaml`](_template.yaml) only |
| Your manifests | `agents/<name>.yaml` (gitignored) |
| Generated output | `agents/provisioned/<name>/` (gitignored; contains private keys and client secrets) |
| Provision | `make provision` or `aif agent <name>.yaml` |
| Re-issue | `make provision-reprovision` or `aif agent <name>.yaml --reprovision` |
| Check before provisioning | `make validate-agents` |
| Needs | The stack running (`make up`) |

## What goes here

- `_template.yaml`: an annotated example. Files whose names start with `_` are never provisioned.
- `<name>.yaml`: your manifests. `.gitignore` ignores `agents/*.yaml` except the template, because
  manifests contain owner emails and internal action names.
- `provisioned/<name>/`: the credential bundle for each agent. `.gitignore` ignores the whole
  `agents/provisioned/` directory. Never commit it.

Only files ending in `.yaml` are read; `.yml` files are ignored.

## Write a manifest

This manifest works with the bundled [mcp-demo](../mcp-demo/README.md) tool server, which serves
`POST /example_tool`:

```yaml
name: my-agent
scope:
  - example_tool
tools:
  - example_tool
owner: you@example.com
```

Create it in one of two ways:

- Copy the template and edit it:

  ```bash
  cp agents/_template.yaml agents/my-agent.yaml
  ```

- Or let `aif` write it (this also runs provisioning, see below):

  ```bash
  aif agent add my-agent --tools example_tool --owner you@example.com
  ```

  `aif agent add` sets both `scope` and `tools` to the `--tools` list, `max_delegation_depth` to
  `--max-depth` (default 1), and `delegation_expires_hours` to 720.

### Choose scope entries

A scope entry is an action name as the gateway derives it from the request. The path must be a
single segment of letters, digits, `_`, and `.`. The HTTP method decides the action:

| Request | Action (scope entry) |
|---|---|
| `POST`, `PUT`, or `PATCH /example_tool` | `example_tool` |
| `GET` or `HEAD /example_tool` | `read_example_tool` |
| `DELETE /example_tool` | `delete_example_tool` |
| Any other method, for example `OPTIONS /example_tool` | `options_example_tool` |

The provisioner rejects entries that contain `:`. For limits on scopes and on the policy, see
[docs/AUTHORING_RULES.md](../docs/AUTHORING_RULES.md).

## Manifest fields

| Field | Type | Required | Default when omitted | Limits and effect |
|---|---|---|---|---|
| `name` | string | yes | none | At most 256 characters. Becomes the Keycloak `clientId`, the ledger `role`, the output directory name, and `AGENT_CLIENT_ID`. Characters are not checked; use lowercase letters, digits, and hyphens. |
| `display_name` | string | no | `name` | Keycloak client display name and `agent.json`. |
| `provider` | string | no | empty | Stored in `agent.json`. `scripts/provision.sh` uses it to pick a usage hint (`claude`, `openai`, `gemini`, anything else). No runtime effect. |
| `model` | string | no | empty | Read but not stored anywhere. |
| `scope` | list of strings | yes, at least one | none | No `:` in an entry. All entries joined with spaces must fit in 4096 characters. Written to the ledger, to the delegation edge, and as Keycloak optional client scopes. |
| `tools` | list of strings | no | empty | Used only for the provisioner's printed endpoint summary and by `make validate-agents`. The gateway does not enforce it; `scope` is what grants access. |
| `max_delegation_depth` | integer | no | `1` (also when `0`) | Must be at least 1. Stored on the delegation edge as the chain ceiling. The gateway also caps every chain at depth 3. |
| `delegation_expires_hours` | integer | no | `24` (also when `0`) | Must give a time in the future; no upper bound. After expiry the gateway denies the agent. |
| `owner` | string | yes | none | At most 256 characters. Stored in clear on the ledger as the agent's owner and as the delegation edge's `fromIdentity`. A value starting with `did:fabric:agent:` makes the edge a child of that agent. |
| `tags` | list of maps | no | empty | Read but not stored anywhere. |
| `source` | string | no | none | Path relative to the repo root of a file with YAML front matter. Its `name` and `description` fill an empty `name` and `display_name`. |

The template sets `delegation_expires_hours: 720`, but a manifest without the field gets 24 hours.
Unknown keys are ignored silently, so check spelling. A value of the wrong type (for example a
string for `scope`) fails that manifest.

## Provision the agent

1. Make sure the stack is up (`make up` or `aif up`).
2. Optionally check manifests against tool routes and policy:

   ```bash
   make validate-agents
   ```

3. Provision:

   ```bash
   make provision
   ```

   or, with `aif`:

   ```bash
   aif agent my-agent.yaml
   ```

   Both provision every manifest in `agents/`, not only the one you name. The script asks for
   confirmation; add `ARGS=--yes` to the make command or `--yes` to the aif command to skip it.
   Agents that are already active are skipped.

4. To re-issue agents after changing their manifests:

   ```bash
   make provision-reprovision
   ```

   or `aif agent my-agent.yaml --reprovision`. This revokes and re-issues every active agent in
   `agents/`, each with a new DID, certificate, and key. `make provision --reprovision` does not work.

To revoke an agent without re-issuing it, run `aif agent revoke my-agent`. To revoke it and delete
its manifest and bundle, run `aif agent remove my-agent`. Both leave the Keycloak client in place.

The provisioning steps and the skip rules are in
[cmd/provision-agents/README.md](../cmd/provision-agents/README.md#what-happens-to-each-manifest).

## The output bundle

`agents/provisioned/<name>/` (directory mode 0700):

| File | Mode | Content |
|---|---|---|
| `agent.crt` | 0644 | The agent's X.509 certificate, used for mTLS to the gateway |
| `agent.key` | 0600 | The agent's private key |
| `agent.env` | 0600 | Nine settings, including the Keycloak client secret |
| `agent.json` | 0644 | `name`, `display_name`, `agent_id`, `did`, `provider`, `scope`, `owner`, `max_delegation_depth`, `delegation_expires_hours`, `keycloak_client_id`, `provisioned_at` |

`agent.env` keys: `AGENT_CLIENT_ID`, `AGENT_CLIENT_SECRET`, `KEYCLOAK_TOKEN_URL`,
`IDENTITY_SERVICE_URL`, `AGENT_DID`, `AGENT_SCOPE`, `AGENT_CERT_PATH`, `AGENT_KEY_PATH`,
`GATEWAY_URL`. `AGENT_SCOPE`, `AGENT_CERT_PATH`, and `AGENT_KEY_PATH` are in double quotes. The
URLs point at `localhost`; an agent in a container or on another host needs a copy with reachable
URLs. Full value list: [cmd/provision-agents/README.md](../cmd/provision-agents/README.md#output-bundle).

Anyone holding `agent.key` and `agent.env` can act as the agent. Keep the directory private, and
revoke the agent if the files leak.

## Naming rules in practice

One value, the manifest `name`, ties the agent together:

| Where | Name used as |
|---|---|
| Keycloak | client `clientId` |
| Ledger (`agentregistry`) | the agent's `role` |
| Access token | `client_id` |
| Bundle | directory `agents/provisioned/<name>/`, `AGENT_CLIENT_ID`, `agent.json` `name` and `keycloak_client_id` |

The gateway denies a request when the token's `client_id` differs from the ledger `role` of the
certificate's agent. So renaming an agent means issuing a new identity. The DID is not derived from
the name: it is `did:fabric:agent:<uuid>` with a random UUID, and the Fabric CA enrollment ID is
`agent-<uuid>`.

Keep the file name equal to `name` (`agents/my-agent.yaml` for `name: my-agent`). The output directory
uses `name`, while `aif agent revoke`, `aif agent remove`, and the result summary in
`scripts/provision.sh` use the file name.

## Use the bundle

Paths to `agent.env` below are relative to the repository root, so run from there or use an
absolute path. Each example calls `example_tool` on mcp-demo through the gateway.

### Python

Install the SDK first (see [sdk/python/README.md](../sdk/python/README.md)).

```python
from aif_client import AIFAgent

agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
resp = agent.call("example_tool", {"query": "hello"})
print(resp.status_code, resp.json())
```

`call` sends `POST /<tool>`, so the scope entry is `example_tool`.

### TypeScript

Build and install the SDK first (see [sdk/typescript/README.md](../sdk/typescript/README.md)).

```typescript
import { AIFAgent } from "aif-client";

const agent = AIFAgent.fromEnv("agents/provisioned/my-agent/agent.env");
const resp = await agent.call("example_tool", { query: "hello" });
console.log(resp.statusCode, resp.json());
```

Both SDKs find the dev gateway's certificate (`gateway/tls/server.crt`) by walking up from the
`agent.env` file, or use `GATEWAY_CA_PATH` from the file or `AIF_GATEWAY_CA` from the environment.

### Shell

`agent.env` is valid bash, so you can export its values:

```bash
set -a; source agents/provisioned/my-agent/agent.env; set +a
echo "$AGENT_DID" "$AGENT_SCOPE"
```

A plain `curl` cannot pass the gateway by itself, because each request needs a DPoP proof and a
DPoP-bound token. Run the local proxy from the Python SDK and send plain HTTP to it:

```bash
python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001 &
curl -X POST http://127.0.0.1:4001/example_tool -d '{"query":"hello"}'
```

`aif connect curl my-agent` starts the same proxy in the background on a free port. The proxy
listens on `127.0.0.1` only, and any local process can use it while it runs.

## Editing a manifest of a live agent

Provisioning copies manifest values into the ledger and Keycloak once. Editing the file afterward
changes nothing until you reprovision.

| You change | Effect without reprovisioning | After reprovisioning |
|---|---|---|
| `scope` | None. The ledger scope and the Keycloak client scopes stay as they were. | New identity with the new scope. |
| `owner`, `max_delegation_depth`, `delegation_expires_hours` | None. The delegation edge on the ledger is unchanged. | New identity with a new edge. |
| `name` | None for the running agent. The next `make provision` creates a second agent under the new name, and the old one stays active. | Revoke the old agent first (`aif agent revoke <old-name>`). |
| `display_name` | None. | Shown on the new Keycloak client. |
| `provider` | None at runtime. | Stored in the new `agent.json`. |
| `tools`, `model`, `tags` | None at runtime. | None at runtime. |
| Delete the manifest | The agent stays active. | Not reprovisioned. Use `aif agent remove` to revoke and delete. |

When an agent's delegation edge expires, the gateway denies it, but `make provision` still skips it
because its registry status is `active`. Renew it with a reprovision.

## Change it for your deployment

| Knob | Where | Notes |
|---|---|---|
| Shipped template values | [`_template.yaml`](_template.yaml) | `name: my-agent`, `owner: you@example.com`, `provider: claude`, and the `example_tool` scope are placeholders. Replace them in your copy. |
| URLs in `agent.env` | `writeOutputFiles` in [`cmd/provision-agents/main.go`](../cmd/provision-agents/main.go) | Fixed to `localhost`; edit a copy of `agent.env` for remote agents. |
| Depth ceiling above 3 | gateway code | The gateway's cap of 3 is a code constant. See [gateway/README.md](../gateway/README.md). |
| Where to route an action | `cmd/provision-agents/tool-endpoints.yaml` | See [cmd/provision-agents/README.md](../cmd/provision-agents/README.md#tool-endpointsyaml). |

## Troubleshooting

<details><summary><code>scope "read:docs" uses colon notation</code></summary>

Scope entries cannot contain `:`. Rename the action with `_` (for example `read_docs`) in the
manifest, the policy, and the tool server.

</details>

<details><summary>The agent gets <code>403</code> from the gateway</summary>

The requested action is not in the agent's scope, or the policy denied it. Check that the scope
entry matches the action the gateway derives (the method table above: a `GET` needs `read_<tool>`).
If you changed the manifest after provisioning, reprovision.

</details>

<details><summary><code>Already provisioned ... skipping</code> after editing the manifest</summary>

Expected. Run `make provision-reprovision` or `aif agent <name>.yaml --reprovision`.

</details>

<details><summary><code>source agent.env</code> fails with <code>command not found</code></summary>

The bundle was written before `AGENT_SCOPE` was quoted, and the agent has more than one scope.
Reprovision to regenerate `agent.env`, or add double quotes around the `AGENT_SCOPE` value.

</details>

<details><summary><code>aif agent revoke my-agent</code> says <code>not provisioned</code></summary>

The manifest file name and its `name` field differ. Pass the value of `name`.

</details>

## Related

- [cmd/provision-agents/README.md](../cmd/provision-agents/README.md): how manifests are provisioned
- [cmd/aif/README.md](../cmd/aif/README.md): `aif agent` and `aif connect`
- [docs/AUTHORING_RULES.md](../docs/AUTHORING_RULES.md): limits on manifests and policy
- [docs/AGENT_MANIFEST.md](../docs/AGENT_MANIFEST.md): manifest reference and routing
- [policy/README.md](../policy/README.md): how scope and policy decide a request
- [sdk/python/README.md](../sdk/python/README.md) and [sdk/typescript/README.md](../sdk/typescript/README.md)
- [docs/PROVIDER_SETUP.md](../docs/PROVIDER_SETUP.md): using an agent from an LLM provider

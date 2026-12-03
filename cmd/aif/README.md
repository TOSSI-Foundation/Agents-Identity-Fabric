<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

[AIF](../../README.md) / cmd / aif

# aif

`aif` is the command-line front end for operators and agent developers. Most subcommands run an
existing `make` target. The rest do small local jobs: write an agent manifest, edit the tool
routing file, start and stop background SDK processes, revoke an agent through identity-service,
and check that the stack answers. It does not reimplement provisioning; that stays in
[`cmd/provision-agents`](../provision-agents/README.md).

```mermaid
flowchart LR
    aif["aif"] --> mk["make targets<br/>(setup, up, down, status,<br/>validate-agents, provision)"]
    aif --> ids["identity-service<br/>POST /agents/{id}/revoke, GET /health"]
    aif --> files["agents/NAME.yaml<br/>cmd/provision-agents/tool-endpoints.yaml"]
    aif --> bg["python3 -m aif_client.proxy<br/>python3 -m aif_client.mcp_adapter"]
    mk --> prov["scripts/provision.sh<br/>then cmd/provision-agents"]
```

## At a glance

| Item | Value |
|---|---|
| Language | Go (module in [`go.mod`](go.mod)) |
| Entry point | [`main.go`](main.go) |
| Install | `make aif-build` (builds `cmd/aif/aif` and links it to `/usr/local/bin/aif` with `sudo`) |
| Repo root | The nearest directory, from the current one upward, that contains a `Makefile` |
| State | `.aif/` in the repo root (gitignored) |
| Test | `cd cmd/aif && go test -count=1 ./...` |
| Needs | Go to build; `make`; `python3` with the Python SDK installed for `aif connect` and `aif tool add --mcp-command` |

## Install

1. Install Go. The module declares `go 1.21.0`; the rest of the repository needs Go 1.26.4, which
   also builds `aif`.
2. From the repository root, build and link the binary:

   ```bash
   make aif-build
   ```

   This runs `go build -o aif .` in `cmd/aif`, then `sudo ln -sf <repo>/cmd/aif/aif /usr/local/bin/aif`,
   so it asks for your password. Without sudo, build it and call it by path:

   ```bash
   cd cmd/aif && go build -o aif . && ./aif doctor
   ```

3. Run `aif` from anywhere inside the repository. It walks up from the current directory to the
   first directory that contains a file named `Makefile` and treats that as the repo root. Run it
   inside another project and it uses that project's root; outside any project it fails with
   `no Makefile found in <dir> or any parent directory`.

## Quick example

Prerequisites: Docker, Go, `make`, and `python3`. Install the Python SDK into the `python3` on your
`PATH` (see [sdk/python/README.md](../../sdk/python/README.md)) before the `connect` step.

```bash
make aif-build
aif setup                        # one time: install prerequisites, configure secrets
aif up                           # Fabric network, chaincode, Keycloak, identity-service, gateway, mcp-demo
aif agent add my-agent --tools example_tool --owner you@example.com --yes
aif doctor
aif connect curl my-agent        # starts a local proxy and prints its port
curl -X POST http://127.0.0.1:<port>/example_tool -d '{}'
aif connect stop my-agent
aif agent revoke my-agent
```

`example_tool` is the action served by the bundled [mcp-demo](../../mcp-demo/README.md) tool server.

## Command reference

`aif` with no arguments prints the full usage and exits 1. `aif agent`, `aif tool`, and
`aif connect` with no further arguments print their own short usage. `aif agent add --help` and
`aif tool add --help` print flag help.

For `aif agent add` and `aif tool add`, flags may appear in any order after the command, and
`--flag=value` works as well as `--flag value`; use the double-dash form. `aif agent <file>...`
accepts only `--reprovision`, `--yes` and `-y`.

| Command | What it does |
|---|---|
| `aif setup` | Runs `make setup` (installs prerequisites, then configures secrets). |
| `aif up` | Runs `make up` (Fabric network, chaincode, provisioner identity, then the application containers). |
| `aif down` | Runs `make down`: stops and removes containers and volumes, and stops the Fabric network. |
| `aif status` | Runs `make status`. |
| `aif validate` | Runs `make validate-agents` (manifests against tool routes and policy). |
| `aif agent add <name> --tools a,b --owner x [--provider p] [--model m] [--max-depth n] [--yes]` | Writes `agents/<name>.yaml`, then runs `make provision`. |
| `aif agent <file.yaml>... [--reprovision] [--yes\|-y]` | Checks that each `agents/<name>.yaml` exists, then runs `make provision` or `make provision-reprovision`. |
| `aif agent revoke <file.yaml>...` | Revokes each agent through identity-service. |
| `aif agent remove <file.yaml>...` | Revokes, then deletes `agents/provisioned/<name>/` and `agents/<name>.yaml`. |
| `aif tool add <name> --url <backend>` | Sets `tools.<name>.url` in `cmd/provision-agents/tool-endpoints.yaml`. |
| `aif tool add <name> --mcp-command "<cmd>"` | Starts an MCP adapter in the background and routes the tool to it. |
| `aif tool <routes-file.yaml>...` | Adds every route in files shaped like `tool-endpoints.yaml`. |
| `aif tool stop <name>` | Stops the background MCP adapter for `<name>`. |
| `aif connect python <agent>` | Prints a Python `AIFAgent.from_env(...)` line. Starts nothing. |
| `aif connect curl <agent>`, `aif connect node <agent>` | Start a background local proxy for the agent (both behave the same). |
| `aif connect claude <agent>`, `aif connect cursor <agent>` | Print the MCP bridge command and write or print the host app's MCP config. |
| `aif connect stop <agent>` | Stops the background proxy for `<agent>`. |
| `aif doctor` | Health-checks the stack. |

### `aif agent`

- `add` flags: `--tools` (required, comma-separated), `--owner` (required), `--provider` (default
  `custom`), `--model` (default empty), `--max-depth` (default `1`), `--yes` (skip the provisioning
  prompt). The manifest gets `display_name` equal to the name, `scope` and `tools` both set to the
  tool list, and `delegation_expires_hours: 720`. It refuses to overwrite an existing manifest.
  aif does not validate the name or the depth.
- Provisioning always covers every manifest in `agents/`, not only the files you name. The names
  are an existence check. `--yes` becomes `make ... ARGS=--yes`. Without it,
  `scripts/provision.sh` asks `[y/N]`, which fails without a terminal.
- A name, a file name, or a path all mean the same agent: aif strips the directory and a `.yaml`
  suffix and looks in `<root>/agents/`. It assumes the file name equals the manifest's `name`.
- `revoke` and `remove` read `agent_id` from `agents/provisioned/<name>/agent.json` and send
  `POST /agents/<agent_id>/revoke` with reason `aif agent revoke` or `aif agent remove`. They
  expect `204`, use a 10 second timeout, and stop at the first error.
- `revoke` and `remove` do not delete the Keycloak client. The gateway can serve a cached allow
  for up to `HLF_CACHE_TTL` (default `25s`) after the ledger write.

### `aif tool`

- Edits `cmd/provision-agents/tool-endpoints.yaml`, a tracked file, in place. Adding a tool replaces
  its whole entry with `{url: ...}`, so any `method` or `description` on that entry is dropped. The
  header comment is kept.
- A routes file needs exactly one of `url` or `mcp_command` per entry under `tools:`.
- The gateway uses this file only when `TOOL_ROUTES_PATH=/app/tool-routes.yaml` is set in the root
  `.env` and the gateway is recreated (`docker compose up -d gateway`). After later edits to the
  file, run `docker compose restart gateway`. Once active, a granted
  action with no route gets `502`. See [cmd/provision-agents/README.md](../provision-agents/README.md#tool-endpointsyaml).
- `--mcp-command` runs `python3 -m aif_client.mcp_adapter --port <free port> --mcp-command "<cmd>"`
  from `sdk/python`, and records the route as `http://<host IP>:<port>`. A live adapter already
  recorded for that name is reused.

### `aif connect`

- Requires `agents/provisioned/<agent>/agent.env` to exist.
- `curl` and `node` run `python3 -m aif_client.proxy --env <absolute agent.env path> --port <free port>`
  from `sdk/python`. The proxy listens on `127.0.0.1` only. aif prints the pid, the URL, and a
  sample `curl` line. A live proxy already recorded for the agent is reused.
- `claude` and `cursor` build the entry
  `{"command":"python3","args":["-m","aif_client.mcp_bridge","--env","agents/provisioned/<agent>/agent.env"]}`
  under `mcpServers.aif`. On macOS, aif merges it into
  `~/Library/Application Support/Claude/claude_desktop_config.json` or `~/.cursor/mcp.json`,
  keeps other entries, and refuses to touch a file that is not valid JSON. On every other OS it
  prints the JSON for you to paste. Restart the host app afterward.

### `aif doctor`

Runs these checks with a 3 second timeout. A check passes on any HTTP status below 500.

| Check | Target |
|---|---|
| Keycloak | `http://localhost:9000/health/ready` |
| identity-service | `<identity-service URL>/health`, with the client certificate described below |
| gateway | `http://localhost:9091/metrics` |
| Provisioned agents | Counts `agents/provisioned/*/agent.json` |
| Tool backends | `GET` on each distinct `url` in `tool-endpoints.yaml` |

`aif doctor` exits 0 even when a check prints `FAIL`. Read the output.

## How aif reaches identity-service

| Setting | Resolution |
|---|---|
| Client certificate, key, CA | `AIF_IDENTITY_CLIENT_CERT`, `AIF_IDENTITY_CLIENT_KEY`, `AIF_IDENTITY_CA` if any of them is set. Otherwise `identity-service/tls/client.crt`, `client.key`, and `client-ca.crt` when all three exist (written by `scripts/gen-secrets.sh`). Otherwise none. |
| Base URL | `AIF_IDENTITY_URL` if set; else `https://localhost:8082` when a certificate was found; else `http://localhost:8082`. |
| Partial settings | If some but not all three certificate variables are set, aif fails with `identity-service mTLS: client cert, key and CA must all be present` instead of falling back to plain HTTP. |

The TLS client requires TLS 1.3 and trusts only the given CA. With the shipped stack no setup is
needed: `make app-up` writes the dev certificates and aif finds them.

## Files aif reads and writes

| Path | Read | Written |
|---|---|---|
| `agents/<name>.yaml` | existence check | `aif agent add` (mode 0644); deleted by `aif agent remove` |
| `agents/provisioned/<name>/agent.json` | `revoke`, `remove`, `doctor` | never (deleted by `remove`) |
| `agents/provisioned/<name>/agent.env` | existence check for `connect` | never |
| `cmd/provision-agents/tool-endpoints.yaml` | `tool`, `doctor` | `aif tool` (mode 0644) |
| `identity-service/tls/client.crt`, `client.key`, `client-ca.crt` | fallback client certificate | never |
| `.aif/<name>.proxy.json`, `.aif/<name>.mcp-adapter.json` | liveness of background processes | `{"pid","port"}` on start; removed on stop |
| `.aif/<name>.proxy.log`, `.aif/<name>.mcp-adapter.log` | shown if the process dies at start | process output |
| macOS Claude Desktop or Cursor MCP config | merge | `aif connect claude\|cursor` (macOS only) |

Background processes are started in their own session, so they keep running after aif exits.
aif checks the process is still alive 400 ms after start and prints its log if not. A state file
whose pid is dead counts as not running.

## Requirements for `connect` and `tool --mcp-command`

aif runs `python3` from your `PATH` with its working directory set to `sdk/python`, so the
`aif_client` package itself is found there. Its dependencies (`httpx`, `cryptography`, `mcp`) must
be importable by that same `python3`. Install the SDK into it, or activate the virtual
environment that has it before you run aif. See [sdk/python/README.md](../../sdk/python/README.md).
If a dependency is missing, the process exits at once and aif prints its log.

## Security notes

> [!WARNING]
> `aif tool add --mcp-command` starts the adapter listening on `0.0.0.0` over plain HTTP with no
> authentication, because aif passes no TLS flags. Anyone who can reach that port can call the MCP
> server behind it. The route stores the host's LAN address (the local address of a route lookup
> toward `8.8.8.8`; no packet is sent), so it also needs a default route. Use it only on a trusted
> network. For mutual TLS on that hop, run the adapter yourself; see
> [docs/MTLS_SETUP.md](../../docs/MTLS_SETUP.md) and [docs/DEPLOYMENT.md](../../docs/DEPLOYMENT.md).

- `aif connect curl|node` starts a proxy on `127.0.0.1` without a proxy token, so any local process
  can send requests as that agent while it runs.
- `aif connect claude|cursor` writes host config files only on macOS, and the `--env` path it
  writes is relative (`agents/provisioned/<agent>/agent.env`). The host app starts the bridge from
  its own working directory, so you may need to make that path absolute.
- `aif agent revoke` is not instant at the gateway (cache TTL above) and leaves the Keycloak client
  in place. Re-adding an agent with the same name reuses that client and its secret.
- `aif down` removes volumes. `aif agent remove` deletes the agent's key and credentials.

## Change it for your deployment

| Knob | Where | Notes |
|---|---|---|
| identity-service URL | `AIF_IDENTITY_URL` | Default `https://localhost:8082` or `http://localhost:8082` as above. |
| Control-plane client certificate | `AIF_IDENTITY_CLIENT_CERT`, `AIF_IDENTITY_CLIENT_KEY`, `AIF_IDENTITY_CA` | Set all three. The certificate's CN must be allowed by identity-service; `revoke` and `remove` need the revoke role. See [identity-service/README.md](../../identity-service/README.md#authorization). |
| Defaults for `agent add` | `cmdAgentAdd` in [`agent.go`](agent.go) | `--provider custom` and `--max-depth 1` are flag defaults; `delegation_expires_hours: 720` is fixed. For other values, edit `agents/<name>.yaml` and reprovision. |
| Health check URLs | `cmdDoctor` in [`doctor.go`](doctor.go) | Hard-coded to `localhost:9000` and `localhost:9091`. |
| Revoke timeout | `cmdAgentRevoke` in [`agent.go`](agent.go) | 10 seconds; the server may take longer to commit. |

## Troubleshooting

<details><summary><code>aif: no Makefile found in ... or any parent directory</code></summary>

Run aif from inside the repository. It locates the root by the nearest `Makefile`.

</details>

<details><summary><code>aif agent revoke</code> fails with <code>revoke failed, HTTP 400</code> or a TLS error</summary>

aif spoke plain HTTP to the mTLS listener, or used the wrong certificate. Check that
`identity-service/tls/client.crt`, `client.key`, and `client-ca.crt` all exist, or set all three
`AIF_IDENTITY_*` certificate variables. `HTTP 403` means the certificate's CN lacks the revoke role.
`HTTP 500` can mean the agent is already revoked.

</details>

<details><summary><code>aif agent revoke &lt;name&gt;</code> says <code>not provisioned</code></summary>

aif looks for `agents/provisioned/<name>/agent.json`, where `<name>` comes from the file name you
passed. If the manifest's `name` field differs from its file name, pass the `name` value.

</details>

<details><summary><code>proxy exited immediately</code> or <code>mcp-adapter exited immediately</code></summary>

The log printed below the message shows the Python error. Usually the SDK dependencies are not
installed for the `python3` on your `PATH`. Install the SDK, then retry.

</details>

<details><summary>A new tool route has no effect</summary>

If `TOOL_ROUTES_PATH` is not set yet, set `TOOL_ROUTES_PATH=/app/tool-routes.yaml` in the root
`.env` and run `docker compose up -d gateway`. If it is already set, run
`docker compose restart gateway`. The gateway reads the routing file only at startup.

</details>

<details><summary>A tool added to an existing agent's manifest is still denied</summary>

`make provision` skips agents that are already active. Edit the manifest, then run
`aif agent <name>.yaml --reprovision --yes`. That revokes and re-issues every active agent in
`agents/`, each with a new identity and Keycloak client secret.

</details>

## Related

- [cmd/provision-agents/README.md](../provision-agents/README.md): what `make provision` does
- [agents/README.md](../../agents/README.md): manifest fields and the provisioned bundle
- [identity-service/README.md](../../identity-service/README.md): the API aif calls
- [sdk/python/README.md](../../sdk/python/README.md): proxy, MCP bridge, and MCP adapter
- [docs/DEPLOYMENT.md](../../docs/DEPLOYMENT.md): integrating an existing tool server
- [docs/PROVIDER_SETUP.md](../../docs/PROVIDER_SETUP.md): connecting LLM providers

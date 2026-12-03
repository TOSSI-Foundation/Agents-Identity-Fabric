# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""stdio MCP server -- lets Claude Desktop/Cursor/Continue call an agent's
tools through the gateway, no sidecar, no port, no JSON-RPC hand-rolling.

    python3 -m aif_client.mcp_bridge --env agents/provisioned/<name>/agent.env

Each request builds a fresh AIFAgent from agent.env rather than caching one at
startup: AgentConfig.from_env re-reads the file every call, so growing an
agent's access is `make provision-reprovision` on the manifest -- no bridge
restart. A cached AIFAgent would keep using the old, reprovision-invalidated
cert/secret and start failing tools/call with auth errors.
"""

from __future__ import annotations

import argparse
import asyncio

from mcp import types
from mcp.server import Server
from mcp.server.stdio import stdio_server

from .client import AIFAgent
from .errors import AuthenticationError, GatewayError, PermissionDeniedError


def _make_list_tools(env_path: str):
    async def on_list_tools(ctx, params):
        with AIFAgent.from_env(env_path) as agent:
            tools = [
                types.Tool(name=s, description=f"AIF-granted tool: {s}", inputSchema={"type": "object"})
                for s in agent.scopes
            ]
        return types.ListToolsResult(tools=tools)

    return on_list_tools


def _make_call_tool(env_path: str):
    async def on_call_tool(ctx, params):
        with AIFAgent.from_env(env_path) as agent:
            try:
                resp = agent.call(params.name, params.arguments or {})
            except (PermissionDeniedError, AuthenticationError, GatewayError) as e:
                return types.CallToolResult(content=[types.TextContent(type="text", text=str(e))], isError=True)
        return types.CallToolResult(content=[types.TextContent(type="text", text=resp.text)])

    return on_call_tool


def build_server(env_path: str) -> Server:
    return Server("aif-tools", on_list_tools=_make_list_tools(env_path), on_call_tool=_make_call_tool(env_path))


async def _run(env_path: str) -> None:
    server = build_server(env_path)
    async with stdio_server() as (read_stream, write_stream):
        await server.run(read_stream, write_stream, server.create_initialization_options())


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--env", required=True, help="path to agent.env")
    args = ap.parse_args()
    asyncio.run(_run(args.env))


if __name__ == "__main__":
    main()

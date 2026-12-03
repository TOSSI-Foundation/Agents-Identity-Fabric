# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Minimal real MCP server (stdio) for test_mcp_adapter.py to spawn as a
subprocess -- exercises the adapter against an actual MCP server process,
not a mock, since spawning+talking-over-stdio is exactly the risky part.
"""
import asyncio

from mcp import types
from mcp.server import Server
from mcp.server.stdio import stdio_server


async def on_list_tools(ctx, params):
    return types.ListToolsResult(tools=[types.Tool(name="echo", description="echo", inputSchema={"type": "object"})])


async def on_call_tool(ctx, params):
    text = (params.arguments or {}).get("text", "")
    return types.CallToolResult(content=[types.TextContent(type="text", text=f"echo:{text}")])


async def _run():
    server = Server("fixture", on_list_tools=on_list_tools, on_call_tool=on_call_tool)
    async with stdio_server() as (read, write):
        await server.run(read, write, server.create_initialization_options())


if __name__ == "__main__":
    asyncio.run(_run())

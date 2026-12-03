# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""aif-client -- Python SDK for the Agent Identity Fabric.

Collapses the per-request auth stack an agent would otherwise hand-roll
(mTLS + OAuth2 client_credentials + DPoP proof + token refresh) into::

    from aif_client import AIFAgent

    agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
    resp = agent.call("example_tool", {"note": "hello"})

For non-Python agents, run the bundled sidecar and speak plain HTTP to it::

    python3 -m aif_client.proxy --env agents/provisioned/my-agent/agent.env --port 4001
"""

from .client import AIFAgent, AIFResponse
from .config import AgentConfig
from .dpop import DPoPKey
from .errors import (
    AIFError,
    AuthenticationError,
    ConfigError,
    GatewayError,
    PermissionDeniedError,
    TokenError,
)

__version__ = "0.1.0"

__all__ = [
    "AIFAgent",
    "AIFResponse",
    "AgentConfig",
    "DPoPKey",
    "AIFError",
    "ConfigError",
    "TokenError",
    "GatewayError",
    "AuthenticationError",
    "PermissionDeniedError",
]

# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""AIFAgent -- the one object an agent developer touches.

    from aif_client import AIFAgent

    agent = AIFAgent.from_env("agents/provisioned/my-agent/agent.env")
    result = agent.post("/example_tool", {"note": "hello"})

Everything underneath -- mTLS, the DPoP-bound token, a fresh DPoP proof per
request, retry-on-401 -- is handled here so the caller never sees it. The
gateway still runs all five checks on every call; the SDK's only job is to
produce a request that can pass them.
"""

from __future__ import annotations

import json as jsonlib
import ssl
from typing import Any, Mapping

import httpx

from .config import AgentConfig
from .dpop import DPoPKey
from .errors import AuthenticationError, GatewayError, PermissionDeniedError
from .token import TokenManager


def _htu(url: str) -> str:
    """RFC 9449 htu: scheme://host[:port]/path -- no query, no fragment.

    Must equal what the gateway reconstructs in ``buildHTU``: the scheme, the
    Host header this client sends, and the path. httpx normalizes the URL
    before sending (lowercase host, default port dropped), so the proof is
    built from that same normalized form. ``GATEWAY_URL=https://Host:443``
    then signs ``https://host/...``, exactly what the gateway rebuilds.
    """
    u = httpx.URL(url)
    return f"{u.scheme}://{u.netloc.decode('ascii')}{u.path or '/'}"


class AIFResponse:
    """A thin, friendly wrapper over the gateway's HTTP response."""

    def __init__(self, resp: httpx.Response) -> None:
        self._resp = resp

    @property
    def status_code(self) -> int:
        return self._resp.status_code

    @property
    def headers(self) -> httpx.Headers:
        return self._resp.headers

    @property
    def text(self) -> str:
        return self._resp.text

    def json(self) -> Any:
        return self._resp.json()

    def __repr__(self) -> str:
        return f"<AIFResponse {self.status_code}>"


class AIFAgent:
    """Authenticated client for one provisioned agent."""

    def __init__(self, config: AgentConfig, *, dpop_key: DPoPKey | None = None) -> None:
        self._cfg = config
        self._key = dpop_key or DPoPKey()

        # mTLS in one SSL context: trust the gateway's server cert (cafile) and
        # present the agent's client cert (load_cert_chain).
        ctx = ssl.create_default_context(cafile=config.gateway_ca_path)
        ctx.load_cert_chain(certfile=config.cert_path, keyfile=config.key_path)
        self._http = httpx.Client(base_url=config.gateway_url, verify=ctx, timeout=30.0)
        self._tokens = TokenManager(
            config.token_url,
            config.client_id,
            config.client_secret,
            self._key,
            scope=config.scope,
        )

    # -- construction -------------------------------------------------------

    @classmethod
    def from_env(cls, env_path: str, *, dpop_key: DPoPKey | None = None) -> "AIFAgent":
        return cls(AgentConfig.from_env(env_path), dpop_key=dpop_key)

    # -- identity (read-only, for logging/attribution) ----------------------

    @property
    def did(self) -> str:
        return self._cfg.did

    @property
    def scopes(self) -> list[str]:
        return self._cfg.scopes()

    # -- request surface ----------------------------------------------------

    def get(self, path: str, **kwargs: Any) -> AIFResponse:
        return self.request("GET", path, **kwargs)

    def post(self, path: str, body: Any = None, **kwargs: Any) -> AIFResponse:
        return self.request("POST", path, body=body, **kwargs)

    def call(self, tool: str, body: Any = None, **kwargs: Any) -> AIFResponse:
        """Invoke a tool by name. ``call("example_tool", {...})`` == POST /example_tool."""
        path = tool if tool.startswith("/") else "/" + tool
        return self.request("POST", path, body=body, **kwargs)

    def request(
        self,
        method: str,
        path: str,
        *,
        body: Any = None,
        headers: Mapping[str, str] | None = None,
    ) -> AIFResponse:
        """Send one authenticated request through the gateway.

        On a 401 the token is force-refreshed once and the request retried --
        this covers a token that expired between refresh checks or was rotated
        server-side. A second 401 is surfaced as :class:`AuthenticationError`.
        """
        content, extra = self._encode_body(body)
        base_headers = dict(headers or {})
        base_headers.update(extra)

        resp = self._send(method, path, content, base_headers, force_token_refresh=False)
        if resp.status_code == 401:
            resp = self._send(method, path, content, base_headers, force_token_refresh=True)

        if resp.status_code == 401:
            raise AuthenticationError(resp.status_code, resp.text)
        if resp.status_code == 403:
            raise PermissionDeniedError(resp.status_code, resp.text)
        if resp.status_code >= 400:
            raise GatewayError(resp.status_code, resp.text)
        return AIFResponse(resp)

    # -- internals ----------------------------------------------------------

    def _send(
        self,
        method: str,
        path: str,
        content: bytes | None,
        headers: dict[str, str],
        *,
        force_token_refresh: bool,
    ) -> httpx.Response:
        url = self._cfg.gateway_url + (path if path.startswith("/") else "/" + path)
        token = self._tokens.token(force_refresh=force_token_refresh)

        req_headers = dict(headers)
        # Fresh DPoP proof bound to this method + URL, new jti each time.
        req_headers["DPoP"] = self._key.proof(method, _htu(url), access_token=token)
        # The gateway reads the token under the DPoP or the Bearer scheme
        # (gateway/checker.go extractBearer); Bearer also works with gateways
        # that predate the DPoP scheme.
        req_headers["Authorization"] = f"Bearer {token}"

        return self._http.request(method, path, content=content, headers=req_headers)

    @staticmethod
    def _encode_body(body: Any) -> tuple[bytes | None, dict[str, str]]:
        if body is None:
            return None, {}
        if isinstance(body, (bytes, bytearray)):
            return bytes(body), {}
        if isinstance(body, str):
            return body.encode("utf-8"), {}
        # dict/list -> JSON
        return jsonlib.dumps(body).encode("utf-8"), {"Content-Type": "application/json"}

    # -- lifecycle ----------------------------------------------------------

    def close(self) -> None:
        self._tokens.close()
        self._http.close()

    def __enter__(self) -> "AIFAgent":
        return self

    def __exit__(self, *exc: object) -> None:
        self.close()

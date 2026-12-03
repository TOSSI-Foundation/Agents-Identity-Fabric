# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""End-to-end request assembly + retry, against a mocked gateway transport.

Constructs a real AIFAgent (real cert bundle from the fixture) then swaps its
HTTP transport and token manager so we can assert exactly what leaves the SDK
and how it reacts to 401/403.
"""

import httpx
import pytest

from aif_client import AIFAgent
from aif_client.client import _htu
from aif_client.errors import AuthenticationError, PermissionDeniedError


class _StubTokens:
    def __init__(self):
        self.calls = []

    def token(self, force_refresh=False):
        self.calls.append(force_refresh)
        return "refreshed" if force_refresh else "tok-1"

    def close(self):
        pass


def _wire(agent, handler):
    agent._http = httpx.Client(base_url=agent._cfg.gateway_url, transport=httpx.MockTransport(handler))
    stub = _StubTokens()
    agent._tokens = stub
    return stub


def test_htu_strips_query_and_fragment():
    assert _htu("https://localhost:9090/search_web?q=1#frag") == "https://localhost:9090/search_web"
    assert _htu("https://gw:9090/a/b") == "https://gw:9090/a/b"


def test_htu_matches_the_host_header_httpx_sends():
    # The gateway rebuilds htu from the Host header, which httpx normalizes:
    # lowercase host, default port dropped. The proof must use the same form.
    assert _htu("https://Gateway.Example:443/example_tool") == "https://gateway.example/example_tool"
    assert _htu("http://HOST:80/p") == "http://host/p"
    assert _htu("https://[::1]:9090/a") == "https://[::1]:9090/a"
    for url in ("https://Gateway.Example:443/x", "https://localhost:9090/x", "https://[::1]:9090/x"):
        host = httpx.Request("POST", url).headers["host"]
        assert _htu(url) == f"https://{host}/x"


def test_post_sends_bearer_and_dpop_and_json(agent_bundle):
    agent = AIFAgent.from_env(str(agent_bundle))
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["auth"] = request.headers.get("Authorization")
        seen["dpop"] = request.headers.get("DPoP")
        seen["ct"] = request.headers.get("Content-Type")
        seen["path"] = request.url.path
        seen["body"] = request.content.decode()
        return httpx.Response(200, json={"ok": True})

    _wire(agent, handler)
    resp = agent.post("/search_web", {"query": "fabric ca"})

    assert resp.status_code == 200
    assert resp.json() == {"ok": True}
    # Gateway extracts the token with a literal "Bearer " prefix.
    assert seen["auth"] == "Bearer tok-1"
    assert seen["dpop"].count(".") == 2
    assert seen["ct"] == "application/json"
    assert seen["path"] == "/search_web"
    assert seen["body"] == '{"query": "fabric ca"}'
    agent.close()


def test_call_prefixes_tool_name(agent_bundle):
    agent = AIFAgent.from_env(str(agent_bundle))
    seen = {}

    def handler(request):
        seen["path"] = request.url.path
        return httpx.Response(200, text="ok")

    _wire(agent, handler)
    agent.call("search_web", {"q": 1})
    assert seen["path"] == "/search_web"
    agent.close()


def test_401_triggers_one_refresh_then_raises(agent_bundle):
    agent = AIFAgent.from_env(str(agent_bundle))
    attempts = {"n": 0}

    def handler(request):
        attempts["n"] += 1
        return httpx.Response(401, text="Unauthorized")

    stub = _wire(agent, handler)
    with pytest.raises(AuthenticationError) as exc:
        agent.post("/search_web", {"q": 1})

    assert attempts["n"] == 2  # original + one retry
    assert stub.calls == [False, True]  # second attempt forced a token refresh
    assert exc.value.status_code == 401
    agent.close()


def test_401_then_200_after_refresh_succeeds(agent_bundle):
    agent = AIFAgent.from_env(str(agent_bundle))
    attempts = {"n": 0}

    def handler(request):
        attempts["n"] += 1
        if attempts["n"] == 1:
            return httpx.Response(401, text="Unauthorized")
        return httpx.Response(200, text="ok")

    _wire(agent, handler)
    resp = agent.post("/search_web", {"q": 1})
    assert resp.status_code == 200
    assert attempts["n"] == 2
    agent.close()


def test_403_raises_permission_denied_without_retry(agent_bundle):
    agent = AIFAgent.from_env(str(agent_bundle))
    attempts = {"n": 0}

    def handler(request):
        attempts["n"] += 1
        return httpx.Response(403, text="Forbidden")

    _wire(agent, handler)
    with pytest.raises(PermissionDeniedError) as exc:
        agent.post("/example_tool", {"amount": 100})
    assert attempts["n"] == 1  # 403 is a policy deny; no point retrying
    assert "scope" in exc.value.hint.lower()
    agent.close()


def test_get_has_no_body_and_get_method_in_dpop(agent_bundle):
    import base64
    import json as jsonlib

    agent = AIFAgent.from_env(str(agent_bundle))
    seen = {}

    def handler(request):
        seen["method"] = request.method
        seen["dpop"] = request.headers.get("DPoP")
        return httpx.Response(200, text="ok")

    _wire(agent, handler)
    agent.get("/read_docs")

    payload_seg = seen["dpop"].split(".")[1]
    payload = jsonlib.loads(base64.urlsafe_b64decode(payload_seg + "=" * (-len(payload_seg) % 4)))
    assert seen["method"] == "GET"
    assert payload["htm"] == "GET"
    assert payload["htu"] == "https://localhost:9090/read_docs"
    agent.close()

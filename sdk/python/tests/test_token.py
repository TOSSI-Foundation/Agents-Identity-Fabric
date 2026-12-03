# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Token acquisition, caching, refresh timing, and error mapping."""

import time

import httpx
import pytest

from aif_client.dpop import DPoPKey
from aif_client.errors import TokenError
from aif_client.token import TokenManager

TOKEN_URL = "http://kc.local/realms/agent-identity/protocol/openid-connect/token"


def _manager(handler, key=None):
    transport = httpx.MockTransport(handler)
    http = httpx.Client(transport=transport)
    return TokenManager(TOKEN_URL, "web-searcher", "s3cr3t", key or DPoPKey(), http=http)


def test_fetches_and_sends_dpop_and_basic_auth():
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["dpop"] = request.headers.get("DPoP")
        seen["auth"] = request.headers.get("Authorization")
        seen["body"] = request.content.decode()
        return httpx.Response(200, json={"access_token": "tok-1", "expires_in": 300})

    tm = _manager(handler)
    assert tm.token() == "tok-1"
    assert seen["dpop"] and seen["dpop"].count(".") == 2  # a compact JWS
    assert seen["auth"].startswith("Basic ")  # client_secret via Basic auth
    assert "grant_type=client_credentials" in seen["body"]
    assert "client_secret" not in seen["body"]  # never in the body


def test_caches_until_refresh_window():
    calls = {"n": 0}

    def handler(request):
        calls["n"] += 1
        return httpx.Response(200, json={"access_token": f"tok-{calls['n']}", "expires_in": 300})

    tm = _manager(handler)
    assert tm.token() == "tok-1"
    assert tm.token() == "tok-1"  # cached, no second fetch
    assert calls["n"] == 1


def test_force_refresh_refetches():
    calls = {"n": 0}

    def handler(request):
        calls["n"] += 1
        return httpx.Response(200, json={"access_token": f"tok-{calls['n']}", "expires_in": 300})

    tm = _manager(handler)
    assert tm.token() == "tok-1"
    assert tm.token(force_refresh=True) == "tok-2"
    assert calls["n"] == 2


def test_refresh_after_lifetime_elapses():
    calls = {"n": 0}

    def handler(request):
        calls["n"] += 1
        return httpx.Response(200, json={"access_token": f"tok-{calls['n']}", "expires_in": 10})

    tm = _manager(handler)
    assert tm.token() == "tok-1"
    # Force the refresh clock into the past; next token() must refetch.
    tm._refresh_after = time.monotonic() - 1
    assert tm.token() == "tok-2"


def test_non_200_raises_token_error():
    def handler(request):
        return httpx.Response(401, json={"error": "invalid_client"})

    with pytest.raises(TokenError, match="401"):
        _manager(handler).token()


def test_error_field_raises():
    def handler(request):
        return httpx.Response(200, json={"error": "unauthorized_client"})

    with pytest.raises(TokenError, match="unauthorized_client"):
        _manager(handler).token()


def test_missing_access_token_raises():
    def handler(request):
        return httpx.Response(200, json={"expires_in": 300})

    with pytest.raises(TokenError, match="no access_token"):
        _manager(handler).token()

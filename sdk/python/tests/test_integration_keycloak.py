# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Live integration test against a running Keycloak.

Proves the single most important runtime property the offline tests cannot:
that Keycloak *accepts* the SDK's DPoP proof and mints a token whose
``cnf.jkt`` equals the SDK key's thumbprint -- i.e. the exact binding the
gateway later enforces.

Skipped unless Keycloak is reachable AND a client secret is provided:

    export AIF_KC_URL=http://localhost:8080          # optional, this is the default
    export AIF_KC_CLIENT=e2e-allow                   # a client from the realm
                                                     # (created by oauth/scripts/bootstrap-keycloak.sh)
    export AIF_KC_SECRET=<secret>                    # its client secret
    pytest tests/test_integration_keycloak.py -v
"""

import base64
import json
import os

import httpx
import pytest

from aif_client.dpop import DPoPKey
from aif_client.token import TokenManager

KC_URL = os.environ.get("AIF_KC_URL", "http://localhost:8080")
REALM = os.environ.get("AIF_KC_REALM", "agent-identity")
CLIENT = os.environ.get("AIF_KC_CLIENT", "")
SECRET = os.environ.get("AIF_KC_SECRET", "")
# The resource server (the gateway) introspects with its own client, because a
# Keycloak client cannot introspect a token whose audience isn't itself.
INTROSPECT_CLIENT = os.environ.get("AIF_KC_INTROSPECT_CLIENT", "")
INTROSPECT_SECRET = os.environ.get("AIF_KC_INTROSPECT_SECRET", "")

TOKEN_URL = f"{KC_URL}/realms/{REALM}/protocol/openid-connect/token"
INTROSPECT_URL = f"{TOKEN_URL}/introspect"


def _keycloak_up() -> bool:
    try:
        r = httpx.get(f"{KC_URL}/realms/{REALM}/.well-known/openid-configuration", timeout=3)
        return r.status_code == 200
    except httpx.HTTPError:
        return False


pytestmark = pytest.mark.skipif(
    not (CLIENT and SECRET and _keycloak_up()),
    reason="set AIF_KC_CLIENT/AIF_KC_SECRET and run Keycloak to exercise the live DPoP path",
)


def _decode_payload(token: str) -> dict:
    seg = token.split(".")[1]
    return json.loads(base64.urlsafe_b64decode(seg + "=" * (-len(seg) % 4)))


def test_dpop_bound_token_binds_to_our_key():
    key = DPoPKey()
    tm = TokenManager(TOKEN_URL, CLIENT, SECRET, key)
    token = tm.token()

    payload = _decode_payload(token)
    assert payload["iss"] == f"{KC_URL}/realms/{REALM}"
    cnf = payload.get("cnf")
    assert cnf and cnf.get("jkt"), "token is not DPoP-bound (no cnf.jkt)"
    assert cnf["jkt"] == key.thumbprint(), "cnf.jkt does not match the SDK key thumbprint"
    tm.close()


@pytest.mark.skipif(
    not (INTROSPECT_CLIENT and INTROSPECT_SECRET),
    reason="set AIF_KC_INTROSPECT_CLIENT/SECRET (e.g. gateway-introspect) to test introspection",
)
def test_token_introspects_active_with_binding():
    """Introspect exactly as the gateway does, and confirm the bound claims.

    This is the token as the gateway's check 3 sees it: active, DPoP-bound
    (cnf.jkt == our key), and carrying the agent's granted scope.
    """
    key = DPoPKey()
    tm = TokenManager(TOKEN_URL, CLIENT, SECRET, key)
    token = tm.token()

    resp = httpx.post(
        INTROSPECT_URL,
        data={"token": token},
        auth=(INTROSPECT_CLIENT, INTROSPECT_SECRET),
        timeout=10,
    )
    assert resp.status_code == 200
    data = resp.json()
    assert data.get("active") is True
    assert data.get("cnf", {}).get("jkt") == key.thumbprint()
    assert data.get("scope")  # the gateway forwards this as X-Agent-Scope
    tm.close()

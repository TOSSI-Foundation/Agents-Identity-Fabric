# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""DPoP-bound access-token lifecycle against Keycloak.

Flow (matches ``scripts/test_oauth_dpop_test.go``):

1. POST ``grant_type=client_credentials`` to ``KEYCLOAK_TOKEN_URL``.
2. Authenticate the client with HTTP Basic (id:secret) -- never in the body.
3. Attach a DPoP proof (``DPoP`` header) for ``POST <token_url>`` signed with
   the agent's long-lived :class:`~aif_client.dpop.DPoPKey`.
4. Keycloak returns a token whose ``cnf.jkt`` is that key's thumbprint.

The token is cached and refreshed once 80% of its lifetime has passed or 5
seconds before expiry, whichever is later (295 s for a 300 s token); a 401 at
the gateway also triggers one refresh and retry. The same :class:`DPoPKey` is used here and at the
gateway, so ``cnf.jkt`` stays stable across refreshes.
"""

from __future__ import annotations

import threading
import time

import httpx

from .dpop import DPoPKey
from .errors import TokenError

# Refresh once the token is this far through its advertised lifetime.
_REFRESH_AT = 0.80
# Never treat a lifetime as longer than this even if Keycloak says so; and
# subtract a small floor so clock skew can't hand out an already-dead token.
_MIN_SKEW_SECONDS = 5.0


class TokenManager:
    """Fetches, caches, and refreshes one agent's DPoP-bound access token."""

    def __init__(
        self,
        token_url: str,
        client_id: str,
        client_secret: str,
        dpop_key: DPoPKey,
        *,
        scope: str = "",
        http: httpx.Client | None = None,
    ) -> None:
        self._token_url = token_url
        self._client_id = client_id
        self._client_secret = client_secret
        # Keycloak client scopes provisioned as "optional" (the default for
        # scopes cmd/provision-agents assigns) are NOT included in a
        # client_credentials token unless explicitly requested via `scope=`.
        # Without this, agents silently get a token with an empty scope claim
        # and every gateway call is denied at Check 5 (OPA), even in-scope
        # ones -- discovered via a full live load test, not theoretical.
        self._scope = scope
        self._key = dpop_key
        # Plain client -- the token endpoint is normal TLS, not mTLS.
        self._http = http or httpx.Client(timeout=10.0)
        self._owns_http = http is None

        self._lock = threading.Lock()
        self._access_token: str | None = None
        self._refresh_after: float = 0.0

    def token(self, *, force_refresh: bool = False) -> str:
        """Return a valid access token, fetching/refreshing if needed."""
        with self._lock:
            if force_refresh or self._access_token is None or time.monotonic() >= self._refresh_after:
                self._fetch_locked()
            assert self._access_token is not None
            return self._access_token

    def _fetch_locked(self) -> None:
        proof = self._key.proof("POST", self._token_url)
        data = {"grant_type": "client_credentials", "client_id": self._client_id}
        if self._scope:
            data["scope"] = self._scope
        try:
            resp = self._http.post(
                self._token_url,
                data=data,
                headers={
                    "Content-Type": "application/x-www-form-urlencoded",
                    "DPoP": proof,
                },
                auth=(self._client_id, self._client_secret),
            )
        except httpx.HTTPError as exc:  # network / TLS / timeout
            raise TokenError(f"token request to {self._token_url} failed: {exc}") from exc

        if resp.status_code != 200:
            raise TokenError(
                f"token endpoint returned {resp.status_code}: {resp.text.strip()}"
            )

        try:
            body = resp.json()
        except ValueError as exc:
            raise TokenError(f"token endpoint returned non-JSON: {resp.text[:200]}") from exc

        if body.get("error"):
            raise TokenError(f"token error: {body.get('error')} {body.get('error_description', '')}".strip())

        access = body.get("access_token")
        if not access:
            raise TokenError("token response contained no access_token")

        lifetime = float(body.get("expires_in", 300))
        # Refresh well before expiry; clamp so a tiny lifetime still refreshes.
        window = max(lifetime * _REFRESH_AT, lifetime - _MIN_SKEW_SECONDS, 0.0)
        self._access_token = access
        self._refresh_after = time.monotonic() + window

    def close(self) -> None:
        if self._owns_http:
            self._http.close()

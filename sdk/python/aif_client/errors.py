# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Exception hierarchy for the AIF client.

The gateway is fail-closed and deliberately terse: checks 1-4 (mTLS, DPoP,
token, Fabric) all return ``401 Unauthorized``; the token-to-certificate
binding, the action-name rule and the policy return ``403 Forbidden``; an
unreadable body or a query string returns 400, routing or downstream failure
502, and an unsignable decision record 503.
The body does not name the failing check, so the SDK cannot either -- it maps
status codes to exception types and attaches the most likely causes as a hint
rather than pretending to know which of the four 401 checks tripped.
"""

from __future__ import annotations


class AIFError(Exception):
    """Base class for every error raised by the SDK."""


class ConfigError(AIFError):
    """agent.env is missing, unreadable, or missing a required field."""


class TokenError(AIFError):
    """Acquiring or refreshing the DPoP-bound access token from Keycloak failed."""


class GatewayError(AIFError):
    """The gateway returned a non-2xx status. Carries the raw status/body."""

    def __init__(self, status_code: int, body: str, hint: str = "") -> None:
        self.status_code = status_code
        self.body = body
        self.hint = hint
        msg = f"gateway returned {status_code}: {body.strip() or '<empty>'}"
        if hint:
            msg += f"\n  hint: {hint}"
        super().__init__(msg)


class AuthenticationError(GatewayError):
    """401 -- one of mTLS / DPoP / token / Fabric checks denied (which one is opaque)."""

    _HINT = (
        "401 comes from one of checks 1-4 (mTLS cert, DPoP proof, access token, "
        "or Fabric ledger). Common causes: agent cert not trusted by the gateway "
        "CA, clock skew > 60s (DPoP iat), token expired/revoked, or the agent is "
        "revoked / unknown on the ledger."
    )

    def __init__(self, status_code: int, body: str) -> None:
        super().__init__(status_code, body, hint=self._HINT)


class PermissionDeniedError(GatewayError):
    """403 -- identity verified, but binding, action name, or policy refused the call."""

    _HINT = (
        "403 means identity was proven but the request was refused: the action "
        "is not in the agent's granted scope, delegation depth or chain expiry "
        "failed the policy, the token belongs to a different agent than the "
        "certificate, or the path is not a single action name. A 403 returned "
        "by the tool server itself is also raised as this error."
    )

    def __init__(self, status_code: int, body: str) -> None:
        super().__init__(status_code, body, hint=self._HINT)

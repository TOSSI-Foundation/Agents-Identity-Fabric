# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""DPoP proof generation (RFC 9449).

This module produces DPoP proof JWTs that the trust gateway
(`gateway/dpop.go`) and Keycloak's token endpoint both accept. The wire
format is matched byte-for-byte to the Go reference implementation in
`scripts/test_oauth_dpop_test.go`:

- JOSE header: ``{"typ":"dpop+jwt","alg":"ES256","jwk":{EC P-256 public key}}``
- Payload:     ``{"jti","htm","htu","iat"}`` (RFC 9449 s4.2), plus ``ath`` --
  base64url(SHA-256(access token)) -- on every gateway call, so the proof is bound
  to the token it accompanies and not only to the key. Omitted at the token
  endpoint, where no access token exists yet.
- Signature:   ES256 = ECDSA/P-256/SHA-256, encoded as raw ``r||s`` (64 bytes),
  base64url without padding (RFC 7518 s3.4) -- **not** DER.

One :class:`DPoPKey` is created per :class:`~aif_client.client.AIFAgent` and
reused for the agent's lifetime. That is deliberate: the JWK thumbprint
(``jkt``) derived from this key is what Keycloak binds into the access token
as ``cnf.jkt`` and what the gateway recomputes from the proof and compares.
Same key for the token request and every gateway request => the binding holds
across token refreshes.
"""

from __future__ import annotations

import base64
import hashlib
import json
import os
import time

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.asymmetric.utils import decode_dss_signature


def _b64url(data: bytes) -> str:
    """base64url-encode without padding (RFC 7515 Appendix C)."""
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _p256_coord(value: int) -> bytes:
    """Fixed 32-byte big-endian encoding of a P-256 coordinate."""
    return value.to_bytes(32, byteorder="big")


class DPoPKey:
    """An ECDSA P-256 keypair plus the DPoP proof machinery around it."""

    def __init__(self, private_key: ec.EllipticCurvePrivateKey | None = None) -> None:
        self._priv = private_key or ec.generate_private_key(ec.SECP256R1())
        numbers = self._priv.public_key().public_numbers()
        self._jwk = {
            "kty": "EC",
            "crv": "P-256",
            "x": _b64url(_p256_coord(numbers.x)),
            "y": _b64url(_p256_coord(numbers.y)),
        }

    @property
    def public_jwk(self) -> dict[str, str]:
        """Public JWK embedded in the DPoP header (member order kty,crv,x,y)."""
        return dict(self._jwk)

    def thumbprint(self) -> str:
        """RFC 7638 JWK thumbprint -- the value the gateway checks as cnf.jkt.

        Canonical JSON uses the lexicographically-ordered required members
        for an EC key: ``crv, kty, x, y``. The gateway computes the same value
        in ``gateway/dpop.go``; we only expose it for tests and diagnostics --
        the gateway is authoritative at runtime.
        """
        canonical = json.dumps(
            {"crv": "P-256", "kty": "EC", "x": self._jwk["x"], "y": self._jwk["y"]},
            separators=(",", ":"),
            sort_keys=False,
        )
        digest = hashlib.sha256(canonical.encode("ascii")).digest()
        return _b64url(digest)

    def proof(self, htm: str, htu: str, *, iat: int | None = None,
              access_token: str | None = None) -> str:
        """Build a signed DPoP proof for one HTTP request.

        Args:
            htm: HTTP method, upper-cased (e.g. ``"POST"``).
            htu: Target URI -- scheme://host[:port]/path, **no** query or
                 fragment (RFC 9449 s4.2). Must equal what the gateway
                 reconstructs, or the check fails.
            iat: Override issued-at (seconds); for tests only.
            access_token: The bearer this proof accompanies. Adds ``ath``
                 (RFC 9449 s4.2). Leave ``None`` at the token endpoint.
        """
        header = {"typ": "dpop+jwt", "alg": "ES256", "jwk": self._jwk}
        payload = {
            "jti": _b64url(os.urandom(16)),  # unique per proof -> replay-safe
            "htm": htm.upper(),
            "htu": htu,
            "iat": iat if iat is not None else int(time.time()),
        }
        if access_token is not None:
            # RFC 9449 s4.2: base64url(SHA-256(ASCII(access token))), no padding.
            # Omitted at the token endpoint -- there is no access token yet.
            payload["ath"] = _b64url(hashlib.sha256(access_token.encode("ascii")).digest())

        signing_input = (
            _b64url(json.dumps(header, separators=(",", ":")).encode())
            + "."
            + _b64url(json.dumps(payload, separators=(",", ":")).encode())
        )

        der_sig = self._priv.sign(signing_input.encode("ascii"), ec.ECDSA(hashes.SHA256()))
        r, s = decode_dss_signature(der_sig)
        raw_sig = _p256_coord(r) + _p256_coord(s)  # r||s, 64 bytes (JOSE, not DER)

        return signing_input + "." + _b64url(raw_sig)

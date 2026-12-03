# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""DPoP proof correctness -- the crypto that the gateway verifies.

These tests reproduce, on the client side, exactly what
``gateway/dpop.go`` checks: header shape, claim set, ES256 raw r||s signature,
the ``ath`` token binding, and the RFC 7638 thumbprint. If any of these drift,
the gateway 401s every request, so they are the SDK's most important tests.
"""

import base64
import json
import time

import pytest
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.asymmetric.utils import encode_dss_signature

from aif_client.dpop import DPoPKey


def _b64url_decode(s: str) -> bytes:
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


def _parts(proof: str):
    h, p, sig = proof.split(".")
    return (
        json.loads(_b64url_decode(h)),
        json.loads(_b64url_decode(p)),
        _b64url_decode(sig),
    )


def test_header_shape():
    proof = DPoPKey().proof("POST", "https://localhost:9090/search_web")
    header, _, _ = _parts(proof)
    assert header["typ"] == "dpop+jwt"
    assert header["alg"] == "ES256"
    jwk = header["jwk"]
    assert jwk["kty"] == "EC"
    assert jwk["crv"] == "P-256"
    # x and y are 32-byte base64url values (P-256 coordinates).
    assert len(_b64url_decode(jwk["x"])) == 32
    assert len(_b64url_decode(jwk["y"])) == 32


def test_payload_claims():
    before = int(time.time())
    proof = DPoPKey().proof("get", "https://localhost:9090/read_docs")
    _, payload, _ = _parts(proof)
    assert payload["htm"] == "GET"  # upper-cased
    assert payload["htu"] == "https://localhost:9090/read_docs"
    assert before <= payload["iat"] <= int(time.time()) + 1
    assert len(_b64url_decode(payload["jti"])) == 16


def test_jti_unique_per_proof():
    key = DPoPKey()
    a = _parts(key.proof("POST", "https://x/y"))[1]["jti"]
    b = _parts(key.proof("POST", "https://x/y"))[1]["jti"]
    assert a != b


def test_signature_is_raw_rs_and_verifies():
    """Signature must be 64-byte r||s (JOSE) and validate against the JWK."""
    key = DPoPKey()
    proof = key.proof("POST", "https://localhost:9090/search_web")
    header, _, sig = _parts(proof)
    assert len(sig) == 64, "ES256 signature must be raw r||s, not DER"

    # Rebuild the public key from the embedded JWK and verify the signature
    # over the signing input, exactly as the gateway does.
    jwk = header["jwk"]
    x = int.from_bytes(_b64url_decode(jwk["x"]), "big")
    y = int.from_bytes(_b64url_decode(jwk["y"]), "big")
    pub = ec.EllipticCurvePublicNumbers(x, y, ec.SECP256R1()).public_key()

    signing_input = ".".join(proof.split(".")[:2]).encode("ascii")
    r = int.from_bytes(sig[:32], "big")
    s = int.from_bytes(sig[32:], "big")
    der = encode_dss_signature(r, s)
    pub.verify(der, signing_input, ec.ECDSA(hashes.SHA256()))  # raises on mismatch


def test_thumbprint_matches_rfc7638_canonical_form():
    key = DPoPKey()
    jwk = key.public_jwk
    canonical = json.dumps(
        {"crv": "P-256", "kty": "EC", "x": jwk["x"], "y": jwk["y"]},
        separators=(",", ":"),
    )
    import hashlib

    expected = base64.urlsafe_b64encode(hashlib.sha256(canonical.encode()).digest()).rstrip(b"=").decode()
    assert key.thumbprint() == expected


def test_stable_key_stable_thumbprint():
    priv = ec.generate_private_key(ec.SECP256R1())
    assert DPoPKey(priv).thumbprint() == DPoPKey(priv).thumbprint()


# One fixed token, one fixed expected ath, asserted verbatim here and in
# sdk/typescript/test/dpop.test.ts. If the two SDKs ever disagree on ath, one of
# them 401s at the gateway and nothing else in the system says which.
ATH_OF_TOK = "GnZ0607njffhrEOak8P6jjyUV4TU3sn9jjARc4svHWI"


def test_ath_binds_proof_to_access_token():
    import hashlib

    _, payload, _ = _parts(DPoPKey().proof("POST", "https://gw/x", access_token="tok"))
    assert payload["ath"] == ATH_OF_TOK
    assert _b64url_decode(payload["ath"]) == hashlib.sha256(b"tok").digest()


def test_no_access_token_omits_ath():
    """The token endpoint has no access token yet, so the proof must not carry ath."""
    _, payload, _ = _parts(DPoPKey().proof("POST", "https://kc/token"))
    assert "ath" not in payload

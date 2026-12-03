# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Shared fixtures: a real (throwaway) mTLS cert bundle + agent.env.

httpx builds an SSL context at client construction when ``cert=`` is given, so
tests that construct an :class:`AIFAgent` need a *real* EC key and certificate
on disk -- fake PEM won't parse. We mint a self-signed P-256 cert here.
"""

import datetime

import pytest
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID


@pytest.fixture
def agent_bundle(tmp_path):
    key = ec.generate_private_key(ec.SECP256R1())
    subject = issuer = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "agent-test-uuid")])
    # Use a fixed, clearly-past/future validity window; avoids importing utcnow
    # semantics and keeps the cert deterministic across runs.
    not_before = datetime.datetime(2020, 1, 1)
    not_after = datetime.datetime(2035, 1, 1)
    cert = (
        x509.CertificateBuilder()
        .subject_name(subject)
        .issuer_name(issuer)
        .public_key(key.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(not_before)
        .not_valid_after(not_after)
        .sign(key, hashes.SHA256())
    )

    cert_path = tmp_path / "agent.crt"
    key_path = tmp_path / "agent.key"
    cert_path.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    key_path.write_bytes(
        key.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )

    env = tmp_path / "agent.env"
    env.write_text(
        "AGENT_CLIENT_ID=web-searcher\n"
        "AGENT_CLIENT_SECRET=s3cr3t\n"
        "KEYCLOAK_TOKEN_URL=http://localhost:8080/realms/agent-identity/protocol/openid-connect/token\n"
        "AGENT_DID=did:fabric:agent:abc-123\n"
        "AGENT_SCOPE=read_docs search_docs\n"
        f"AGENT_CERT_PATH={cert_path}\n"
        f"AGENT_KEY_PATH={key_path}\n"
        "GATEWAY_URL=https://localhost:9090\n"
    )
    return env

# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""agent.env parsing and validation."""

import pytest

from aif_client.config import AgentConfig
from aif_client.errors import ConfigError


def _write_bundle(tmp_path, extra=""):
    cert = tmp_path / "agent.crt"
    key = tmp_path / "agent.key"
    cert.write_text("-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n")
    key.write_text("-----BEGIN PRIVATE KEY-----\nx\n-----END PRIVATE KEY-----\n")
    env = tmp_path / "agent.env"
    env.write_text(
        f"AGENT_CLIENT_ID=web-searcher\n"
        f"AGENT_CLIENT_SECRET=s3cr3t\n"
        f"KEYCLOAK_TOKEN_URL=http://localhost:8080/realms/agent-identity/protocol/openid-connect/token\n"
        f"IDENTITY_SERVICE_URL=http://localhost:8082\n"
        f"AGENT_DID=did:fabric:agent:abc-123\n"
        f"AGENT_SCOPE=read_docs search_docs\n"
        f"AGENT_CERT_PATH={cert}\n"
        f"AGENT_KEY_PATH={key}\n"
        f"{extra}"
    )
    return env


def test_from_env_happy_path(tmp_path):
    cfg = AgentConfig.from_env(_write_bundle(tmp_path))
    assert cfg.client_id == "web-searcher"
    assert cfg.client_secret == "s3cr3t"
    assert cfg.did == "did:fabric:agent:abc-123"
    assert cfg.scopes() == ["read_docs", "search_docs"]
    assert cfg.gateway_url == "https://localhost:9090"  # default


def test_missing_file(tmp_path):
    with pytest.raises(ConfigError, match="not found"):
        AgentConfig.from_env(tmp_path / "nope.env")


def test_missing_required_field(tmp_path):
    env = _write_bundle(tmp_path)
    lines = [l for l in env.read_text().splitlines() if not l.startswith("AGENT_CLIENT_SECRET")]
    env.write_text("\n".join(lines) + "\n")
    with pytest.raises(ConfigError, match="AGENT_CLIENT_SECRET"):
        AgentConfig.from_env(env)


def test_missing_cert_file(tmp_path):
    env = _write_bundle(tmp_path)
    (tmp_path / "agent.crt").unlink()
    with pytest.raises(ConfigError, match="AGENT_CERT_PATH"):
        AgentConfig.from_env(env)


def test_gateway_url_override_from_env_file(tmp_path):
    env = _write_bundle(tmp_path, extra="GATEWAY_URL=https://gw.example.com:9090\n")
    cfg = AgentConfig.from_env(env)
    assert cfg.gateway_url == "https://gw.example.com:9090"


def test_quoted_and_export_lines(tmp_path):
    env = _write_bundle(tmp_path, extra='export GATEWAY_URL="https://quoted:9090"\n')
    cfg = AgentConfig.from_env(env)
    assert cfg.gateway_url == "https://quoted:9090"

# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

"""Load and validate an agent credential bundle (``agent.env``).

``agent.env`` is written by the provisioner (``cmd/provision-agents``) as
shell-sourceable ``KEY=value`` lines. The required fields are::

    AGENT_CLIENT_ID       Keycloak OAuth2 client id
    AGENT_CLIENT_SECRET   client secret (client_credentials grant)
    KEYCLOAK_TOKEN_URL    DPoP-bound token endpoint
    AGENT_DID             did:fabric:agent:<uuid>
    AGENT_CERT_PATH       PEM X.509 client cert (mTLS)
    AGENT_KEY_PATH        PEM PKCS#8 EC private key (mTLS)

These fields are optional; the provisioner writes them explicitly::

    AGENT_SCOPE           space-separated scopes requested at the token endpoint

    GATEWAY_URL           default https://localhost:9090
    GATEWAY_CA_PATH       PEM cert to trust for the gateway's TLS *server*
                          cert (the gateway uses a self-signed dev cert, so
                          this is not the same anchor as the mTLS client cert).
                          If unset, the SDK looks for ``gateway/tls/server.crt``
                          relative to the repo, then falls back to system roots.
"""

from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path

from .errors import ConfigError

_REQUIRED = (
    "AGENT_CLIENT_ID",
    "AGENT_CLIENT_SECRET",
    "KEYCLOAK_TOKEN_URL",
    "AGENT_DID",
    "AGENT_CERT_PATH",
    "AGENT_KEY_PATH",
)

_DEFAULT_GATEWAY_URL = "https://localhost:9090"


def _parse_env_file(path: Path) -> dict[str, str]:
    values: dict[str, str] = {}
    for raw in path.read_text().splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export ") :]
        if "=" not in line:
            continue
        key, _, val = line.partition("=")
        # Strip a single layer of surrounding quotes if present.
        val = val.strip()
        if len(val) >= 2 and val[0] == val[-1] and val[0] in "\"'":
            val = val[1:-1]
        values[key.strip()] = val
    return values


@dataclass(frozen=True)
class AgentConfig:
    client_id: str
    client_secret: str
    token_url: str
    did: str
    scope: str
    cert_path: str
    key_path: str
    gateway_url: str
    gateway_ca_path: str | None

    @classmethod
    def from_env(cls, env_path: str | os.PathLike[str]) -> "AgentConfig":
        """Load from an ``agent.env`` file, validating required fields and paths."""
        path = Path(env_path).expanduser()
        if not path.is_file():
            raise ConfigError(f"agent.env not found: {path}")

        env = _parse_env_file(path)
        missing = [k for k in _REQUIRED if not env.get(k)]
        if missing:
            raise ConfigError(f"{path}: missing required field(s): {', '.join(missing)}")

        cert_path = Path(env["AGENT_CERT_PATH"]).expanduser()
        key_path = Path(env["AGENT_KEY_PATH"]).expanduser()
        for label, p in (("AGENT_CERT_PATH", cert_path), ("AGENT_KEY_PATH", key_path)):
            if not p.is_file():
                raise ConfigError(f"{label} points to a missing file: {p}")

        gateway_url = env.get("GATEWAY_URL") or os.environ.get(
            "AIF_GATEWAY_URL", _DEFAULT_GATEWAY_URL
        )
        ca_path = cls._resolve_ca(env, path)

        return cls(
            client_id=env["AGENT_CLIENT_ID"],
            client_secret=env["AGENT_CLIENT_SECRET"],
            token_url=env["KEYCLOAK_TOKEN_URL"],
            did=env["AGENT_DID"],
            scope=env.get("AGENT_SCOPE", ""),
            cert_path=str(cert_path),
            key_path=str(key_path),
            gateway_url=gateway_url.rstrip("/"),
            gateway_ca_path=ca_path,
        )

    @staticmethod
    def _resolve_ca(env: dict[str, str], env_path: Path) -> str | None:
        """Find a CA/cert to verify the gateway's TLS server certificate."""
        explicit = env.get("GATEWAY_CA_PATH") or os.environ.get("AIF_GATEWAY_CA")
        if explicit:
            p = Path(explicit).expanduser()
            if not p.is_file():
                raise ConfigError(f"GATEWAY_CA_PATH points to a missing file: {p}")
            return str(p)

        # Best-effort: the dev gateway's self-signed cert lives at
        # <repo>/gateway/tls/server.crt. Walk up from agent.env to find it.
        for parent in env_path.resolve().parents:
            candidate = parent / "gateway" / "tls" / "server.crt"
            if candidate.is_file():
                return str(candidate)
        # Fall back to system roots (works if the gateway ever gets a real cert).
        return None

    def scopes(self) -> list[str]:
        return self.scope.split()

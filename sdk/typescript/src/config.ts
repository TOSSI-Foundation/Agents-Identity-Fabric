// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * Load and validate an agent credential bundle (agent.env).
 *
 * agent.env is written by the provisioner (cmd/provision-agents) as
 * shell-sourceable KEY=value lines. Required fields:
 *
 *   AGENT_CLIENT_ID       Keycloak OAuth2 client id
 *   AGENT_CLIENT_SECRET   client secret (client_credentials grant)
 *   KEYCLOAK_TOKEN_URL    DPoP-bound token endpoint
 *   AGENT_DID             did:fabric:agent:<uuid>
 *   AGENT_CERT_PATH       PEM X.509 client cert (mTLS)
 *   AGENT_KEY_PATH        PEM PKCS#8 EC private key (mTLS)
 *
 * Optional, defaulting sensibly:
 *
 *   AGENT_SCOPE           space-separated granted scopes
 *   GATEWAY_URL           default https://localhost:9090
 *   GATEWAY_CA_PATH       PEM cert to trust for the gateway's TLS *server*
 *                         cert (a different trust anchor from the mTLS
 *                         client cert -- the gateway uses a self-signed dev
 *                         cert). If unset, looks for gateway/tls/server.crt
 *                         relative to the repo, then falls back to system
 *                         roots.
 */

import { existsSync, readFileSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { homedir } from "node:os";
import { ConfigError } from "./errors.js";

const REQUIRED = [
  "AGENT_CLIENT_ID",
  "AGENT_CLIENT_SECRET",
  "KEYCLOAK_TOKEN_URL",
  "AGENT_DID",
  "AGENT_CERT_PATH",
  "AGENT_KEY_PATH",
] as const;

const DEFAULT_GATEWAY_URL = "https://localhost:9090";

function expandHome(p: string): string {
  if (p === "~") return homedir();
  if (p.startsWith("~/")) return join(homedir(), p.slice(2));
  return p;
}

function parseEnvFile(path: string): Record<string, string> {
  const values: Record<string, string> = {};
  for (const raw of readFileSync(path, "utf8").split("\n")) {
    let line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    if (line.startsWith("export ")) line = line.slice("export ".length);
    const eq = line.indexOf("=");
    if (eq < 0) continue;
    const key = line.slice(0, eq).trim();
    let val = line.slice(eq + 1).trim();
    if (val.length >= 2 && val[0] === val[val.length - 1] && (val[0] === '"' || val[0] === "'")) {
      val = val.slice(1, -1);
    }
    values[key] = val;
  }
  return values;
}

export interface AgentConfig {
  clientId: string;
  clientSecret: string;
  tokenUrl: string;
  did: string;
  scope: string;
  certPath: string;
  keyPath: string;
  gatewayUrl: string;
  gatewayCaPath: string | null;
  scopes(): string[];
}

export function loadAgentConfig(envPath: string): AgentConfig {
  const path = resolve(expandHome(envPath));
  if (!existsSync(path) || !statSync(path).isFile()) {
    throw new ConfigError(`agent.env not found: ${path}`);
  }

  const env = parseEnvFile(path);
  const missing = REQUIRED.filter((k) => !env[k]);
  if (missing.length > 0) {
    throw new ConfigError(`${path}: missing required field(s): ${missing.join(", ")}`);
  }

  const certPath = resolve(expandHome(env.AGENT_CERT_PATH!));
  const keyPath = resolve(expandHome(env.AGENT_KEY_PATH!));
  for (const [label, p] of [
    ["AGENT_CERT_PATH", certPath],
    ["AGENT_KEY_PATH", keyPath],
  ] as const) {
    if (!existsSync(p) || !statSync(p).isFile()) {
      throw new ConfigError(`${label} points to a missing file: ${p}`);
    }
  }

  const gatewayUrl = (env.GATEWAY_URL || process.env.AIF_GATEWAY_URL || DEFAULT_GATEWAY_URL).replace(/\/+$/, "");
  const gatewayCaPath = resolveCa(env, path);
  const scope = env.AGENT_SCOPE ?? "";

  return {
    clientId: env.AGENT_CLIENT_ID!,
    clientSecret: env.AGENT_CLIENT_SECRET!,
    tokenUrl: env.KEYCLOAK_TOKEN_URL!,
    did: env.AGENT_DID!,
    scope,
    certPath,
    keyPath,
    gatewayUrl,
    gatewayCaPath,
    scopes(): string[] {
      return scope.split(/\s+/).filter(Boolean);
    },
  };
}

/** Find a CA/cert to verify the gateway's TLS server certificate. */
function resolveCa(env: Record<string, string>, envPath: string): string | null {
  const explicit = env.GATEWAY_CA_PATH || process.env.AIF_GATEWAY_CA;
  if (explicit) {
    const p = resolve(expandHome(explicit));
    if (!existsSync(p) || !statSync(p).isFile()) {
      throw new ConfigError(`GATEWAY_CA_PATH points to a missing file: ${p}`);
    }
    return p;
  }

  // Best-effort: the dev gateway's self-signed cert lives at
  // <repo>/gateway/tls/server.crt. Walk up from agent.env to find it.
  let dir = dirname(envPath);
  while (true) {
    const candidate = join(dir, "gateway", "tls", "server.crt");
    if (existsSync(candidate) && statSync(candidate).isFile()) {
      return candidate;
    }
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  // Fall back to system roots (works if the gateway ever gets a real cert).
  return null;
}

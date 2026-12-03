// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/** agent.env parsing and validation. Mirrors sdk/python/tests/test_config.py. */

import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, rmSync, unlinkSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { loadAgentConfig } from "../src/config.js";
import { ConfigError } from "../src/errors.js";

function writeBundle(dir: string, extra = ""): string {
  const cert = join(dir, "agent.crt");
  const key = join(dir, "agent.key");
  writeFileSync(cert, "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n");
  writeFileSync(key, "-----BEGIN PRIVATE KEY-----\nx\n-----END PRIVATE KEY-----\n");
  const env = join(dir, "agent.env");
  writeFileSync(
    env,
    `AGENT_CLIENT_ID=web-searcher\n` +
      `AGENT_CLIENT_SECRET=s3cr3t\n` +
      `KEYCLOAK_TOKEN_URL=http://localhost:8080/realms/agent-identity/protocol/openid-connect/token\n` +
      `AGENT_DID=did:fabric:agent:abc-123\n` +
      `AGENT_SCOPE=read_docs search_docs\n` +
      `AGENT_CERT_PATH=${cert}\n` +
      `AGENT_KEY_PATH=${key}\n${extra}`,
  );
  return env;
}

function withTmpDir(fn: (dir: string) => void): void {
  const dir = mkdtempSync(join(tmpdir(), "aif-client-test-"));
  try {
    fn(dir);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

test("from_env happy path", () => {
  withTmpDir((dir) => {
    const cfg = loadAgentConfig(writeBundle(dir));
    assert.equal(cfg.clientId, "web-searcher");
    assert.equal(cfg.clientSecret, "s3cr3t");
    assert.equal(cfg.did, "did:fabric:agent:abc-123");
    assert.deepEqual(cfg.scopes(), ["read_docs", "search_docs"]);
    assert.equal(cfg.gatewayUrl, "https://localhost:9090"); // default
  });
});

test("missing file", () => {
  withTmpDir((dir) => {
    assert.throws(() => loadAgentConfig(join(dir, "nope.env")), (err: unknown) => {
      return err instanceof ConfigError && /not found/.test((err as Error).message);
    });
  });
});

test("missing required field", () => {
  withTmpDir((dir) => {
    const env = writeBundle(dir);
    unlinkSync(env);
    const cert = join(dir, "agent.crt");
    const key = join(dir, "agent.key");
    writeFileSync(
      env,
      `AGENT_CLIENT_ID=web-searcher\n` +
        `KEYCLOAK_TOKEN_URL=http://localhost:8080/token\n` +
        `AGENT_DID=did:fabric:agent:abc-123\n` +
        `AGENT_CERT_PATH=${cert}\n` +
        `AGENT_KEY_PATH=${key}\n`,
    );
    assert.throws(() => loadAgentConfig(env), (err: unknown) => {
      return err instanceof ConfigError && /AGENT_CLIENT_SECRET/.test((err as Error).message);
    });
  });
});

test("missing cert file", () => {
  withTmpDir((dir) => {
    const env = writeBundle(dir);
    unlinkSync(join(dir, "agent.crt"));
    assert.throws(() => loadAgentConfig(env), (err: unknown) => {
      return err instanceof ConfigError && /AGENT_CERT_PATH/.test((err as Error).message);
    });
  });
});

test("gateway_url override from env file", () => {
  withTmpDir((dir) => {
    const env = writeBundle(dir, "GATEWAY_URL=https://gw.example.com:9090\n");
    const cfg = loadAgentConfig(env);
    assert.equal(cfg.gatewayUrl, "https://gw.example.com:9090");
  });
});

test("quoted and export lines", () => {
  withTmpDir((dir) => {
    const env = writeBundle(dir, 'export GATEWAY_URL="https://quoted:9090"\n');
    const cfg = loadAgentConfig(env);
    assert.equal(cfg.gatewayUrl, "https://quoted:9090");
  });
});

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * AIFAgent -- the one object an agent developer touches.
 *
 *   import { AIFAgent } from "aif-client";
 *
 *   const agent = AIFAgent.fromEnv("agents/provisioned/my-agent/agent.env");
 *   const result = await agent.post("/example_tool", { note: "hello" });
 *
 * Everything underneath -- mTLS, the DPoP-bound token, a fresh DPoP proof per
 * request, retry-on-401 -- is handled here so the caller never sees it. The
 * gateway still runs all five checks on every call; the SDK's only job is to
 * produce a request that can pass them.
 */

import { readFileSync } from "node:fs";
import { request as httpsRequest, type RequestOptions } from "node:https";
import { URL } from "node:url";
import { loadAgentConfig, type AgentConfig } from "./config.js";
import { DPoPKey } from "./dpop.js";
import { TokenManager } from "./token.js";
import { AuthenticationError, GatewayError, PermissionDeniedError } from "./errors.js";

/** RFC 9449 htu: scheme://host[:port]/path -- no query, no fragment. Must
 * equal what the gateway reconstructs (scheme + host + path), so it is
 * derived from the exact URL the client dials. */
function htu(url: string): string {
  const u = new URL(url);
  return `${u.protocol}//${u.host}${u.pathname || "/"}`;
}

export interface AIFResponse {
  readonly statusCode: number;
  readonly headers: Record<string, string | string[] | undefined>;
  readonly text: string;
  json(): unknown;
}

export interface RequestOpts {
  body?: unknown;
  headers?: Record<string, string>;
}

function encodeBody(body: unknown): { content: Buffer | null; extraHeaders: Record<string, string> } {
  if (body === undefined || body === null) return { content: null, extraHeaders: {} };
  if (Buffer.isBuffer(body)) return { content: body, extraHeaders: {} };
  if (typeof body === "string") return { content: Buffer.from(body, "utf8"), extraHeaders: {} };
  return {
    content: Buffer.from(JSON.stringify(body), "utf8"),
    extraHeaders: { "Content-Type": "application/json" },
  };
}

export class AIFAgent {
  private readonly cfg: AgentConfig;
  private readonly key: DPoPKey;
  private readonly tokens: TokenManager;
  private readonly agentOptions: { cert: Buffer; key: Buffer; ca?: Buffer };

  constructor(config: AgentConfig, dpopKey?: DPoPKey) {
    this.cfg = config;
    this.key = dpopKey ?? new DPoPKey();
    this.tokens = new TokenManager(config.tokenUrl, config.clientId, config.clientSecret, this.key, config.scope);
    this.agentOptions = {
      cert: readFileSync(config.certPath),
      key: readFileSync(config.keyPath),
      ...(config.gatewayCaPath ? { ca: readFileSync(config.gatewayCaPath) } : {}),
    };
  }

  static fromEnv(envPath: string, dpopKey?: DPoPKey): AIFAgent {
    return new AIFAgent(loadAgentConfig(envPath), dpopKey);
  }

  /** Agent's Fabric DID -- read-only, for logging/attribution. */
  get did(): string {
    return this.cfg.did;
  }

  /** Granted scopes -- read-only, for logging/attribution. */
  get scopes(): string[] {
    return this.cfg.scopes();
  }

  get(path: string, opts: Omit<RequestOpts, "body"> = {}): Promise<AIFResponse> {
    return this.request("GET", path, opts);
  }

  post(path: string, body?: unknown, opts: Omit<RequestOpts, "body"> = {}): Promise<AIFResponse> {
    return this.request("POST", path, { ...opts, body });
  }

  /** Invoke a tool by name. call("example_tool", {...}) == POST /example_tool. */
  call(tool: string, body?: unknown, opts: Omit<RequestOpts, "body"> = {}): Promise<AIFResponse> {
    const path = tool.startsWith("/") ? tool : `/${tool}`;
    return this.request("POST", path, { ...opts, body });
  }

  /**
   * Send one authenticated request through the gateway.
   *
   * On a 401 the token is force-refreshed once and the request retried --
   * this covers a token that expired between refresh checks or was rotated
   * server-side. A second 401 is surfaced as AuthenticationError.
   */
  async request(method: string, path: string, opts: RequestOpts = {}): Promise<AIFResponse> {
    const { content, extraHeaders } = encodeBody(opts.body);
    const headers = { ...extraHeaders, ...(opts.headers ?? {}) };

    let resp = await this.send(method, path, content, headers, false);
    if (resp.statusCode === 401) {
      resp = await this.send(method, path, content, headers, true);
    }

    if (resp.statusCode === 401) throw new AuthenticationError(resp.statusCode, resp.text);
    if (resp.statusCode === 403) throw new PermissionDeniedError(resp.statusCode, resp.text);
    if (resp.statusCode >= 400) throw new GatewayError(resp.statusCode, resp.text);
    return resp;
  }

  private async send(
    method: string,
    path: string,
    content: Buffer | null,
    headers: Record<string, string>,
    forceTokenRefresh: boolean,
  ): Promise<AIFResponse> {
    const fullPath = path.startsWith("/") ? path : `/${path}`;
    const url = this.cfg.gatewayUrl + fullPath;
    const token = await this.tokens.token(forceTokenRefresh);

    const reqHeaders: Record<string, string> = { ...headers };
    // Fresh DPoP proof bound to this method + URL, new jti each time.
    reqHeaders["DPoP"] = this.key.proof(method, htu(url), undefined, token);
    // The gateway reads the token under the DPoP or the Bearer scheme
    // (gateway/checker.go extractBearer); Bearer also works with gateways
    // that predate the DPoP scheme.
    reqHeaders["Authorization"] = `Bearer ${token}`;
    if (content) reqHeaders["Content-Length"] = String(content.byteLength);

    return httpsRequestOnce(url, method, reqHeaders, content, this.agentOptions);
  }

  /** Releases nothing today (no persistent connection pool held open across
   * calls beyond what Node's own https.Agent per-request lifecycle does) --
   * present for API parity with the Python SDK's context-manager close(). */
  close(): void {}
}

function httpsRequestOnce(
  url: string,
  method: string,
  headers: Record<string, string>,
  content: Buffer | null,
  tls: { cert: Buffer; key: Buffer; ca?: Buffer },
): Promise<AIFResponse> {
  const u = new URL(url);
  const options: RequestOptions = {
    method,
    hostname: u.hostname,
    port: u.port || 443,
    path: u.pathname + u.search,
    headers,
    cert: tls.cert,
    key: tls.key,
    ca: tls.ca,
    minVersion: "TLSv1.3",
  };

  return new Promise((resolvePromise, reject) => {
    const req = httpsRequest(options, (res) => {
      const chunks: Buffer[] = [];
      res.on("data", (chunk: Buffer) => chunks.push(chunk));
      res.on("end", () => {
        const text = Buffer.concat(chunks).toString("utf8");
        resolvePromise({
          statusCode: res.statusCode ?? 0,
          headers: res.headers,
          text,
          json: () => JSON.parse(text),
        });
      });
    });
    req.on("error", reject);
    if (content) req.write(content);
    req.end();
  });
}

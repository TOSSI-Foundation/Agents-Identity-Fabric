// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * DPoP-bound access-token lifecycle against Keycloak.
 *
 * Flow:
 * 1. POST grant_type=client_credentials to KEYCLOAK_TOKEN_URL.
 * 2. Authenticate the client with HTTP Basic (id:secret) -- never in the body.
 * 3. Attach a DPoP proof (DPoP header) for POST <token_url>, signed with the
 *    agent's long-lived DPoPKey.
 * 4. Keycloak returns a token whose cnf.jkt is that key's thumbprint.
 *
 * The token is cached and refreshed once 80% of its lifetime has passed or 5
 * seconds before expiry, whichever is later (295 s for a 300 s token); a 401
 * at the gateway also triggers one refresh and retry. The same DPoPKey is used here and at the
 * gateway, so cnf.jkt stays stable across refreshes.
 */

import type { DPoPKey } from "./dpop.js";
import { TokenError } from "./errors.js";

const REFRESH_AT = 0.8;
// Never treat a lifetime as longer than this even if Keycloak says so; and
// subtract a small floor so clock skew can't hand out an already-dead token.
const MIN_SKEW_SECONDS = 5.0;

export class TokenManager {
  private readonly tokenUrl: string;
  private readonly clientId: string;
  private readonly clientSecret: string;
  private readonly scope: string;
  private readonly key: DPoPKey;

  private accessToken: string | null = null;
  private refreshAfter = 0; // ms, compared against Date.now()
  private inFlight: Promise<string> | null = null;

  constructor(tokenUrl: string, clientId: string, clientSecret: string, dpopKey: DPoPKey, scope = "") {
    this.tokenUrl = tokenUrl;
    this.clientId = clientId;
    this.clientSecret = clientSecret;
    this.scope = scope;
    this.key = dpopKey;
  }

  /** Return a valid access token, fetching/refreshing if needed. */
  async token(forceRefresh = false): Promise<string> {
    if (!forceRefresh && this.accessToken !== null && Date.now() < this.refreshAfter) {
      return this.accessToken;
    }
    // Collapse concurrent callers into one fetch instead of racing Keycloak.
    if (!this.inFlight) {
      this.inFlight = this.fetch().finally(() => {
        this.inFlight = null;
      });
    }
    return this.inFlight;
  }

  private async fetch(): Promise<string> {
    const proof = this.key.proof("POST", this.tokenUrl);
    const params = new URLSearchParams({ grant_type: "client_credentials", client_id: this.clientId });
    // Keycloak client scopes provisioned as "optional" (the default for
    // scopes cmd/provision-agents assigns) are NOT included in a
    // client_credentials token unless explicitly requested via scope=.
    // Without this, agents silently get a token with an empty scope claim
    // and every gateway call is denied at Check 5 (OPA), even in-scope ones.
    if (this.scope) params.set("scope", this.scope);

    const basicAuth = Buffer.from(`${this.clientId}:${this.clientSecret}`).toString("base64");

    let resp: Response;
    try {
      resp = await fetch(this.tokenUrl, {
        method: "POST",
        headers: {
          "Content-Type": "application/x-www-form-urlencoded",
          Authorization: `Basic ${basicAuth}`,
          DPoP: proof,
        },
        body: params.toString(),
      });
    } catch (exc) {
      throw new TokenError(`token request to ${this.tokenUrl} failed: ${(exc as Error).message}`);
    }

    const text = await resp.text();
    if (resp.status !== 200) {
      throw new TokenError(`token endpoint returned ${resp.status}: ${text.trim()}`);
    }

    let body: Record<string, unknown>;
    try {
      body = JSON.parse(text);
    } catch {
      throw new TokenError(`token endpoint returned non-JSON: ${text.slice(0, 200)}`);
    }

    if (body.error) {
      throw new TokenError(`token error: ${body.error} ${body.error_description ?? ""}`.trim());
    }
    const access = body.access_token;
    if (!access || typeof access !== "string") {
      throw new TokenError("token response contained no access_token");
    }

    const lifetime = typeof body.expires_in === "number" ? body.expires_in : 300;
    const windowSeconds = Math.max(lifetime * REFRESH_AT, lifetime - MIN_SKEW_SECONDS, 0);
    this.accessToken = access;
    this.refreshAfter = Date.now() + windowSeconds * 1000;
    return access;
  }
}

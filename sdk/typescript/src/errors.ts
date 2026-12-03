// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

/**
 * Exception hierarchy for the AIF client.
 *
 * The gateway is fail-closed and deliberately terse: checks 1-4 (mTLS, DPoP,
 * token, Fabric) all return 401 Unauthorized; the token-to-certificate
 * binding, the action-name rule and the policy return 403 Forbidden; an
 * unreadable body or a query string returns 400, routing or downstream
 * failure 502, and an unsignable decision record 503. The body
 * does not name the failing check, so the SDK cannot either -- it maps
 * status codes to error types and attaches the most likely causes as a hint
 * rather than pretending to know which of the four 401 checks tripped.
 */

export class AIFError extends Error {}

/** agent.env is missing, unreadable, or missing a required field. */
export class ConfigError extends AIFError {}

/** Acquiring or refreshing the DPoP-bound access token from Keycloak failed. */
export class TokenError extends AIFError {}

/** The gateway returned a non-2xx status. Carries the raw status/body. */
export class GatewayError extends AIFError {
  readonly statusCode: number;
  readonly body: string;
  readonly hint: string;

  constructor(statusCode: number, body: string, hint = "") {
    let msg = `gateway returned ${statusCode}: ${body.trim() || "<empty>"}`;
    if (hint) msg += `\n  hint: ${hint}`;
    super(msg);
    this.name = new.target.name;
    this.statusCode = statusCode;
    this.body = body;
    this.hint = hint;
  }
}

/** 401 -- one of mTLS / DPoP / token / Fabric checks denied (which one is opaque). */
export class AuthenticationError extends GatewayError {
  private static readonly HINT =
    "401 comes from one of checks 1-4 (mTLS cert, DPoP proof, access token, " +
    "or Fabric ledger). Common causes: agent cert not trusted by the gateway " +
    "CA, clock skew > 60s (DPoP iat), token expired/revoked, or the agent is " +
    "revoked / unknown on the ledger.";

  constructor(statusCode: number, body: string) {
    super(statusCode, body, AuthenticationError.HINT);
  }
}

/** 403 -- identity verified, but binding, action name, or policy refused the call. */
export class PermissionDeniedError extends GatewayError {
  private static readonly HINT =
    "403 means identity was proven but the request was refused: the action " +
    "is not in the agent's granted scope, delegation depth or chain expiry " +
    "failed the policy, the token belongs to a different agent than the " +
    "certificate, or the path is not a single action name. A 403 returned " +
    "by the tool server itself is also raised as this error.";

  constructor(statusCode: number, body: string) {
    super(statusCode, body, PermissionDeniedError.HINT);
  }
}

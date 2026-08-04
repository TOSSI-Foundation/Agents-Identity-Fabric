/**
 * Exception hierarchy for the AIF client.
 *
 * The gateway is fail-closed and deliberately terse: checks 1-4 (mTLS, DPoP,
 * token, Fabric) all return 401 Unauthorized with body "Unauthorized", and
 * the OPA policy check returns 403 Forbidden with body "Forbidden". The body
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

/** 403 -- identity verified but the OPA policy denied this action/scope. */
export class PermissionDeniedError extends GatewayError {
  private static readonly HINT =
    "403 is the OPA policy (check 5): identity is proven but the requested " +
    "action is not in the agent's granted scope, or delegation depth / chain " +
    "TTL was exceeded.";

  constructor(statusCode: number, body: string) {
    super(statusCode, body, PermissionDeniedError.HINT);
  }
}

/**
 * aif-client -- TypeScript/Node SDK for the Agent Identity Fabric.
 *
 * Collapses the per-request auth stack an agent would otherwise hand-roll
 * (mTLS + OAuth2 client_credentials + DPoP proof + token refresh) into:
 *
 *   import { AIFAgent } from "aif-client";
 *
 *   const agent = AIFAgent.fromEnv("agents/provisioned/web-searcher/agent.env");
 *   const resp = await agent.call("search_web", { query: "fabric ca" });
 *
 * For agents in other languages (or that can't import this package), run
 * the Python SDK's bundled sidecar and speak plain HTTP to it instead:
 *
 *   python -m aif_client.proxy --env agents/provisioned/web-searcher/agent.env --port 4001
 */

export { AIFAgent } from "./client.js";
export type { AIFResponse, RequestOpts } from "./client.js";
export { loadAgentConfig } from "./config.js";
export type { AgentConfig } from "./config.js";
export { DPoPKey } from "./dpop.js";
export { AIFError, ConfigError, TokenError, GatewayError, AuthenticationError, PermissionDeniedError } from "./errors.js";

export const VERSION = "0.1.0";

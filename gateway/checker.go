// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// FAIL-CLOSED: any error in any check is a deny. There is no code path from
// "I couldn't verify this" to "let it through."
//
// Every check interface returns (value, error). Callers treat any non-nil error
// as an immediate deny. There is no default-allow branch anywhere in this file.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ---- Check interfaces (each mockable independently in tests) ----

// mTLSChecker verifies the client X.509 certificate against the Fabric CA root
// and extracts the agent DID from the certificate CN.
type mTLSChecker interface {
	Check(r *http.Request) (agentDID string, certPEM []byte, err error)
}

// dpopChecker verifies the DPoP proof header per RFC 9449.
// htm and htu are the HTTP method and URL the proof must bind to.
// Returns the JWK thumbprint (jkt) on success.
type dpopChecker interface {
	Check(r *http.Request, htm, htu string) (jkt string, err error)
}

// jwtChecker introspects the Bearer token with Keycloak.
// token is the raw access token; jkt is the DPoP thumbprint from step 2.
// Returns parsed token claims on success.
type jwtChecker interface {
	Check(ctx context.Context, token, jkt string) (claims *TokenClaims, err error)
}

// FabricResult is what the Fabric check returns on success — every field derived
// on-chain by delegationchain.GetChainInfo rather than asserted by the caller or
// carried in the token.
type FabricResult struct {
	Depth          int      // delegation depth, derived by walking to the human root
	ChainExpiresAt string   // RFC3339; the EARLIEST expiry in the chain ("" if none)
	LedgerScope    []string // effective scope: the intersection along the chain
	Role           string   // on-ledger role: the agent's manifest name, which is also its Keycloak client_id
}

// fabricChecker queries the Fabric ledger for agent status, revocation, and the
// delegation chain. Returns the chain depth + expiry on success; any error,
// revoked status, or invalid chain is a deny (fail-closed).
type fabricChecker interface {
	Check(ctx context.Context, agentDID string) (*FabricResult, error)
}

// opaChecker evaluates the OPA policy with the given input.
// Returns nil on allow, non-nil error on deny.
type opaChecker interface {
	Check(ctx context.Context, input OPAInput) error
}

// ---- Shared types ----

// TokenClaims holds the claims extracted from Keycloak token introspection.
type TokenClaims struct {
	Sub      string // OAuth subject (agent or human depending on flow)
	HumanSub string // human_sub custom claim (injected by Keycloak protocol mapper)
	Scope    string // space-separated scopes
	ClientID string // Keycloak client_id == the agent's manifest name (see jwt.go)
	JKT      string // cnf.jkt — DPoP key thumbprint; must match DPoP proof
	Active   bool   // token active status from introspection
}

// OPAInput is the context sent to OPA for policy evaluation.
//
// Scope and LedgerScope are deliberately kept as SEPARATE fields rather than
// pre-intersected here. The request must satisfy both — what Keycloak issued and
// what the ledger currently grants — and keeping them apart means a denial can say
// which one refused. That distinction is the load-bearing one: revoking a
// delegation edge narrows LedgerScope immediately, without reissuing any token, so
// a still-valid token stops authorising the action it used to.
type OPAInput struct {
	AgentDID           string         `json:"agent_did"`
	AgentName          string         `json:"agent_name"`   // Keycloak client_id == manifest name; "" if introspection didn't return one
	Scope              string         `json:"scope"`        // space-separated, from the Keycloak token
	LedgerScope        []string       `json:"ledger_scope"` // effective scope derived on-chain
	RequestedAction    string         `json:"requested_action"`
	Params             map[string]any `json:"params"` // decoded JSON request body
	DelegationDepth    int            `json:"delegation_depth"`
	MaxDelegationDepth int            `json:"max_delegation_depth"` // configured ceiling, forwarded explicitly
	ChainExpiresAt     string         `json:"chain_expires_at"`     // RFC3339 chain expiry ("" if none)
	HumanSub           string         `json:"human_sub"`
	DelegatedBy        string         `json:"delegated_by"` // optional X-Delegated-By header; "" if this call isn't attributed to a delegation
}

// readParams buffers the request body, decodes it as a JSON object for
// parameter-level policy evaluation, and RESTORES r.Body so the request can still
// be proxied downstream.
//
// Without this the gateway authorizes only the VERB: deriveAction turns
// `POST /submit_order` into "submit_order" and the policy never sees that the
// body said {"amount": 1000000000}. Scope alone cannot express "may submit
// orders, but not for a billion" — the request body has to reach the policy.
//
// FAIL-CLOSED, in three distinct ways:
//   - A body larger than maxBytes is REJECTED, not truncated. Truncating is how a
//     parameter constraint gets bypassed: pad the JSON past the cap and the
//     constraint silently evaluates against a fragment.
//   - A body that is present but not a JSON object is an error, not an empty map.
//     Returning {} would let a caller dodge every parameter rule by sending a
//     payload the gateway cannot read but the MCP server can.
//   - Only a genuinely absent/empty body yields an empty map, which is correct:
//     a GET has no parameters to constrain, and any policy rule that requires a
//     parameter is then undefined and denies under `default allow := false`.
func readParams(r *http.Request, maxBytes int64) (map[string]any, error) {
	if r.Body == nil || r.ContentLength == 0 {
		return map[string]any{}, nil
	}

	// Read one byte past the cap so a body exactly at the limit still passes and
	// anything over it is detectably over rather than quietly clipped.
	limited := io.LimitReader(r.Body, maxBytes+1)
	buf, err := io.ReadAll(limited)
	r.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if int64(len(buf)) > maxBytes {
		return nil, fmt.Errorf("request body exceeds %d byte limit", maxBytes)
	}

	// Restore the body for the downstream proxy. ContentLength is reset too — the
	// original may have been -1 (chunked), and the proxy needs a consistent view.
	r.Body = io.NopCloser(bytes.NewReader(buf))
	r.ContentLength = int64(len(buf))

	if len(bytes.TrimSpace(buf)) == 0 {
		return map[string]any{}, nil
	}

	var params map[string]any
	if err := json.Unmarshal(buf, &params); err != nil {
		return nil, fmt.Errorf("request body is not a JSON object: %w", err)
	}
	if params == nil {
		// Literal JSON `null` decodes into a nil map without erroring.
		return map[string]any{}, nil
	}
	return params, nil
}

// ---- Pipeline ----

// Pipeline holds all 5 checkers and the downstream proxy.
// Each field is an interface so tests can inject mocks.
type Pipeline struct {
	cfg    *config
	mtls   mTLSChecker
	dpop   dpopChecker
	jwt    jwtChecker
	fabric fabricChecker
	opa    opaChecker
	proxy  *httputil.ReverseProxy            // fallback: used when routes is empty
	routes map[string]*httputil.ReverseProxy // optional per-action routing, see loadToolRoutes

	// signer produces the signed decision records. Set by main.go after
	// construction so the checker constructor signature stays as tests expect;
	// nil in unit tests, in which case records are emitted unsigned. See decision.go.
	signer *decisionSigner
}

// humanSubOrFallback returns the human_sub claim, falling back to sub. For
// client_credentials (machine-to-machine) flows human_sub is absent, and an empty
// principal in an audit record is worse than an approximate one.
func humanSubOrFallback(claims *TokenClaims) string {
	if claims.HumanSub != "" {
		return claims.HumanSub
	}
	return claims.Sub
}

// newPipeline constructs a Pipeline with a configured reverse proxy to downstream.
func newPipeline(cfg *config, mtls mTLSChecker, dpop dpopChecker, jwt jwtChecker, fabric fabricChecker, opa opaChecker) (*Pipeline, error) {
	target, err := url.Parse(cfg.DownstreamURL)
	if err != nil {
		return nil, fmt.Errorf("parse downstream URL %s: %w", cfg.DownstreamURL, err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)

	// Downstream mutual TLS. FAIL-CLOSED: if the material is configured but cannot
	// be loaded, refuse to build the pipeline rather than silently proxying over
	// plain HTTP — a downgrade nobody notices is exactly how this boundary gets
	// lost.
	if cfg.DownstreamClientCert != "" {
		tlsCfg, err := downstreamTLS(cfg)
		if err != nil {
			return nil, fmt.Errorf("downstream mTLS: %w", err)
		}
		proxy.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}

	var routes map[string]*httputil.ReverseProxy
	if cfg.ToolRoutesPath != "" {
		routes, err = loadToolRoutes(cfg.ToolRoutesPath, proxy.Transport)
		if err != nil {
			return nil, fmt.Errorf("load tool routes %s: %w", cfg.ToolRoutesPath, err)
		}
	}

	return &Pipeline{
		cfg:    cfg,
		mtls:   mtls,
		dpop:   dpop,
		jwt:    jwt,
		fabric: fabric,
		opa:    opa,
		proxy:  proxy,
		routes: routes,
	}, nil
}

// toolRoutesFile mirrors cmd/provision-agents/tool-endpoints.yaml's shape.
// Only url is load-bearing here; method/description are for that file's own
// provisioning-time summary and are ignored.
type toolRoutesFile struct {
	Tools map[string]struct {
		URL string `yaml:"url"`
	} `yaml:"tools"`
}

// loadToolRoutes builds one reverse proxy per action, all sharing transport
// (the gateway's one downstream identity). An action absent from the file at
// request time is refused, not sent to DownstreamURL -- see the deny branch
// where routes is consulted.
func loadToolRoutes(path string, transport http.RoundTripper) (map[string]*httputil.ReverseProxy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f toolRoutesFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	routes := make(map[string]*httputil.ReverseProxy, len(f.Tools))
	for action, ep := range f.Tools {
		target, err := url.Parse(ep.URL)
		if err != nil {
			return nil, fmt.Errorf("tool %q: parse url %s: %w", action, ep.URL, err)
		}
		p := httputil.NewSingleHostReverseProxy(target)
		p.Transport = transport
		routes[action] = p
	}
	return routes, nil
}

// downstreamTLS builds the client TLS config the gateway uses when proxying to the
// MCP tool server: it presents the gateway's own Fabric-issued certificate and
// verifies the server against the configured CA.
func downstreamTLS(cfg *config) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(cfg.DownstreamClientCert, cfg.DownstreamClientKey)
	if err != nil {
		return nil, fmt.Errorf("load client keypair: %w", err)
	}
	out := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	}
	if cfg.DownstreamCA != "" {
		caPEM, err := os.ReadFile(cfg.DownstreamCA)
		if err != nil {
			return nil, fmt.Errorf("read downstream CA %s: %w", cfg.DownstreamCA, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("no certificates found in %s", cfg.DownstreamCA)
		}
		out.RootCAs = pool
	}
	return out, nil
}

// Run executes the 5-check authorization pipeline in strict order.
// Stops on the first failing check (fail-fast). On full pass, strips sensitive
// headers and forwards the request to downstream with audit headers injected.
//
// FAIL-CLOSED: every check's error path returns immediately with a deny.
// There is no code path that reaches the proxy.ServeHTTP call unless all 5
// checks return nil error.
func (p *Pipeline) Run(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pipelineStart := time.Now()

	// Derive the requested action from the HTTP method + path for OPA evaluation.
	// actionOK is checked once identity is established, below check 4.
	requestedAction, actionOK := deriveAction(r)

	// Build the full URL for DPoP htu verification (scheme + host + path, no query).
	htu := buildHTU(r)

	// ── Check 1: mTLS ────────────────────────────────────────────────────────
	// FAIL-CLOSED: mTLS error → 401, no downstream call.
	check1Start := time.Now()
	agentDID, _, err := p.mtls.Check(r)
	observeCheck("mtls", check1Start)
	if err != nil {
		slog.ErrorContext(ctx, "check1_mtls_fail",
			"error", err.Error(),
			"remote_addr", r.RemoteAddr)
		_ = p.emitDecision(pipelineStart, "deny", "mtls", "", "", requestedAction)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// ── Check 2: DPoP ────────────────────────────────────────────────────────
	// FAIL-CLOSED: DPoP error → 401, no downstream call.
	check2Start := time.Now()
	jkt, err := p.dpop.Check(r, r.Method, htu)
	observeCheck("dpop", check2Start)
	if err != nil {
		slog.ErrorContext(ctx, "check2_dpop_fail",
			"error", err.Error(),
			"agent_did", agentDID)
		_ = p.emitDecision(pipelineStart, "deny", "dpop", agentDID, "", requestedAction)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// ── Check 3: JWT (Keycloak introspection) ────────────────────────────────
	// FAIL-CLOSED: introspection error, inactive token, or jkt mismatch → 401.
	bearerToken := extractBearer(r)
	if bearerToken == "" {
		slog.ErrorContext(ctx, "check3_jwt_missing_token", "agent_did", agentDID)
		_ = p.emitDecision(pipelineStart, "deny", "jwt", agentDID, "", requestedAction)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	check3Start := time.Now()
	claims, err := p.jwt.Check(ctx, bearerToken, jkt)
	observeCheck("jwt", check3Start)
	if err != nil {
		slog.ErrorContext(ctx, "check3_jwt_fail",
			"error", err.Error(),
			"agent_did", agentDID)
		_ = p.emitDecision(pipelineStart, "deny", "jwt", agentDID, "", requestedAction)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// ── Check 4: Fabric ledger (agent status + revocation + delegation chain) ─
	// FAIL-CLOSED: Fabric error (peer down, timeout, status!=active, REVOKED,
	// invalid chain) → 401. The Fabric check now also consults RevocationMgr
	// (authoritative revocation) and returns the REAL chain depth + expiry.
	check4Start := time.Now()
	fabricRes, err := p.fabric.Check(ctx, agentDID)
	observeCheck("fabric", check4Start)
	if err != nil {
		slog.ErrorContext(ctx, "check4_fabric_fail",
			"error", err.Error(),
			"agent_did", agentDID)
		_ = p.emitDecision(pipelineStart, "deny", "fabric", agentDID, humanSubOrFallback(claims), requestedAction)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// ── Token ↔ certificate binding ──────────────────────────────────────────
	// Checks 3 and 4 each prove something about a DIFFERENT identity: check 3 that
	// the token is live and bound to this DPoP key, check 4 that the certificate's
	// agent is active on the ledger. Neither says the two are the SAME agent, so a
	// token legitimately issued to one agent, presented over another agent's
	// certificate, satisfied both. The ledger record's role is the agent's manifest
	// name, which is also its Keycloak clientId, so this is the first point where
	// the two identities are comparable at all.
	// FAIL-CLOSED: mismatch → 403. Both identities are confirmed; they disagree.
	if claims.ClientID != fabricRes.Role {
		slog.ErrorContext(ctx, "check4_binding_fail",
			"reason", "client_id does not match the certificate's agent",
			"agent_did", agentDID,
			"token_client_id", claims.ClientID,
			"ledger_role", fabricRes.Role)
		_ = p.emitDecision(pipelineStart, "deny", "binding", agentDID, humanSubOrFallback(claims), requestedAction)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// ── Action name ──────────────────────────────────────────────────────────
	// The action OPA authorizes has to be a lossless function of the path that is
	// then proxied. deriveAction used to fold "/" and "-" into "_", so /a/b, /a-b
	// and /a_b were one action to the policy while the ORIGINAL path went
	// downstream — scope for one tool authorising a call to another. A path that is
	// not a single well-formed action name is refused here, before OPA and before
	// anything is proxied. FAIL-CLOSED: no action name, no authorization.
	if !actionOK {
		slog.ErrorContext(ctx, "check5_action_invalid",
			"agent_did", agentDID, "path", r.URL.Path)
		_ = p.emitDecision(pipelineStart, "deny", "action", agentDID, humanSubOrFallback(claims), requestedAction)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// ── Check 5: OPA policy evaluation ───────────────────────────────────────
	// FAIL-CLOSED: OPA error OR policy deny → 403.
	// 403 (not 401) because identity is confirmed; scope mismatch is the issue.
	// The real delegation depth, the configured max depth, the chain expiry, and
	// the request parameters all flow into OPA so its rules can actually fire.
	//
	// Parameters are read here rather than at the top of Run so that an oversized
	// or malformed body is only paid for by a caller who already passed checks 1–4.
	// FAIL-CLOSED: unreadable body → 400, and the request never reaches downstream.
	params, err := readParams(r, p.cfg.MaxBodyBytes)
	if err == nil && r.URL.RawQuery != "" {
		err = fmt.Errorf("query string present; parameters are read only from the body")
	}
	if err != nil {
		slog.ErrorContext(ctx, "check5_params_fail",
			"error", err.Error(),
			"agent_did", agentDID)
		_ = p.emitDecision(pipelineStart, "deny", "params", agentDID, humanSubOrFallback(claims), requestedAction)
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	input := OPAInput{
		AgentDID:           agentDID,
		AgentName:          claims.ClientID,
		Scope:              claims.Scope,
		LedgerScope:        fabricRes.LedgerScope,
		RequestedAction:    requestedAction,
		Params:             params,
		DelegationDepth:    fabricRes.Depth,
		MaxDelegationDepth: p.cfg.MaxDelegationDepth,
		ChainExpiresAt:     fabricRes.ChainExpiresAt,
		HumanSub:           claims.HumanSub,
		// Optional, attributional: a caller claims to be acting on behalf of a
		// delegation from this named agent. Not trusted on its own -- OPA's
		// delegation_ok rule is what actually checks it against the parent's
		// allow-list; an unrecognized or unlisted name denies, it never widens
		// what the caller's own already-verified identity is allowed to do.
		DelegatedBy: r.Header.Get("X-Delegated-By"),
	}
	check5Start := time.Now()
	err = p.opa.Check(ctx, input)
	observeCheck("opa", check5Start)
	if err != nil {
		slog.ErrorContext(ctx, "check5_opa_deny",
			"error", err.Error(),
			"agent_did", agentDID,
			"scope", claims.Scope,
			"ledger_scope", fabricRes.LedgerScope,
			"requested_action", requestedAction)
		_ = p.emitDecision(pipelineStart, "deny", "opa", agentDID, humanSubOrFallback(claims), requestedAction)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// ── All 5 checks passed ──────────────────────────────────────────────────
	// Routing: p.routes is only populated once an operator opts in via
	// TOOL_ROUTES_PATH. Empty -> single-backend mode (p.proxy). Non-empty ->
	// fail-closed: an action missing from it is refused, never silently sent
	// to DownstreamURL (that would be a cross-service leak, not a fallback).
	proxy := p.proxy
	if len(p.routes) > 0 {
		var ok bool
		proxy, ok = p.routes[requestedAction]
		if !ok {
			slog.ErrorContext(ctx, "check6_routing_deny",
				"agent_did", agentDID, "requested_action", requestedAction)
			_ = p.emitDecision(pipelineStart, "deny", "routing", agentDID, humanSubOrFallback(claims), requestedAction)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
			return
		}
	}

	// FAIL-CLOSED on audit. An unsigned deny record loses observability; an
	// unsigned ALLOW record loses non-repudiation over an action that then
	// happens. No signature, no action. 503 rather than 500: the five checks
	// passed and the gateway could not discharge its own audit duty, which is a
	// service condition the client may retry, not a client error.
	if err := p.emitDecision(pipelineStart, "allow", "", agentDID, humanSubOrFallback(claims), requestedAction); err != nil {
		recordPipelineOutcome(pipelineStart, "deny", "audit")
		slog.ErrorContext(ctx, "allow_denied_unsigned_record", "error", err.Error(), "agent_did", agentDID)
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}
	slog.InfoContext(ctx, "pipeline_allow",
		"agent_did", agentDID,
		"human_sub", claims.HumanSub,
		"scope", claims.Scope,
		"delegation_depth", fabricRes.Depth,
		"requested_action", requestedAction)

	// Forward to downstream with audit headers injected.
	// Strip sensitive headers so they never reach the MCP server.
	forwardReq := r.Clone(ctx)
	forwardReq.Header.Del("Authorization")
	forwardReq.Header.Del("DPoP")
	forwardReq.Header.Del("Connection")
	// Strip all X-Forwarded-* headers; the reverse proxy re-adds its own X-Forwarded-For.
	for k := range forwardReq.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
			forwardReq.Header.Del(k)
		}
	}

	// Explicitly delete any incoming spoofed gateway trust headers before setting
	// our own. Header.Set replaces, but explicit Del is defensively clearer and
	// prevents any multi-value header confusion.
	for _, h := range []string{"X-Human-Sub", "X-Agent-DID", "X-Agent-Scope", "X-Delegation-Depth", "X-HLF-Verified", "X-Delegated-By"} {
		forwardReq.Header.Del(h)
	}

	// Inject gateway-verified identity headers for the MCP server.
	// For client_credentials (machine-to-machine) flows, human_sub is absent;
	// fall back to sub (service account UUID) so X-Human-Sub is never empty.
	forwardReq.Header.Set("X-Human-Sub", humanSubOrFallback(claims))
	forwardReq.Header.Set("X-Agent-DID", agentDID)
	forwardReq.Header.Set("X-Agent-Scope", claims.Scope)
	forwardReq.Header.Set("X-Delegation-Depth", fmt.Sprintf("%d", fabricRes.Depth))
	forwardReq.Header.Set("X-HLF-Verified", "true")

	proxy.ServeHTTP(w, forwardReq)
}

// extractBearer pulls the raw token from the Authorization header, under the
// DPoP scheme of RFC 9449 or the Bearer scheme.
// Returns empty string if the header is absent or malformed.
func extractBearer(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	for _, prefix := range []string{"DPoP ", "Bearer "} {
		if strings.HasPrefix(auth, prefix) {
			return strings.TrimPrefix(auth, prefix)
		}
	}
	return ""
}

// deriveAction maps the HTTP method + path to an action string for OPA, and
// reports whether the path named an action at all.
// Examples: GET /records → "read_records", POST /submit_order → "submit_order".
//
// The mapping must be INJECTIVE: two paths that differ must never derive the same
// action, or a scope grant for one tool authorises a call to another. Rewriting
// separators to "_" was not — /a/b, /a-b and /a_b all became a_b, and r.URL.Path
// is already percent-decoded, so /a%2Fb collided too — while the untouched path is
// what gets proxied. So the path is validated rather than normalised: one segment
// of [A-Za-z0-9_.], which is the shape real actions have (deploy.list_runs,
// k8s.get_pod_logs, read_invoices). Anything else returns ok=false and the caller
// denies.
func deriveAction(r *http.Request) (action string, ok bool) {
	path := strings.Trim(r.URL.Path, "/")
	if !isActionName(path) {
		return "", false
	}
	switch strings.ToUpper(r.Method) {
	case "GET", "HEAD":
		return "read_" + path, true
	case "POST", "PUT", "PATCH":
		return path, true
	case "DELETE":
		return "delete_" + path, true
	default:
		return strings.ToLower(r.Method) + "_" + path, true
	}
}

// isActionName reports whether s is a single action name: non-empty, and made only
// of [A-Za-z0-9_.]. A "/" therefore fails it, which is what keeps a multi-segment
// path from being folded into one action.
func isActionName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// buildHTU constructs the DPoP htu value: scheme + "://" + host + path (no query string).
func buildHTU(r *http.Request) string {
	scheme := "https"
	if r.TLS == nil {
		scheme = "http"
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	return scheme + "://" + host + r.URL.Path
}

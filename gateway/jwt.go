// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// jwtCheck implements jwtChecker by calling Keycloak token introspection.
//
// FAIL-CLOSED: any network error, 5xx response, inactive token, or jkt mismatch
// returns a non-nil error (deny). The token value is never logged anywhere in
// this file.
type jwtCheck struct {
	introspectionURL string // pre-built at startup
	clientID         string
	clientSecret     string // never logged
	httpClient       *http.Client
}

// newJWTChecker constructs a Keycloak introspection checker.
func newJWTChecker(cfg *config) *jwtCheck {
	// Build introspection URL once at startup.
	introspectionURL := fmt.Sprintf("%s/realms/%s/protocol/openid-connect/token/introspect",
		cfg.KeycloakURL, cfg.KeycloakRealm)
	return &jwtCheck{
		introspectionURL: introspectionURL,
		clientID:         cfg.KeycloakClientID,
		clientSecret:     cfg.KeycloakClientSecret,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// introspectionResponse mirrors the RFC 7662 token introspection response.
// Additional Keycloak fields (human_sub, cnf) are included.
type introspectionResponse struct {
	Active   bool   `json:"active"`
	Sub      string `json:"sub"`
	Scope    string `json:"scope"`
	HumanSub string `json:"human_sub"` // custom claim from Keycloak protocol mapper
	ClientID string `json:"client_id"` // standard RFC 7662 field -- equals the agent's manifest
	// `name` for a client_credentials-flow agent token, since cmd/provision-agents
	// creates each agent's Keycloak client with clientId = manifest name.
	CNF *cnfClaim `json:"cnf"`
}

// cnfClaim holds the confirmation method per RFC 7800.
type cnfClaim struct {
	JKT string `json:"jkt"` // JWK Thumbprint for DPoP binding
}

// Check calls Keycloak token introspection for the given access token.
// jkt is the DPoP thumbprint computed in step 2; it must match cnf.jkt.
//
// FAIL-CLOSED:
//   - network error / timeout → return error (deny)
//   - HTTP non-2xx response → return error (deny)
//   - active:false → return error (deny)
//   - cnf.jkt missing or mismatch → return error (deny)
//   - any JSON parse error → return error (deny)
//
// The raw token value is never included in error messages or log calls.
func (j *jwtCheck) Check(ctx context.Context, token, jkt string) (*TokenClaims, error) {
	// Build form body. Never log `token`.
	form := url.Values{}
	form.Set("token", token)

	req, err := http.NewRequestWithContext(ctx,
		http.MethodPost,
		j.introspectionURL,
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build introspection request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Auth: HTTP Basic with gateway's own Keycloak client credentials.
	req.SetBasicAuth(j.clientID, j.clientSecret)

	// ── FAIL-CLOSED: any HTTP error → deny ───────────────────────────────────
	resp, err := j.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("introspection HTTP call failed: %w", err)
	}
	defer resp.Body.Close()

	// ── FAIL-CLOSED: non-2xx response → deny ─────────────────────────────────
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("introspection returned HTTP %d", resp.StatusCode)
	}

	// ── Parse JSON response ───────────────────────────────────────────────────
	var ir introspectionResponse
	if err := json.NewDecoder(resp.Body).Decode(&ir); err != nil {
		return nil, fmt.Errorf("decode introspection response: %w", err)
	}

	// ── FAIL-CLOSED: inactive token → deny ───────────────────────────────────
	if !ir.Active {
		return nil, fmt.Errorf("token is not active")
	}

	// ── FAIL-CLOSED: cnf.jkt missing → deny ──────────────────────────────────
	if ir.CNF == nil || ir.CNF.JKT == "" {
		return nil, fmt.Errorf("token missing cnf.jkt (DPoP binding required)")
	}

	// ── FAIL-CLOSED: jkt mismatch → deny (prevents token reuse with wrong key) ──
	if ir.CNF.JKT != jkt {
		return nil, fmt.Errorf("cnf.jkt mismatch: token bound to different DPoP key")
	}

	return &TokenClaims{
		Sub:      ir.Sub,
		HumanSub: ir.HumanSub,
		Scope:    ir.Scope,
		ClientID: ir.ClientID,
		JKT:      ir.CNF.JKT,
		Active:   ir.Active,
	}, nil
}

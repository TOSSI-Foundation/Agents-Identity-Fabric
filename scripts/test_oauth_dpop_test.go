// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

//go:build oauth_test || e2e

// Package scripts provides OAuth 2.0 / DPoP helpers for the Agent Identity
// Fabric Keycloak authorization server, implementing RFC 9449 proof
// construction and DPoP-bound token acquisition.
//
// This file holds helpers only; it defines no tests of its own, so running
// `go test -tags oauth_test` executes nothing. e2e_gateway_test.go (what
// `make e2e` runs) uses buildDPoPProof and requestDPoPToken; the other helpers
// (introspectToken, jwkThumbprint, decodeJWTPayload) are available for manual checks.
//
// The build tag is retained so the helpers compile under both `oauth_test` and
// `e2e`; e2e_gateway_test.go carries the `e2e` tag.
package scripts

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

func keycloakURL() string {
	u := os.Getenv("KEYCLOAK_URL")
	if u == "" {
		return "http://localhost:8080"
	}
	return u
}

const realm = "agent-identity"

func tokenURL() string {
	return fmt.Sprintf("%s/realms/%s/protocol/openid-connect/token", keycloakURL(), realm)
}

func introspectURL() string {
	return fmt.Sprintf("%s/realms/%s/protocol/openid-connect/token/introspect", keycloakURL(), realm)
}

// ---------------------------------------------------------------------------
// DPoP proof generation (RFC 9449)
// ---------------------------------------------------------------------------

// jwkPublicKey is the minimal JWK representation for an EC public key.
type jwkPublicKey struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// base64URLEncode encodes bytes to base64url without padding.
func base64URLEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// ecBigIntBytes returns the fixed-size big-endian representation of n for P-256
// (always 32 bytes).
func ecBigIntBytes(n *big.Int) []byte {
	b := n.Bytes()
	// Pad to 32 bytes for P-256
	padded := make([]byte, 32)
	copy(padded[32-len(b):], b)
	return padded
}

// jwkThumbprint computes the JWK thumbprint (RFC 7638) for a P-256 public key.
// Canonical member order for P-256: crv, kty, x, y.
func jwkThumbprint(pub *ecdsa.PublicKey) (string, error) {
	jwk := struct {
		Crv string `json:"crv"`
		Kty string `json:"kty"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}{
		Crv: "P-256",
		Kty: "EC",
		X:   base64URLEncode(ecBigIntBytes(pub.X)),
		Y:   base64URLEncode(ecBigIntBytes(pub.Y)),
	}
	canonical, err := json.Marshal(jwk)
	if err != nil {
		return "", fmt.Errorf("marshal JWK: %w", err)
	}
	hash := sha256.Sum256(canonical)
	return base64URLEncode(hash[:]), nil
}

// buildDPoPProof creates a DPoP proof JWT for the given HTTP method + URL.
// The key is an ephemeral P-256 key generated per test run.
// Per RFC 9449 s4.2: htu MUST NOT include query or fragment.
//
// accessToken binds the proof to the token it accompanies via ath. Pass "" at the
// token endpoint, where no access token exists yet; pass the bearer everywhere else,
// or the gateway refuses the proof at check 2.
func buildDPoPProof(priv *ecdsa.PrivateKey, htm, htu, accessToken string) (string, error) {
	pub := &priv.PublicKey

	// JWK representation of the public key (for the header)
	jwk := jwkPublicKey{
		Kty: "EC",
		Crv: "P-256",
		X:   base64URLEncode(ecBigIntBytes(pub.X)),
		Y:   base64URLEncode(ecBigIntBytes(pub.Y)),
	}

	// Header: alg=ES256, typ=dpop+jwt, jwk=<public key>
	header := map[string]interface{}{
		"alg": "ES256",
		"typ": "dpop+jwt",
		"jwk": jwk,
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("marshal header: %w", err)
	}

	// Payload per RFC 9449 s4.2
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", fmt.Errorf("rand jti: %w", err)
	}
	payload := map[string]interface{}{
		"jti": base64URLEncode(jti), // unique per proof
		"htm": htm,                  // HTTP method
		"htu": htu,                  // HTTP URI (no query/fragment)
		"iat": time.Now().Unix(),    // issued at (must be within 60s of server clock)
	}
	if accessToken != "" {
		// RFC 9449 s4.2: base64url(SHA-256(ASCII(access token))), no padding.
		h := sha256.Sum256([]byte(accessToken))
		payload["ath"] = base64URLEncode(h[:])
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal payload: %w", err)
	}

	// Signing input: base64url(header) + "." + base64url(payload)
	signingInput := base64URLEncode(headerJSON) + "." + base64URLEncode(payloadJSON)

	// Sign with ES256 (ECDSA-SHA256)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", fmt.Errorf("ecdsa sign: %w", err)
	}

	// Encode signature as fixed-size r||s (not DER) per RFC 7518 s3.4
	sig := append(ecBigIntBytes(r), ecBigIntBytes(s)...)

	return signingInput + "." + base64URLEncode(sig), nil
}

// ---------------------------------------------------------------------------
// Token request helpers
// ---------------------------------------------------------------------------

// tokenResponse is the subset of fields we care about.
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Error       string `json:"error"`
}

// jwtPayload is a minimal JWT payload for claim inspection.
type jwtPayload struct {
	Iss      string          `json:"iss"`
	Sub      string          `json:"sub"`
	Scope    string          `json:"scope"`
	ClientID string          `json:"client_id"`
	Azp      string          `json:"azp"`
	Cnf      json.RawMessage `json:"cnf"`
	Act      json.RawMessage `json:"act"`
	HumanSub string          `json:"human_sub"`
	Exp      int64           `json:"exp"`
}

// decodeJWTPayload decodes the payload segment of a JWT without verifying signature.
// Signature verification is handled by Keycloak's introspection endpoint.
func decodeJWTPayload(token string) (*jwtPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT: expected 3 parts, got %d", len(parts))
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("base64url decode payload: %w", err)
	}
	var p jwtPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return nil, fmt.Errorf("unmarshal payload: %w", err)
	}
	return &p, nil
}

// requestDPoPToken requests a DPoP-bound access token via client credentials.
func requestDPoPToken(t *testing.T, clientID, clientSecret string, priv *ecdsa.PrivateKey) string {
	t.Helper()

	// Build DPoP proof for the token endpoint (POST)
	dpopProof, err := buildDPoPProof(priv, "POST", tokenURL(), "")
	if err != nil {
		t.Fatalf("build DPoP proof: %v", err)
	}

	form := url.Values{
		"grant_type": {"client_credentials"},
		"client_id":  {clientID},
	}

	req, err := http.NewRequest("POST", tokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Client secret via Basic Auth — never in URL or logged body
	req.SetBasicAuth(clientID, clientSecret)
	// DPoP proof header per RFC 9449
	req.Header.Set("DPoP", dpopProof)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		// If Keycloak returns 400 because DPoP is required, it means the
		// dpop_bound_access_tokens setting is working correctly.
		// If it returns 200 without DPoP, the setting isn't enforced.
		t.Logf("Token endpoint returned %d: %s", resp.StatusCode, string(body))
		t.Fatalf("Expected 200 OK from token endpoint, got %d", resp.StatusCode)
	}

	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		t.Fatalf("parse token response: %v", err)
	}
	if tr.Error != "" {
		t.Fatalf("token error: %s", tr.Error)
	}
	if tr.AccessToken == "" {
		t.Fatalf("no access_token in response")
	}

	t.Logf("Token received: type=%s expires_in=%ds", tr.TokenType, tr.ExpiresIn)
	return tr.AccessToken
}

// introspectToken calls the Keycloak introspection endpoint.
// Returns the raw JSON response body.
func introspectToken(t *testing.T, token, clientID, clientSecret string) map[string]interface{} {
	t.Helper()

	form := url.Values{"token": {token}}
	req, err := http.NewRequest("POST", introspectURL(), strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("build introspect request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("introspect request: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var result map[string]interface{}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("parse introspect response: %v", err)
	}
	return result
}

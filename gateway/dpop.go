// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwa"
	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/lestrrat-go/jwx/v2/jws"
	"github.com/lestrrat-go/jwx/v2/jwt"
)

// dpopCheck implements dpopChecker per RFC 9449.
//
// FAIL-CLOSED: any parsing error, signature failure, claim mismatch, stale
// timestamp, or replayed jti returns a non-nil error (deny). There is no
// code path that returns a jkt on failure.
type dpopCheck struct {
	maxAge      time.Duration
	replayCache *jtiCache
}

// newDPoPChecker creates a DPoP checker with the given freshness window.
func newDPoPChecker(maxAge time.Duration) *dpopCheck {
	c := &dpopCheck{
		maxAge:      maxAge,
		replayCache: newJTICache(2 * maxAge),
	}
	// Start background cleanup goroutine for the replay cache.
	go c.replayCache.cleanupLoop(context.Background())
	return c
}

// Check verifies the DPoP proof in the request's "DPoP" header.
//
// Verified per RFC 9449 §4.3:
//   - typ header = "dpop+jwt"
//   - alg is one of allowedDPoPAlgs (asymmetric ES, RS and PS families)
//   - jwk header present and contains public key
//   - Signature valid against the embedded jwk
//   - htm matches the HTTP method (uppercase)
//   - htu matches the HTTP target URI (no query string)
//   - iat within maxAge of now (replay window)
//   - jti not seen before in this window (replay protection)
//   - ath equals base64url(SHA-256(access token)): the proof is bound to the
//     token it accompanies, not only to the key and the request (RFC 9449 §4.2)
//
// Returns jkt (base64url-encoded SHA-256 JWK thumbprint per RFC 7638) on success.
//
// FAIL-CLOSED: every error path returns ("", error). The returned jkt is only
// non-empty when all checks pass.
func (d *dpopCheck) Check(r *http.Request, htm, htu string) (string, error) {
	if len(r.Header.Values("DPoP")) > 1 {
		return "", fmt.Errorf("more than one DPoP header")
	}
	proofStr := r.Header.Get("DPoP")
	if proofStr == "" {
		return "", fmt.Errorf("DPoP header missing")
	}

	// ── Parse the JOSE header without signature verification first ────────────
	// We need the embedded JWK to then verify the signature.
	rawHeaders, err := extractJOSEHeader(proofStr)
	if err != nil {
		return "", fmt.Errorf("parse DPoP JOSE header: %w", err)
	}

	// ── Verify typ = "dpop+jwt" ───────────────────────────────────────────────
	// Use two-value assertion: a non-string typ (e.g., numeric) is also a deny.
	typ, ok := rawHeaders["typ"].(string)
	if !ok || typ != "dpop+jwt" {
		return "", fmt.Errorf("DPoP typ must be 'dpop+jwt', got %v (type %T)", rawHeaders["typ"], rawHeaders["typ"])
	}

	// ── Extract the embedded JWK ──────────────────────────────────────────────
	jwkRaw, ok := rawHeaders["jwk"]
	if !ok {
		return "", fmt.Errorf("DPoP header missing 'jwk' field")
	}
	jwkMembers, ok := jwkRaw.(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("DPoP 'jwk' must be a JSON object")
	}
	for _, m := range []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"} {
		if _, found := jwkMembers[m]; found {
			return "", fmt.Errorf("DPoP 'jwk' carries private key member %q", m)
		}
	}
	jwkBytes, err := json.Marshal(jwkRaw)
	if err != nil {
		return "", fmt.Errorf("marshal embedded JWK: %w", err)
	}
	pubKeySet, err := jwk.ParseString(string(jwkBytes))
	if err != nil {
		return "", fmt.Errorf("parse embedded JWK: %w", err)
	}
	if pubKeySet.Len() == 0 {
		return "", fmt.Errorf("embedded JWK set is empty")
	}
	pubKey, ok2 := pubKeySet.Key(0)
	if !ok2 {
		return "", fmt.Errorf("embedded JWK set Key(0) returned false")
	}

	// ── Verify alg is asymmetric ──────────────────────────────────────────────
	// Use two-value assertion: a non-string alg is also a deny.
	algStr, algIsStr := rawHeaders["alg"].(string)
	if !algIsStr || algStr == "" {
		// Fall back to the alg from the embedded JWK key itself.
		algStr = pubKey.Algorithm().String()
	}
	if !isAllowedDPoPAlg(algStr) {
		return "", fmt.Errorf("DPoP alg %q not allowed (must be one of %s)", algStr, strings.Join(allowedDPoPAlgs, ", "))
	}

	// ── Verify signature using the embedded public key ────────────────────────
	// jws.Verify will check the signature; we then parse the JWT claims.
	var rawKey interface{}
	if err := pubKey.Raw(&rawKey); err != nil {
		return "", fmt.Errorf("extract raw public key: %w", err)
	}
	payload, err := jws.Verify([]byte(proofStr), jws.WithKey(jwa.SignatureAlgorithm(algStr), rawKey))
	if err != nil {
		return "", fmt.Errorf("DPoP signature verification failed: %w", err)
	}

	// ── Parse JWT claims from the verified payload ────────────────────────────
	// Signature was already verified via jws.Verify above; pass WithVerify(false)
	// so jwt.Parse doesn't attempt a second verification with no key set.
	token, err := jwt.Parse(payload,
		jwt.WithValidate(false), // claims validated manually below
		jwt.WithVerify(false),   // already verified by jws.Verify
	)
	if err != nil {
		return "", fmt.Errorf("parse DPoP claims: %w", err)
	}

	// ── Verify htm (HTTP method) ──────────────────────────────────────────────
	htmClaim, _ := token.Get("htm")
	htmVal, _ := htmClaim.(string)
	if htmVal != htm {
		return "", fmt.Errorf("DPoP htm %q does not match request method %q", htmVal, htm)
	}

	// ── Verify htu (HTTP target URI) ──────────────────────────────────────────
	htuClaim, _ := token.Get("htu")
	htuVal, _ := htuClaim.(string)
	if htuVal != htu {
		return "", fmt.Errorf("DPoP htu %q does not match request URL %q", htuVal, htu)
	}

	// ── Verify iat freshness ──────────────────────────────────────────────────
	iat := token.IssuedAt()
	if iat.IsZero() {
		return "", fmt.Errorf("DPoP missing iat claim")
	}
	age := time.Since(iat)
	if age < 0 {
		age = -age // handle small clock skew
	}
	if age > d.maxAge {
		return "", fmt.Errorf("DPoP proof too old: age=%v maxAge=%v", age, d.maxAge)
	}

	// ── Verify jti uniqueness (replay protection) ─────────────────────────────
	jtiClaim, _ := token.Get("jti")
	jtiVal, _ := jtiClaim.(string)
	if jtiVal == "" {
		return "", fmt.Errorf("DPoP missing jti claim")
	}
	if !d.replayCache.add(jtiVal) {
		return "", fmt.Errorf("DPoP jti %q already seen (replay attack)", jtiVal)
	}

	// ── Verify ath (access-token hash), RFC 9449 §4.2 ─────────────────────────
	// cnf.jkt binds the TOKEN to a key. ath binds this PROOF to that token. Both
	// are needed: without ath, a proof minted for one token is usable with any
	// other token bound to the same key.
	//
	// The token hashed here is read from the same request with the same helper
	// check 3 uses to introspect it (extractBearer), so the value verified and
	// the value introspected cannot diverge.
	//
	// FAIL-CLOSED: no bearer, no ath, or a mismatch is a deny. A request with no
	// access token was already going to be refused at check 3; refusing it here is
	// RFC-correct and one check earlier.
	accessToken := extractBearer(r)
	if accessToken == "" {
		return "", fmt.Errorf("DPoP proof presented without an access token")
	}
	athClaim, _ := token.Get("ath")
	athVal, _ := athClaim.(string)
	if athVal == "" {
		return "", fmt.Errorf("DPoP missing ath claim")
	}
	sum := sha256.Sum256([]byte(accessToken))
	if want := base64.RawURLEncoding.EncodeToString(sum[:]); subtle.ConstantTimeCompare([]byte(athVal), []byte(want)) != 1 {
		return "", fmt.Errorf("DPoP ath does not match the presented access token")
	}

	// ── Compute JWK thumbprint (RFC 7638) → jkt ───────────────────────────────
	jkt, err := computeJKT(pubKey)
	if err != nil {
		return "", fmt.Errorf("compute JWK thumbprint: %w", err)
	}

	return jkt, nil
}

// extractJOSEHeader parses just the JOSE header of a compact JWT/JWS
// without verifying the signature (needed to extract the embedded JWK).
func extractJOSEHeader(compact string) (map[string]interface{}, error) {
	// A compact JWS has 3 parts: header.payload.signature
	// We only need the header (index 0).
	parts := splitCompact(compact)
	if len(parts) < 2 {
		return nil, fmt.Errorf("not a compact JWS (need at least 2 dots)")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("base64url decode header: %w", err)
	}
	var h map[string]interface{}
	if err := json.Unmarshal(headerBytes, &h); err != nil {
		return nil, fmt.Errorf("JSON unmarshal header: %w", err)
	}
	return h, nil
}

// splitCompact splits a compact serialized token on dots.
func splitCompact(s string) []string {
	var parts []string
	start := 0
	for i, c := range s {
		if c == '.' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

// allowedDPoPAlgs are the asymmetric algorithms accepted for DPoP proofs (RFC 9449
// §4.2). Both shipped SDKs sign ES256, so keep it if you trim this list. The
// rejection message is built from the list, so the two cannot drift apart.
var allowedDPoPAlgs = []string{"ES256", "ES384", "ES512", "RS256", "RS384", "RS512", "PS256", "PS384", "PS512"}

func isAllowedDPoPAlg(alg string) bool {
	return slices.Contains(allowedDPoPAlgs, alg)
}

// computeJKT computes the JWK thumbprint per RFC 7638.
// The thumbprint is SHA-256 over the canonical JSON of the JWK's required members.
// Returns base64url-encoded result (matches Keycloak's cnf.jkt format).
//
// jwk.Key.Thumbprint takes a crypto.Hash; crypto.SHA256 is registered by the
// "crypto/sha256" import above, which Check also uses directly for ath.
func computeJKT(key jwk.Key) (string, error) {
	tp, err := key.Thumbprint(crypto.SHA256)
	if err != nil {
		return "", fmt.Errorf("jwk thumbprint: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(tp), nil
}

// _ ensures the jwa package import is used (for jwa.SignatureAlgorithm in Check).
var _ = jwa.ES256

// ── Replay cache ─────────────────────────────────────────────────────────────

// jtiCache is an in-memory set of seen jti values with TTL-based expiry.
// Thread-safe via sync.Map.
//
// FAIL-CLOSED: add() returns false if the jti is already present → deny.
type jtiCache struct {
	m   sync.Map
	ttl time.Duration
}

type jtiEntry struct {
	expiresAt time.Time
}

func newJTICache(ttl time.Duration) *jtiCache {
	return &jtiCache{ttl: ttl}
}

// add attempts to add jti to the cache.
// Returns true if this is the first time the jti has been seen (accept the proof).
// Returns false if the jti is already in the cache (replay — deny the proof).
//
// FAIL-CLOSED: only returns true on first-seen. Duplicate or load-error → false.
func (c *jtiCache) add(jti string) bool {
	entry := jtiEntry{expiresAt: time.Now().Add(c.ttl)}
	// LoadOrStore: if the key already exists, loaded=true → replay detected → deny.
	_, loaded := c.m.LoadOrStore(jti, entry)
	return !loaded // true = first time seen (allow); false = already seen (deny)
}

// cleanupLoop runs until ctx is cancelled, sweeping expired jti entries every minute.
func (c *jtiCache) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.sweep()
		}
	}
}

// sweep removes all expired entries from the cache.
func (c *jtiCache) sweep() {
	now := time.Now()
	c.m.Range(func(k, v interface{}) bool {
		if entry, ok := v.(jtiEntry); ok && now.After(entry.expiresAt) {
			c.m.Delete(k)
		}
		return true
	})
}

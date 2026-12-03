// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"
)

// These tests drive the REAL dpopCheck. Every pipeline test injects mockDPoP, so
// without this file the whole suite goes green on any change to dpop.go without
// executing a line of it.

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func coord(i *big.Int) []byte {
	b := i.Bytes()
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

// buildProof mints a DPoP proof the way both SDKs do. ath is omitted when empty.
func buildProof(t *testing.T, priv *ecdsa.PrivateKey, htm, htu, ath string) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "dpop+jwt",
		"jwk": map[string]string{"kty": "EC", "crv": "P-256",
			"x": b64u(coord(priv.PublicKey.X)), "y": b64u(coord(priv.PublicKey.Y))}})
	jti := make([]byte, 16)
	rand.Read(jti)
	claims := map[string]any{"jti": b64u(jti), "htm": htm, "htu": htu, "iat": time.Now().Unix()}
	if ath != "" {
		claims["ath"] = ath
	}
	pl, _ := json.Marshal(claims)
	in := b64u(hdr) + "." + b64u(pl)
	d := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, priv, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64u(append(coord(r), coord(s)...))
}

func athOf(tok string) string { h := sha256.Sum256([]byte(tok)); return b64u(h[:]) }

// TestDPoP_AthBindsProofToToken: cnf.jkt binds the token to a key; ath binds the
// proof to the token. Case 3 is the one cnf.jkt alone cannot catch — two tokens
// bound to the SAME key, a proof minted for one, presented with the other.
func TestDPoP_AthBindsProofToToken(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const htu = "https://gw.test/get_metrics"
	tokA, tokB := "access-token-A", "access-token-B"

	for _, tc := range []struct {
		name, bearer, ath string
		wantOK            bool
	}{
		{"matching ath accepted", tokA, athOf(tokA), true},
		{"ath for another token rejected", tokA, athOf(tokB), false},
		{"proof for token A replayed with token B rejected", tokB, athOf(tokA), false},
		{"missing ath rejected", tokA, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDPoPChecker(60 * time.Second)
			r, _ := http.NewRequest("POST", htu, nil)
			r.Header.Set("DPoP", buildProof(t, priv, "POST", htu, tc.ath))
			r.Header.Set("Authorization", "Bearer "+tc.bearer)
			jkt, err := d.Check(r, "POST", htu)
			if tc.wantOK && (err != nil || jkt == "") {
				t.Fatalf("want accept, got jkt=%q err=%v", jkt, err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("want reject, got accept")
			}
		})
	}
}

// TestDPoP_NoBearerRejected: RFC 9449 requires ath whenever a proof accompanies an
// access token, so a proof with no token cannot be verified and is refused here
// rather than one check later.
func TestDPoP_NoBearerRejected(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const htu = "https://gw.test/x"
	d := newDPoPChecker(60 * time.Second)
	r, _ := http.NewRequest("POST", htu, nil)
	r.Header.Set("DPoP", buildProof(t, priv, "POST", htu, athOf("tok")))
	if _, err := d.Check(r, "POST", htu); err == nil {
		t.Fatal("proof with no access token must be refused")
	}
}

func TestDPoP_RejectsSecondProofHeader(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const htu = "https://gw.test/x"
	d := newDPoPChecker(60 * time.Second)
	r, _ := http.NewRequest("POST", htu, nil)
	r.Header.Set("Authorization", "Bearer tok")
	r.Header.Add("DPoP", buildProof(t, priv, "POST", htu, athOf("tok")))
	r.Header.Add("DPoP", buildProof(t, priv, "POST", htu, athOf("tok")))
	if _, err := d.Check(r, "POST", htu); err == nil {
		t.Fatal("a request carrying two DPoP headers must be refused")
	}
}

func TestDPoP_RejectsPrivateKeyInJWK(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const htu = "https://gw.test/x"
	signed := strings.SplitN(buildProof(t, priv, "POST", htu, athOf("tok")), ".", 2)[1]
	hdr, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "dpop+jwt",
		"jwk": map[string]string{"kty": "EC", "crv": "P-256",
			"x": b64u(coord(priv.PublicKey.X)), "y": b64u(coord(priv.PublicKey.Y)), "d": b64u(coord(priv.D))}})
	d := newDPoPChecker(60 * time.Second)
	r, _ := http.NewRequest("POST", htu, nil)
	r.Header.Set("Authorization", "Bearer tok")
	r.Header.Set("DPoP", b64u(hdr)+"."+signed)
	if _, err := d.Check(r, "POST", htu); err == nil || !strings.Contains(err.Error(), "private key member") {
		t.Fatalf("a proof whose jwk carries the private key must be refused for that reason, got %v", err)
	}
}

func TestDPoP_AcceptsDPoPAuthorizationScheme(t *testing.T) {
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const htu = "https://gw.test/x"
	d := newDPoPChecker(60 * time.Second)
	r, _ := http.NewRequest("POST", htu, nil)
	r.Header.Set("Authorization", "DPoP tok")
	r.Header.Set("DPoP", buildProof(t, priv, "POST", htu, athOf("tok")))
	if jkt, err := d.Check(r, "POST", htu); err != nil || jkt == "" {
		t.Fatalf("a token sent under the DPoP scheme must be accepted, got jkt=%q err=%v", jkt, err)
	}
	if got := extractBearer(r); got != "tok" {
		t.Fatalf("extractBearer under the DPoP scheme = %q, want tok", got)
	}
}

func TestDPoP_ReplayRetentionCoversAcceptanceWindow(t *testing.T) {
	d := newDPoPChecker(90 * time.Second)
	if d.replayCache.ttl != 180*time.Second {
		t.Fatalf("a proof is accepted for twice the maximum age, so jti retention must be 3m0s, got %v", d.replayCache.ttl)
	}
}

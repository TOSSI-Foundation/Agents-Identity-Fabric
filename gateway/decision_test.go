// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testKeyPEM returns a fresh EC private key in SEC1 PEM form — the same shape
// parsePrivateKey handles for real Fabric enrollment keys.
func testKeyPEM(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), key
}

// verifyRecord reproduces what an external auditor would do: blank the signature,
// re-marshal, and check the ECDSA signature against the gateway's public key.
func verifyRecord(t *testing.T, rec DecisionRecord, pub *ecdsa.PublicKey) bool {
	t.Helper()
	sig, err := base64.StdEncoding.DecodeString(rec.Sig)
	require.NoError(t, err)
	rec.Sig = ""
	payload, err := json.Marshal(&rec)
	require.NoError(t, err)
	digest := sha256.Sum256(payload)
	return ecdsa.VerifyASN1(pub, digest[:], sig)
}

// TestDecisionRecord_SignVerifyRoundTrip: a signature nobody can verify is
// decoration, so this proves the documented verification procedure actually works.
func TestDecisionRecord_SignVerifyRoundTrip(t *testing.T) {
	keyPEM, key := testKeyPEM(t)
	signer, err := newDecisionSigner(keyPEM)
	require.NoError(t, err)

	rec := DecisionRecord{
		TS:       "2026-08-01T12:00:00Z",
		AgentDID: "did:fabric:agent:agent-001",
		HumanSub: "owner@example.test",
		Action:   "action_b",
		Decision: "allow",
	}
	require.NoError(t, signer.sign(&rec))
	assert.NotEmpty(t, rec.Sig)
	assert.NotEmpty(t, rec.KeyID, "a verifier needs the key id to pick the right cert")
	assert.True(t, verifyRecord(t, rec, &key.PublicKey))
}

// TestDecisionRecord_TamperDetected is the property being claimed: an audit record
// that is edited after the fact no longer verifies. Denials matter most here —
// quietly deleting the "which check refused" field is exactly the edit a
// compromised operator would make.
func TestDecisionRecord_TamperDetected(t *testing.T) {
	keyPEM, key := testKeyPEM(t)
	signer, err := newDecisionSigner(keyPEM)
	require.NoError(t, err)

	rec := DecisionRecord{
		TS:          "2026-08-01T12:00:00Z",
		AgentDID:    "did:fabric:agent:agent-002",
		Action:      "action_b",
		Decision:    "deny",
		FailedCheck: "fabric",
	}
	require.NoError(t, signer.sign(&rec))
	require.True(t, verifyRecord(t, rec, &key.PublicKey), "must verify before tampering")

	for _, tc := range []struct {
		name  string
		apply func(*DecisionRecord)
	}{
		{"flip deny to allow", func(r *DecisionRecord) { r.Decision = "allow" }},
		{"erase which check failed", func(r *DecisionRecord) { r.FailedCheck = "" }},
		{"reattribute to another agent", func(r *DecisionRecord) { r.AgentDID = "did:fabric:agent:someone-else" }},
		{"backdate", func(r *DecisionRecord) { r.TS = "2020-01-01T00:00:00Z" }},
		{"change the action", func(r *DecisionRecord) { r.Action = "action_a" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tampered := rec
			tc.apply(&tampered)
			assert.False(t, verifyRecord(t, tampered, &key.PublicKey),
				"an edited record must not verify")
		})
	}
}

// TestDecisionRecord_WrongKeyFails: a record signed by some other key must not
// verify against the gateway's, or the signature proves nothing about origin.
func TestDecisionRecord_WrongKeyFails(t *testing.T) {
	keyPEM, _ := testKeyPEM(t)
	signer, err := newDecisionSigner(keyPEM)
	require.NoError(t, err)

	_, otherKey := testKeyPEM(t)

	rec := DecisionRecord{TS: "2026-08-01T12:00:00Z", Decision: "allow", Action: "x"}
	require.NoError(t, signer.sign(&rec))
	assert.False(t, verifyRecord(t, rec, &otherKey.PublicKey))
}

func TestNewDecisionSigner_RejectsGarbage(t *testing.T) {
	_, err := newDecisionSigner([]byte("not a pem block"))
	require.Error(t, err, "an unparseable key must not yield a silently unsigned gateway")
}

// TestEmitDecision_NilSignerStillEmits: unit tests build pipelines without a
// signer. That path must not panic and must not report a failure — an allow with
// no signer would otherwise 503 every pipeline test. Production cannot reach it,
// because main.go exits if the signer cannot be built.
func TestEmitDecision_NilSignerStillEmits(t *testing.T) {
	p := &Pipeline{cfg: &config{}}
	assert.NotPanics(t, func() {
		assert.NoError(t, p.emitDecision(time.Now(), "deny", "mtls", "", "", "action_a"))
		assert.NoError(t, p.emitDecision(time.Now(), "allow", "", "", "", "action_a"))
	})
}

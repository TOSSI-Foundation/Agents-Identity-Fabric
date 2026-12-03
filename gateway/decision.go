// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

// Signed decision records.
//
// The project claims tamper-evident audit. Prometheus counters and unsigned
// structured logs do not provide that: anything with write access to the log can
// add, remove, or alter an entry, and nothing about the record proves the gateway
// produced it. Non-repudiation of DENIALS in particular is a property the system
// claims by implication and, until this file, did not have.
//
// Each decision — every allow AND every deny — is emitted as a record signed with
// the gateway's own Fabric identity key, the same key it already loads to query the
// ledger. A verifier holding the gateway's public certificate can confirm that a
// given decision was produced by this gateway and has not been edited since.
//
// DELIBERATELY NOT written to the ledger. A ledger write per request would put
// consensus latency in the request path and cap throughput at the ordering
// service's rate — the exact cost this project exists to measure, not to pay on
// every call. Signed-and-logged is the cheap tier; anchoring a periodic digest of
// the log to the ledger would be the next step and is not built here.
type decisionSigner struct {
	key   *ecdsa.PrivateKey
	keyID string // base64url of the first 8 bytes of SHA-256 over the public key's X and Y
}

// DecisionRecord is one authorization decision. Field order is part of the signed
// representation: encoding/json emits struct fields in declaration order, which
// makes the serialization deterministic without a canonicalisation library.
// Sig is excluded from what it covers (it is set after signing).
type DecisionRecord struct {
	TS          string `json:"ts"` // RFC3339Nano, gateway wall clock
	AgentDID    string `json:"agent_did"`
	HumanSub    string `json:"human_sub"`
	Action      string `json:"action"`
	Decision    string `json:"decision"`               // "allow" | "deny"
	FailedCheck string `json:"failed_check,omitempty"` // which check refused; empty on allow
	KeyID       string `json:"key_id,omitempty"`
	Sig         string `json:"sig,omitempty"` // base64 ASN.1 ECDSA over the record with Sig=""
}

// newDecisionSigner builds a signer from the gateway's existing Fabric identity key.
// FAIL-CLOSED at startup: if the key cannot be parsed, the gateway does not start.
// It is not acceptable to silently fall back to unsigned records while continuing to
// claim tamper-evident audit — a downgrade nobody would notice is worse than a
// refusal to boot.
func newDecisionSigner(keyPEM []byte) (*decisionSigner, error) {
	parsed, err := parsePrivateKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("signing key is %T, want *ecdsa.PrivateKey", parsed)
	}
	pub, err := json.Marshal(struct{ X, Y string }{
		key.PublicKey.X.String(), key.PublicKey.Y.String(),
	})
	if err != nil {
		return nil, fmt.Errorf("derive key id: %w", err)
	}
	sum := sha256.Sum256(pub)
	return &decisionSigner{key: key, keyID: base64.RawURLEncoding.EncodeToString(sum[:8])}, nil
}

// sign fills in KeyID and Sig. The signature covers the JSON encoding of the record
// with Sig empty, so a verifier reproduces it by blanking Sig and re-marshalling.
func (s *decisionSigner) sign(rec *DecisionRecord) error {
	rec.KeyID = s.keyID
	rec.Sig = ""
	payload, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal decision record: %w", err)
	}
	digest := sha256.Sum256(payload)
	sig, err := ecdsa.SignASN1(rand.Reader, s.key, digest[:])
	if err != nil {
		return fmt.Errorf("sign decision record: %w", err)
	}
	rec.Sig = base64.StdEncoding.EncodeToString(sig)
	return nil
}

// emitDecision records one authorization outcome: a signed, greppable audit line,
// then the Prometheus counters.
//
// FAIL-CLOSED on the allow path only. An unsigned deny record is a lost signature
// on an action that did not happen; an unsigned ALLOW record is an executed action
// with no non-repudiable trace. Different losses, different handling: a signing
// failure on an allow is returned to the caller, which refuses the request instead
// of proxying it, while a signing failure on a deny is logged at ERROR and the
// record emitted unsigned. The availability cost of failing closed here is
// approximately zero — the signer is an in-process ECDSA over a key parsed and
// validated at startup, with no network call, no external service and no token to
// expire, so a runtime signing failure means a memory or crypto fault in a process
// that is already serving requests. The trade the earlier version of this comment
// described (audit fault vs outage) was never a real trade.
//
// The counters are recorded AFTER signing and marshalling, so an allow that is
// about to be refused for an unsigned record is never counted as an allow; the
// caller records it as ("deny", "audit") itself.
//
// When signer is nil (unit tests construct pipelines without one) the record is
// still emitted, unsigned, and nil is returned. Production cannot reach that state:
// main.go fails to start if the signer cannot be built.
func (p *Pipeline) emitDecision(start time.Time, decision, failedCheck, agentDID, humanSub, action string) error {
	rec := DecisionRecord{
		TS:          time.Now().UTC().Format(time.RFC3339Nano),
		AgentDID:    agentDID,
		HumanSub:    humanSub,
		Action:      action,
		Decision:    decision,
		FailedCheck: failedCheck,
	}
	if p.signer != nil {
		if err := p.signer.sign(&rec); err != nil {
			slog.Error("decision_record_sign_failed", "error", err.Error(), "agent_did", agentDID, "decision", decision)
			if decision == "allow" {
				return err
			}
		}
	}
	blob, err := json.Marshal(&rec)
	if err != nil {
		// Unreachable in practice — every DecisionRecord field is a string — but
		// the allow path must never proceed on a record it could not produce.
		slog.Error("decision_record_marshal_failed", "error", err.Error(), "agent_did", agentDID)
		return err
	}
	recordPipelineOutcome(start, decision, failedCheck)
	slog.Info("decision_record", "record", string(blob))
	return nil
}

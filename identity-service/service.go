// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"strings"
	"time"
)

// Service orchestrates CA enrollment, chaincode submission, and wallet storage.
type Service struct {
	ca     caEnroller
	ledger ledger
	wallet *Wallet
}

func NewService(ca caEnroller, l ledger, w *Wallet) *Service {
	return &Service{ca: ca, ledger: l, wallet: w}
}

// CreateAgent enrolls a new AI agent identity end-to-end:
//  1. Generate keypair + CSR
//  2. Register+enroll with Fabric CA (custom ecert attrs: role, scope, owner, did)
//  3. Write DID+certHash to AgentRegistry chaincode
//  4. Encrypt and store cert+key in wallet
//  5. Return cert+key exactly once — caller must store key securely; this service
//     never returns or logs the key again after this response.
func (s *Service) CreateAgent(req createAgentReq) (*createAgentResp, error) {
	if req.Role == "" {
		return nil, &validationErr{"role is required"}
	}
	if req.Scope == "" {
		return nil, &validationErr{"scope is required"}
	}
	if req.Owner == "" {
		return nil, &validationErr{"owner is required"}
	}
	// Role/Owner are single short values (agent name, owner email) -- 256 is
	// plenty. Scope is a space-joined list and legitimately grows with a
	// broad, many-tool supervisor agent (see docs/AGENT_MANIFEST.md "Choosing
	// scope granularity"); its old 256 cap dates from when these three values
	// were meant to become Fabric CA cert attributes (see the Register()
	// comment in ca.go for why that was abandoned) -- ledger state has no
	// such constraint, so this is now a plain input-sanity bound, not a
	// cert-size one. 4096 comfortably fits a supervisor with ~150 scopes
	// while still rejecting garbage-sized input.
	if len(req.Role) > 256 || len(req.Owner) > 256 {
		return nil, &validationErr{"role/owner must be ≤256 chars"}
	}
	if len(req.Scope) > 4096 {
		return nil, &validationErr{"scope must be ≤4096 chars"}
	}

	agentID, err := generateID()
	if err != nil {
		return nil, fmt.Errorf("generate agent ID: %w", err)
	}
	did := "did:fabric:agent:" + agentID
	enrollmentID := "agent-" + agentID

	secret, err := generateSecret()
	if err != nil {
		return nil, fmt.Errorf("generate enrollment secret: %w", err)
	}

	// Generate ECDSA P-256 keypair for this agent
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate keypair: %w", err)
	}
	csrPEM, err := buildCSR(privKey, enrollmentID)
	if err != nil {
		return nil, fmt.Errorf("build CSR: %w", err)
	}

	// Register identity on CA (uses admin token auth)
	stepStart := time.Now()
	err = s.ca.Register(enrollmentID, secret, did, req.Role, req.Scope, req.Owner)
	observeEnrollStep("ca_register", stepStart)
	if err != nil {
		return nil, fmt.Errorf("CA register: %w", err)
	}

	// Enroll: CA signs the CSR, returns X.509 cert with custom attrs baked in
	stepStart = time.Now()
	certPEM, err := s.ca.Enroll(enrollmentID, secret, csrPEM)
	observeEnrollStep("ca_enroll", stepStart)
	if err != nil {
		return nil, fmt.Errorf("CA enroll: %w", err)
	}

	certHash, err := hashCert(certPEM)
	if err != nil {
		return nil, fmt.Errorf("hash cert: %w", err)
	}

	// Anchor DID + certHash in AgentRegistry chaincode (SecurityOrgMSP-gated)
	stepStart = time.Now()
	err = s.ledger.RegisterAgent(did, certHash, req.Role, req.Scope, req.Owner)
	observeEnrollStep("ledger_register", stepStart)
	if err != nil {
		return nil, fmt.Errorf("ledger RegisterAgent: %w", err)
	}

	// Serialize private key as PKCS#8 PEM — encrypted into wallet, never logged
	keyPEM, err := marshalKey(privKey)
	if err != nil {
		return nil, fmt.Errorf("marshal key: %w", err)
	}
	stepStart = time.Now()
	err = s.wallet.Store(agentID, certPEM, keyPEM)
	observeEnrollStep("wallet_store", stepStart)
	if err != nil {
		return nil, fmt.Errorf("wallet store: %w", err)
	}

	agentsEnrolledTotal.Inc()
	return &createAgentResp{
		AgentID: agentID,
		DID:     did,
		Cert:    string(certPEM),
		Key:     string(keyPEM), // returned exactly once; not logged by handler
	}, nil
}

// RecordDelegation writes a delegation edge to the DelegationChain chaincode.
func (s *Service) RecordDelegation(agentID string, req delegationReq) (*delegationResp, error) {
	if req.FromIdentity == "" {
		return nil, &validationErr{"fromIdentity is required"}
	}
	if len(req.FromIdentity) > 256 {
		return nil, &validationErr{"fromIdentity must be ≤256 chars"}
	}
	if req.MaxDepth < 1 {
		return nil, &validationErr{"maxDepth must be ≥1"}
	}
	// A delegation granting no scope is a caller bug, not a valid zero-privilege
	// grant — reject it rather than writing a useless edge to the ledger.
	if len(strings.Fields(req.Scope)) == 0 {
		return nil, &validationErr{"scope is required"}
	}
	expiry, err := time.Parse(time.RFC3339, req.ExpiresAt)
	if err != nil {
		return nil, &validationErr{"expiresAt must be RFC3339"}
	}
	if !expiry.After(time.Now()) {
		return nil, &validationErr{"expiresAt must be in the future"}
	}

	agentDID := "did:fabric:agent:" + agentID
	delegID, err := generateID()
	if err != nil {
		return nil, fmt.Errorf("generate delegation ID: %w", err)
	}
	issuedAt := time.Now().UTC().Format(time.RFC3339)

	depth, err := s.ledger.RecordDelegation(delegID, req.FromIdentity, agentDID,
		req.MaxDepth, req.Scope, issuedAt, req.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("ledger RecordDelegation: %w", err)
	}

	return &delegationResp{
		ID:           delegID,
		FromIdentity: req.FromIdentity,
		ToAgentDID:   agentDID,
		Depth:        depth,
		MaxDepth:     req.MaxDepth,
		IssuedAt:     issuedAt,
		ExpiresAt:    req.ExpiresAt,
	}, nil
}

// RevokeAgent revokes an agent in both RevocationMgr and AgentRegistry chaincodes.
// RevocationMgr is updated first (it is the fast-path check in the trust gateway).
// Known limitation: if UpdateAgentStatus fails after RevokeAgent succeeds, the agent
// is still effectively revoked via RevocationMgr but the registry status is stale.
func (s *Service) RevokeAgent(agentID, reason string) error {
	if reason == "" {
		return &validationErr{"reason is required"}
	}
	if len(reason) > 256 {
		return &validationErr{"reason must be ≤256 chars"}
	}
	agentDID := "did:fabric:agent:" + agentID

	if err := s.ledger.RevokeAgent(agentDID, reason); err != nil {
		return fmt.Errorf("ledger RevokeAgent: %w", err)
	}
	if err := s.ledger.UpdateAgentStatus(agentDID, "revoked"); err != nil {
		return fmt.Errorf("ledger UpdateAgentStatus: %w", err)
	}
	agentsRevokedTotal.Inc()
	return nil
}

// GetAgent returns the current AgentRegistry record for the given agentID.
// Never returns key material.
func (s *Service) GetAgent(agentID string) (*AgentRecord, error) {
	return s.ledger.GetAgent("did:fabric:agent:" + agentID)
}

// validationErr is a sentinel for 400 Bad Request responses.
type validationErr struct{ msg string }

func (e *validationErr) Error() string { return e.msg }

// helpers

func generateID() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func generateSecret() (string, error) {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	for i, v := range b {
		b[i] = chars[v%byte(len(chars))]
	}
	return string(b), nil
}

func buildCSR(key *ecdsa.PrivateKey, cn string) ([]byte, error) {
	template := &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: cn},
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func hashCert(certPEM []byte) (string, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return "", fmt.Errorf("no PEM block in cert")
	}
	h := sha256.Sum256(block.Bytes)
	return hex.EncodeToString(h[:]), nil
}

func marshalKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

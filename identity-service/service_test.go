// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockCA implements caEnroller for unit tests.
type mockCA struct {
	registerErr error
	enrollCert  []byte
	enrollErr   error
	registered  []string // enrollment IDs passed to Register
}

func (m *mockCA) Register(id, secret, did, role, scope, owner string) error {
	m.registered = append(m.registered, id)
	return m.registerErr
}

func (m *mockCA) Enroll(id, secret string, csrPEM []byte) ([]byte, error) {
	return m.enrollCert, m.enrollErr
}

// mockLedger implements ledger for unit tests.
type mockLedger struct {
	registerErr   error
	getAgent      *AgentRecord
	getAgentErr   error
	updateErr     error
	delegationErr error
	revokeErr     error
	delegations   []string // IDs recorded
}

func (m *mockLedger) RegisterAgent(did, certHash, role, scope, owner string) error {
	return m.registerErr
}

func (m *mockLedger) GetAgent(did string) (*AgentRecord, error) {
	return m.getAgent, m.getAgentErr
}

func (m *mockLedger) UpdateAgentStatus(did, status string) error {
	return m.updateErr
}

func (m *mockLedger) RecordDelegation(id, from, toAgent string, maxDepth int, scope, issuedAt, expiresAt string) (int, error) {
	if m.delegationErr == nil {
		m.delegations = append(m.delegations, id)
	}
	return 1, m.delegationErr // fixed stand-in for the ledger-derived depth
}

func (m *mockLedger) RevokeAgent(did, reason string) error {
	return m.revokeErr
}

// selfSignedCert generates a minimal valid X.509 cert+key for test use.
func selfSignedCert(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-agent"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return
}

func newTestService(t *testing.T, ca *mockCA, l *mockLedger) *Service {
	t.Helper()
	w, err := NewWallet(t.TempDir(), "test-wallet-passphrase!!")
	require.NoError(t, err)
	return NewService(ca, l, w)
}

func TestCreateAgent_Success(t *testing.T) {
	cert, _ := selfSignedCert(t)
	ca := &mockCA{enrollCert: cert}
	l := &mockLedger{}
	svc := newTestService(t, ca, l)

	resp, err := svc.CreateAgent(createAgentReq{
		Role:  "test-agent",
		Scope: "test:scope",
		Owner: "alice@example.com",
	})

	require.NoError(t, err)
	assert.NotEmpty(t, resp.AgentID)
	assert.Equal(t, "did:fabric:agent:"+resp.AgentID, resp.DID)
	assert.Equal(t, string(cert), resp.Cert)
	assert.Contains(t, resp.Key, "PRIVATE KEY") // PKCS8 PEM
	// Enrollment ID must be "agent-<uuid>"
	require.Len(t, ca.registered, 1)
	assert.Equal(t, "agent-"+resp.AgentID, ca.registered[0])
}

func TestCreateAgent_ValidationErrors(t *testing.T) {
	svc := newTestService(t, &mockCA{}, &mockLedger{})

	cases := []createAgentReq{
		{Role: "", Scope: "s", Owner: "o"},
		{Role: "r", Scope: "", Owner: "o"},
		{Role: "r", Scope: "s", Owner: ""},
	}
	for _, req := range cases {
		_, err := svc.CreateAgent(req)
		assert.Error(t, err)
	}
}

func TestCreateAgent_CARegisterError(t *testing.T) {
	ca := &mockCA{registerErr: errors.New("CA down")}
	svc := newTestService(t, ca, &mockLedger{})
	_, err := svc.CreateAgent(createAgentReq{Role: "r", Scope: "s", Owner: "o"})
	assert.ErrorContains(t, err, "CA register")
}

func TestCreateAgent_LedgerError(t *testing.T) {
	cert, _ := selfSignedCert(t)
	ca := &mockCA{enrollCert: cert}
	l := &mockLedger{registerErr: errors.New("chaincode error")}
	svc := newTestService(t, ca, l)
	_, err := svc.CreateAgent(createAgentReq{Role: "r", Scope: "s", Owner: "o"})
	assert.ErrorContains(t, err, "ledger RegisterAgent")
}

func TestRecordDelegation_Success(t *testing.T) {
	l := &mockLedger{}
	svc := newTestService(t, &mockCA{}, l)
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)

	resp, err := svc.RecordDelegation("abc123", delegationReq{
		FromIdentity: "alice@example.com",
		Scope:        "test_scope",
		MaxDepth:     3,
		ExpiresAt:    future,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.ID)
	assert.Equal(t, "did:fabric:agent:abc123", resp.ToAgentDID)
	assert.Equal(t, "alice@example.com", resp.FromIdentity)
	assert.Equal(t, 1, resp.Depth) // depth is ledger-derived; mockLedger returns 1
	assert.Len(t, l.delegations, 1)
}

func TestRecordDelegation_ValidationErrors(t *testing.T) {
	svc := newTestService(t, &mockCA{}, &mockLedger{})
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)

	cases := []struct {
		req delegationReq
	}{
		{delegationReq{FromIdentity: "", Scope: "test_scope", MaxDepth: 3, ExpiresAt: future}},
		{delegationReq{FromIdentity: "alice", Scope: "test_scope", MaxDepth: 0, ExpiresAt: future}},
		{delegationReq{FromIdentity: "alice", Scope: "   ", MaxDepth: 3, ExpiresAt: future}},
		{delegationReq{FromIdentity: "alice", Scope: "test_scope", MaxDepth: 3, ExpiresAt: "not-rfc3339"}},
		{delegationReq{FromIdentity: "alice", Scope: "test_scope", MaxDepth: 3, ExpiresAt: past}},
	}
	for _, tc := range cases {
		_, err := svc.RecordDelegation("id", tc.req)
		assert.Error(t, err)
	}
}

// TestRecordDelegation_EmptyScope proves a scope of only whitespace (which
// strings.Fields reduces to zero fields) is rejected — a delegation granting
// nothing is a caller bug, not a valid zero-privilege grant.
func TestRecordDelegation_EmptyScope(t *testing.T) {
	svc := newTestService(t, &mockCA{}, &mockLedger{})
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)

	_, err := svc.RecordDelegation("id", delegationReq{
		FromIdentity: "alice",
		Scope:        "",
		MaxDepth:     3,
		ExpiresAt:    future,
	})
	require.Error(t, err)
	var ve *validationErr
	require.ErrorAs(t, err, &ve)
}

func TestRevokeAgent_Success(t *testing.T) {
	l := &mockLedger{
		getAgent: &AgentRecord{DID: "did:fabric:agent:xyz", Status: "active"},
	}
	svc := newTestService(t, &mockCA{}, l)
	err := svc.RevokeAgent("xyz", "compromised")
	assert.NoError(t, err)
}

func TestRevokeAgent_EmptyReason(t *testing.T) {
	svc := newTestService(t, &mockCA{}, &mockLedger{})
	err := svc.RevokeAgent("xyz", "")
	assert.Error(t, err)
}

func TestGetAgent_Success(t *testing.T) {
	expected := &AgentRecord{DID: "did:fabric:agent:abc", Status: "active"}
	l := &mockLedger{getAgent: expected}
	svc := newTestService(t, &mockCA{}, l)
	got, err := svc.GetAgent("abc")
	require.NoError(t, err)
	assert.Equal(t, expected, got)
}

func TestGetAgent_NotFound(t *testing.T) {
	l := &mockLedger{getAgentErr: errors.New("agent not found")}
	svc := newTestService(t, &mockCA{}, l)
	_, err := svc.GetAgent("missing")
	assert.Error(t, err)
}

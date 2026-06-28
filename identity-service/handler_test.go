package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// buildHandler builds a test HTTP handler backed by mock CA and ledger.
func buildHandler(t *testing.T, ca *mockCA, l *mockLedger) http.Handler {
	t.Helper()
	w, err := NewWallet(t.TempDir(), "handler-test-passphrase!")
	require.NoError(t, err)
	return newRouter(NewService(ca, l, w))
}

func postJSON(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func getPath(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// --- POST /agents ---

func TestHandleCreateAgent_Success(t *testing.T) {
	cert, _ := selfSignedCert(t)
	h := buildHandler(t, &mockCA{enrollCert: cert}, &mockLedger{})

	rr := postJSON(t, h, "/agents", map[string]string{
		"role":  "test-agent",
		"scope": "test:scope",
		"owner": "alice@example.com",
	})

	assert.Equal(t, http.StatusCreated, rr.Code)
	var resp createAgentResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.AgentID)
	assert.NotEmpty(t, resp.DID)
	assert.Contains(t, resp.Cert, "CERTIFICATE")
	assert.Contains(t, resp.Key, "PRIVATE KEY")
}

func TestHandleCreateAgent_MissingFields(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	rr := postJSON(t, h, "/agents", map[string]string{"role": "r"})
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestHandleCreateAgent_CAError(t *testing.T) {
	h := buildHandler(t, &mockCA{registerErr: errors.New("CA down")}, &mockLedger{})
	rr := postJSON(t, h, "/agents", map[string]string{
		"role": "r", "scope": "s", "owner": "o",
	})
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
}

// --- GET /agents/{id} ---

func TestHandleGetAgent_Success(t *testing.T) {
	l := &mockLedger{
		getAgent: &AgentRecord{DID: "did:fabric:agent:abc123", Status: "active"},
	}
	h := buildHandler(t, &mockCA{}, l)
	rr := getPath(h, "/agents/abc123")
	assert.Equal(t, http.StatusOK, rr.Code)
	var got AgentRecord
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	assert.Equal(t, "active", got.Status)
}

func TestHandleGetAgent_NotFound(t *testing.T) {
	l := &mockLedger{getAgentErr: errors.New("not found")}
	h := buildHandler(t, &mockCA{}, l)
	rr := getPath(h, "/agents/abc123")
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestHandleGetAgent_InvalidID(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	// dot is valid in URLs but rejected by validateAgentID (only [a-zA-Z0-9-] allowed)
	rr := getPath(h, "/agents/bad.id.here")
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

// --- POST /agents/{id}/delegations ---

func TestHandleRecordDelegation_Success(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	rr := postJSON(t, h, "/agents/abc123/delegations", delegationReq{
		FromIdentity: "alice@example.com",
		Scope:        "test_scope",
		MaxDepth:     3,
		ExpiresAt:    future,
	})
	assert.Equal(t, http.StatusCreated, rr.Code)
	var resp delegationResp
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.ID)
	assert.Equal(t, 1, resp.Depth) // depth is ledger-derived; mockLedger returns 1
}

func TestHandleRecordDelegation_PastExpiry(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	rr := postJSON(t, h, "/agents/abc123/delegations", delegationReq{
		FromIdentity: "alice", Scope: "test_scope", MaxDepth: 3, ExpiresAt: past,
	})
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

// --- POST /agents/{id}/revoke ---

func TestHandleRevokeAgent_Success(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	rr := postJSON(t, h, "/agents/abc123/revoke", revokeReq{Reason: "compromised"})
	assert.Equal(t, http.StatusNoContent, rr.Code)
}

func TestHandleRevokeAgent_NoReason(t *testing.T) {
	h := buildHandler(t, &mockCA{}, &mockLedger{})
	rr := postJSON(t, h, "/agents/abc123/revoke", revokeReq{Reason: ""})
	assert.Equal(t, http.StatusBadRequest, rr.Code)
}

func TestHandleRevokeAgent_LedgerError(t *testing.T) {
	l := &mockLedger{revokeErr: errors.New("chaincode error")}
	h := buildHandler(t, &mockCA{}, l)
	rr := postJSON(t, h, "/agents/abc123/revoke", revokeReq{Reason: "test"})
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
}

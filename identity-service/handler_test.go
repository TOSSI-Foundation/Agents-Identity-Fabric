// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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
	// A zero config leaves both roles unconfigured, so requireCN returns every
	// handler unwrapped and these tests keep exercising the handlers, not the gate.
	return newRouter(NewService(ca, l, w), &config{})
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

// --- per-endpoint control-plane authorization ---

// TestRequireCN: the CN pin in mtls.go answers "is this the control plane?";
// requireCN answers "may this control-plane identity do THIS?". No TLS server is
// needed — http.Request.TLS is a plain struct, so the client certificate the real
// listener would have verified can be handed to the handler directly.
func TestRequireCN(t *testing.T) {
	hit := false
	h := requireCN("provisioner-revoke", func(w http.ResponseWriter, r *http.Request) { hit = true })
	for _, tc := range []struct {
		cn   string
		want int
	}{{"provisioner-revoke", 200}, {"provisioner-write", 403}, {"", 403}} {
		hit = false
		r := httptest.NewRequest("POST", "/agents/x/revoke", nil)
		if tc.cn != "" {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{
				{Subject: pkix.Name{CommonName: tc.cn}},
			}}
		}
		w := httptest.NewRecorder()
		h(w, r)
		if (w.Code == 200) != (tc.want == 200) || hit != (tc.want == 200) {
			t.Fatalf("CN %q: got %d hit=%v, want %d", tc.cn, w.Code, hit, tc.want)
		}
	}
}

// TestRequireCN_UnconfiguredRoleIsUnwrapped: an empty allowlist means the operator
// did not configure this role, so the transport-level pin stays the whole
// authorization. This is the compatibility half of the change — without it, every
// existing deployment 403s on upgrade.
func TestRequireCN_UnconfiguredRoleIsUnwrapped(t *testing.T) {
	hit := false
	h := requireCN("  ,  ", func(w http.ResponseWriter, r *http.Request) { hit = true })
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("POST", "/agents", nil))
	if !hit || w.Code != 200 {
		t.Fatalf("unconfigured role must pass through: got %d hit=%v", w.Code, hit)
	}
}

// TestRouter_WriteAndRevokeRolesAreWiredSeparately: TestRequireCN proves the
// wrapper works in isolation; this proves it is attached to the right routes with
// the right allowlist. Transposing cfg.WriteCNs and cfg.RevokeCNs — or dropping the
// wrapper from one endpoint — compiles and passes every other test in this file,
// and the write/revoke split is the whole property this change delivers. The reads
// are in the table too: they must stay open even with both roles configured.
func TestRouter_WriteAndRevokeRolesAreWiredSeparately(t *testing.T) {
	wal, err := NewWallet(t.TempDir(), "handler-test-passphrase!")
	require.NoError(t, err)
	h := newRouter(NewService(&mockCA{}, &mockLedger{}, wal),
		&config{WriteCNs: "writer", RevokeCNs: "revoker"})

	for _, tc := range []struct {
		name, cn, method, path string
		denied                 bool
	}{
		{"writer may create", "writer", http.MethodPost, "/agents", false},
		{"writer may delegate", "writer", http.MethodPost, "/delegations", false},
		{"writer may NOT revoke", "writer", http.MethodPost, "/agents/abc123/revoke", true},
		{"revoker may revoke", "revoker", http.MethodPost, "/agents/abc123/revoke", false},
		{"revoker may NOT create", "revoker", http.MethodPost, "/agents", true},
		{"stranger may do neither", "stranger", http.MethodPost, "/agents", true},
		{"reads stay open to anyone", "stranger", http.MethodGet, "/agents/abc123", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{}`)))
			req.Header.Set("Content-Type", "application/json")
			req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{
				{Subject: pkix.Name{CommonName: tc.cn}},
			}}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if tc.denied {
				assert.Equal(t, http.StatusForbidden, rr.Code)
			} else {
				// The handler beyond the gate may still reject the empty body; any
				// status other than 403 proves requireCN let the request through.
				assert.NotEqual(t, http.StatusForbidden, rr.Code)
			}
		})
	}
}

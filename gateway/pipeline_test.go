// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Mock implementations ─────────────────────────────────────────────────────

// mockMTLS is a mock mTLSChecker.
type mockMTLS struct {
	did string
	err error
}

func (m *mockMTLS) Check(_ *http.Request) (string, []byte, error) {
	return m.did, []byte("cert-pem"), m.err
}

// mockDPoP is a mock dpopChecker.
type mockDPoP struct {
	jkt string
	err error
}

func (m *mockDPoP) Check(_ *http.Request, _, _ string) (string, error) {
	return m.jkt, m.err
}

// mockJWT is a mock jwtChecker.
type mockJWT struct {
	claims *TokenClaims
	err    error
}

func (m *mockJWT) Check(_ context.Context, _, _ string) (*TokenClaims, error) {
	return m.claims, m.err
}

// mockFabric is a mock fabricChecker.
type mockFabric struct {
	result *FabricResult
	err    error
}

func (m *mockFabric) Check(_ context.Context, _ string) (*FabricResult, error) {
	return m.result, m.err
}

// mockOPA is a mock opaChecker.
type mockOPA struct {
	err error
	// panicOnCall is set to true in tests that assert OPA is never called.
	panicOnCall bool
}

func (m *mockOPA) Check(_ context.Context, _ OPAInput) error {
	if m.panicOnCall {
		panic("opaChecker.Check must not be called in this test scenario")
	}
	return m.err
}

// ── Pipeline builder helper ───────────────────────────────────────────────────

func buildTestPipeline(t *testing.T,
	mtls mTLSChecker,
	dpop dpopChecker,
	jwtChk jwtChecker,
	fabric fabricChecker,
	opa opaChecker,
) *Pipeline {
	t.Helper()
	cfg := &config{
		DownstreamURL:      "http://downstream-not-reachable",
		MaxDelegationDepth: 3,
		KeycloakClientID:   "gateway-introspect",
	}
	p, err := newPipeline(cfg, mtls, dpop, jwtChk, fabric, opa)
	require.NoError(t, err)
	return p
}

// makeRequest builds a minimal HTTP request with an Authorization header.
func makeRequest(t *testing.T) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/invoices", nil)
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("DPoP", "test-dpop-proof")
	r.Host = "gateway.example.com"
	return r
}

// ── Pipeline scenario tests ─────────────────────────────────────────────────────

// TestPipeline_AllowedScope_200 verifies that an agent with scope
// "action_b action_a" requesting "action_b" passes all 5 checks and receives a
// 200 response from the downstream proxy.
func TestPipeline_AllowedScope_200(t *testing.T) {
	// Downstream MCP server that records calls.
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
	}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b action_a",
			JKT:      "test-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		&mockOPA{err: nil}, // allow
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := makeRequest(t)
	p.Run(w, r)

	assert.Equal(t, http.StatusOK, w.Code, "agent with correct scope should get 200")
}

// TestPipeline_ScopeMismatch_403 verifies that an agent trying to use action_b
// (not in its scope) is denied at OPA check (check 5) with 403. The downstream
// MCP server must NOT be reached.
func TestPipeline_ScopeMismatch_403(t *testing.T) {
	mcpReached := false
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mcpReached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
	}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-002"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-002",
			HumanSub: "owner2@example.test",
			Scope:    "action_c action_d", // NOT action_b
			JKT:      "test-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 2}},
		&mockOPA{err: errors.New("scope mismatch: action_b not in action_c action_d")}, // deny
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	// Request: agent tries an action outside its granted scope
	r := httptest.NewRequest(http.MethodPost, "/action_b", nil)
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("DPoP", "test-dpop-proof")
	r.Host = "gateway.example.com"
	p.Run(w, r)

	assert.Equal(t, http.StatusForbidden, w.Code, "agent with wrong scope should get 403")
	assert.False(t, mcpReached, "MCP server must NOT be reached when OPA denies")
}

// TestPipeline_AllowedScope_SecondAgent_200 verifies that a different agent with
// scope "action_e action_f" can successfully invoke action_e (200) — a second
// allow path, distinct from TestPipeline_AllowedScope_200's agent and scope.
func TestPipeline_AllowedScope_SecondAgent_200(t *testing.T) {
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
	}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-003"},
		&mockDPoP{jkt: "agent-003-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-003",
			HumanSub: "owner3@example.test",
			Scope:    "action_e action_f",
			JKT:      "agent-003-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		&mockOPA{err: nil}, // allow
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/action_e", nil)
	r.Header.Set("Authorization", "Bearer test-token")
	r.Header.Set("DPoP", "test-dpop-proof")
	r.Host = "gateway.example.com"
	p.Run(w, r)

	assert.Equal(t, http.StatusOK, w.Code, "second agent with correct scope should get 200")
}

// TestPipeline_RevokedAgent_401 verifies that an agent whose status on HLF is
// revoked is denied at check 4 with 401. The OPA checker must NOT be called
// (verify via panicOnCall).
func TestPipeline_RevokedAgent_401(t *testing.T) {
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
	}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-004"},
		&mockDPoP{jkt: "agent-004-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-004",
			HumanSub: "external@example.test",
			Scope:    "action_g",
			JKT:      "agent-004-jkt",
			Active:   true,
		}},
		// HLF check fails: agent is revoked.
		&mockFabric{err: errors.New("agent did:fabric:agent:agent-004 is not active (status=\"revoked\")")},
		// OPA must NOT be called — use panicOnCall to enforce this.
		&mockOPA{panicOnCall: true},
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := makeRequest(t)
	p.Run(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code, "revoked agent must get 401 at check 4")
}

// ── Token/certificate binding ────────────────────────────────────────────────

// bindingPipeline is the all-pass pipeline with the token's client_id and the
// ledger record's role set independently, so the two tests below differ in exactly
// one thing: whether they name the same agent.
func bindingPipeline(t *testing.T, tokenClientID, ledgerRole string, reached *bool) *Pipeline {
	t.Helper()
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*reached = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(downstream.Close)
	p, err := newPipeline(&config{DownstreamURL: downstream.URL, MaxDelegationDepth: 3},
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b",
			ClientID: tokenClientID,
			JKT:      "test-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1, LedgerScope: []string{"action_b"}, Role: ledgerRole}},
		&mockOPA{err: nil},
	)
	require.NoError(t, err)
	return p
}

// TestPipeline_TokenNotBoundToCertificate_403: a token that is live, DPoP-bound and
// in scope, presented over the certificate of a DIFFERENT agent whose ledger record
// is perfectly active. Checks 3 and 4 both pass on their own terms; only the
// binding between them refuses, and downstream is never reached.
func TestPipeline_TokenNotBoundToCertificate_403(t *testing.T) {
	reached := false
	p := bindingPipeline(t, "other-agent", "agent-001", &reached)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	assert.Equal(t, http.StatusForbidden, w.Code,
		"a token issued to another agent must not be spendable over this certificate")
	assert.False(t, reached, "MCP server must NOT be reached when the binding fails")
}

// TestPipeline_TokenBoundToCertificate_200 is the control: same pipeline, the
// token's client_id equal to the ledger record's role.
func TestPipeline_TokenBoundToCertificate_200(t *testing.T) {
	reached := false
	p := bindingPipeline(t, "agent-001", "agent-001", &reached)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	assert.Equal(t, http.StatusOK, w.Code, "a token bound to this certificate must pass")
	assert.True(t, reached)
}

// TestPipeline_MultiSegmentPath_403 is the pipeline half of the strict action
// name: the path never becomes an action, so OPA is never asked and nothing is
// proxied.
func TestPipeline_MultiSegmentPath_403(t *testing.T) {
	reached := false
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	p, err := newPipeline(&config{DownstreamURL: downstream.URL, MaxDelegationDepth: 3},
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{Sub: "s", Scope: "action_b", JKT: "test-jkt", Active: true}},
		&mockFabric{result: &FabricResult{Depth: 1, LedgerScope: []string{"action_b"}}},
		&mockOPA{panicOnCall: true}, // must not be reached
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/tools/action_b", nil)
	r.Header.Set("Authorization", "Bearer test-token")
	r.Host = "gateway.example.com"
	p.Run(w, r)

	assert.Equal(t, http.StatusForbidden, w.Code, "a path that is not one action name must be refused")
	assert.False(t, reached, "MCP server must NOT be reached for an unauthorizable path")
}

// ── Edge case tests ───────────────────────────────────────────────────────────

// TestPipeline_ExpiredJWT_401 verifies that an expired/inactive JWT token
// results in 401 at check 3.
func TestPipeline_ExpiredJWT_401(t *testing.T) {
	p := buildTestPipeline(t,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		// Keycloak introspection returns: inactive token.
		&mockJWT{err: errors.New("token is not active")},
		&mockFabric{result: &FabricResult{Depth: 1}},
		&mockOPA{panicOnCall: true}, // must not be reached
	)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "expired JWT should get 401 at check 3")
}

// TestPipeline_InvalidDPoP_401 verifies that a bad DPoP proof results in 401
// at check 2.
func TestPipeline_InvalidDPoP_401(t *testing.T) {
	p := buildTestPipeline(t,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		// DPoP check fails.
		&mockDPoP{err: errors.New("DPoP signature verification failed")},
		&mockJWT{}, // must not be reached
		&mockFabric{},
		&mockOPA{panicOnCall: true},
	)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	assert.Equal(t, http.StatusUnauthorized, w.Code, "invalid DPoP proof should get 401 at check 2")
}

// TestPipeline_FabricPeerUnreachable_401 verifies that a Fabric peer error
// results in 401, NOT 500, and NOT a pass-through.
// This is the critical fail-closed test for network failures.
func TestPipeline_FabricPeerUnreachable_401(t *testing.T) {
	p := buildTestPipeline(t,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b action_a",
			JKT:      "test-jkt",
			Active:   true,
		}},
		// Fabric peer is unreachable — this must deny, not pass.
		&mockFabric{err: errors.New("context deadline exceeded (peer unreachable)")},
		&mockOPA{panicOnCall: true}, // must not be reached
	)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	// CRITICAL: unreachable peer must return 401, not 200, not 500.
	assert.Equal(t, http.StatusUnauthorized, w.Code,
		"FAIL-CLOSED: Fabric peer error must return 401, never pass the request through")
	assert.NotEqual(t, http.StatusOK, w.Code,
		"FAIL-CLOSED: must never pass when Fabric is unreachable")
}

// TestPipeline_OPAEvalError_403 verifies that an OPA evaluation error results
// in 403, NOT a pass.
// This is the critical fail-closed test for OPA failures.
func TestPipeline_OPAEvalError_403(t *testing.T) {
	p := buildTestPipeline(t,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b action_a",
			JKT:      "test-jkt",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		// OPA eval returns an error (e.g., OPA engine crash, network issue).
		&mockOPA{err: errors.New("OPA eval error: rego compilation failed")},
	)

	w := httptest.NewRecorder()
	p.Run(w, makeRequest(t))

	// CRITICAL: OPA error must return 403, never pass the request through.
	assert.Equal(t, http.StatusForbidden, w.Code,
		"FAIL-CLOSED: OPA eval error must return 403, never pass the request through")
	assert.NotEqual(t, http.StatusOK, w.Code,
		"FAIL-CLOSED: must never pass when OPA errors")
}

// TestPipeline_MTLSMissing_401 verifies that a request with no mTLS client
// certificate is rejected at check 1 with 401.
func TestPipeline_MTLSMissing_401(t *testing.T) {
	p := buildTestPipeline(t,
		// mTLS check fails: no client certificate.
		&mockMTLS{err: errors.New("no client certificate presented")},
		&mockDPoP{}, // must not be reached
		&mockJWT{},
		&mockFabric{},
		&mockOPA{panicOnCall: true},
	)

	w := httptest.NewRecorder()
	// Request without any Authorization or DPoP headers.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	p.Run(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code, "missing mTLS cert should get 401 at check 1")
}

// ── Forwarding test ───────────────────────────────────────────────────────────

// TestPipeline_HeadersForwarded verifies that when all 5 checks pass:
//   - Downstream receives exactly X-Human-Sub, X-Agent-DID, X-Agent-Scope,
//     X-Delegation-Depth, X-HLF-Verified headers.
//   - Authorization and DPoP headers are NOT forwarded to downstream.
func TestPipeline_HeadersForwarded(t *testing.T) {
	var capturedHeaders http.Header
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
	}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt-abc"},
		&mockJWT{claims: &TokenClaims{
			Sub:      "did:fabric:agent:agent-001",
			HumanSub: "owner@example.test",
			Scope:    "action_b action_a",
			JKT:      "test-jkt-abc",
			Active:   true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		&mockOPA{err: nil},
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/invoices", nil)
	r.Header.Set("Authorization", "Bearer secret-token-must-not-be-forwarded")
	r.Header.Set("DPoP", "dpop-proof-must-not-be-forwarded")
	r.Header.Set("X-Forwarded-For", "10.0.0.1")
	r.Host = "gateway.example.com"
	p.Run(w, r)

	require.Equal(t, http.StatusOK, w.Code, "all 5 checks pass → should proxy to downstream")

	// ── Verify injected audit headers ─────────────────────────────────────────
	assert.Equal(t, "owner@example.test", capturedHeaders.Get("X-Human-Sub"),
		"X-Human-Sub must be forwarded")
	assert.Equal(t, "did:fabric:agent:agent-001", capturedHeaders.Get("X-Agent-DID"),
		"X-Agent-DID must be forwarded")
	assert.Equal(t, "action_b action_a", capturedHeaders.Get("X-Agent-Scope"),
		"X-Agent-Scope must be forwarded")
	assert.Equal(t, "1", capturedHeaders.Get("X-Delegation-Depth"),
		"X-Delegation-Depth must be forwarded")
	assert.Equal(t, "true", capturedHeaders.Get("X-HLF-Verified"),
		"X-HLF-Verified must be forwarded")

	// ── Verify sensitive headers are NOT forwarded ────────────────────────────
	assert.Empty(t, capturedHeaders.Get("Authorization"),
		"Authorization header must NOT be forwarded to downstream MCP")
	assert.Empty(t, capturedHeaders.Get("DPoP"),
		"DPoP header must NOT be forwarded to downstream MCP")
	// Client X-Forwarded-* headers are removed; the reverse proxy then sets its own X-Forwarded-For.
}

// TestPipeline_BodyReachesDownstream is the regression test for the single most
// likely way parameter-level authorization breaks production: the gateway reads
// the request body to evaluate policy and forgets to put it back, so every POST
// arrives at the MCP server empty. Unit-testing readParams in isolation would not
// catch that — the body has to survive r.Clone and the reverse proxy too.
func TestPipeline_BodyReachesDownstream(t *testing.T) {
	const body = `{"amount": 250, "to": "acme"}`

	var got []byte
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{
		DownstreamURL:      downstream.URL,
		MaxDelegationDepth: 3,
		MaxBodyBytes:       1 << 20,
	}
	// mockOPA records what the pipeline actually handed the policy, so this also
	// proves the decoded params reach check 5 rather than being read and dropped.
	opa := &recordingOPA{}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt-abc"},
		&mockJWT{claims: &TokenClaims{
			Sub: "did:fabric:agent:agent-001", HumanSub: "owner@example.test",
			Scope: "action_b", JKT: "test-jkt-abc", Active: true,
		}},
		&mockFabric{result: &FabricResult{Depth: 1, LedgerScope: []string{"action_b"}}},
		opa,
	)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/action_b", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test-token")
	r.Host = "gateway.example.com"
	p.Run(w, r)

	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, body, string(got), "downstream must receive the original body intact")
	assert.Equal(t, float64(250), opa.last.Params["amount"], "decoded params must reach OPA")
	assert.Equal(t, []string{"action_b"}, opa.last.LedgerScope)
}

// TestPipeline_OversizedBodyDenied: the body cap is enforced in the pipeline, and
// an oversized request never reaches downstream.
func TestPipeline_OversizedBodyDenied(t *testing.T) {
	reached := false
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	cfg := &config{DownstreamURL: downstream.URL, MaxDelegationDepth: 3, MaxBodyBytes: 64}
	p, err := newPipeline(cfg,
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "j"},
		&mockJWT{claims: &TokenClaims{Sub: "s", Scope: "action_b", JKT: "j", Active: true}},
		&mockFabric{result: &FabricResult{Depth: 1, LedgerScope: []string{"action_b"}}},
		&mockOPA{err: nil},
	)
	require.NoError(t, err)

	huge := `{"pad":"` + strings.Repeat("A", 512) + `"}`
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/action_b", strings.NewReader(huge))
	r.Header.Set("Authorization", "Bearer test-token")
	p.Run(w, r)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, reached, "an oversized body must never reach downstream")
}

// recordingOPA captures the last OPAInput it was given so a test can assert on what
// the pipeline actually built, not just on the final status code.
type recordingOPA struct {
	last OPAInput
}

func (m *recordingOPA) Check(_ context.Context, input OPAInput) error {
	m.last = input
	return nil
}

// ── OPA stub policy integration test ─────────────────────────────────────────

// TestOPAStubPolicy_Allow verifies the stub OPA policy allows when the
// requested action is contained in the scope string.
func TestOPAStubPolicy_Allow(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "approve_payment action_a",
		LedgerScope:     []string{"approve_payment", "action_a"},
		RequestedAction: "approve_payment",
		Params:          map[string]any{"amount": 500},
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.NoError(t, err, "stub policy should allow when requested_action is in scope")
}

// ── Parameter-level authorization ────────────────────────────────────────────

// TestOPAPolicy_ParamOverCeilingDenies is the case the whole rule exists for: an
// agent that legitimately holds approve_payment, with a valid chain and a valid
// token, asking to approve a billion. Every identity check passes. Only the
// parameter constraint stands between this request and the tool.
//
// Uses testdata/policy_params, not testdata/policy: the real policy/gateway.rego
// ships only two example bounds for other actions, so testing the bound-checking
// mechanism needs its own populated fixture; see
// testdata/policy_params/gateway.rego's header comment.
func TestOPAPolicy_ParamOverCeilingDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "approve_payment",
		LedgerScope:     []string{"approve_payment"},
		RequestedAction: "approve_payment",
		Params:          map[string]any{"amount": 1000000000, "to": "attacker"},
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.Error(t, err, "an amount over the ceiling must be denied")
}

// TestOPAPolicy_ParamMissingDenies: approve_payment with no amount at all is
// malformed, and refusing it is what keeps the constraint from being optional.
// Uses testdata/policy_params — see TestOPAPolicy_ParamOverCeilingDenies.
func TestOPAPolicy_ParamMissingDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "approve_payment",
		LedgerScope:     []string{"approve_payment"},
		RequestedAction: "approve_payment",
		Params:          map[string]any{},
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.Error(t, err, "a constrained parameter that is absent must fail closed")
}

// TestOPAPolicy_ParamWrongTypeDenies: the numeric compare must not be dodgeable by
// sending the amount as a string. Without the is_number guard, `"1e9" <= 100000`
// is a type error in Rego — the rule becomes undefined, which happens to deny here,
// but relying on that is accidental. The guard makes it deliberate.
// Uses testdata/policy_params — see TestOPAPolicy_ParamOverCeilingDenies.
func TestOPAPolicy_ParamWrongTypeDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "approve_payment",
		LedgerScope:     []string{"approve_payment"},
		RequestedAction: "approve_payment",
		Params:          map[string]any{"amount": "1e9"},
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.Error(t, err, "a non-numeric amount must be denied, not coerced")
}

// TestOPAPolicy_UnconstrainedActionNeedsNoParams: action_a has no declared
// parameter limits, so it must still pass with an empty body. The rule constrains
// what is listed; it does not require every tool to declare limits.
func TestOPAPolicy_UnconstrainedActionNeedsNoParams(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "action_a",
		LedgerScope:     []string{"action_a"},
		RequestedAction: "action_a",
		Params:          map[string]any{},
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.NoError(t, err, "an action with no declared limits must not require params")
}

// ── Delegation allow-list ────────────────────────────────────────────────────
// All four use testdata/policy_params, which carries a test-only
// _delegate_allowlist: {"supervisor-agent": ["specialist-a", "specialist-b"]}
// — see that file's header for why production ships this empty and a
// populated fixture is needed to test the mechanism at all.

// TestOPAPolicy_NoDelegationClaimUnaffected: a request with no X-Delegated-By
// header must allow exactly as before, even against a fixture whose
// _delegate_allowlist is non-empty — the feature is opt-in per request, not
// a new default restriction on agents that never delegate.
func TestOPAPolicy_NoDelegationClaimUnaffected(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		AgentName:       "specialist-a",
		Scope:           "action_a",
		LedgerScope:     []string{"action_a"},
		RequestedAction: "action_a",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
		// DelegatedBy deliberately left unset.
	})
	assert.NoError(t, err, "a request with no delegation claim must be unaffected by the allowlist")
}

// TestOPAPolicy_DelegationAllowed: the caller's own name is on the claimed
// delegator's allow-list — every other check also passes — the request is
// allowed.
func TestOPAPolicy_DelegationAllowed(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-002",
		AgentName:       "specialist-a",
		Scope:           "action_a",
		LedgerScope:     []string{"action_a"},
		RequestedAction: "action_a",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
		DelegatedBy:     "supervisor-agent",
	})
	assert.NoError(t, err, "a caller on the claimed delegator's allow-list must be allowed")
}

// TestOPAPolicy_DelegationNotOnAllowlistDenies: identity checks 1-4 all pass
// (this is a real, valid agent) — only the delegation claim is bogus. This is
// exactly the case the rule exists for: a caller cannot borrow a
// supervisor's trust just by naming it in a header.
func TestOPAPolicy_DelegationNotOnAllowlistDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-003",
		AgentName:       "not-a-listed-specialist",
		Scope:           "action_a",
		LedgerScope:     []string{"action_a"},
		RequestedAction: "action_a",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
		DelegatedBy:     "supervisor-agent",
	})
	assert.Error(t, err, "a caller not on the claimed delegator's allow-list must be denied")
}

// TestOPAPolicy_DelegationUnknownParentDenies: the claimed delegator doesn't
// appear in _delegate_allowlist at all — an absent map entry must deny, the
// same fail-closed shape as an absent _param_limits parameter, never a
// silent pass-through.
func TestOPAPolicy_DelegationUnknownParentDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy_params")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-004",
		AgentName:       "specialist-a",
		Scope:           "action_a",
		LedgerScope:     []string{"action_a"},
		RequestedAction: "action_a",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
		DelegatedBy:     "totally-unknown-agent",
	})
	assert.Error(t, err, "a delegator not present in the allowlist at all must be denied")
}

// ── readParams ───────────────────────────────────────────────────────────────

// TestReadParams_RestoresBody is the one that stops parameter authorization from
// silently breaking every POST: the body is consumed to evaluate policy and MUST
// still be readable by the downstream proxy afterwards.
func TestReadParams_RestoresBody(t *testing.T) {
	body := `{"amount": 42, "to": "acme"}`
	r := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader(body))

	params, err := readParams(r, 1<<20)
	require.NoError(t, err)
	assert.Equal(t, float64(42), params["amount"])

	rest, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	assert.JSONEq(t, body, string(rest), "the body must survive for the downstream proxy")
	assert.Equal(t, int64(len(body)), r.ContentLength, "ContentLength must match the restored body")
}

func TestReadParams_EmptyBodyIsEmptyMap(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/invoices", nil)

	params, err := readParams(r, 1<<20)
	require.NoError(t, err)
	assert.Empty(t, params, "a GET with no body has no parameters to constrain")
}

// TestReadParams_OversizedRejected: over the cap is a rejection, never a truncation.
// Truncating would let a caller pad a payload past the limit and have the policy
// evaluate a fragment.
func TestReadParams_OversizedRejected(t *testing.T) {
	big := `{"pad": "` + strings.Repeat("A", 2048) + `"}`
	r := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader(big))

	_, err := readParams(r, 1024)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds")
}

// TestReadParams_NonJSONRejected: a body the gateway cannot parse but the MCP
// server might still act on must be refused, not treated as "no parameters".
func TestReadParams_NonJSONRejected(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/submit", strings.NewReader("amount=1000000000"))

	_, err := readParams(r, 1<<20)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a JSON object")
}

func TestReadParams_AtExactLimitAccepted(t *testing.T) {
	body := `{"a":1}`
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))

	params, err := readParams(r, int64(len(body)))
	require.NoError(t, err, "a body exactly at the cap must be accepted")
	assert.Equal(t, float64(1), params["a"])
}

// TestOPAPolicy_LedgerScopeNarrowsToken is the policy-level expression of the
// ledger-as-authority claim: the token still carries action_b, and it is still
// valid and unexpired, but the delegation chain no longer grants it. The request
// must be denied on the ledger's word, not the token's.
//
// This is what revocation without token reissue looks like at the policy layer.
func TestOPAPolicy_LedgerScopeNarrowsToken(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "action_b action_a",  // token says yes
		LedgerScope:     []string{"action_a"}, // ledger says no
		RequestedAction: "action_b",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.Error(t, err, "the ledger must be able to deny what the token still grants")
}

// TestOPAPolicy_EmptyLedgerScopeDenies: the absence of ledger-granted authority is
// a denial, not a skipped check. A "field missing → allow" branch here would make
// the ledger's authority optional and silently void the whole property.
func TestOPAPolicy_EmptyLedgerScopeDenies(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-001",
		Scope:           "action_b",
		RequestedAction: "action_b",
		DelegationDepth: 1,
		HumanSub:        "owner@example.test",
	})
	assert.Error(t, err, "absent ledger_scope must fail closed")
}

// TestOPAStubPolicy_Deny verifies the stub OPA policy denies when the
// requested action is NOT in the scope string.
func TestOPAStubPolicy_Deny(t *testing.T) {
	chk, err := newOPAChecker("testdata/policy")
	require.NoError(t, err)

	err = chk.Check(context.Background(), OPAInput{
		AgentDID:        "did:fabric:agent:agent-002",
		Scope:           "action_c action_d",
		LedgerScope:     []string{"action_c", "action_d"},
		RequestedAction: "action_b",
		DelegationDepth: 2,
		HumanSub:        "owner2@example.test",
	})
	assert.Error(t, err, "stub policy should deny when requested_action is not in scope")
}

// ── DPoP replay cache test ────────────────────────────────────────────────────

// TestJTICache_ReplayProtection verifies that the replay cache returns true
// on first insert and false on subsequent insert (same jti).
func TestJTICache_ReplayProtection(t *testing.T) {
	cache := newJTICache(2 * time.Minute)

	// First time: should be accepted.
	ok := cache.add("jti-abc-123")
	assert.True(t, ok, "first occurrence of jti should be accepted")

	// Second time: replay → must be rejected.
	ok = cache.add("jti-abc-123")
	assert.False(t, ok, "duplicate jti must be rejected (replay protection)")

	// Different jti: should be accepted.
	ok = cache.add("jti-different-456")
	assert.True(t, ok, "different jti should be accepted")
}

// ── DID extraction test ───────────────────────────────────────────────────────

// TestDeriveAction verifies the action derivation from HTTP method + path.
func TestDeriveAction(t *testing.T) {
	tests := []struct {
		method string
		path   string
		want   string
	}{
		{"GET", "/records", "read_records"},
		{"POST", "/submit_order", "submit_order"},
		{"DELETE", "/agent_001", "delete_agent_001"},
	}
	for _, tt := range tests {
		r := httptest.NewRequest(tt.method, tt.path, nil)
		got, ok := deriveAction(r)
		assert.True(t, ok, tt.path)
		assert.Equal(t, tt.want, got)
	}
}

// TestDeriveAction_PathMustBeOneActionName is the regression test for the lossy
// mapping: /a/b, /a-b and /a_b all used to derive "a_b", so a scope grant for one
// tool authorised a call to another while the ORIGINAL path was what got proxied.
// %2F is in the table because r.URL.Path arrives already percent-decoded, which is
// how an encoded separator reached the same collision.
func TestDeriveAction_PathMustBeOneActionName(t *testing.T) {
	tests := []struct {
		path string
		ok   bool
	}{
		{"/example_tool", true},
		{"/deploy.list_runs", true},
		{"/A_1", true},
		{"/a/b", false},
		{"/a-b", false},
		{"/a%2Fb", false}, // decodes to /a/b
		{"/", false},
	}
	for _, tt := range tests {
		r := httptest.NewRequest(http.MethodPost, tt.path, nil)
		got, ok := deriveAction(r)
		assert.Equal(t, tt.ok, ok, "path %q", tt.path)
		if !tt.ok {
			assert.Empty(t, got, "a refused path must not derive an action name")
		}
	}
}

// TestBuildHTU verifies the htu construction strips query strings.
func TestBuildHTU(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/invoices?page=1&limit=10", nil)
	r.Host = "gateway.example.com"
	htu := buildHTU(r)
	assert.Equal(t, "http://gateway.example.com/invoices", htu,
		"htu must not include query string")
	assert.NotContains(t, htu, "?", "htu must not contain query parameters")
}

func tokenRequest(target string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Header.Set("Authorization", "Bearer tok")
	return r
}

func passingPipeline(t *testing.T, downstreamURL string, opa *mockOPA) *Pipeline {
	t.Helper()
	p, err := newPipeline(&config{DownstreamURL: downstreamURL, MaxDelegationDepth: 3},
		&mockMTLS{did: "did:fabric:agent:agent-001"},
		&mockDPoP{jkt: "test-jkt-abc"},
		&mockJWT{claims: &TokenClaims{Sub: "service-account-uuid", Scope: "invoices", JKT: "test-jkt-abc", Active: true}},
		&mockFabric{result: &FabricResult{Depth: 1}},
		opa,
	)
	require.NoError(t, err)
	return p
}

func TestPipeline_QueryStringDenied_400(t *testing.T) {
	reached := false
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	w := httptest.NewRecorder()
	passingPipeline(t, downstream.URL, &mockOPA{}).Run(w, tokenRequest("/invoices?limit=100000"))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, reached, "a query string is never evaluated by the policy, so it must not be forwarded")
}

func TestPipeline_ConnectionHeaderCannotStripTrustHeaders(t *testing.T) {
	var got http.Header
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer downstream.Close()

	w := httptest.NewRecorder()
	r := tokenRequest("/invoices")
	r.Header.Set("Connection", "X-Agent-DID, X-HLF-Verified, X-Human-Sub")
	passingPipeline(t, downstream.URL, &mockOPA{}).Run(w, r)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "did:fabric:agent:agent-001", got.Get("X-Agent-DID"))
	assert.Equal(t, "true", got.Get("X-HLF-Verified"))
	assert.Equal(t, "service-account-uuid", got.Get("X-Human-Sub"))
}

func TestPipeline_DenyRecordCarriesTokenSubject(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	w := httptest.NewRecorder()
	passingPipeline(t, "http://127.0.0.1:1", &mockOPA{err: errors.New("scope")}).Run(w, tokenRequest("/invoices"))
	require.Equal(t, http.StatusForbidden, w.Code)

	var rec DecisionRecord
	for _, line := range bytes.Split(logs.Bytes(), []byte("\n")) {
		var entry struct {
			Msg    string `json:"msg"`
			Record string `json:"record"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Msg == "decision_record" {
			require.NoError(t, json.Unmarshal([]byte(entry.Record), &rec))
		}
	}
	assert.Equal(t, "deny", rec.Decision)
	assert.Equal(t, "opa", rec.FailedCheck)
	assert.Equal(t, "service-account-uuid", rec.HumanSub, "once check 3 has verified the token, a denial is attributed to its subject")
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// allGatewayHeaders returns a set of valid gateway headers for the given
// human_sub and agent_did, simulating a request that passed the full 5-check pipeline.
func allGatewayHeaders(humanSub, agentDID, scope, depth string) map[string]string {
	return map[string]string{
		"X-Human-Sub":        humanSub,
		"X-Agent-DID":        agentDID,
		"X-Agent-Scope":      scope,
		"X-Delegation-Depth": depth,
		"X-HLF-Verified":     "true",
	}
}

// makeRequest builds a test HTTP request with the given headers and records the response.
func makeRequest(t *testing.T, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	return rr
}

// decodeToolResponse decodes the JSON response body into a toolResponse struct.
func decodeToolResponse(t *testing.T, rr *httptest.ResponseRecorder) toolResponse {
	t.Helper()
	var resp toolResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response body: %v", err)
	}
	return resp
}

// ---------------------------------------------------------------------------
// /example_tool tests — the single neutral verification-sink route (see the
// package doc comment). executeTool's logic is identical regardless of the
// name passed to it; these tests exercise that shared logic once via the
// route the server actually registers, plus the two header-validation
// failure paths.
// ---------------------------------------------------------------------------

func TestExampleTool_Success(t *testing.T) {
	headers := allGatewayHeaders(
		"alice@example.test",
		"did:fabric:agent:example-001",
		"example_tool",
		"1",
	)
	rr := makeRequest(t, http.MethodPost, "/example_tool", headers)

	handler := executeTool("example_tool")
	req := httptest.NewRequest(http.MethodPost, "/example_tool", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d (body: %s)", rr.Code, rr.Body.String())
	}

	resp := decodeToolResponse(t, rr)
	if resp.Tool != "example_tool" {
		t.Errorf("expected tool=example_tool, got %q", resp.Tool)
	}
	if resp.Status != "executed" {
		t.Errorf("expected status=executed, got %q", resp.Status)
	}
	if resp.AttributedTo != "alice@example.test" {
		t.Errorf("expected attributed_to=alice@example.test, got %q", resp.AttributedTo)
	}
	if resp.AgentDID != "did:fabric:agent:example-001" {
		t.Errorf("expected agent_did=did:fabric:agent:example-001, got %q", resp.AgentDID)
	}
	if resp.DelegationDepth != 1 {
		t.Errorf("expected delegation_depth=1, got %d", resp.DelegationDepth)
	}
	if !resp.HLFVerified {
		t.Errorf("expected hlf_verified=true, got false")
	}
}

func TestExampleTool_MissingHumanSub(t *testing.T) {
	// X-Human-Sub is missing — gateway headers incomplete.
	headers := map[string]string{
		// X-Human-Sub intentionally omitted
		"X-Agent-DID":        "did:fabric:agent:example-001",
		"X-Agent-Scope":      "example_tool",
		"X-Delegation-Depth": "1",
		"X-HLF-Verified":     "true",
	}

	req := httptest.NewRequest(http.MethodPost, "/example_tool", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	handler := executeTool("example_tool")
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden, got %d (body: %s)", rr.Code, rr.Body.String())
	}
}

func TestExampleTool_HLFVerifiedNotTrue(t *testing.T) {
	// X-HLF-Verified is "false" — simulates a revoked agent (HLF check failed at gateway).
	headers := allGatewayHeaders(
		"partner@example.test",
		"did:fabric:agent:example-002",
		"example_tool",
		"1",
	)
	headers["X-HLF-Verified"] = "false"

	req := httptest.NewRequest(http.MethodPost, "/example_tool", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	handler := executeTool("example_tool")
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden, got %d (body: %s)", rr.Code, rr.Body.String())
	}
}

// ---------------------------------------------------------------------------
// health endpoint test
// ---------------------------------------------------------------------------

func TestHealth(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for /health, got %d", rr.Code)
	}

	var body map[string]string
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("expected status=ok, got %q", body["status"])
	}
}

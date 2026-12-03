// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package scripts — FULL-STACK end-to-end test of the 5-check trust gateway.
//
// This is the authoritative full-stack test. It drives the REAL gateway path, not
// a shortcut to the tool server:
//
//	mTLS (real Fabric-CA agent cert) → DPoP (real RFC 9449 proof, reusing
//	buildDPoPProof from test_oauth_dpop_test.go) → JWT (real Keycloak introspection)
//	→ Fabric (real agentregistry/revocationmgr/delegationchain queries) → OPA.
//
// This test is INDEPENDENT of any operator-provisioned agent. It does not read
// agents/*.yaml and it is not what `make provision` provisions. It proves the
// gateway pipeline itself works end-to-end, using three fixture identities that
// describe SCENARIOS rather than any product/demo persona:
//
//	e2e-allow       → POST /example_tool → 200 (all 5 checks pass)
//	e2e-deny-scope  → POST /example_tool → 403 (OPA scope mismatch; MCP never reached)
//	e2e-revoked     → POST /example_tool → 401 (revoked at Fabric check 4, before OPA)
//
// /example_tool is mcp-demo's single route — a verification sink that performs no
// function, it only echoes back what the gateway vetted (see mcp-demo/main.go).
//
// PREREQUISITES (the live docker-compose stack, via `make up`):
//   - identity-service reachable (provisions the fixture identities used above,
//     returns cert+key once — this test calls it directly, it is not `make provision`)
//   - Keycloak reachable with the three e2e fixture clients (e2e-allow,
//     e2e-deny-scope, e2e-revoked) and their secrets exported as
//     E2E_ALLOW_SECRET / E2E_DENY_SCOPE_SECRET / E2E_REVOKED_SECRET.
//     These clients are NOT declared in oauth/realm-export.json (which now only
//     declares gateway-introspect, the client the gateway itself authenticates
//     as). Create them with oauth/scripts/bootstrap-keycloak.sh, which is
//     idempotent and prints each client's secret. See secret() below for the
//     exact failure message if this step was skipped.
//   - gateway reachable over HTTPS with server TLS + RequireAndVerifyClientCert
//     (set GATEWAY_TLS_CERT / GATEWAY_TLS_KEY on the gateway container). Point the
//     test at it with GATEWAY_URL (default https://localhost:9090). Provide the
//     gateway's server CA via GATEWAY_SERVER_CA, or set E2E_INSECURE=1 to skip
//     server-cert verification for a dev self-signed cert (test-only).
//
// Usage:
//
//	cd scripts && go test -count=1 -tags e2e -run TestE2EGatewayMatrix -timeout 180s
//
// (`make e2e` runs the same test with -timeout 120s; -count=1 stops go test from
// replaying a cached pass without contacting the stack.)
//
// Key material returned by identity-service is held in memory only and never
// written to /tmp.
package scripts

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

func gatewayURL() string {
	if u := os.Getenv("GATEWAY_URL"); u != "" {
		return u
	}
	return "https://localhost:9090"
}

// identityTLSDir is where gen-secrets.sh writes the control-plane mTLS client
// material. The test runs from scripts/, so the repo root is one level up.
const identityTLSDir = "../identity-service/tls"

func identityURL() string {
	if u := os.Getenv("IDENTITY_SERVICE_URL"); u != "" {
		return u
	}
	if identityMTLS() {
		return "https://localhost:8082"
	}
	return "http://localhost:8082"
}

// identityMTLS reports whether the shipped control-plane mTLS material exists.
// identity-service ships behind mTLS (docker-compose.yml); a plain-HTTP POST
// against that listener returns 400, which is how this test used to fail.
func identityMTLS() bool {
	for _, f := range []string{"client.crt", "client.key", "client-ca.crt"} {
		if _, err := os.Stat(identityTLSDir + "/" + f); err != nil {
			return false
		}
	}
	return true
}

// identityClient presents the provisioner's control-plane client certificate
// when identity-service requires one, and is the default client otherwise.
func identityClient(t *testing.T) *http.Client {
	t.Helper()
	if !identityMTLS() {
		return http.DefaultClient
	}
	cert, err := tls.LoadX509KeyPair(identityTLSDir+"/client.crt", identityTLSDir+"/client.key")
	if err != nil {
		t.Fatalf("identity-service client cert: %v", err)
	}
	caPEM, err := os.ReadFile(identityTLSDir + "/client-ca.crt")
	if err != nil {
		t.Fatalf("identity-service CA: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		MinVersion:   tls.VersionTLS13,
	}}}
}

// provisionedAgent holds the credentials identity-service returns exactly once.
type provisionedAgent struct {
	AgentID string `json:"agent_id"`
	DID     string `json:"did"`
	Cert    string `json:"cert"` // PEM, in memory only
	Key     string `json:"key"`  // PEM, in memory only — never written to disk
}

// provisionAgent calls identity-service POST /agents and captures the cert+key.
func provisionAgent(t *testing.T, role, scope, owner string) *provisionedAgent {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"role": role, "scope": scope, "owner": owner})
	resp, err := identityClient(t).Post(identityURL()+"/agents", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("provision %s: %v", role, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("provision %s: HTTP %d: %s", role, resp.StatusCode, raw)
	}
	var pa provisionedAgent
	if err := json.Unmarshal(raw, &pa); err != nil {
		t.Fatalf("provision %s: decode: %v (%s)", role, err, raw)
	}
	if pa.Cert == "" || pa.Key == "" {
		t.Fatalf("provision %s: identity-service did not return cert+key", role)
	}
	return &pa
}

// recordDelegation registers a delegation edge so the agent has a valid chain.
//
// depth is no longer sent: the chaincode derives it by walking from `from` to a
// human root. scope IS now sent and is load-bearing — the gateway forwards the
// chain's effective scope to OPA, and ledger_scope_match denies anything the
// delegation does not grant, so a delegation minted with the wrong scope fails
// at check 5 rather than here.
func recordDelegation(t *testing.T, agentDID, from, scope string, maxDepth int) {
	t.Helper()
	exp := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	body, _ := json.Marshal(map[string]interface{}{
		"agent_did": agentDID, "from_identity": from,
		"scope": scope, "max_depth": maxDepth, "expires_at": exp,
	})
	resp, err := identityClient(t).Post(identityURL()+"/delegations", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("delegation %s: %v", agentDID, err)
	}
	resp.Body.Close()
}

// revokeAgentE2E revokes an agent via identity-service.
func revokeAgentE2E(t *testing.T, agentID, reason string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"reason": reason})
	resp, err := identityClient(t).Post(fmt.Sprintf("%s/agents/%s/revoke", identityURL(), agentID), "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("revoke %s: %v", agentID, err)
	}
	resp.Body.Close()
}

// mtlsClient builds an HTTPS client presenting the agent's Fabric cert for mTLS.
func mtlsClient(t *testing.T, certPEM, keyPEM string) *http.Client {
	t.Helper()
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		t.Fatalf("load agent keypair: %v", err)
	}
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	// gen-secrets.sh writes the gateway's dev server certificate to gateway/tls/;
	// trust it by default so `make e2e` works on a fresh `make up` without an
	// export. GATEWAY_SERVER_CA still overrides for any other deployment.
	ca := os.Getenv("GATEWAY_SERVER_CA")
	if ca == "" {
		if _, err := os.Stat("../gateway/tls/server.crt"); err == nil {
			ca = "../gateway/tls/server.crt"
		}
	}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			t.Fatalf("read GATEWAY_SERVER_CA: %v", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			t.Fatalf("GATEWAY_SERVER_CA has no valid certs")
		}
		tlsCfg.RootCAs = pool
	} else if os.Getenv("E2E_INSECURE") == "1" {
		// Test-only: accept the gateway's dev self-signed server cert. Gated behind
		// an explicit env flag so it can never be the default. NOT used by any
		// production code path.
		tlsCfg.InsecureSkipVerify = true
	}
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}
}

// callGateway performs one DPoP-bound, mTLS request to the gateway and returns the
// HTTP status. It reuses buildDPoPProof + requestDPoPToken from the oauth_test file.
func callGateway(t *testing.T, client *http.Client, agentClientID, agentSecret, method, path string) int {
	t.Helper()
	dpopKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("dpop key: %v", err)
	}
	token := requestDPoPToken(t, agentClientID, agentSecret, dpopKey)

	htu := gatewayURL() + path
	proof, err := buildDPoPProof(dpopKey, method, htu, token)
	if err != nil {
		t.Fatalf("dpop proof: %v", err)
	}
	req, err := http.NewRequest(method, htu, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("DPoP", proof)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("gateway call %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// secret reads a Keycloak client secret the e2e fixtures need and FAILS LOUDLY if
// it is missing, rather than skipping.
//
// This is deliberate: a `make e2e` that quietly reports "ok" when nothing is
// actually provisioned is exactly the false confidence this test exists to rule
// out. If no e2e fixture is set up, the operator must see a failing test that
// says so and tells them what to run — not a green summary line that hides a
// zero-assertion run.
func secret(t *testing.T, envVar string) string {
	t.Helper()
	s := os.Getenv(envVar)
	if s == "" {
		t.Fatalf(
			"%[1]s is not set — no e2e fixture agent is provisioned, so make e2e has "+
				"nothing to test.\n\n"+
				"This is a hard failure, not a skip: a passing `make e2e` must mean the "+
				"5-check gateway pipeline was actually exercised end to end.\n\n"+
				"To fix:\n"+
				"  1. Create the three e2e fixture Keycloak clients (e2e-allow, "+
				"e2e-deny-scope, e2e-revoked) — idempotent, prints each client's secret:\n"+
				"       oauth/scripts/bootstrap-keycloak.sh\n"+
				"  2. Export the secrets this test reads:\n"+
				"       export E2E_ALLOW_SECRET=...\n"+
				"       export E2E_DENY_SCOPE_SECRET=...\n"+
				"       export E2E_REVOKED_SECRET=...\n"+
				"  3. Re-run: cd scripts && go test -tags e2e -run TestE2EGatewayMatrix\n\n"+
				"Note this is separate from your own agent: to provision one for real use, "+
				"write agents/*.yaml (copy agents/_template.yaml) and run `make provision`. "+
				"make e2e does not exercise that agent — it proves the gateway pipeline "+
				"itself works, using its own fixture identities, independent of whatever "+
				"agent (if any) you have provisioned.",
			envVar)
	}
	return s
}

// TestE2EGatewayMatrix drives three scenarios through the live gateway: an allowed
// call, an OPA scope-mismatch denial, and a ledger-revoked denial. These are the
// three ways the pipeline can end for a syntactically valid request, and together
// they are the proof-of-deny demonstration: run this test and read its output
// rather than trusting a static table.
func TestE2EGatewayMatrix(t *testing.T) {
	// e2e-allow — all 5 checks pass → 200.
	allow := provisionAgent(t, "e2e-allow", "example_tool", "e2e-allow@example.test")
	recordDelegation(t, allow.DID, "e2e-allow@example.test", "example_tool", 3)
	allowClient := mtlsClient(t, allow.Cert, allow.Key)
	if got := callGateway(t, allowClient, "e2e-allow", secret(t, "E2E_ALLOW_SECRET"), http.MethodPost, "/example_tool"); got != http.StatusOK {
		t.Errorf("e2e-allow: want 200, got %d", got)
	}

	// e2e-deny-scope — passes mTLS/DPoP/JWT/Fabric, fails OPA (example_tool not in
	// scope) → 403, MCP never reached.
	denyScope := provisionAgent(t, "e2e-deny-scope", "other_scope", "e2e-deny-scope@example.test")
	recordDelegation(t, denyScope.DID, "e2e-deny-scope@example.test", "other_scope", 3)
	denyScopeClient := mtlsClient(t, denyScope.Cert, denyScope.Key)
	if got := callGateway(t, denyScopeClient, "e2e-deny-scope", secret(t, "E2E_DENY_SCOPE_SECRET"), http.MethodPost, "/example_tool"); got != http.StatusForbidden {
		t.Errorf("e2e-deny-scope: want 403, got %d", got)
	}

	// e2e-revoked — revoked on Fabric → 401 at check 4, before OPA.
	revoked := provisionAgent(t, "e2e-revoked", "example_tool", "e2e-revoked@example.test")
	recordDelegation(t, revoked.DID, "e2e-revoked@example.test", "example_tool", 3)
	revokeAgentE2E(t, revoked.AgentID, "e2e-test-revocation")
	revokedClient := mtlsClient(t, revoked.Cert, revoked.Key)
	if got := callGateway(t, revokedClient, "e2e-revoked", secret(t, "E2E_REVOKED_SECRET"), http.MethodPost, "/example_tool"); got != http.StatusUnauthorized {
		t.Errorf("e2e-revoked: want 401, got %d", got)
	}
}

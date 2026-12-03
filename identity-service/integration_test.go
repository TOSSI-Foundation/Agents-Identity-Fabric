// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

// Integration test — requires the live Fabric network (`make up`).
//
// Prerequisites:
//   1. scripts/network-up.sh already run (peers + orderer + CAs running)
//   2. scripts/deploy-cc.sh already run (3 chaincodes committed)
//   3. scripts/bootstrap-provisioner.sh already run (provisioner cert in keystore/)
//   4. WALLET_PASSPHRASE must be set. CA_ADMIN_SECRET, PROVISIONER_CERT_PATH etc.
//      have working defaults for a run from identity-service/ -- CA_TLS_CERT does
//      NOT: newFabricCA's fabric-ca-client subprocess is run with
//      FABRIC_CA_HOME=/tmp/fca-home (ca.go), and fabric-ca-client resolves a
//      relative --tls.certfiles path against THAT, not the process's actual
//      working directory. The relative default (../network/...) silently
//      resolves to /tmp/network/... and fails. Pass an absolute path.
//
// Run from identity-service/ directory:
//   WALLET_PASSPHRASE=devpass \
//   CA_TLS_CERT=$(cd .. && pwd)/network/organizations/fabric-ca/securityorg/ca-cert.pem \
//   go test -v -tags integration -run TestAgentLifecycle -timeout 120s

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentLifecycle(t *testing.T) {
	cfg, err := loadConfig()
	require.NoError(t, err, "loadConfig: check WALLET_PASSPHRASE and other env vars")

	ca, err := newFabricCA(cfg.CAURL, cfg.CAName, cfg.CATLSCert, cfg.CAAdminSecret)
	require.NoError(t, err, "Fabric CA client — is network up? Run scripts/network-up.sh")

	fab, err := newFabricLedger(cfg)
	require.NoError(t, err, "Fabric Gateway — is network up and chaincode deployed?")
	defer fab.Close()

	wallet, err := NewWallet(t.TempDir(), cfg.WalletPassphrase)
	require.NoError(t, err)

	svc := NewService(ca, fab, wallet)

	// ---- Step 1: Enroll a new agent ----------------------------------------
	t.Log("Step 1: CreateAgent")
	resp, err := svc.CreateAgent(createAgentReq{
		Role:  "test-agent",
		Scope: "read:test",
		Owner: "integration-test@example.com",
	})
	require.NoError(t, err)
	t.Logf("  agentId=%s did=%s", resp.AgentID, resp.DID)
	assert.NotEmpty(t, resp.AgentID)
	assert.Equal(t, "did:fabric:agent:"+resp.AgentID, resp.DID)
	assert.Contains(t, resp.Cert, "CERTIFICATE")
	assert.Contains(t, resp.Key, "PRIVATE KEY")

	agentID := resp.AgentID

	// ---- Step 2: Verify active in registry ---------------------------------
	t.Log("Step 2: GetAgent — expect status=active")
	agent, err := svc.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "active", agent.Status)
	assert.Equal(t, "did:fabric:agent:"+agentID, agent.DID)

	// ---- Step 3: Record delegation -----------------------------------------
	t.Log("Step 3: RecordDelegation")
	future := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	deleg, err := svc.RecordDelegation(agentID, delegationReq{
		FromIdentity: "human-owner@example.com",
		Scope:        "read:test",
		MaxDepth:     3,
		ExpiresAt:    future,
	})
	require.NoError(t, err)
	t.Logf("  delegId=%s depth=%d", deleg.ID, deleg.Depth)
	assert.NotEmpty(t, deleg.ID)
	assert.Equal(t, 1, deleg.Depth) // first delegation from a root identity is depth 1

	// ---- Step 4: Revoke ----------------------------------------------------
	t.Log("Step 4: RevokeAgent")
	err = svc.RevokeAgent(agentID, "integration-test teardown")
	require.NoError(t, err)

	// ---- Step 5: Confirm revoked status -------------------------------------
	t.Log("Step 5: GetAgent — expect status=revoked")
	agent, err = svc.GetAgent(agentID)
	require.NoError(t, err)
	assert.Equal(t, "revoked", agent.Status)

	t.Log("PASS: full agent lifecycle verified against live network")
}

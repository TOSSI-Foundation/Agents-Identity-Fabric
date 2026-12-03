// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubQuerier is a canned chaincodeQuerier: it returns the same bytes/err for any
// EvaluateWithContext call. Each of the three chaincode handles in fabricCheck is
// given its own stub, so a test can model "agentregistry says active" and
// "revocationmgr says revoked" independently — the exact partial-failure the
// RevocationMgr wiring is meant to catch.
type stubQuerier struct {
	resp []byte
	err  error
}

func (s *stubQuerier) EvaluateWithContext(_ context.Context, _ string, _ ...client.ProposalOption) ([]byte, error) {
	return s.resp, s.err
}

func mustJSON(t *testing.T, v interface{}) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// newTestFabricCheck assembles a fabricCheck with stubbed chaincode handles and a
// real (empty) cache, bypassing the live gRPC connection.
func newTestFabricCheck(reg, rev, deleg chaincodeQuerier) *fabricCheck {
	return &fabricCheck{
		cfg:             &config{MaxDelegationDepth: 3, HLFCacheTTL: 25 * time.Second},
		agentRegistry:   reg,
		revocationMgr:   rev,
		delegationChain: deleg,
		cache:           newFabricCache(25 * time.Second),
	}
}

// TestFabricCheck_RevocationMgrRevoked_DeniesEvenIfRegistryActive is the
// regression test: simulate the partial-revocation failure where RevokeAgent
// committed to RevocationMgr but the follow-up UpdateAgentStatus did NOT run, so
// agentregistry still reports "active". The gateway must still deny because
// RevocationMgr is authoritative.
func TestFabricCheck_RevocationMgrRevoked_DeniesEvenIfRegistryActive(t *testing.T) {
	reg := &stubQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "active"})}
	rev := &stubQuerier{resp: []byte("true")} // RevocationMgr: REVOKED
	deleg := &stubQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 1, ExpiresAt: futureRFC3339(), Scope: []string{"action_a"}})}

	fc := newTestFabricCheck(reg, rev, deleg)
	res, err := fc.Check(context.Background(), "did:fabric:agent:x")

	require.Error(t, err, "revoked-in-RevocationMgr must deny even when agentregistry says active")
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), "revoked")
}

// TestFabricCheck_RevocationMgrError_FailsClosed: a RevocationMgr query error is a
// deny, never a pass.
func TestFabricCheck_RevocationMgrError_FailsClosed(t *testing.T) {
	reg := &stubQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "active"})}
	rev := &stubQuerier{err: errors.New("peer unreachable")}
	deleg := &stubQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 1, ExpiresAt: futureRFC3339(), Scope: []string{"action_a"}})}

	fc := newTestFabricCheck(reg, rev, deleg)
	res, err := fc.Check(context.Background(), "did:fabric:agent:x")

	require.Error(t, err, "RevocationMgr query error must fail closed")
	assert.Nil(t, res)
}

// TestFabricCheck_HappyPath_ReturnsRealDepthAndExpiry is the
// gateway-threading test: the REAL depth and chain expiry from GetChainInfo flow
// out of the Fabric check (no more hardcoded depth=1).
func TestFabricCheck_HappyPath_ReturnsRealDepthAndExpiry(t *testing.T) {
	expiry := futureRFC3339()
	reg := &stubQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "active", Role: "agent-x"})}
	rev := &stubQuerier{resp: []byte("false")} // not revoked
	deleg := &stubQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 2, ExpiresAt: expiry, Scope: []string{"action_a"}})}

	fc := newTestFabricCheck(reg, rev, deleg)
	res, err := fc.Check(context.Background(), "did:fabric:agent:x")

	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, 2, res.Depth, "real chain depth must flow through, not hardcoded 1")
	assert.Equal(t, expiry, res.ChainExpiresAt, "real chain expiry must flow through to OPA")
	assert.Equal(t, "agent-x", res.Role, "the ledger role must reach the token/certificate binding")
}

// TestFabricCheck_DepthExceedsMax_Denies: the gateway's own depth>max guard fires
// (defence in depth alongside the chaincode's maxAllowedDepth filter).
func TestFabricCheck_DepthExceedsMax_Denies(t *testing.T) {
	reg := &stubQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "active"})}
	rev := &stubQuerier{resp: []byte("false")}
	deleg := &stubQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 4, ExpiresAt: futureRFC3339(), Scope: []string{"action_a"}})}

	fc := newTestFabricCheck(reg, rev, deleg)
	res, err := fc.Check(context.Background(), "did:fabric:agent:x")

	require.Error(t, err, "depth 4 over max 3 must deny")
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), "exceeds max")
}

// TestFabricCheck_InactiveRegistry_Denies: agentregistry status != active still
// denies (unchanged behaviour, kept as a guard).
func TestFabricCheck_InactiveRegistry_Denies(t *testing.T) {
	reg := &stubQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "suspended"})}
	rev := &stubQuerier{resp: []byte("false")}
	deleg := &stubQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 1, ExpiresAt: futureRFC3339(), Scope: []string{"action_a"}})}

	fc := newTestFabricCheck(reg, rev, deleg)
	_, err := fc.Check(context.Background(), "did:fabric:agent:x")
	require.Error(t, err)
}

func futureRFC3339() string {
	return time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
}

type optionCountingQuerier struct {
	resp  []byte
	calls []int
}

func (q *optionCountingQuerier) EvaluateWithContext(_ context.Context, _ string, opts ...client.ProposalOption) ([]byte, error) {
	q.calls = append(q.calls, len(opts))
	return q.resp, nil
}

func TestFabricCheck_QueriesArePinnedToOwnOrganization(t *testing.T) {
	reg := &optionCountingQuerier{resp: mustJSON(t, agentRecord{DID: "did:fabric:agent:x", Status: "active", Role: "agent-x"})}
	rev := &optionCountingQuerier{resp: []byte("false")}
	deleg := &optionCountingQuerier{resp: mustJSON(t, chainInfo{Valid: true, Depth: 1, ExpiresAt: futureRFC3339(), Scope: []string{"action_a"}})}

	_, err := newTestFabricCheck(reg, rev, deleg).Check(context.Background(), "did:fabric:agent:x")
	require.NoError(t, err)

	for name, q := range map[string]*optionCountingQuerier{"GetAgent": reg, "CheckRevocationStatus": rev, "GetChainInfo": deleg} {
		require.Len(t, q.calls, 1, name)
		assert.Equal(t, 2, q.calls[0], "%s must carry its arguments and the endorsing-organization pin", name)
	}
}

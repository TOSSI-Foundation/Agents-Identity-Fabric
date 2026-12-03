// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hyperledger/fabric-chaincode-go/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/shim"
	"github.com/hyperledger/fabric-chaincode-go/shimtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MockClientIdentity for delegation tests.
type MockClientIdentity struct {
	mspID string
	role  string
}

func (m *MockClientIdentity) GetMSPID() (string, error)                      { return m.mspID, nil }
func (m *MockClientIdentity) GetID() (string, error)                         { return "mockID", nil }
func (m *MockClientIdentity) GetX509Certificate() (*x509.Certificate, error) { return nil, nil }
func (m *MockClientIdentity) GetAttributeValue(string) (string, bool, error) { return "", false, nil }
func (m *MockClientIdentity) AssertAttributeValue(attrName, attrValue string) error {
	if attrName == "role" && m.role == attrValue {
		return nil
	}
	return errors.New("attribute " + attrName + " does not have value " + attrValue)
}

// Compile-time check that MockClientIdentity satisfies cid.ClientIdentity.
var _ cid.ClientIdentity = (*MockClientIdentity)(nil)

// MockTransactionContext for delegation tests.
type MockTransactionContext struct {
	stub     *shimtest.MockStub
	identity *MockClientIdentity
}

func (m *MockTransactionContext) GetStub() shim.ChaincodeStubInterface {
	return m.stub
}

func (m *MockTransactionContext) GetClientIdentity() cid.ClientIdentity {
	return m.identity
}

func newMockCtx(mspID string) *MockTransactionContext {
	stub := shimtest.NewMockStub("test", nil)
	stub.MockTransactionStart("txid-1")
	// Must track wall clock: futureTime()/pastTime() below are relative to
	// time.Now(), and the contract compares expiry against the TX timestamp.
	// A pinned past timestamp would make pastTime() edges read as still-valid.
	stub.TxTimestamp = timestamppb.New(time.Now())
	return &MockTransactionContext{
		stub:     stub,
		identity: &MockClientIdentity{mspID: mspID, role: "system-provisioner"},
	}
}

func futureTime() string {
	return time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
}

func pastTime() string {
	return time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
}

// did builds a real agent DID. The prefix is load-bearing: the contract uses it to
// tell "delegating agent, must have its own parent edge" from "human chain root".
func did(name string) string { return agentDIDPrefix + name }

const issued = "2025-01-01T00:00:00Z"

// mintChain builds an n-hop chain human → a1 → a2 → ... → an, all with the same
// scope and ceiling, and returns the DIDs in order. Used by the depth tests, which
// can no longer just assert a depth — they have to earn it.
func mintChain(t *testing.T, ctx *MockTransactionContext, c *DelegationChainContract, n, ceiling int, scope string) []string {
	t.Helper()
	dids := make([]string, 0, n)
	from := "human-sub"
	for i := 1; i <= n; i++ {
		to := did(fmt.Sprintf("hop%d", i))
		depth, err := c.RecordDelegation(ctx, fmt.Sprintf("deleg-hop%d", i), from, to, ceiling, scope, issued, futureTime())
		require.NoError(t, err, "minting hop %d", i)
		require.Equal(t, i, depth, "hop %d must derive depth %d", i, i)
		dids = append(dids, to)
		from = to
	}
	return dids
}

// ── Mint-time derivation ──────────────────────────────────────────────────────

func TestRecordDelegation_Success(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	depth, err := c.RecordDelegation(ctx, "deleg-001", "human-sub-1", did("001"), 3, "action_a", issued, futureTime())
	require.NoError(t, err)
	assert.Equal(t, 1, depth, "a human-rooted delegation is depth 1")

	data, err := ctx.GetStub().GetState("DELEG_deleg-001")
	require.NoError(t, err)
	assert.NotNil(t, data)
}

// TestRecordDelegation_DepthIsDerivedNotAsserted is the core regression test for
// the central claim: depth is a ledger-derived property, not a number the caller
// supplies. There is no longer a depth parameter to forge — the only way to reach
// depth 3 is to actually hold a chain three hops from a human.
func TestRecordDelegation_DepthIsDerivedNotAsserted(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	dids := mintChain(t, ctx, c, 3, 5, "action_a")

	// Each edge reports the depth the ledger computed, regardless of what any
	// caller wanted it to be.
	for i, d := range dids {
		info, err := c.GetChainInfo(ctx, d, 5)
		require.NoError(t, err)
		require.True(t, info.Valid)
		assert.Equal(t, i+1, info.Depth, "%s must be at depth %d", d, i+1)
	}
}

// TestRecordDelegation_NoParentEdge_Rejected: an agent that holds no delegation of
// its own cannot pass on authority it does not have. This is the forged-depth attack
// in its remaining form — claim a parent that isn't real.
func TestRecordDelegation_NoParentEdge_Rejected(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-orphan", did("ghost"), did("child"), 3, "action_a", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "holds no valid delegation")
}

// TestRecordDelegation_RevokedParentCannotDelegate: the parent existed, but its
// grant is gone. It must not be able to mint children afterwards.
func TestRecordDelegation_RevokedParentCannotDelegate(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-p", "human", did("parent"), 3, "action_a", issued, futureTime())
	require.NoError(t, err)
	require.NoError(t, c.RevokeDelegation(ctx, "deleg-p", "compromised"))

	_, err = c.RecordDelegation(ctx, "deleg-c", did("parent"), did("child"), 3, "action_a", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "holds no valid delegation")
}

// TestRecordDelegation_SecondActiveEdgeRejected is the invariant that replaces
// "which of an agent's several edges wins?" with "an agent has exactly one."
// Because every agent has at most one parent, the delegation graph is a forest,
// which is what makes O(1) depth derivation sound and cycles impossible.
func TestRecordDelegation_SecondActiveEdgeRejected(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-first", "alice", did("dual"), 3, "action_a", issued, futureTime())
	require.NoError(t, err)

	// A second grant — even a more permissive one from a different human — is refused.
	_, err = c.RecordDelegation(ctx, "deleg-second", "mallory", did("dual"), 3, "action_a action_b", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already holds an active delegation")
}

// TestRecordDelegation_ReplacesExpiredEdge: the single-edge rule must not wedge an
// agent forever. Once a grant lapses, re-delegation is allowed.
func TestRecordDelegation_ReplacesExpiredEdge(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-old", "alice", did("renew"), 3, "action_a", issued, pastTime())
	require.NoError(t, err)

	depth, err := c.RecordDelegation(ctx, "deleg-new", "alice", did("renew"), 3, "action_a", issued, futureTime())
	require.NoError(t, err, "an expired edge must be replaceable")
	assert.Equal(t, 1, depth)
}

func TestRecordDelegation_SelfDelegationRejected(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-self", did("loop"), did("loop"), 3, "action_a", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "self-delegation")
}

func TestRecordDelegation_MissingFields(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "", "human", did("004"), 3, "action_a", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id")
}

func TestRecordDelegation_BadExpiryRejectedAtMint(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-badexp", "human", did("badexp"), 3, "action_a", issued, "not-a-timestamp")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "RFC3339")
}

// ── Scope attenuation ─────────────────────────────────────────────────────────

// TestRecordDelegation_ScopeEscalationRejected is the attenuation property enforced
// at mint time, with the ledger — not the token — as the authority of record.
func TestRecordDelegation_ScopeEscalationRejected(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-par", "alice", did("par"), 3, "action_a", issued, futureTime())
	require.NoError(t, err)

	// action_b was never granted to the parent, so it cannot be passed on.
	_, err = c.RecordDelegation(ctx, "deleg-esc", did("par"), did("esc"), 3, "action_a action_b", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "may only attenuate")
}

func TestRecordDelegation_ScopeNarrowingAllowed(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-wide", "alice", did("wide"), 3, "action_a action_b", issued, futureTime())
	require.NoError(t, err)

	depth, err := c.RecordDelegation(ctx, "deleg-narrow", did("wide"), did("narrow"), 3, "action_a", issued, futureTime())
	require.NoError(t, err, "narrowing scope is the whole point of delegation")
	assert.Equal(t, 2, depth)
}

// TestGetChainInfo_EffectiveScopeIsIntersection: attenuation is re-derived at verify
// time, not just checked once at mint. The gateway gets the ledger's answer.
func TestGetChainInfo_EffectiveScopeIsIntersection(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-i1", "alice", did("i1"), 3, "a b c", issued, futureTime())
	require.NoError(t, err)
	_, err = c.RecordDelegation(ctx, "deleg-i2", did("i1"), did("i2"), 3, "a b", issued, futureTime())
	require.NoError(t, err)

	// Reads stay open to every org on the channel; only writes are MSP-gated.
	// Seeding above had to be SecurityOrgMSP, so flip here rather than let the
	// property go unencoded — a read from a non-security org is the point.
	ctx.identity.mspID = "AuditOrgMSP"
	info, err := c.GetChainInfo(ctx, did("i2"), 3)
	require.NoError(t, err)
	require.True(t, info.Valid)
	assert.ElementsMatch(t, []string{"a", "b"}, info.Scope)
}

// ── Ceiling inheritance ───────────────────────────────────────────────────────

// TestRecordDelegation_ChildCannotRaiseCeiling: a child asking for a bigger ceiling
// than its parent was issued under is given the parent's, not its own. Same class of
// escalation as scope, and just as important to refuse.
func TestRecordDelegation_ChildCannotRaiseCeiling(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-ceil1", "alice", did("ceil1"), 2, "x", issued, futureTime())
	require.NoError(t, err)

	// Child asks for ceiling 99. It inherits 2, so depth 2 is the end of the line.
	_, err = c.RecordDelegation(ctx, "deleg-ceil2", did("ceil1"), did("ceil2"), 99, "x", issued, futureTime())
	require.NoError(t, err)

	raw, err := ctx.GetStub().GetState("DELEG_deleg-ceil2")
	require.NoError(t, err)
	var edge DelegationEdge
	require.NoError(t, json.Unmarshal(raw, &edge))
	assert.Equal(t, 2, edge.MaxDepth, "ceiling must be inherited, not asserted")

	// And the inherited ceiling actually bites: a third hop exceeds it.
	_, err = c.RecordDelegation(ctx, "deleg-ceil3", did("ceil2"), did("ceil3"), 99, "x", issued, futureTime())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds chain ceiling")
}

// ── Verify-time chain resolution ──────────────────────────────────────────────

func TestValidateChain_Valid(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-v1", "human-sub", did("valid"), 3, "action_a", issued, futureTime())
	require.NoError(t, err)

	valid, err := c.ValidateChain(ctx, did("valid"), 3)
	require.NoError(t, err)
	assert.True(t, valid)
}

func TestValidateChain_Expired(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-exp", "human-sub", did("expired"), 3, "action_a", issued, pastTime())
	require.NoError(t, err)

	valid, err := c.ValidateChain(ctx, did("expired"), 3)
	require.NoError(t, err)
	assert.False(t, valid)
}

// TestValidateChain_TooDeep: a genuine 4-hop chain evaluated against a max of 3.
// Previously this test asserted depth 5 directly, which is the bug it was meant
// to guard — the depth now has to be real.
func TestValidateChain_TooDeep(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	dids := mintChain(t, ctx, c, 4, 10, "action_a")

	valid, err := c.ValidateChain(ctx, dids[3], 3)
	require.NoError(t, err)
	assert.False(t, valid, "depth 4 must be rejected against a max of 3")

	valid, err = c.ValidateChain(ctx, dids[2], 3)
	require.NoError(t, err)
	assert.True(t, valid, "depth 3 is at the boundary and must be allowed")
}

// TestRevokeDelegation_IsTransitive is the property the ancestry walk buys: revoking
// one edge kills every delegation beneath it, with no writes to the descendants.
// This is what makes the ledger an authority rather than a notary.
func TestRevokeDelegation_IsTransitive(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	dids := mintChain(t, ctx, c, 3, 5, "action_a")
	for _, d := range dids {
		valid, err := c.ValidateChain(ctx, d, 5)
		require.NoError(t, err)
		require.True(t, valid, "%s must start valid", d)
	}

	// Revoke the middle edge only.
	require.NoError(t, c.RevokeDelegation(ctx, "deleg-hop2", "parent compromised"))

	valid, err := c.ValidateChain(ctx, dids[0], 5)
	require.NoError(t, err)
	assert.True(t, valid, "the edge above the revocation is unaffected")

	for _, d := range dids[1:] {
		valid, err := c.ValidateChain(ctx, d, 5)
		require.NoError(t, err)
		assert.False(t, valid, "%s is at or below the revoked edge and must be dead", d)
	}
}

// TestGetChainInfo_ExpiryIsEarliestInChain: a child cannot outlive the grant it
// descends from, so the chain's effective expiry is its earliest member's.
func TestGetChainInfo_ExpiryIsEarliestInChain(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	soon := time.Now().UTC().Add(1 * time.Hour).Format(time.RFC3339)
	later := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)

	_, err := c.RecordDelegation(ctx, "deleg-e1", "alice", did("e1"), 3, "x", issued, soon)
	require.NoError(t, err)
	_, err = c.RecordDelegation(ctx, "deleg-e2", did("e1"), did("e2"), 3, "x", issued, later)
	require.NoError(t, err)

	info, err := c.GetChainInfo(ctx, did("e2"), 3)
	require.NoError(t, err)
	require.True(t, info.Valid)
	assert.Equal(t, soon, info.ExpiresAt, "chain expires when its earliest member does")
}

// TestGetChainInfo_ExpiredAncestorInvalidatesChild: same property, enforced rather
// than merely reported.
func TestGetChainInfo_ExpiredAncestorInvalidatesChild(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	// Mint the parent with a live expiry so the child can be created, then overwrite
	// it in place to simulate the parent lapsing while the child is still in-window.
	_, err := c.RecordDelegation(ctx, "deleg-a1", "alice", did("a1"), 3, "x", issued, futureTime())
	require.NoError(t, err)
	_, err = c.RecordDelegation(ctx, "deleg-a2", did("a1"), did("a2"), 3, "x", issued, futureTime())
	require.NoError(t, err)

	raw, err := ctx.GetStub().GetState("DELEG_deleg-a1")
	require.NoError(t, err)
	var parent DelegationEdge
	require.NoError(t, json.Unmarshal(raw, &parent))
	parent.ExpiresAt = pastTime()
	lapsed, err := json.Marshal(&parent)
	require.NoError(t, err)
	require.NoError(t, ctx.GetStub().PutState("DELEG_deleg-a1", lapsed))

	valid, err := c.ValidateChain(ctx, did("a2"), 3)
	require.NoError(t, err)
	assert.False(t, valid, "a child must not outlive its parent's grant")
}

// TestValidateChain_TimezoneOffsetExpiry is a regression test for the
// security fix: expiry is parsed with time.Parse and compared with .After() instead
// of a lexicographic string comparison. A future expiry expressed with a numeric
// timezone offset (e.g. +05:30, not "Z") must be recognised as in-window.
func TestValidateChain_TimezoneOffsetExpiry(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	ist := time.FixedZone("IST", 5*3600+30*60) // +05:30
	futureOffset := time.Now().Add(24 * time.Hour).In(ist).Format(time.RFC3339)
	pastOffset := time.Now().Add(-24 * time.Hour).In(ist).Format(time.RFC3339)

	_, err := c.RecordDelegation(ctx, "deleg-tzf", "human", did("tzf"), 3, "x", issued, futureOffset)
	require.NoError(t, err)
	validFuture, err := c.ValidateChain(ctx, did("tzf"), 3)
	require.NoError(t, err)
	assert.True(t, validFuture, "future expiry with +05:30 offset must be in-window")

	_, err = c.RecordDelegation(ctx, "deleg-tzp", "human", did("tzp"), 3, "x", issued, pastOffset)
	require.NoError(t, err)
	validPast, err := c.ValidateChain(ctx, did("tzp"), 3)
	require.NoError(t, err)
	assert.False(t, validPast, "past expiry with +05:30 offset must be out-of-window")
}

// TestValidateChain_UnparseableExpiry_FailClosed: RecordDelegation now rejects a
// malformed expiry at mint, so this writes the bad edge straight to state to prove
// the READ path is independently fail-closed. Belt and braces on purpose — the two
// guards protect against different failures (bad caller vs. corrupted/legacy state).
func TestValidateChain_UnparseableExpiry_FailClosed(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	edge := DelegationEdge{
		ID: "deleg-bad", FromIdentity: "human", ToAgentDID: did("bad"),
		Depth: 1, MaxDepth: 3, Scope: []string{"x"},
		IssuedAt: issued, ExpiresAt: "not-a-timestamp", Status: "active",
	}
	raw, err := json.Marshal(&edge)
	require.NoError(t, err)
	require.NoError(t, ctx.GetStub().PutState("DELEG_deleg-bad", raw))
	idxKey, err := ctx.GetStub().CreateCompositeKey(delegIndexName, []string{did("bad"), "deleg-bad"})
	require.NoError(t, err)
	require.NoError(t, ctx.GetStub().PutState(idxKey, []byte{0x00}))

	valid, err := c.ValidateChain(ctx, did("bad"), 3)
	require.NoError(t, err)
	assert.False(t, valid, "unparseable expiry must fail closed on read")
}

func TestGetChainInfo_ReturnsRealDepthAndExpiry(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	exp := futureTime()
	_, err := c.RecordDelegation(ctx, "deleg-ci", "human", did("ci"), 3, "action_a", issued, exp)
	require.NoError(t, err)

	info, err := c.GetChainInfo(ctx, did("ci"), 3)
	require.NoError(t, err)
	assert.True(t, info.Valid)
	assert.Equal(t, 1, info.Depth)
	assert.Equal(t, exp, info.ExpiresAt)
	assert.ElementsMatch(t, []string{"action_a"}, info.Scope)
}

func TestGetChainInfo_AtMaxDepthValid(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	dids := mintChain(t, ctx, c, 3, 3, "action_a")

	info, err := c.GetChainInfo(ctx, dids[2], 3)
	require.NoError(t, err)
	assert.True(t, info.Valid, "depth==max must be valid")
	assert.Equal(t, 3, info.Depth)
}

func TestGetChainInfo_OverMaxDepthInvalid(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	dids := mintChain(t, ctx, c, 4, 10, "action_a")

	info, err := c.GetChainInfo(ctx, dids[3], 3)
	require.NoError(t, err)
	assert.False(t, info.Valid, "depth one over max must be invalid")
	assert.Equal(t, 0, info.Depth)
}

func TestGetChainInfo_NoDelegation(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	info, err := c.GetChainInfo(ctx, did("nobody"), 3)
	require.NoError(t, err)
	assert.False(t, info.Valid)
	assert.Equal(t, 0, info.Depth)
	assert.Empty(t, info.Scope)
}

// ── Mint authorization ────────────────────────────────────────────────────────

// TestRecordDelegation_NonSecurityOrgRejected: minting a root delegation edge is
// gated on the caller's MSP, matching RevokeDelegation and the three entry points
// in agentregistry and revocationmgr.
func TestRecordDelegation_NonSecurityOrgRejected(t *testing.T) {
	for _, msp := range []string{"BusinessOrgMSP", "AuditOrgMSP", ""} {
		ctx := newMockCtx(msp)
		c := &DelegationChainContract{}
		_, err := c.RecordDelegation(ctx, "d-"+msp, "alice@corp", did("A"), 3,
			"read_invoices", issued, futureTime())
		require.Error(t, err, "MSP %q must not be able to mint a root delegation edge", msp)
		assert.Contains(t, err.Error(), "only SecurityOrgMSP")
	}
}

// TestGetChainInfo_ReadableByAnyOrg: reads stay open to every organization on the
// channel; only writes are MSP-gated. The gateway queries as SecurityOrgMSP, but an
// auditor peer must be able to resolve the same chain.
func TestGetChainInfo_ReadableByAnyOrg(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}
	_, err := c.RecordDelegation(ctx, "d-read", "alice@corp", did("R"), 3,
		"read_invoices", issued, futureTime())
	require.NoError(t, err)

	ctx.identity.mspID = "AuditOrgMSP"
	info, err := c.GetChainInfo(ctx, did("R"), 3)
	require.NoError(t, err)
	assert.True(t, info.Valid)
	assert.ElementsMatch(t, []string{"read_invoices"}, info.Scope)
}

// ── Revocation authorization ──────────────────────────────────────────────────

func TestRevokeDelegation_RequiresSecurityOrg(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	_, err := c.RecordDelegation(ctx, "deleg-auth", "human", did("auth"), 3, "x", issued, futureTime())
	require.NoError(t, err)

	// Seeding needs SecurityOrgMSP now that RecordDelegation is gated too; the
	// property under test is the REVOKE refusal, so switch identity here.
	ctx.identity.mspID = "Org1MSP"
	err = c.RevokeDelegation(ctx, "deleg-auth", "trying it on")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only SecurityOrgMSP")

	valid, err := c.ValidateChain(ctx, did("auth"), 3)
	require.NoError(t, err)
	assert.True(t, valid, "the refused revocation must not have taken effect")
}

func TestRevokeDelegation_UnknownID(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &DelegationChainContract{}

	err := c.RevokeDelegation(ctx, "deleg-nope", "reason")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestRecordDelegation_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	ctx.identity.role = ""
	_, err := (&DelegationChainContract{}).RecordDelegation(ctx, "deleg-role", "human-sub-1", did("900"), 3, "action_a", "2025-06-19T00:00:00Z", futureTime())
	require.Error(t, err, "an agent certificate belongs to SecurityOrgMSP but carries no provisioner role")
	assert.Contains(t, err.Error(), "system-provisioner")
}

func TestRevokeDelegation_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	ctx.identity.role = ""
	err := (&DelegationChainContract{}).RevokeDelegation(ctx, "deleg-role", "compromised")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system-provisioner")
}

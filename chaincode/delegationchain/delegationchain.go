// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// DelegationChain: the ledger is the authority of record for delegation state.
//
// The central invariant this contract enforces is that NO property of a delegation
// is taken on the caller's word. Depth is derived on-chain from the parent edge;
// scope is checked against the parent's scope at mint time and re-derived at verify
// time; the delegation ceiling is inherited from the parent and cannot be raised by
// a child. An identity service that lies about any of these is rejected by the
// chaincode, not trusted by it.
//
// This is the property that distinguishes ledger-authoritative delegation from
// token-carried delegation: the token cannot assert a capability the ledger did not
// grant, because the ledger recomputes the capability rather than reading it.
package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// agentDIDPrefix distinguishes a delegation from a parent AGENT (which must itself
// hold a valid delegation) from a delegation rooted at a HUMAN identity (which
// terminates the chain). Must match the DID format the gateway reconstructs from
// the client certificate CN — see gateway/mtls.go.
const agentDIDPrefix = "did:fabric:agent:"

// DelegationEdge represents a delegation from one identity to an agent.
type DelegationEdge struct {
	ID           string   `json:"id"`
	FromIdentity string   `json:"fromIdentity"` // human sub (chain root) or parent agent DID
	ToAgentDID   string   `json:"toAgentDID"`
	Depth        int      `json:"depth"`     // DERIVED on-chain. Never accepted from the caller.
	MaxDepth     int      `json:"maxDepth"`  // chain ceiling; inherited from parent, never raised
	Scope        []string `json:"scope"`     // capabilities granted; must be a subset of the parent's
	IssuedAt     string   `json:"issuedAt"`  // RFC3339
	ExpiresAt    string   `json:"expiresAt"` // RFC3339
	Status       string   `json:"status"`    // "active" | "revoked"
}

// DelegationChainContract manages delegation edges on the ledger.
type DelegationChainContract struct {
	contractapi.Contract
}

const delegIndexName = "toAgent~id"

// txTime returns the transaction timestamp, which is identical across every
// endorsing peer. time.Now() is NOT usable in chaincode: it differs per peer, so
// an expiry comparison against it can endorse differently on different peers and
// fail to reach the endorsement policy. Safe under single-peer Evaluate; broken
// the moment multi-org endorsement is used — which is the point of the network.
//
// FAIL-CLOSED: an unavailable timestamp is an error, never a fallback to wall clock.
func txTime(ctx contractapi.TransactionContextInterface) (time.Time, error) {
	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to read tx timestamp: %w", err)
	}
	return ts.AsTime().UTC(), nil
}

// parseScope splits a space-separated scope string into discrete grant tokens.
// Space-separated is the format used everywhere else in the system (agentregistry's
// Agent.Scope, the Keycloak scope claim, and OPA's split(input.scope, " ")), so the
// wire format is unchanged; only the on-edge storage is structured.
func parseScope(s string) []string {
	return strings.Fields(s)
}

// isSubset reports whether every token in child appears in parent. This is the
// monotonic-attenuation check: a delegation can only ever narrow what it received.
// An empty child is trivially a subset (a delegation may grant nothing).
func isSubset(child, parent []string) bool {
	have := make(map[string]bool, len(parent))
	for _, p := range parent {
		have[p] = true
	}
	for _, c := range child {
		if !have[c] {
			return false
		}
	}
	return true
}

// intersect returns the tokens present in both a and b, preserving a's order.
// Used at verify time to collapse a whole chain down to its effective capability.
func intersect(a, b []string) []string {
	have := make(map[string]bool, len(b))
	for _, x := range b {
		have[x] = true
	}
	out := make([]string, 0, len(a))
	for _, x := range a {
		if have[x] {
			out = append(out, x)
		}
	}
	return out
}

// activeEdgeFor returns the single unexpired, active delegation edge for agentDID,
// or nil if none exists.
//
// RecordDelegation enforces that at most one such edge can exist at a time, so this
// is a lookup and not a selection — there is no "which edge wins" question to get
// wrong. It defensively returns the FIRST match anyway rather than assuming.
//
// FAIL-CLOSED: an edge whose ExpiresAt cannot be parsed as RFC3339 cannot be proven
// in-window, so it is skipped rather than admitted. Lexicographic comparison of
// RFC3339 strings is avoided — a numeric timezone offset would compare wrong.
func activeEdgeFor(ctx contractapi.TransactionContextInterface, agentDID string, now time.Time) (*DelegationEdge, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(delegIndexName, []string{agentDID})
	if err != nil {
		return nil, fmt.Errorf("failed to query index: %w", err)
	}
	defer iter.Close()

	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, fmt.Errorf("failed to iterate: %w", err)
		}

		_, parts, err := ctx.GetStub().SplitCompositeKey(kv.Key)
		if err != nil || len(parts) < 2 {
			continue
		}

		edgeBytes, err := ctx.GetStub().GetState("DELEG_" + parts[1])
		if err != nil || edgeBytes == nil {
			continue
		}

		var edge DelegationEdge
		if err := json.Unmarshal(edgeBytes, &edge); err != nil {
			continue
		}
		if edge.Status != "active" {
			continue
		}
		expiresAt, perr := time.Parse(time.RFC3339, edge.ExpiresAt)
		if perr != nil || !expiresAt.After(now) {
			continue
		}
		edgeCopy := edge
		return &edgeCopy, nil
	}
	return nil, nil
}

// RecordDelegation records a new delegation edge and returns the DERIVED depth.
//
// Depth is not a parameter. It is computed from the parent edge, so an identity
// service cannot mint a depth-1 edge for an agent that is actually three hops from
// a human. The rules:
//
//   - fromIdentity is a human sub (no did:fabric:agent: prefix) → chain root, depth 1,
//     ceiling and scope are whatever the human grants.
//   - fromIdentity is an agent DID → that agent MUST itself hold a valid unexpired
//     delegation. depth = parent.Depth + 1; scope must be a subset of the parent's;
//     the ceiling is INHERITED from the parent and the caller's maxDepth is ignored,
//     so a child cannot raise the limit its parent was issued under.
//
// An agent may hold at most one unexpired active edge, so at any moment every agent
// has at most one parent. Revoking an edge and minting a new one can still produce a
// cycle; resolveChain's hop bound turns that into an error, which the gateway denies.
//
// Only the SecurityOrgMSP system-provisioner identity may record delegations.
func (c *DelegationChainContract) RecordDelegation(ctx contractapi.TransactionContextInterface, id, fromIdentity, toAgentDID string, maxDepth int, scope, issuedAt, expiresAt string) (int, error) {
	if id == "" {
		return 0, fmt.Errorf("id must not be empty")
	}
	if fromIdentity == "" {
		return 0, fmt.Errorf("fromIdentity must not be empty")
	}
	if toAgentDID == "" {
		return 0, fmt.Errorf("toAgentDID must not be empty")
	}
	if issuedAt == "" {
		return 0, fmt.Errorf("issuedAt must not be empty")
	}
	if expiresAt == "" {
		return 0, fmt.Errorf("expiresAt must not be empty")
	}
	if _, err := time.Parse(time.RFC3339, expiresAt); err != nil {
		return 0, fmt.Errorf("expiresAt %q is not RFC3339: %w", expiresAt, err)
	}
	// FAIL-CLOSED: an agent delegating to itself would be a depth-1 cycle.
	if fromIdentity == toAgentDID {
		return 0, fmt.Errorf("self-delegation is not permitted: %s", toAgentDID)
	}

	// Write gate, shared by all six write functions: the caller must be a
	// SecurityOrgMSP client whose certificate carries role=system-provisioner
	// (enrolled by scripts/bootstrap-provisioner.sh). To move write authority, change
	// both literals in all six functions, enroll that identity, and upgrade the chaincode.
	mspID, mspErr := ctx.GetClientIdentity().GetMSPID()
	if mspErr != nil {
		return 0, fmt.Errorf("failed to get MSP ID: %w", mspErr)
	}
	if mspID != "SecurityOrgMSP" {
		return 0, fmt.Errorf("only SecurityOrgMSP may record delegations, got %s", mspID)
	}
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil {
		return 0, fmt.Errorf("only the system-provisioner identity may record delegations: %w", roleErr)
	}

	now, err := txTime(ctx)
	if err != nil {
		return 0, err
	}

	key := "DELEG_" + id
	existing, err := ctx.GetStub().GetState(key)
	if err != nil {
		return 0, fmt.Errorf("failed to read ledger: %w", err)
	}
	if existing != nil {
		return 0, fmt.Errorf("delegation id already used: %s", id)
	}

	// ── Single-active-edge invariant ──────────────────────────────────────────
	// An expired or revoked edge may be replaced (re-delegation is legitimate);
	// a live one may not be shadowed by a second grant.
	if held, err := activeEdgeFor(ctx, toAgentDID, now); err != nil {
		return 0, err
	} else if held != nil {
		return 0, fmt.Errorf("agent %s already holds an active delegation (%s); revoke it before re-delegating", toAgentDID, held.ID)
	}

	scopeTokens := parseScope(scope)

	// ── Derive depth and ceiling from the parent, or root at the human ────────
	depth := 1
	effectiveMaxDepth := maxDepth
	if strings.HasPrefix(fromIdentity, agentDIDPrefix) {
		parent, err := activeEdgeFor(ctx, fromIdentity, now)
		if err != nil {
			return 0, err
		}
		// FAIL-CLOSED: an agent parent with no valid delegation of its own cannot
		// pass on authority it does not hold.
		if parent == nil {
			return 0, fmt.Errorf("parent agent %s holds no valid delegation; cannot delegate to %s", fromIdentity, toAgentDID)
		}
		// Monotonic attenuation: a child can only narrow what its parent holds.
		if !isSubset(scopeTokens, parent.Scope) {
			return 0, fmt.Errorf("scope %v exceeds parent %s scope %v; delegation may only attenuate", scopeTokens, fromIdentity, parent.Scope)
		}
		depth = parent.Depth + 1
		// The ceiling is inherited, not asserted. Ignoring the caller's maxDepth
		// here is deliberate: otherwise a child could raise its own limit.
		effectiveMaxDepth = parent.MaxDepth
	} else if maxDepth < 1 {
		return 0, fmt.Errorf("maxDepth must be >= 1 for a root delegation, got %d", maxDepth)
	}

	if depth > effectiveMaxDepth {
		return 0, fmt.Errorf("derived depth %d exceeds chain ceiling %d", depth, effectiveMaxDepth)
	}

	edge := &DelegationEdge{
		ID:           id,
		FromIdentity: fromIdentity,
		ToAgentDID:   toAgentDID,
		Depth:        depth,
		MaxDepth:     effectiveMaxDepth,
		Scope:        scopeTokens,
		IssuedAt:     issuedAt,
		ExpiresAt:    expiresAt,
		Status:       "active",
	}

	edgeBytes, err := json.Marshal(edge)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal delegation edge: %w", err)
	}
	if err := ctx.GetStub().PutState(key, edgeBytes); err != nil {
		return 0, fmt.Errorf("failed to put state: %w", err)
	}

	indexKey, err := ctx.GetStub().CreateCompositeKey(delegIndexName, []string{toAgentDID, id})
	if err != nil {
		return 0, fmt.Errorf("failed to create composite key: %w", err)
	}
	if err := ctx.GetStub().PutState(indexKey, []byte{0x00}); err != nil {
		return 0, fmt.Errorf("failed to put index: %w", err)
	}
	return depth, nil
}

// RevokeDelegation marks an edge revoked. Because GetChainInfo re-walks the whole
// ancestry on every verification, revoking one edge immediately invalidates every
// delegation beneath it — revocation is transitive without touching descendants.
//
// Only the SecurityOrgMSP system-provisioner identity may revoke, as in RevocationMgr.
func (c *DelegationChainContract) RevokeDelegation(ctx contractapi.TransactionContextInterface, id, reason string) error {
	if id == "" {
		return fmt.Errorf("id must not be empty")
	}
	if reason == "" {
		return fmt.Errorf("reason must not be empty")
	}

	mspID, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return fmt.Errorf("failed to get MSP ID: %w", err)
	}
	if mspID != "SecurityOrgMSP" {
		return fmt.Errorf("only SecurityOrgMSP may revoke delegations, got %s", mspID)
	}
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil {
		return fmt.Errorf("only the system-provisioner identity may revoke delegations: %w", roleErr)
	}

	edgeBytes, err := ctx.GetStub().GetState("DELEG_" + id)
	if err != nil {
		return fmt.Errorf("failed to read ledger: %w", err)
	}
	if edgeBytes == nil {
		return fmt.Errorf("delegation %s not found", id)
	}

	var edge DelegationEdge
	if err := json.Unmarshal(edgeBytes, &edge); err != nil {
		return fmt.Errorf("failed to unmarshal delegation edge: %w", err)
	}
	if edge.Status == "revoked" {
		return fmt.Errorf("delegation %s already revoked", id)
	}
	edge.Status = "revoked"

	updated, err := json.Marshal(&edge)
	if err != nil {
		return fmt.Errorf("failed to marshal delegation edge: %w", err)
	}
	return ctx.GetStub().PutState("DELEG_"+id, updated)
}

// ChainInfo is the result of GetChainInfo: whether a valid active chain exists for
// an agent and, when it does, the chain's derived properties. Every field is
// recomputed from the ledger on each call — none is read off a token.
type ChainInfo struct {
	Valid     bool     `json:"valid"`
	Depth     int      `json:"depth"`     // depth stored on the agent's edge at mint time (0 when !Valid)
	ExpiresAt string   `json:"expiresAt"` // EARLIEST expiry in the chain ("" when !Valid)
	Scope     []string `json:"scope"`     // effective scope: intersection along the chain
}

// resolveChain walks from agentDID up to its human root, verifying every ancestor
// and collapsing the chain into its effective authority. It is the single source of
// truth shared by ValidateChain and GetChainInfo so the two cannot disagree.
//
// The walk is what makes the ledger authoritative rather than notarial. Three
// properties fall out of it that a stored-depth lookup cannot provide:
//
//   - Transitive revocation: revoking any ancestor edge invalidates everything below.
//   - Transitive expiry: the chain expires when its EARLIEST member expires, so a
//     child cannot outlive the grant it descends from.
//   - Re-verified attenuation: effective scope is re-intersected down the chain, so
//     a scope check that passed at mint time cannot be outlived by a parent whose
//     own grant later narrowed.
//
// Cost is bounded by maxAllowedDepth (the gateway passes its MaxDelegationDepth, 3 as
// shipped), so this is a small number of state reads, not an unbounded traversal.
//
// FAIL-CLOSED: a missing, revoked, or expired ancestor invalidates the whole chain.
func resolveChain(ctx contractapi.TransactionContextInterface, agentDID string, maxAllowedDepth int) (*ChainInfo, error) {
	now, err := txTime(ctx)
	if err != nil {
		return nil, err
	}

	edge, err := activeEdgeFor(ctx, agentDID, now)
	if err != nil {
		return nil, err
	}
	if edge == nil || edge.Depth > maxAllowedDepth {
		return &ChainInfo{Valid: false, Scope: []string{}}, nil
	}

	scope := edge.Scope
	earliest, err := time.Parse(time.RFC3339, edge.ExpiresAt)
	if err != nil {
		// Unreachable: activeEdgeFor already rejected unparseable expiry. Kept so a
		// future change to that filter cannot silently open a hole here.
		return &ChainInfo{Valid: false, Scope: []string{}}, nil
	}
	earliestStr := edge.ExpiresAt

	// One active edge per agent does not rule out a cycle (revoke, then re-delegate),
	// so the walk stops after maxAllowedDepth hops and returns an error instead.
	cur := edge
	for hops := 0; strings.HasPrefix(cur.FromIdentity, agentDIDPrefix); hops++ {
		if hops > maxAllowedDepth {
			return nil, fmt.Errorf("delegation chain for %s exceeds %d hops; possible cycle", agentDID, maxAllowedDepth)
		}
		parent, err := activeEdgeFor(ctx, cur.FromIdentity, now)
		if err != nil {
			return nil, err
		}
		// FAIL-CLOSED: ancestor revoked or expired → the whole chain is dead.
		if parent == nil {
			return &ChainInfo{Valid: false, Scope: []string{}}, nil
		}
		scope = intersect(scope, parent.Scope)
		if pExp, err := time.Parse(time.RFC3339, parent.ExpiresAt); err == nil && pExp.Before(earliest) {
			earliest, earliestStr = pExp, parent.ExpiresAt
		}
		cur = parent
	}

	if scope == nil {
		scope = []string{}
	}
	return &ChainInfo{Valid: true, Depth: edge.Depth, ExpiresAt: earliestStr, Scope: scope}, nil
}

// ValidateChain returns true if a fully valid delegation chain exists for agentDID
// within the allowed depth — every ancestor active, unexpired, and in-ceiling.
func (c *DelegationChainContract) ValidateChain(ctx contractapi.TransactionContextInterface, agentDID string, maxAllowedDepth int) (bool, error) {
	if agentDID == "" {
		return false, fmt.Errorf("agentDID must not be empty")
	}
	if maxAllowedDepth < 1 {
		return false, fmt.Errorf("maxAllowedDepth must be >= 1, got %d", maxAllowedDepth)
	}
	info, err := resolveChain(ctx, agentDID, maxAllowedDepth)
	if err != nil {
		return false, err
	}
	return info.Valid, nil
}

// GetChainInfo returns the chain's derived depth, earliest expiry, and effective
// scope. This is what the trust gateway calls so it can forward ledger-derived
// authority to OPA instead of trusting the token's claims.
//
// FAIL-CLOSED: no valid chain returns {Valid:false, ...}; the gateway denies on it.
func (c *DelegationChainContract) GetChainInfo(ctx contractapi.TransactionContextInterface, agentDID string, maxAllowedDepth int) (*ChainInfo, error) {
	if agentDID == "" {
		return nil, fmt.Errorf("agentDID must not be empty")
	}
	if maxAllowedDepth < 1 {
		return nil, fmt.Errorf("maxAllowedDepth must be >= 1, got %d", maxAllowedDepth)
	}
	return resolveChain(ctx, agentDID, maxAllowedDepth)
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// RevocationRecord represents a revocation entry on the ledger.
type RevocationRecord struct {
	Type      string `json:"type"` // "agent" | "delegation"
	TargetID  string `json:"targetId"`
	RevokedAt string `json:"revokedAt"` // RFC3339 UTC from tx timestamp
	Reason    string `json:"reason"`
}

// RevocationMgrContract manages revocation of agents and delegations.
type RevocationMgrContract struct {
	contractapi.Contract
}

// RevokeAgent revokes an agent by DID.
// Only SecurityOrgMSP is allowed to call this function.
func (c *RevocationMgrContract) RevokeAgent(ctx contractapi.TransactionContextInterface, did, reason string) error {
	if did == "" {
		return fmt.Errorf("did must not be empty")
	}
	if reason == "" {
		return fmt.Errorf("reason must not be empty")
	}

	mspID, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return fmt.Errorf("failed to get MSP ID: %w", err)
	}
	if mspID != "SecurityOrgMSP" {
		return fmt.Errorf("only SecurityOrgMSP may revoke agents, got %s", mspID)
	}
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil { // write gate: see RecordDelegation in delegationchain
		return fmt.Errorf("only the system-provisioner identity may revoke agents: %w", roleErr)
	}

	key := "REVOKED_AGENT_" + did
	existing, err := ctx.GetStub().GetState(key)
	if err != nil {
		return fmt.Errorf("failed to read ledger: %w", err)
	}
	if existing != nil {
		return fmt.Errorf("agent %s already revoked", did)
	}

	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return fmt.Errorf("failed to get tx timestamp: %w", err)
	}
	revokedAt := ts.AsTime().UTC().Format("2006-01-02T15:04:05Z")

	rec := &RevocationRecord{
		Type:      "agent",
		TargetID:  did,
		RevokedAt: revokedAt,
		Reason:    reason,
	}

	recBytes, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("failed to marshal revocation record: %w", err)
	}
	return ctx.GetStub().PutState(key, recBytes)
}

// RevokeDelegation revokes a delegation by ID.
// Only SecurityOrgMSP is allowed to call this function.
func (c *RevocationMgrContract) RevokeDelegation(ctx contractapi.TransactionContextInterface, delegationID, reason string) error {
	if delegationID == "" {
		return fmt.Errorf("delegationID must not be empty")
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
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil { // write gate: see RecordDelegation in delegationchain
		return fmt.Errorf("only the system-provisioner identity may revoke delegations: %w", roleErr)
	}

	key := "REVOKED_DELEG_" + delegationID
	existing, err := ctx.GetStub().GetState(key)
	if err != nil {
		return fmt.Errorf("failed to read ledger: %w", err)
	}
	if existing != nil {
		return fmt.Errorf("delegation %s already revoked", delegationID)
	}

	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return fmt.Errorf("failed to get tx timestamp: %w", err)
	}
	revokedAt := ts.AsTime().UTC().Format("2006-01-02T15:04:05Z")

	rec := &RevocationRecord{
		Type:      "delegation",
		TargetID:  delegationID,
		RevokedAt: revokedAt,
		Reason:    reason,
	}

	recBytes, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("failed to marshal revocation record: %w", err)
	}
	return ctx.GetStub().PutState(key, recBytes)
}

// CheckRevocationStatus returns true if the targetID is revoked (as agent or delegation).
// Uses two direct key lookups — this is the fast path for <30s revocation propagation.
func (c *RevocationMgrContract) CheckRevocationStatus(ctx contractapi.TransactionContextInterface, targetID string) (bool, error) {
	if targetID == "" {
		return false, fmt.Errorf("targetID must not be empty")
	}

	agentBytes, err := ctx.GetStub().GetState("REVOKED_AGENT_" + targetID)
	if err != nil {
		return false, fmt.Errorf("failed to read ledger: %w", err)
	}
	if agentBytes != nil {
		return true, nil
	}

	delegBytes, err := ctx.GetStub().GetState("REVOKED_DELEG_" + targetID)
	if err != nil {
		return false, fmt.Errorf("failed to read ledger: %w", err)
	}
	if delegBytes != nil {
		return true, nil
	}

	return false, nil
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

// Agent represents a registered AI agent on the ledger.
type Agent struct {
	DID          string `json:"did"`
	CertHash     string `json:"certHash"`
	Role         string `json:"role"`
	Scope        string `json:"scope"`        // space-separated scopes
	Owner        string `json:"owner"`        // human sub
	Status       string `json:"status"`       // "active" | "suspended" | "revoked"
	RegisteredAt string `json:"registeredAt"` // RFC3339 UTC
	UpdatedAt    string `json:"updatedAt"`
}

// AgentRegistryContract manages agent registration and status.
type AgentRegistryContract struct {
	contractapi.Contract
}

// RegisterAgent registers a new AI agent on the ledger.
// Only SecurityOrgMSP is allowed to call this function.
func (c *AgentRegistryContract) RegisterAgent(ctx contractapi.TransactionContextInterface, did, certHash, role, scope, owner string) error {
	if did == "" {
		return fmt.Errorf("did must not be empty")
	}
	if certHash == "" {
		return fmt.Errorf("certHash must not be empty")
	}
	if role == "" {
		return fmt.Errorf("role must not be empty")
	}
	if scope == "" {
		return fmt.Errorf("scope must not be empty")
	}
	if owner == "" {
		return fmt.Errorf("owner must not be empty")
	}

	mspID, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return fmt.Errorf("failed to get MSP ID: %w", err)
	}
	if mspID != "SecurityOrgMSP" {
		return fmt.Errorf("only SecurityOrgMSP may register agents, got %s", mspID)
	}
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil { // write gate: see RecordDelegation in delegationchain
		return fmt.Errorf("only the system-provisioner identity may register agents: %w", roleErr)
	}

	key := "AGENT_" + did
	existing, err := ctx.GetStub().GetState(key)
	if err != nil {
		return fmt.Errorf("failed to read ledger: %w", err)
	}
	if existing != nil {
		return fmt.Errorf("agent already registered: %s", did)
	}

	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return fmt.Errorf("failed to get tx timestamp: %w", err)
	}
	registeredAt := ts.AsTime().UTC().Format("2006-01-02T15:04:05Z")

	agent := &Agent{
		DID:          did,
		CertHash:     certHash,
		Role:         role,
		Scope:        scope,
		Owner:        owner,
		Status:       "active",
		RegisteredAt: registeredAt,
		UpdatedAt:    registeredAt,
	}

	agentBytes, err := json.Marshal(agent)
	if err != nil {
		return fmt.Errorf("failed to marshal agent: %w", err)
	}

	return ctx.GetStub().PutState(key, agentBytes)
}

// GetAgent retrieves an agent by DID.
func (c *AgentRegistryContract) GetAgent(ctx contractapi.TransactionContextInterface, did string) (*Agent, error) {
	if did == "" {
		return nil, fmt.Errorf("did must not be empty")
	}

	agentBytes, err := ctx.GetStub().GetState("AGENT_" + did)
	if err != nil {
		return nil, fmt.Errorf("failed to read ledger: %w", err)
	}
	if agentBytes == nil {
		return nil, fmt.Errorf("agent %s not found", did)
	}

	var agent Agent
	if err := json.Unmarshal(agentBytes, &agent); err != nil {
		return nil, fmt.Errorf("failed to unmarshal agent: %w", err)
	}
	return &agent, nil
}

// UpdateAgentStatus updates the status of an existing agent.
// Only SecurityOrgMSP is allowed to call this function.
func (c *AgentRegistryContract) UpdateAgentStatus(ctx contractapi.TransactionContextInterface, did, status string) error {
	if did == "" {
		return fmt.Errorf("did must not be empty")
	}
	validStatuses := map[string]bool{"active": true, "suspended": true, "revoked": true}
	if !validStatuses[status] {
		return fmt.Errorf("invalid status %q: valid values are active, suspended, revoked", status)
	}

	mspID, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return fmt.Errorf("failed to get MSP ID: %w", err)
	}
	if mspID != "SecurityOrgMSP" {
		return fmt.Errorf("only SecurityOrgMSP may update agent status, got %s", mspID)
	}
	if roleErr := ctx.GetClientIdentity().AssertAttributeValue("role", "system-provisioner"); roleErr != nil { // write gate: see RecordDelegation in delegationchain
		return fmt.Errorf("only the system-provisioner identity may update agent status: %w", roleErr)
	}

	agent, err := c.GetAgent(ctx, did)
	if err != nil {
		return err
	}

	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return fmt.Errorf("failed to get tx timestamp: %w", err)
	}
	agent.Status = status
	agent.UpdatedAt = ts.AsTime().UTC().Format("2006-01-02T15:04:05Z")

	agentBytes, err := json.Marshal(agent)
	if err != nil {
		return fmt.Errorf("failed to marshal agent: %w", err)
	}

	return ctx.GetStub().PutState("AGENT_"+did, agentBytes)
}

// IsAgentActive returns true if the agent exists and has status "active".
// Returns false (not an error) if the agent does not exist.
func (c *AgentRegistryContract) IsAgentActive(ctx contractapi.TransactionContextInterface, did string) (bool, error) {
	agentBytes, err := ctx.GetStub().GetState("AGENT_" + did)
	if err != nil {
		return false, fmt.Errorf("failed to read ledger: %w", err)
	}
	if agentBytes == nil {
		return false, nil
	}
	var agent Agent
	if err := json.Unmarshal(agentBytes, &agent); err != nil {
		return false, fmt.Errorf("failed to unmarshal agent: %w", err)
	}
	return agent.Status == "active", nil
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/shim"
	"github.com/hyperledger/fabric-chaincode-go/shimtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MockClientIdentity implements cid.ClientIdentity for testing.
type MockClientIdentity struct {
	mspID string
	role  string
}

func (m *MockClientIdentity) GetMSPID() (string, error) { return m.mspID, nil }
func (m *MockClientIdentity) GetID() (string, error)    { return "mockID", nil }
func (m *MockClientIdentity) GetX509Certificate() (*x509.Certificate, error) {
	return nil, nil
}
func (m *MockClientIdentity) GetAttributeValue(attrName string) (string, bool, error) {
	return "", false, nil
}
func (m *MockClientIdentity) AssertAttributeValue(attrName, attrValue string) error {
	if attrName == "role" && m.role == attrValue {
		return nil
	}
	return errors.New("attribute " + attrName + " does not have value " + attrValue)
}

// Compile-time check that MockClientIdentity satisfies cid.ClientIdentity.
var _ cid.ClientIdentity = (*MockClientIdentity)(nil)

// MockTransactionContext satisfies contractapi.TransactionContextInterface.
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
	stub.TxTimestamp = &timestamppb.Timestamp{Seconds: 1750291200}
	return &MockTransactionContext{
		stub:     stub,
		identity: &MockClientIdentity{mspID: mspID, role: "system-provisioner"},
	}
}

func TestRegisterAgent_Success(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	err := c.RegisterAgent(ctx, "did:example:001", "abc123hash", "worker", "read write", "human-sub-1")
	require.NoError(t, err)

	agent, err := c.GetAgent(ctx, "did:example:001")
	require.NoError(t, err)
	assert.Equal(t, "did:example:001", agent.DID)
	assert.Equal(t, "active", agent.Status)
	assert.Equal(t, "abc123hash", agent.CertHash)
}

func TestRegisterAgent_MSPDenied(t *testing.T) {
	ctx := newMockCtx("BusinessOrgMSP")
	c := &AgentRegistryContract{}

	err := c.RegisterAgent(ctx, "did:example:002", "abc123hash", "worker", "read", "human-sub-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SecurityOrgMSP")
}

func TestRegisterAgent_AlreadyExists(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	err := c.RegisterAgent(ctx, "did:example:003", "hash1", "worker", "read", "human-sub-1")
	require.NoError(t, err)

	err = c.RegisterAgent(ctx, "did:example:003", "hash2", "worker", "read", "human-sub-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already registered")
}

func TestRegisterAgent_MissingFields(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	err := c.RegisterAgent(ctx, "", "hash", "role", "scope", "owner")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did")
}

func TestGetAgent_NotFound(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	_, err := c.GetAgent(ctx, "did:example:nonexistent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestUpdateAgentStatus_InvalidStatus(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	_ = c.RegisterAgent(ctx, "did:example:004", "hash", "role", "scope", "owner")

	err := c.UpdateAgentStatus(ctx, "did:example:004", "banned")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "valid values")
}

func TestUpdateAgentStatus_MSPDenied(t *testing.T) {
	secCtx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}
	_ = c.RegisterAgent(secCtx, "did:example:005", "hash", "role", "scope", "owner")

	bizCtx := &MockTransactionContext{
		stub:     secCtx.stub,
		identity: &MockClientIdentity{mspID: "BusinessOrgMSP"},
	}

	err := c.UpdateAgentStatus(bizCtx, "did:example:005", "suspended")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SecurityOrgMSP")
}

func TestIsAgentActive_Active(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	_ = c.RegisterAgent(ctx, "did:example:006", "hash", "role", "scope", "owner")

	active, err := c.IsAgentActive(ctx, "did:example:006")
	require.NoError(t, err)
	assert.True(t, active)
}

func TestIsAgentActive_Revoked(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}

	_ = c.RegisterAgent(ctx, "did:example:007", "hash", "role", "scope", "owner")
	_ = c.UpdateAgentStatus(ctx, "did:example:007", "revoked")

	active, err := c.IsAgentActive(ctx, "did:example:007")
	require.NoError(t, err)
	assert.False(t, active)
}

// Ensure Agent JSON round-trips correctly.
func TestAgentJSONRoundTrip(t *testing.T) {
	a := Agent{
		DID:          "did:example:rt",
		CertHash:     "hash",
		Role:         "worker",
		Scope:        "read write",
		Owner:        "sub",
		Status:       "active",
		RegisteredAt: "2025-01-01T00:00:00Z",
		UpdatedAt:    "2025-01-01T00:00:00Z",
	}
	b, err := json.Marshal(a)
	require.NoError(t, err)
	var a2 Agent
	require.NoError(t, json.Unmarshal(b, &a2))
	assert.Equal(t, a, a2)
}

func TestRegisterAgent_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	ctx.identity.role = ""
	err := (&AgentRegistryContract{}).RegisterAgent(ctx, "did:example:900", "hash", "worker", "read", "owner")
	require.Error(t, err, "an agent certificate belongs to SecurityOrgMSP but carries no provisioner role")
	assert.Contains(t, err.Error(), "system-provisioner")
}

func TestUpdateAgentStatus_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &AgentRegistryContract{}
	require.NoError(t, c.RegisterAgent(ctx, "did:example:901", "hash", "worker", "read", "owner"))
	ctx.identity.role = ""
	err := c.UpdateAgentStatus(ctx, "did:example:901", "suspended")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system-provisioner")
}

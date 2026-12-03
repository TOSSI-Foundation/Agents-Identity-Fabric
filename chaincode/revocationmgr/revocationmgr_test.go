// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/x509"
	"errors"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/pkg/cid"
	"github.com/hyperledger/fabric-chaincode-go/shim"
	"github.com/hyperledger/fabric-chaincode-go/shimtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// MockClientIdentity for revocation tests.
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

// MockTransactionContext for revocation tests.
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

func TestRevokeAgent_Success(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeAgent(ctx, "did:agent:001", "compromised key")
	require.NoError(t, err)
}

func TestRevokeAgent_MSPDenied(t *testing.T) {
	ctx := newMockCtx("BusinessOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeAgent(ctx, "did:agent:002", "compromised")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SecurityOrgMSP")
}

func TestRevokeAgent_MissingFields(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeAgent(ctx, "did:agent:003", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason")
}

func TestRevokeDelegation_Success(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeDelegation(ctx, "deleg-001", "expired relationship")
	require.NoError(t, err)
}

func TestCheckRevocationStatus_NotRevoked(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	revoked, err := c.CheckRevocationStatus(ctx, "did:agent:unknown")
	require.NoError(t, err)
	assert.False(t, revoked)
}

func TestCheckRevocationStatus_AgentRevoked(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeAgent(ctx, "did:agent:100", "test revocation")
	require.NoError(t, err)

	revoked, err := c.CheckRevocationStatus(ctx, "did:agent:100")
	require.NoError(t, err)
	assert.True(t, revoked)
}

func TestCheckRevocationStatus_DelegationRevoked(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	c := &RevocationMgrContract{}

	err := c.RevokeDelegation(ctx, "deleg-revoked", "trust revoked")
	require.NoError(t, err)

	revoked, err := c.CheckRevocationStatus(ctx, "deleg-revoked")
	require.NoError(t, err)
	assert.True(t, revoked)
}

func TestRevokeAgent_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	ctx.identity.role = ""
	err := (&RevocationMgrContract{}).RevokeAgent(ctx, "did:agent:900", "compromised")
	require.Error(t, err, "an agent certificate belongs to SecurityOrgMSP but carries no provisioner role")
	assert.Contains(t, err.Error(), "system-provisioner")
}

func TestRevokeDelegation_RequiresProvisionerRole(t *testing.T) {
	ctx := newMockCtx("SecurityOrgMSP")
	ctx.identity.role = ""
	err := (&RevocationMgrContract{}).RevokeDelegation(ctx, "deleg-900", "compromised")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "system-provisioner")
}

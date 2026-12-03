// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

// AgentRecord mirrors the AgentRegistry chaincode Agent struct.
// Never contains key material.
type AgentRecord struct {
	DID          string `json:"did"`
	CertHash     string `json:"certHash"`
	Role         string `json:"role"`
	Scope        string `json:"scope"`
	Owner        string `json:"owner"`
	Status       string `json:"status"`
	RegisteredAt string `json:"registeredAt"`
	UpdatedAt    string `json:"updatedAt"`
}

// caEnroller abstracts Fabric CA register+enroll. Implemented by fabricCA; mocked in tests.
type caEnroller interface {
	Register(id, secret, did, role, scope, owner string) error
	Enroll(id, secret string, csrPEM []byte) (certPEM []byte, err error)
}

// ledger abstracts Fabric chaincode submit/evaluate. Implemented by fabricLedger; mocked in tests.
type ledger interface {
	RegisterAgent(did, certHash, role, scope, owner string) error
	GetAgent(did string) (*AgentRecord, error)
	UpdateAgentStatus(did, status string) error
	RecordDelegation(id, from, toAgent string, maxDepth int, scope, issuedAt, expiresAt string) (int, error)
	RevokeAgent(did, reason string) error
}

// HTTP request/response shapes

type createAgentReq struct {
	Role  string `json:"role"`
	Scope string `json:"scope"`
	Owner string `json:"owner"`
}

// createAgentResp contains the private key — returned exactly once, never logged.
type createAgentResp struct {
	AgentID string `json:"agent_id"`
	DID     string `json:"did"`
	Cert    string `json:"cert"` // PEM
	Key     string `json:"key"`  // PEM — caller must store securely; service never returns it again
}

// flatDelegationReq is accepted by POST /delegations (cmd/provision-agents, e2e test).
// The agent is identified by DID in the body rather than a URL path segment.
type flatDelegationReq struct {
	AgentDID     string `json:"agent_did"`
	FromIdentity string `json:"from_identity"`
	Scope        string `json:"scope"`
	MaxDepth     int    `json:"max_depth"`
	ExpiresAt    string `json:"expires_at"` // RFC3339
}

type delegationReq struct {
	FromIdentity string `json:"fromIdentity"`
	Scope        string `json:"scope"`
	MaxDepth     int    `json:"maxDepth"`
	ExpiresAt    string `json:"expiresAt"` // RFC3339
}

type delegationResp struct {
	ID           string `json:"id"`
	FromIdentity string `json:"fromIdentity"`
	ToAgentDID   string `json:"toAgentDID"`
	Depth        int    `json:"depth"`
	MaxDepth     int    `json:"maxDepth"`
	IssuedAt     string `json:"issuedAt"`
	ExpiresAt    string `json:"expiresAt"`
}

type revokeReq struct {
	Reason string `json:"reason"`
}

type errResp struct {
	Error string `json:"error"`
}

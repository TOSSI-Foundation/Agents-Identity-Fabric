// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// fabricLedger submits and evaluates Fabric chaincode transactions via the
// Fabric Gateway SDK, authenticated as the system-provisioner identity.
type fabricLedger struct {
	gw              *client.Gateway
	agentRegistry   *client.Contract
	delegationChain *client.Contract
	revocationMgr   *client.Contract
	conn            *grpc.ClientConn
}

// newFabricLedger creates a gateway client. Validates provisioner cert+key at startup.
func newFabricLedger(cfg *config) (*fabricLedger, error) {
	tlsCreds, err := credentials.NewClientTLSFromFile(cfg.PeerTLSCert, "")
	if err != nil {
		return nil, fmt.Errorf("load peer TLS cert %s: %w", cfg.PeerTLSCert, err)
	}
	conn, err := grpc.NewClient(cfg.PeerEndpoint, grpc.WithTransportCredentials(tlsCreds))
	if err != nil {
		return nil, fmt.Errorf("grpc dial %s: %w", cfg.PeerEndpoint, err)
	}

	certPEM, err := os.ReadFile(cfg.ProvisionerCertPath)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read provisioner cert: %w", err)
	}
	keyPEM, err := os.ReadFile(cfg.ProvisionerKeyPath)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read provisioner key: %w", err)
	}

	gwID, gwSign, err := buildGatewayIdentity(cfg.MSPID, certPEM, keyPEM)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("build provisioner gateway identity: %w", err)
	}

	gw, err := client.Connect(
		gwID,
		client.WithSign(gwSign),
		client.WithClientConnection(conn),
		client.WithEvaluateTimeout(10*time.Second),
		client.WithEndorseTimeout(15*time.Second),
		client.WithSubmitTimeout(5*time.Second),
		client.WithCommitStatusTimeout(60*time.Second),
	)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("connect fabric gateway: %w", err)
	}

	net := gw.GetNetwork(cfg.ChannelName)
	return &fabricLedger{
		gw:              gw,
		agentRegistry:   net.GetContract("agentregistry"),
		delegationChain: net.GetContract("delegationchain"),
		revocationMgr:   net.GetContract("revocationmgr"),
		conn:            conn,
	}, nil
}

func (l *fabricLedger) Close() {
	l.gw.Close()
	l.conn.Close()
}

func (l *fabricLedger) RegisterAgent(did, certHash, role, scope, owner string) error {
	_, err := l.agentRegistry.SubmitTransaction("RegisterAgent", did, certHash, role, scope, owner)
	if err != nil {
		return fmt.Errorf("RegisterAgent chaincode: %w", err)
	}
	return nil
}

func (l *fabricLedger) GetAgent(did string) (*AgentRecord, error) {
	result, err := l.agentRegistry.EvaluateTransaction("GetAgent", did)
	if err != nil {
		return nil, fmt.Errorf("GetAgent chaincode: %w", err)
	}
	var a AgentRecord
	if err := json.Unmarshal(result, &a); err != nil {
		return nil, fmt.Errorf("unmarshal agent: %w", err)
	}
	return &a, nil
}

func (l *fabricLedger) UpdateAgentStatus(did, status string) error {
	_, err := l.agentRegistry.SubmitTransaction("UpdateAgentStatus", did, status)
	if err != nil {
		return fmt.Errorf("UpdateAgentStatus chaincode: %w", err)
	}
	return nil
}

func (l *fabricLedger) RecordDelegation(id, from, toAgent string, maxDepth int, scope, issuedAt, expiresAt string) (int, error) {
	result, err := l.delegationChain.SubmitTransaction("RecordDelegation",
		id, from, toAgent, strconv.Itoa(maxDepth), scope, issuedAt, expiresAt)
	if err != nil {
		return 0, fmt.Errorf("RecordDelegation chaincode: %w", err)
	}
	// The chaincode now derives depth on-chain and returns it as the payload;
	// callers must not assert their own depth. FAIL-CLOSED: an empty or
	// unparseable payload is an error, never a silently defaulted depth.
	if len(result) == 0 {
		return 0, fmt.Errorf("RecordDelegation chaincode: empty depth payload")
	}
	depth, err := strconv.Atoi(string(result))
	if err != nil {
		return 0, fmt.Errorf("RecordDelegation chaincode: parse depth payload %q: %w", string(result), err)
	}
	return depth, nil
}

func (l *fabricLedger) RevokeAgent(did, reason string) error {
	_, err := l.revocationMgr.SubmitTransaction("RevokeAgent", did, reason)
	if err != nil {
		return fmt.Errorf("RevokeAgent chaincode: %w", err)
	}
	return nil
}

// buildGatewayIdentity constructs a Fabric Gateway identity+signer from PEM cert and key.
func buildGatewayIdentity(mspID string, certPEM, keyPEM []byte) (identity.Identity, identity.Sign, error) {
	cert, err := identity.CertificateFromPEM(certPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("parse cert PEM: %w", err)
	}
	id, err := identity.NewX509Identity(mspID, cert)
	if err != nil {
		return nil, nil, fmt.Errorf("create X509 identity: %w", err)
	}
	// parsePrivateKey (defined in ca.go) handles both EC and PKCS8 formats
	key, err := parsePrivateKey(keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("parse key PEM: %w", err)
	}
	sign, err := identity.NewPrivateKeySign(key)
	if err != nil {
		return nil, nil, fmt.Errorf("create signer: %w", err)
	}
	return id, sign, nil
}

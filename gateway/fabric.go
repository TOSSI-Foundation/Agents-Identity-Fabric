// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// chaincodeQuerier is the subset of *client.Contract the Fabric check uses. It
// exists so the three chaincode handles can be replaced with fakes in unit tests
// (e.g. to exercise the RevocationMgr-says-revoked-while-agentregistry-says-active
// partial-failure path without a live peer). *client.Contract satisfies it.
type chaincodeQuerier interface {
	EvaluateWithContext(ctx context.Context, transactionName string, options ...client.ProposalOption) ([]byte, error)
}

// fabricCheck implements fabricChecker.
// It queries agentregistry, revocationmgr, and delegationchain chaincodes via the
// Fabric Gateway SDK, with an in-memory short-TTL cache to avoid per-request peer
// calls.
//
// FAIL-CLOSED: peer unreachable, timeout, status != "active", REVOKED on
// RevocationMgr, invalid/expired chain, or depth > MaxDelegationDepth all return a
// non-nil error (deny). There is no fallback to cached data when the cache is empty
// and the peer is down — the deny is the only outcome in that case.
type fabricCheck struct {
	cfg             *config
	agentRegistry   chaincodeQuerier
	delegationChain chaincodeQuerier
	revocationMgr   chaincodeQuerier
	conn            *grpc.ClientConn
	gw              *client.Gateway
	cache           *fabricCache
}

// fabricCacheEntry holds the result of a successful Fabric query.
type fabricCacheEntry struct {
	res       FabricResult
	expiresAt time.Time
}

// fabricCache is a TTL-aware in-memory cache for Fabric ledger results.
// Key = agentDID, value = fabricCacheEntry.
type fabricCache struct {
	m   sync.Map
	ttl time.Duration
}

func newFabricCache(ttl time.Duration) *fabricCache {
	return &fabricCache{ttl: ttl}
}

// get returns the cached result if a non-expired entry exists for agentDID.
func (c *fabricCache) get(agentDID string) (*FabricResult, bool) {
	v, ok := c.m.Load(agentDID)
	if !ok {
		return nil, false
	}
	entry := v.(fabricCacheEntry)
	if time.Now().After(entry.expiresAt) {
		c.m.Delete(agentDID)
		return nil, false
	}
	res := entry.res
	return &res, true
}

// set stores a verified result in the cache.
func (c *fabricCache) set(agentDID string, res FabricResult) {
	c.m.Store(agentDID, fabricCacheEntry{
		res:       res,
		expiresAt: time.Now().Add(c.ttl),
	})
}

// agentRecord mirrors the agentregistry chaincode Agent struct.
type agentRecord struct {
	DID    string `json:"did"`
	Status string `json:"status"`
	Role   string `json:"role"` // the agent's manifest name == its Keycloak client_id
}

// chainInfo mirrors the delegationchain chaincode ChainInfo struct.
type chainInfo struct {
	Valid     bool     `json:"valid"`
	Depth     int      `json:"depth"`
	ExpiresAt string   `json:"expiresAt"`
	Scope     []string `json:"scope"`
}

// readFileRetry wraps os.ReadFile with retry on EDEADLK ("resource deadlock
// avoided") or on a hanging read. macOS Docker Desktop VirtioFS sometimes hangs
// the read() syscall indefinitely on newly bind-mounted files; the goroutine+
// channel pattern enforces a per-attempt timeout so the retry loop can proceed.
func readFileRetry(path string, maxRetries int, delay time.Duration) ([]byte, error) {
	const readTimeout = 8 * time.Second
	type result struct {
		data []byte
		err  error
	}
	for i := 0; i < maxRetries; i++ {
		ch := make(chan result, 1)
		go func() {
			data, err := os.ReadFile(path)
			ch <- result{data, err}
		}()
		select {
		case r := <-ch:
			if r.err == nil {
				return r.data, nil
			}
			if strings.Contains(r.err.Error(), "resource deadlock") && i < maxRetries-1 {
				slog.Warn("bind-mount not ready, retrying", "path", path, "attempt", i+1, "delay", delay)
				time.Sleep(delay)
				continue
			}
			return nil, r.err
		case <-time.After(readTimeout):
			slog.Warn("bind-mount read timed out, retrying", "path", path, "attempt", i+1, "delay", delay)
			time.Sleep(delay)
		}
	}
	return nil, os.ErrDeadlineExceeded
}

// newFabricChecker connects to the Fabric peer and initialises the chaincode contracts.
// FAIL-CLOSED: returns error if cert/key cannot be loaded, gRPC dial fails, or
// gateway connect fails.
func newFabricChecker(cfg *config) (*fabricCheck, error) {
	tlsCreds, err := credentials.NewClientTLSFromFile(cfg.PeerTLSCert, "")
	if err != nil {
		return nil, fmt.Errorf("load peer TLS cert %s: %w", cfg.PeerTLSCert, err)
	}
	conn, err := grpc.NewClient(cfg.PeerEndpoint, grpc.WithTransportCredentials(tlsCreds))
	if err != nil {
		return nil, fmt.Errorf("grpc dial %s: %w", cfg.PeerEndpoint, err)
	}

	certPEM, err := readFileRetry(cfg.ProvisionerCertPath, 60, 5*time.Second)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read provisioner cert: %w", err)
	}
	keyPEM, err := readFileRetry(cfg.ProvisionerKeyPath, 60, 5*time.Second)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read provisioner key: %w", err)
	}

	gwID, gwSign, err := buildGatewayIdentity(cfg.MSPID, certPEM, keyPEM)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("build gateway identity: %w", err)
	}

	gw, err := client.Connect(
		gwID,
		client.WithSign(gwSign),
		client.WithClientConnection(conn),
		client.WithEvaluateTimeout(8*time.Second),
		client.WithEndorseTimeout(8*time.Second),
	)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("connect fabric gateway: %w", err)
	}

	net := gw.GetNetwork(cfg.ChannelName)
	return &fabricCheck{
		cfg:             cfg,
		agentRegistry:   net.GetContract("agentregistry"),
		delegationChain: net.GetContract("delegationchain"),
		revocationMgr:   net.GetContract("revocationmgr"),
		conn:            conn,
		gw:              gw,
		cache:           newFabricCache(cfg.HLFCacheTTL),
	}, nil
}

// Close tears down the gRPC connection and gateway.
func (f *fabricCheck) Close() {
	if f.gw != nil {
		f.gw.Close()
	}
	if f.conn != nil {
		f.conn.Close()
	}
}

// Check queries the Fabric ledger for agentDID status and delegation depth.
// Uses the short-TTL in-memory cache to avoid per-request peer calls.
//
// FAIL-CLOSED:
//   - cache miss + peer unreachable → error (deny)
//   - context deadline exceeded → error (deny)
//   - status != "active" → error (deny)
//   - delegation depth > MaxDelegationDepth → error (deny)
//   - any JSON parse error → error (deny)
//
// NOTE: A cached result is used only when the cache entry has not expired.
// A stale-but-present result is NEVER returned if the TTL has passed — the
// cache.get() call already deleted the expired entry. If the peer is down at
// that moment, the request is denied (fail-closed, not fail-open).
func (f *fabricCheck) Check(ctx context.Context, agentDID string) (*FabricResult, error) {
	// ── Cache hit path (TTL not expired) ─────────────────────────────────────
	// NOTE: a cache hit skips ALL THREE ledger queries, including the revocation
	// check. Worst-case revocation propagation is therefore ledger-confirm time
	// PLUS HLFCacheTTL. That is the staleness/latency trade-off the cache-TTL
	// sweep exists to quantify.
	if res, ok := f.cache.get(agentDID); ok {
		observeAnchorQuery("hit")
		return res, nil
	}
	observeAnchorQuery("miss")

	// ── Live Fabric query path ────────────────────────────────────────────────
	// Wrap with timeout so peer latency cannot hold up the pipeline indefinitely.
	// FAIL-CLOSED: if deadline exceeded, the context error is returned → deny.
	queryCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	// ── Step 1: GetAgent → check status == "active" ───────────────────────────
	// Pass queryCtx so the request-level deadline/cancellation propagates to the peer.
	// FAIL-CLOSED: any error (peer down, timeout, context cancelled) → deny.
	agentBytes, err := f.agentRegistry.EvaluateWithContext(queryCtx, "GetAgent", client.WithArguments(agentDID), client.WithEndorsingOrganizations(f.cfg.MSPID))
	if err != nil {
		// FAIL-CLOSED: peer error, timeout, peer unreachable → deny.
		return nil, fmt.Errorf("agentregistry.GetAgent failed for %s: %w", agentDID, err)
	}

	var agent agentRecord
	if err := json.Unmarshal(agentBytes, &agent); err != nil {
		return nil, fmt.Errorf("parse GetAgent response: %w", err)
	}
	// FAIL-CLOSED: any status other than "active" → deny.
	if agent.Status != "active" {
		return nil, fmt.Errorf("agent %s is not active (status=%q)", agentDID, agent.Status)
	}

	// ── Step 2: RevocationMgr.CheckRevocationStatus (authoritative) ───────────
	// This is independent of agentregistry's status field. It closes the
	// partial-revocation fail-open: RevokeAgent commits to RevocationMgr first,
	// then UpdateAgentStatus flips agentregistry to "revoked". If that second
	// write fails, agentregistry still says "active" — but RevocationMgr already
	// says revoked, and that MUST win. FAIL-CLOSED: query error OR revoked → deny.
	revBytes, err := f.revocationMgr.EvaluateWithContext(queryCtx, "CheckRevocationStatus", client.WithArguments(agentDID), client.WithEndorsingOrganizations(f.cfg.MSPID))
	if err != nil {
		return nil, fmt.Errorf("revocationmgr.CheckRevocationStatus failed for %s: %w", agentDID, err)
	}
	var revoked bool
	if err := json.Unmarshal(revBytes, &revoked); err != nil {
		// The chaincode returns a JSON bool; anything that does not parse fails closed.
		switch string(revBytes) {
		case "true":
			revoked = true
		case "false":
			revoked = false
		default:
			return nil, fmt.Errorf("parse CheckRevocationStatus result %q: %w", string(revBytes), err)
		}
	}
	if revoked {
		return nil, fmt.Errorf("agent %s is revoked (RevocationMgr), denying regardless of registry status", agentDID)
	}

	// ── Step 3: GetChainInfo → derived depth, chain expiry, effective scope ───
	// FAIL-CLOSED: delegation error, no valid chain → deny.
	res, err := f.queryChainInfo(queryCtx, agentDID)
	if err != nil {
		return nil, fmt.Errorf("delegation chain check failed for %s: %w", agentDID, err)
	}

	// ── FAIL-CLOSED: depth exceeds max ────────────────────────────────────────
	if res.Depth > f.cfg.MaxDelegationDepth {
		return nil, fmt.Errorf("agent %s delegation depth %d exceeds max %d",
			agentDID, res.Depth, f.cfg.MaxDelegationDepth)
	}

	// The ledger's own answer to WHICH agent this certificate is: the role it was
	// registered under. The pipeline compares it with the token's client_id, so a
	// token issued to one agent cannot be spent over another agent's certificate.
	res.Role = agent.Role

	// ── Store in cache (only on full success) ─────────────────────────────────
	f.cache.set(agentDID, *res)

	return res, nil
}

// queryChainInfo queries delegationchain.GetChainInfo, which walks the agent's
// delegation chain to its human root and returns the chain's DERIVED properties:
// depth, earliest expiry across the chain, and effective scope (the intersection
// along the chain). None of these is read off a token — the chaincode recomputes
// all three from ledger state on every call, which is what makes the ledger the
// authority of record rather than a notary for numbers the caller supplied.
//
// FAIL-CLOSED: call error, Valid=false, or JSON parse error → error (deny).
func (f *fabricCheck) queryChainInfo(ctx context.Context, agentDID string) (*FabricResult, error) {
	maxDepthStr := fmt.Sprintf("%d", f.cfg.MaxDelegationDepth)
	// Pass ctx so request-level cancellation propagates to the peer call.
	// FAIL-CLOSED: any error → deny.
	result, err := f.delegationChain.EvaluateWithContext(ctx, "GetChainInfo", client.WithArguments(agentDID, maxDepthStr), client.WithEndorsingOrganizations(f.cfg.MSPID))
	if err != nil {
		return nil, fmt.Errorf("delegationchain.GetChainInfo: %w", err)
	}

	var info chainInfo
	if err := json.Unmarshal(result, &info); err != nil {
		return nil, fmt.Errorf("parse GetChainInfo result %q: %w", string(result), err)
	}

	// FAIL-CLOSED: no valid active chain → deny.
	if !info.Valid {
		return nil, fmt.Errorf("agent %s has no valid active delegation chain", agentDID)
	}
	// FAIL-CLOSED: a valid chain that grants nothing authorises nothing. Letting an
	// empty ledger scope through would make the OPA subset check vacuous.
	if len(info.Scope) == 0 {
		return nil, fmt.Errorf("agent %s has a valid chain but an empty effective scope", agentDID)
	}

	return &FabricResult{
		Depth:          info.Depth,
		ChainExpiresAt: info.ExpiresAt,
		LedgerScope:    info.Scope,
	}, nil
}

// ── Fabric identity helpers (copied from identity-service/gateway.go pattern) ──

// buildGatewayIdentity constructs a Fabric Gateway identity and signer from PEM.
func buildGatewayIdentity(mspID string, certPEM, keyPEM []byte) (identity.Identity, identity.Sign, error) {
	cert, err := identity.CertificateFromPEM(certPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("parse cert PEM: %w", err)
	}
	id, err := identity.NewX509Identity(mspID, cert)
	if err != nil {
		return nil, nil, fmt.Errorf("create X509 identity: %w", err)
	}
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

// parsePrivateKey handles both SEC1 (EC) and PKCS8 PEM-encoded private keys.
func parsePrivateKey(keyPEM []byte) (interface{}, error) {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found in key")
	}
	switch block.Type {
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		return x509.ParsePKCS8PrivateKey(block.Bytes)
	default:
		// Try PKCS8 as fallback for any unrecognised header
		if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			return key, nil
		}
		return nil, fmt.Errorf("unsupported PEM block type: %q", block.Type)
	}
}

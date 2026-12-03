// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// polledAnchor is the BASELINE trust anchor: a single trusted service, polled on
// an interval, answers cached locally. It is a second implementation of the
// existing fabricChecker interface, not a new abstraction — the pipeline already
// depends on that interface, so choosing a backend is purely a constructor choice
// in main.go and every downstream stage (OPA input, decision records, metrics) is
// byte-identical across backends.
//
// This is the design every competing system uses, and the one SEB
// (arXiv:2606.20520v2) measures: a global revocation service, 5 s poll, 5 s cache.
// SEB's own §9.2 lists that service as a trusted component BY ASSUMPTION, and its
// §10.2 names distributed consistency of the revocation epoch as future work. The
// point of having both backends behind one interface is to measure what replacing
// that single trusted service with a multi-org ordered ledger actually costs,
// under the same harness and the same workload.
//
// The latency profile differs structurally from the ledger backend, which is the
// whole reason to compare them: Check() here touches no network at all — it reads
// a local snapshot — so its cost is a map lookup, and its staleness is bounded by
// the poll interval rather than by a cache TTL over a per-request query.
type polledAnchor struct {
	url      string
	interval time.Duration
	maxStale time.Duration
	client   *http.Client

	mu        sync.RWMutex
	snapshot  map[string]anchorRecord
	fetchedAt time.Time
	populated bool

	stop     chan struct{}
	stopOnce sync.Once
}

// anchorRecord is one agent's state as reported by the revocation service. The
// field set deliberately mirrors what delegationchain.GetChainInfo derives, so
// both backends can fill the same FabricResult.
type anchorRecord struct {
	Status         string   `json:"status"` // "active" | "revoked" | "suspended"
	Depth          int      `json:"depth"`
	ChainExpiresAt string   `json:"chain_expires_at"`
	Scope          []string `json:"scope"`
	Role           string   `json:"role"` // manifest name == Keycloak client_id, for the token binding
}

// newPolledAnchor starts the background poller and returns immediately.
//
// It does NOT block until the first successful poll. That is deliberate: a
// backend that cannot be reached at startup must not hold the gateway hostage,
// and Check() already fails closed while the snapshot is unpopulated. The gateway
// therefore starts and denies, rather than hanging.
func newPolledAnchor(cfg *config) *polledAnchor {
	p := &polledAnchor{
		url:      cfg.RevocationServiceURL,
		interval: cfg.RevocationPollInterval,
		maxStale: cfg.RevocationMaxStaleness,
		client:   &http.Client{Timeout: 5 * time.Second},
		snapshot: map[string]anchorRecord{},
		stop:     make(chan struct{}),
	}
	go p.pollLoop()
	return p
}

func (p *polledAnchor) pollLoop() {
	// Poll once immediately so a healthy service is usable without waiting a full
	// interval, then on the tick.
	if err := p.pollOnce(context.Background()); err != nil {
		slog.Warn("trust anchor initial poll failed", "error", err.Error(), "url", p.url)
	}
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			if err := p.pollOnce(context.Background()); err != nil {
				// Do NOT clear the snapshot here. A single failed poll is survivable;
				// the staleness check in Check() is what turns sustained failure into
				// a deny, and it does so on a time bound rather than on one error.
				slog.Warn("trust anchor poll failed", "error", err.Error(), "url", p.url)
			}
		}
	}
}

// pollOnce fetches a full snapshot and swaps it in wholesale. Exported to the
// package so tests can drive polling deterministically instead of sleeping.
func (p *polledAnchor) pollOnce(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url+"/status", nil)
	if err != nil {
		return fmt.Errorf("build status request: %w", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("poll %s: %w", p.url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("poll %s: HTTP %d", p.url, resp.StatusCode)
	}

	var snap map[string]anchorRecord
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return fmt.Errorf("decode status snapshot: %w", err)
	}

	p.mu.Lock()
	p.snapshot = snap
	p.fetchedAt = time.Now()
	p.populated = true
	p.mu.Unlock()
	return nil
}

// Check answers from the local snapshot. No network call is made here — that is
// the design being measured.
//
// FAIL-CLOSED, and deliberately as strict as the ledger backend so the comparison
// is not rigged in this one's favour:
//   - snapshot never populated (service down since startup) → deny
//   - snapshot older than maxStale (service unreachable for too long) → deny.
//     Serving indefinitely from a stale snapshot would make this backend look
//     better on availability by silently trading away the revocation guarantee.
//   - agent unknown, not active, or carrying an empty scope → deny
func (p *polledAnchor) Check(_ context.Context, agentDID string) (*FabricResult, error) {
	p.mu.RLock()
	populated, fetchedAt := p.populated, p.fetchedAt
	rec, found := p.snapshot[agentDID]
	p.mu.RUnlock()

	if !populated {
		return nil, fmt.Errorf("revocation service snapshot unavailable (never populated)")
	}
	if age := time.Since(fetchedAt); age > p.maxStale {
		return nil, fmt.Errorf("revocation service snapshot is stale (%s old, limit %s)", age.Round(time.Millisecond), p.maxStale)
	}
	// The snapshot is authoritative and complete, so an absent agent is an unknown
	// agent — a deny, never a default-allow.
	if !found {
		return nil, fmt.Errorf("agent %s not present in revocation service snapshot", agentDID)
	}
	if rec.Status != "active" {
		return nil, fmt.Errorf("agent %s is not active (status=%q)", agentDID, rec.Status)
	}
	// Matches the ledger backend's guard: a valid record granting nothing would make
	// the OPA ledger_scope subset check vacuous.
	if len(rec.Scope) == 0 {
		return nil, fmt.Errorf("agent %s has an empty effective scope", agentDID)
	}

	observeAnchorQuery("hit") // always local; there is no per-request miss path
	return &FabricResult{
		Depth:          rec.Depth,
		ChainExpiresAt: rec.ChainExpiresAt,
		LedgerScope:    rec.Scope,
		Role:           rec.Role,
	}, nil
}

// Close stops the poller. Safe to call more than once.
func (p *polledAnchor) Close() {
	p.stopOnce.Do(func() { close(p.stop) })
}

// Compile-time proof that the baseline is substitutable for the ledger backend.
// If this ever stops compiling, the two backends have diverged and any measured
// comparison between them is no longer apples-to-apples.
var _ fabricChecker = (*polledAnchor)(nil)

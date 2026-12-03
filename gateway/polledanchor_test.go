// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestAnchor builds a polledAnchor pointed at url WITHOUT starting the poll
// loop, so tests drive pollOnce deterministically instead of sleeping.
func newTestAnchor(url string, maxStale time.Duration) *polledAnchor {
	return &polledAnchor{
		url:      url,
		interval: time.Hour,
		maxStale: maxStale,
		client:   &http.Client{Timeout: 2 * time.Second},
		snapshot: map[string]anchorRecord{},
		stop:     make(chan struct{}),
	}
}

func anchorServer(t *testing.T, snap map[string]anchorRecord, hits *int64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			atomic.AddInt64(hits, 1)
		}
		require.Equal(t, "/status", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(snap))
	}))
}

func TestPolledAnchor_HappyPath(t *testing.T) {
	srv := anchorServer(t, map[string]anchorRecord{
		"did:fabric:agent:agent-001": {
			Status: "active", Depth: 2,
			ChainExpiresAt: "2099-01-01T00:00:00Z",
			Scope:          []string{"action_b", "action_a"},
		},
	}, nil)
	defer srv.Close()

	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))

	res, err := a.Check(context.Background(), "did:fabric:agent:agent-001")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Depth)
	assert.Equal(t, "2099-01-01T00:00:00Z", res.ChainExpiresAt)
	assert.Equal(t, []string{"action_b", "action_a"}, res.LedgerScope,
		"both backends must fill LedgerScope identically or the comparison is not apples-to-apples")
}

func TestPolledAnchor_RevokedDenies(t *testing.T) {
	srv := anchorServer(t, map[string]anchorRecord{
		"did:fabric:agent:x": {Status: "revoked", Depth: 1, Scope: []string{"action_a"}},
	}, nil)
	defer srv.Close()

	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))

	_, err := a.Check(context.Background(), "did:fabric:agent:x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")
}

// TestPolledAnchor_UnknownAgentDenies: the snapshot is authoritative and complete,
// so an agent that is not in it is unknown — never a default-allow.
func TestPolledAnchor_UnknownAgentDenies(t *testing.T) {
	srv := anchorServer(t, map[string]anchorRecord{}, nil)
	defer srv.Close()

	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))

	_, err := a.Check(context.Background(), "did:fabric:agent:ghost")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not present")
}

func TestPolledAnchor_EmptyScopeDenies(t *testing.T) {
	srv := anchorServer(t, map[string]anchorRecord{
		"did:fabric:agent:x": {Status: "active", Depth: 1, Scope: []string{}},
	}, nil)
	defer srv.Close()

	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))

	_, err := a.Check(context.Background(), "did:fabric:agent:x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty effective scope")
}

// TestPolledAnchor_NeverPopulatedDenies: the service was down at startup. The
// gateway must start (not hang) and deny (not allow).
func TestPolledAnchor_NeverPopulatedDenies(t *testing.T) {
	a := newTestAnchor("http://127.0.0.1:1", time.Minute) // nothing listening

	require.Error(t, a.pollOnce(context.Background()), "poll against a dead service must error")

	_, err := a.Check(context.Background(), "did:fabric:agent:x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "never populated")
}

// TestPolledAnchor_StaleSnapshotDenies is the test that keeps the backend
// comparison honest. Serving indefinitely from a snapshot whose source has gone
// away would make this baseline look better on availability while silently giving
// up the revocation guarantee — the ledger backend fails closed in the equivalent
// situation, and so must this one.
func TestPolledAnchor_StaleSnapshotDenies(t *testing.T) {
	srv := anchorServer(t, map[string]anchorRecord{
		"did:fabric:agent:x": {Status: "active", Depth: 1, Scope: []string{"action_a"}},
	}, nil)
	defer srv.Close()

	a := newTestAnchor(srv.URL, 50*time.Millisecond)
	require.NoError(t, a.pollOnce(context.Background()))

	// Fresh: allowed.
	_, err := a.Check(context.Background(), "did:fabric:agent:x")
	require.NoError(t, err)

	// Age the snapshot past the staleness limit without sleeping.
	a.mu.Lock()
	a.fetchedAt = time.Now().Add(-time.Hour)
	a.mu.Unlock()

	_, err = a.Check(context.Background(), "did:fabric:agent:x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stale")
}

// TestPolledAnchor_FailedPollKeepsSnapshotUntilStale: one failed poll is
// survivable. Sustained failure is what denies, and it denies on a time bound
// rather than on a single error — otherwise a transient blip would drop every
// in-flight request.
func TestPolledAnchor_FailedPollKeepsSnapshotUntilStale(t *testing.T) {
	snap := map[string]anchorRecord{
		"did:fabric:agent:x": {Status: "active", Depth: 1, Scope: []string{"action_a"}},
	}
	srv := anchorServer(t, snap, nil)
	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))
	srv.Close() // service goes away

	require.Error(t, a.pollOnce(context.Background()), "poll must fail once the service is gone")

	_, err := a.Check(context.Background(), "did:fabric:agent:x")
	assert.NoError(t, err, "a single failed poll must not drop a still-fresh snapshot")
}

func TestPolledAnchor_SnapshotSwappedWholesale(t *testing.T) {
	snap := map[string]anchorRecord{
		"a": {Status: "active", Depth: 1, Scope: []string{"x"}},
		"b": {Status: "active", Depth: 1, Scope: []string{"x"}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		require.NoError(t, json.NewEncoder(w).Encode(snap))
	}))
	defer srv.Close()

	a := newTestAnchor(srv.URL, time.Minute)
	require.NoError(t, a.pollOnce(context.Background()))
	_, err := a.Check(context.Background(), "b")
	require.NoError(t, err)

	// b is removed upstream; a wholesale swap must drop it, not merge it forward.
	delete(snap, "b")
	require.NoError(t, a.pollOnce(context.Background()))
	_, err = a.Check(context.Background(), "b")
	assert.Error(t, err, "a removed agent must not survive in a merged snapshot")
}

func TestPolledAnchor_CloseIsIdempotent(t *testing.T) {
	a := newTestAnchor("http://127.0.0.1:1", time.Minute)
	assert.NotPanics(t, func() {
		a.Close()
		a.Close()
	})
}

// TestPolledAnchor_PollLoopStops proves Close actually stops the goroutine rather
// than just satisfying the API.
func TestPolledAnchor_PollLoopStops(t *testing.T) {
	var hits int64
	srv := anchorServer(t, map[string]anchorRecord{}, &hits)
	defer srv.Close()

	cfg := &config{
		RevocationServiceURL:   srv.URL,
		RevocationPollInterval: 10 * time.Millisecond,
		RevocationMaxStaleness: time.Minute,
	}
	a := newPolledAnchor(cfg)

	require.Eventually(t, func() bool { return atomic.LoadInt64(&hits) > 0 },
		2*time.Second, 5*time.Millisecond, "poller should have run at least once")

	a.Close()
	time.Sleep(30 * time.Millisecond) // let any in-flight tick drain
	settled := atomic.LoadInt64(&hits)
	time.Sleep(50 * time.Millisecond) // several intervals would have elapsed
	assert.Equal(t, settled, atomic.LoadInt64(&hits), "no polls may occur after Close")
}

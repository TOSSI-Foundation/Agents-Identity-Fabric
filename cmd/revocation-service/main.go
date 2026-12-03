// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// revocation-service is the BASELINE trust anchor for the backend comparison: a
// single trusted service holding agent status, polled by the gateway on an
// interval. It is the design every competing agent-enforcement system uses, and
// specifically the one SEB (arXiv:2606.20520v2) measures — its §9.2 lists "the
// global Revocation Epoch Service" as a trusted component BY ASSUMPTION, and its
// §10.2 names distributed consistency of that state as future work.
//
// This exists so the ledger backend is measured against a FAIR baseline rather
// than a strawman. It is deliberately the fast, simple, centralized design: one
// in-memory map, one writer, no consensus, no replication, no persistence. Each
// record must carry the agent's role (its manifest name), which the gateway
// compares with the token's client_id after the status check. Those
// omissions are the point — they are exactly what a multi-org ordered ledger buys
// and charges for, and the experiment's job is to price that difference.
//
// NOT for production. There is no authentication on any endpoint: whoever can
// reach it can revoke any agent. A real deployment of this design would need the
// authorization story that the ledger backend gets from MSP membership.
package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"
)

// agentRecord mirrors what delegationchain.GetChainInfo derives on the ledger
// side, so the gateway can build an identical FabricResult from either backend.
// If these diverge, the two backends stop being interchangeable and any measured
// comparison between them becomes meaningless.
type agentRecord struct {
	Status         string   `json:"status"` // "active" | "revoked"
	Depth          int      `json:"depth"`
	ChainExpiresAt string   `json:"chain_expires_at"`
	Scope          []string `json:"scope"`
	Role           string   `json:"role"` // manifest name == Keycloak client_id; the gateway binds the token to it
}

// store is the single-writer in-memory state. A RWMutex is the right primitive
// here and not a simplification to apologise for: reads (the gateway's poll)
// vastly outnumber writes (revocations), which is the same access pattern the
// real design has.
type store struct {
	mu      sync.RWMutex
	agents  map[string]agentRecord
	revoked map[string]time.Time // revocation timestamps, for propagation measurement
}

func newStore() *store {
	return &store{
		agents:  map[string]agentRecord{},
		revoked: map[string]time.Time{},
	}
}

// snapshot returns a copy for serialization. Copying under the read lock rather
// than encoding while holding it keeps a slow client from blocking writers.
func (s *store) snapshot() map[string]agentRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]agentRecord, len(s.agents))
	for k, v := range s.agents {
		out[k] = v
	}
	return out
}

func (s *store) put(did string, rec agentRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents[did] = rec
}

// revoke flips status and records WHEN, which is the t0 the revocation-propagation
// experiment measures from. Returns false if the agent is unknown.
func (s *store) revoke(did string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.agents[did]
	if !ok {
		return time.Time{}, false
	}
	rec.Status = "revoked"
	s.agents[did] = rec
	now := time.Now().UTC()
	s.revoked[did] = now
	return now, true
}

func main() {
	addr := os.Getenv("REVOCATION_LISTEN_ADDR")
	if addr == "" {
		addr = ":8183"
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	s := newStore()
	mux := http.NewServeMux()

	// GET /status — the full snapshot the gateway polls. Deliberately returns
	// EVERY agent in one response: that is what makes the gateway's per-request
	// cost a local map lookup, and it is the property being compared against the
	// ledger's per-request query.
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.snapshot())
	})

	// POST /agents — register or update one agent.
	mux.HandleFunc("POST /agents", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DID string `json:"did"`
			agentRecord
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		if req.DID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "did is required"})
			return
		}
		if req.Status == "" {
			req.Status = "active"
		}
		s.put(req.DID, req.agentRecord)
		slog.Info("agent_upserted", "did", req.DID, "status", req.Status, "depth", req.Depth)
		writeJSON(w, http.StatusCreated, map[string]string{"did": req.DID})
	})

	// POST /revoke — the experiment's trigger. The returned revoked_at is t0 for
	// the propagation measurement; the harness records t1 when the gateway first
	// denies, and the difference is the propagation delay for this backend.
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DID    string `json:"did"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		revokedAt, ok := s.revoke(req.DID)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown agent"})
			return
		}
		slog.Info("agent_revoked", "did", req.DID, "reason", req.Reason, "revoked_at", revokedAt)
		writeJSON(w, http.StatusOK, map[string]string{
			"did":        req.DID,
			"revoked_at": revokedAt.Format(time.RFC3339Nano),
		})
	})

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	slog.Info("revocation service starting", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("revocation service failed", "error", err)
		os.Exit(1)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("encode response failed", "error", err)
	}
}

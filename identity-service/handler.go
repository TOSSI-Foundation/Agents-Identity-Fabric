// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// newRouter wires all endpoints. Uses Go 1.22 ServeMux pattern routing.
// Every business endpoint is wrapped with withMetrics for request-duration
// and status-code observability; /metrics and /health are not (nothing
// useful to measure about measuring, and health checks should stay cheap).
//
// The four write endpoints additionally pass through requireCN on the caller's
// client-certificate Subject CN — the three additive ones under cfg.WriteCNs, the
// revoke under cfg.RevokeCNs. Whether that actually gates anything is a deployment
// choice: an unconfigured role is an empty allowlist, and requireCN returns the
// handler unwrapped for one. The shipped docker-compose.yml configures both.
// The reads never pass through it — GET /agents/{id} exposes no authority, and
// /health and /metrics have to stay reachable by the orchestrator.
func newRouter(svc *Service, cfg *config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("POST /agents", withMetrics("/agents", requireCN(cfg.WriteCNs, handleCreateAgent(svc))))
	mux.HandleFunc("GET /agents/{id}", withMetrics("/agents/{id}", handleGetAgent(svc)))
	mux.HandleFunc("POST /agents/{id}/delegations", withMetrics("/agents/{id}/delegations", requireCN(cfg.WriteCNs, handleRecordDelegation(svc))))
	mux.HandleFunc("POST /delegations", withMetrics("/delegations", requireCN(cfg.WriteCNs, handleFlatDelegation(svc))))
	mux.HandleFunc("POST /agents/{id}/revoke", withMetrics("/agents/{id}/revoke", requireCN(cfg.RevokeCNs, handleRevokeAgent(svc))))
	return mux
}

// requireCN admits a request only when its client certificate's Subject CN is in
// allowed. An empty allowlist means the operator did not configure this role, so
// the transport-level CN pin in mtls.go is the whole authorization — which is the
// pre-existing behaviour and what §5.3 describes as still open.
//
// FAIL-CLOSED: a configured role with no client certificate is refused. Config
// validation already guarantees roles imply mTLS, so this is unreachable in a
// correct deployment and is here so a future config change cannot open a hole.
func requireCN(raw string, h http.HandlerFunc) http.HandlerFunc {
	allowed := allowedClientCNs(raw)
	if len(allowed) == 0 {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			writeErr(w, http.StatusForbidden, "client certificate required")
			return
		}
		cn := r.TLS.PeerCertificates[0].Subject.CommonName
		if _, ok := allowed[cn]; !ok {
			slog.Warn("control-plane authorization denied", "cn", cn, "path", r.URL.Path)
			writeErr(w, http.StatusForbidden, "not authorized for this endpoint")
			return
		}
		h(w, r)
	}
}

// POST /agents — enroll a new agent, returns cert+key exactly once.
// The key is included in the JSON response body but NEVER logged (slog call
// below logs only agentId and did).
func handleCreateAgent(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limitBody(w, r)
		var req createAgentReq
		if err := decodeJSON(r, &req); err != nil {
			// Keep the parser detail server-side only; return a generic message so
			// we don't disclose struct field names / decoder internals to clients.
			slog.Warn("decode request body", "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if req.Role == "" || req.Scope == "" || req.Owner == "" {
			writeErr(w, http.StatusBadRequest, "role, scope, and owner are required")
			return
		}

		resp, err := svc.CreateAgent(req)
		if err != nil {
			var ve *validationErr
			if errors.As(err, &ve) {
				writeErr(w, http.StatusBadRequest, ve.Error())
				return
			}
			slog.Error("CreateAgent", "err", err)
			writeErr(w, http.StatusInternalServerError, "enrollment failed")
			return
		}

		// Log enrollment success — agentId and DID only; never log the key.
		slog.Info("agent enrolled", "agentId", resp.AgentID, "did", resp.DID)
		writeJSON(w, http.StatusCreated, resp)
	}
}

// GET /agents/{id} — return registry record; never includes key material.
func handleGetAgent(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := validateAgentID(id); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}

		agent, err := svc.GetAgent(id)
		if err != nil {
			slog.Error("GetAgent", "id", id, "err", err)
			writeErr(w, http.StatusNotFound, "agent not found")
			return
		}
		writeJSON(w, http.StatusOK, agent)
	}
}

// POST /agents/{id}/delegations — record a delegation edge.
func handleRecordDelegation(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limitBody(w, r)
		id := r.PathValue("id")
		if err := validateAgentID(id); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}

		var req delegationReq
		if err := decodeJSON(r, &req); err != nil {
			// Keep the parser detail server-side only; return a generic message so
			// we don't disclose struct field names / decoder internals to clients.
			slog.Warn("decode request body", "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return
		}

		resp, err := svc.RecordDelegation(id, req)
		if err != nil {
			var ve *validationErr
			if errors.As(err, &ve) {
				writeErr(w, http.StatusBadRequest, ve.Error())
				return
			}
			slog.Error("RecordDelegation", "agentId", id, "err", err)
			writeErr(w, http.StatusInternalServerError, "delegation failed")
			return
		}
		slog.Info("delegation recorded", "id", resp.ID, "toAgent", id)
		writeJSON(w, http.StatusCreated, resp)
	}
}

// POST /agents/{id}/revoke — revoke an agent.
func handleRevokeAgent(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limitBody(w, r)
		id := r.PathValue("id")
		if err := validateAgentID(id); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}

		var req revokeReq
		if err := decodeJSON(r, &req); err != nil {
			// Keep the parser detail server-side only; return a generic message so
			// we don't disclose struct field names / decoder internals to clients.
			slog.Warn("decode request body", "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if req.Reason == "" {
			writeErr(w, http.StatusBadRequest, "reason is required")
			return
		}

		if err := svc.RevokeAgent(id, req.Reason); err != nil {
			var ve *validationErr
			if errors.As(err, &ve) {
				writeErr(w, http.StatusBadRequest, ve.Error())
				return
			}
			slog.Error("RevokeAgent", "agentId", id, "err", err)
			writeErr(w, http.StatusInternalServerError, "revocation failed")
			return
		}
		slog.Info("agent revoked", "agentId", id)
		w.WriteHeader(http.StatusNoContent)
	}
}

// POST /delegations: flat body form used by cmd/provision-agents and the e2e test.
// Body: agent_did, from_identity, scope, max_depth, expires_at (depth is derived).
func handleFlatDelegation(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limitBody(w, r)
		var req flatDelegationReq
		if err := decodeJSON(r, &req); err != nil {
			slog.Warn("decode request body", "path", r.URL.Path, "err", err)
			writeErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
		// Extract UUID from DID: "did:fabric:agent:<uuid>" → "<uuid>"
		parts := strings.Split(req.AgentDID, ":")
		agentID := parts[len(parts)-1]
		if err := validateAgentID(agentID); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid agent_did: "+err.Error())
			return
		}
		inner := delegationReq{
			FromIdentity: req.FromIdentity,
			Scope:        req.Scope,
			MaxDepth:     req.MaxDepth,
			ExpiresAt:    req.ExpiresAt,
		}
		resp, err := svc.RecordDelegation(agentID, inner)
		if err != nil {
			var ve *validationErr
			if errors.As(err, &ve) {
				writeErr(w, http.StatusBadRequest, ve.Error())
				return
			}
			slog.Error("RecordDelegation (flat)", "agentDID", req.AgentDID, "err", err)
			writeErr(w, http.StatusInternalServerError, "delegation failed")
			return
		}
		slog.Info("delegation recorded", "id", resp.ID, "toAgent", req.AgentDID)
		writeJSON(w, http.StatusCreated, resp)
	}
}

// validateAgentID rejects empty or obviously malformed IDs before they reach chaincode.
func validateAgentID(id string) error {
	if len(id) == 0 || len(id) > 64 {
		return errors.New("agent id must be 1–64 characters")
	}
	for _, c := range id {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-') {
			return errors.New("agent id contains invalid character")
		}
	}
	return nil
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// limitBody caps request body size at 64 KiB. Call at the top of each handler.
func limitBody(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errResp{Error: msg})
}

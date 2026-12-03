// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package main implements the MCP demo server for the Agent Identity Fabric project.
//
// It performs NO function of its own. Its sole job is to be a verification
// sink that proves a request reaching it was already vetted by the trust
// gateway's 5-check pipeline (mTLS -> DPoP -> JWT -> Fabric ledger -> OPA),
// not a sample tool server. It exposes exactly one neutral endpoint:
//
//	POST /example_tool     verification sink: returns JSON with tool, status,
//	                       attributed_to, agent_did, delegation_depth, hlf_verified
//	GET  /health           liveness probe (behind the same mTLS listener)
//
// It has no scope or grant logic. It reads five gateway-injected headers and runs
// the tool. If a header is absent or X-HLF-Verified is not "true", it refuses with
// 403 and logs a security warning, as defense in depth against direct access that
// bypasses the trust gateway. Transport authentication is the mTLS CN pin below.
//
// The trust gateway (running on :9090) runs the 5-check pipeline (mTLS, DPoP, JWT,
// HLF, OPA) before proxying to this server.
//
// MUTUAL TLS: when MCP_TLS_CERT/MCP_TLS_KEY/MCP_CLIENT_CA are set (docker-compose
// sets all three), this server requires a client certificate issued by the Fabric
// CA and, by default, accepts only the CN the gateway presents. That turns "this
// server should never be reachable without going through the gateway" from a
// deployment assumption into an enforced property: the header check below is
// defence-in-depth, but the TLS handshake is the actual boundary.
//
// Without those variables it falls back to plain HTTP and says so loudly, so a
// bare `go run .` still works for local development.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"
)

// requiredHeaders lists the five headers the trust gateway injects on every
// allowed request. This server checks all five before executing any tool.
var requiredHeaders = []string{
	"X-Human-Sub",
	"X-Agent-DID",
	"X-Agent-Scope",
	"X-Delegation-Depth",
	"X-HLF-Verified",
}

// toolResponse is the JSON body returned on successful tool execution.
type toolResponse struct {
	Tool            string `json:"tool"`
	Status          string `json:"status"`
	AttributedTo    string `json:"attributed_to"`
	AgentDID        string `json:"agent_did"`
	DelegationDepth int    `json:"delegation_depth"`
	HLFVerified     bool   `json:"hlf_verified"`
}

// listenAddr returns the address to listen on from the MCP_LISTEN_ADDR env var,
// defaulting to :8181.
func listenAddr() string {
	if v := os.Getenv("MCP_LISTEN_ADDR"); v != "" {
		return v
	}
	return ":8181"
}

// allowedClientCN is the certificate CN permitted to connect. Verifying the chain
// alone would admit ANY identity the Fabric CA ever issued, including every agent
// certificate. The gateway is the only principal that should reach this server, so
// the CN is pinned as well. Set MCP_ALLOWED_CLIENT_CN to override.
func allowedClientCN() string {
	if v := os.Getenv("MCP_ALLOWED_CLIENT_CN"); v != "" {
		return v
	}
	return "system-provisioner"
}

// mtlsConfig builds the server TLS config, or returns nil when the material is
// absent (local development over plain HTTP).
//
// FAIL-CLOSED: if the variables ARE set but the files cannot be loaded, that is a
// fatal error rather than a silent downgrade to HTTP. A tool server that quietly
// stops requiring client certificates is worse than one that refuses to start.
func mtlsConfig() (*tls.Config, error) {
	certPath, keyPath, caPath := os.Getenv("MCP_TLS_CERT"), os.Getenv("MCP_TLS_KEY"), os.Getenv("MCP_CLIENT_CA")
	if certPath == "" || keyPath == "" || caPath == "" {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load server keypair: %w", err)
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("read client CA %s: %w", caPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("no certificates found in %s", caPath)
	}
	want := allowedClientCN()
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		MinVersion:   tls.VersionTLS13,
		// Chain validity is checked by RequireAndVerifyClientCert; this pins WHICH
		// validated identity is acceptable.
		VerifyPeerCertificate: func(_ [][]byte, chains [][]*x509.Certificate) error {
			for _, chain := range chains {
				if len(chain) > 0 && chain[0].Subject.CommonName == want {
					return nil
				}
			}
			return fmt.Errorf("client certificate CN is not %q", want)
		},
	}, nil
}

// selfCheck dials our own /health over mTLS using the gateway's credentials. Used
// as the container healthcheck so the probe exercises the real mTLS path instead
// of asserting a plain-HTTP port is open.
func selfCheck() int {
	addr := listenAddr()
	if addr[0] == ':' {
		addr = "localhost" + addr
	}
	certPath, keyPath := os.Getenv("MCP_HEALTH_CERT"), os.Getenv("MCP_HEALTH_KEY")
	if certPath == "" || keyPath == "" {
		resp, err := http.Get("http://" + addr + "/health")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return map[bool]int{true: 0, false: 1}[resp.StatusCode == 200]
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	c := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates: []tls.Certificate{cert},
			// The server cert is a generated dev cert; the healthcheck is a liveness
			// probe from inside the same container, not a trust decision.
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS13,
		}},
	}
	resp, err := c.Get("https://" + addr + "/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}

// checkGatewayHeaders validates that all five required gateway headers are present
// and that X-HLF-Verified is exactly "true". Returns false and writes a 403 if
// validation fails, logging a security warning.
func checkGatewayHeaders(w http.ResponseWriter, r *http.Request) bool {
	for _, h := range requiredHeaders {
		if r.Header.Get(h) == "" {
			slog.Warn("SECURITY WARNING: direct access to MCP demo server bypassing trust gateway — this is not a supported or secure path",
				"missing_header", h,
				"remote_addr", r.RemoteAddr,
				"path", r.URL.Path,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "missing required gateway header: " + h,
			})
			return false
		}
	}

	if r.Header.Get("X-HLF-Verified") != "true" {
		slog.Warn("SECURITY WARNING: direct access to MCP demo server bypassing trust gateway — this is not a supported or secure path",
			"reason", "X-HLF-Verified is not true",
			"hlf_verified_value", r.Header.Get("X-HLF-Verified"),
			"remote_addr", r.RemoteAddr,
			"path", r.URL.Path,
		)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "X-HLF-Verified must be true",
		})
		return false
	}

	return true
}

// executeTool handles all tool endpoints. It checks gateway headers, then
// responds with a structured JSON body and logs an audit line.
func executeTool(toolName string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !checkGatewayHeaders(w, r) {
			return
		}

		humanSub := r.Header.Get("X-Human-Sub")
		agentDID := r.Header.Get("X-Agent-DID")
		scope := r.Header.Get("X-Agent-Scope")
		depthStr := r.Header.Get("X-Delegation-Depth")

		depth, err := strconv.Atoi(depthStr)
		if err != nil {
			// Non-numeric depth: treat as invalid gateway header (defense-in-depth).
			slog.Warn("SECURITY WARNING: direct access to MCP demo server bypassing trust gateway — this is not a supported or secure path",
				"reason", "X-Delegation-Depth is not a valid integer",
				"depth_value", depthStr,
				"remote_addr", r.RemoteAddr,
				"path", r.URL.Path,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"error": "X-Delegation-Depth must be a valid integer",
			})
			return
		}

		// Structured audit log for every successful tool execution.
		slog.Info("tool_executed",
			"tool", toolName,
			"human_sub", humanSub,
			"agent_did", agentDID,
			"scope", scope,
			"delegation_depth", depth,
			"hlf_verified", true,
		)

		resp := toolResponse{
			Tool:            toolName,
			Status:          "executed",
			AttributedTo:    humanSub,
			AgentDID:        agentDID,
			DelegationDepth: depth,
			HLFVerified:     true,
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "dial our own /health over mTLS and exit non-zero on failure")
	flag.Parse()
	if *healthcheck {
		os.Exit(selfCheck())
	}

	// Use JSON structured logging for the audit trail.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	mux := http.NewServeMux()

	// Single neutral verification-sink endpoint; see the package doc comment.
	mux.HandleFunc("POST /example_tool", executeTool("example_tool"))

	// Liveness probe. No header checks; with TLS on, the client-cert CN pin still applies.
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	addr := listenAddr()

	tlsCfg, err := mtlsConfig()
	if err != nil {
		slog.Error("mtls_config_failed", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:      addr,
		Handler:   mux,
		TLSConfig: tlsCfg,
	}

	if tlsCfg != nil {
		slog.Info("mcp_demo_server_starting", "addr", addr, "mtls", true,
			"allowed_client_cn", allowedClientCN())
		if err := server.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			slog.Error("server_error", "error", err)
			os.Exit(1)
		}
		return
	}

	slog.Warn("mcp_demo_server_starting_WITHOUT_mtls", "addr", addr,
		"detail", "MCP_TLS_CERT/MCP_TLS_KEY/MCP_CLIENT_CA not set — any host that can "+
			"reach this port can invoke tools by sending the gateway headers")
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server_error", "error", err)
		os.Exit(1)
	}
}

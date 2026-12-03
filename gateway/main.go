// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	// ── Structured JSON logging ───────────────────────────────────────────────
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	// ── Load configuration ────────────────────────────────────────────────────
	// Hard-fail if required fields (KeycloakClientSecret) are missing.
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("config load failed", "error", err)
		os.Exit(1)
	}
	slog.Info("config loaded",
		"listen_addr", cfg.ListenAddr,
		"downstream_url", cfg.DownstreamURL,
		"tool_routes_path", cfg.ToolRoutesPath,
		"peer_endpoint", cfg.PeerEndpoint,
		"channel", cfg.ChannelName,
		"hlf_cache_ttl", cfg.HLFCacheTTL,
		"dpop_max_age", cfg.DPoPMaxAge,
		"max_delegation_depth", cfg.MaxDelegationDepth)

	// ── Initialise mTLS checker ───────────────────────────────────────────────
	mtlsChk, err := newMTLSChecker(cfg.FabricCARootCert)
	if err != nil {
		slog.Error("mtls checker init failed", "error", err)
		os.Exit(1)
	}
	slog.Info("mtls checker ready", "ca_cert", cfg.FabricCARootCert)

	// ── Initialise DPoP checker ───────────────────────────────────────────────
	dpopChk := newDPoPChecker(cfg.DPoPMaxAge)
	slog.Info("dpop checker ready", "max_age", cfg.DPoPMaxAge)

	// ── Initialise JWT (Keycloak introspection) checker ───────────────────────
	jwtChk := newJWTChecker(cfg)
	slog.Info("jwt checker ready",
		"keycloak_url", cfg.KeycloakURL,
		"realm", cfg.KeycloakRealm)

	// ── Initialise the trust anchor ───────────────────────────────────────────
	// Both backends implement fabricChecker, so everything downstream — OPA input,
	// decision records, metrics — is identical and any measured difference is
	// attributable to the backend itself. activeTrustAnchor is set BEFORE the
	// listener accepts traffic so every sample carries the right label; a run whose
	// backend cannot be identified from the metrics is not a usable measurement.
	activeTrustAnchor = cfg.TrustAnchor

	var anchor fabricChecker
	switch cfg.TrustAnchor {
	case "polled":
		polled := newPolledAnchor(cfg)
		defer polled.Close()
		anchor = polled
		slog.Info("trust anchor ready", "backend", "polled",
			"url", cfg.RevocationServiceURL,
			"poll_interval", cfg.RevocationPollInterval,
			"max_staleness", cfg.RevocationMaxStaleness)
	default: // "fabric" — loadConfig already rejected any other value
		fabricChk, err := newFabricChecker(cfg)
		if err != nil {
			slog.Error("fabric checker init failed", "error", err)
			os.Exit(1)
		}
		defer fabricChk.Close()
		anchor = fabricChk
		slog.Info("trust anchor ready", "backend", "fabric",
			"peer", cfg.PeerEndpoint, "hlf_cache_ttl", cfg.HLFCacheTTL)
	}

	// ── Initialise OPA checker ────────────────────────────────────────────────
	opaChk, err := newOPAChecker(cfg.OPABundlePath)
	if err != nil {
		slog.Error("opa checker init failed", "error", err, "bundle_path", cfg.OPABundlePath)
		os.Exit(1)
	}
	slog.Info("opa checker ready", "bundle_path", cfg.OPABundlePath)

	// ── Build pipeline ────────────────────────────────────────────────────────
	pipeline, err := newPipeline(cfg, mtlsChk, dpopChk, jwtChk, anchor, opaChk)
	if err != nil {
		slog.Error("pipeline init failed", "error", err)
		os.Exit(1)
	}

	// ── Decision-record signer ────────────────────────────────────────────────
	// Reuses the provisioner key the gateway already needs to query the ledger, so
	// this adds no new secret to manage. FAIL-CLOSED at startup: refuse to boot
	// rather than run while silently emitting unsigned records — the whole point is
	// non-repudiation, and a downgrade nobody notices is worse than not starting.
	signerKeyPEM, err := readFileRetry(cfg.ProvisionerKeyPath, 60, 5*time.Second)
	if err != nil {
		slog.Error("decision signer: read provisioner key failed", "error", err, "path", cfg.ProvisionerKeyPath)
		os.Exit(1)
	}
	signer, err := newDecisionSigner(signerKeyPEM)
	if err != nil {
		slog.Error("decision signer init failed", "error", err)
		os.Exit(1)
	}
	pipeline.signer = signer
	slog.Info("decision signer ready", "key_id", signer.keyID)

	// ── Metrics server (separate plain-HTTP listener, no mTLS) ───────────────
	// Optional in the sense that nothing else depends on it: if this listener
	// fails or is never scraped, the pipeline itself is unaffected.
	metricsCtx, stopMetrics := context.WithCancel(context.Background())
	defer stopMetrics()
	startMetricsServer(metricsCtx, cfg.MetricsAddr)
	slog.Info("metrics ready", "addr", cfg.MetricsAddr, "path", "/metrics")

	// ── Configure TLS server with mutual TLS ──────────────────────────────────
	tlsCfg := mtlsChk.tlsConfig()

	mux := http.NewServeMux()
	mux.HandleFunc("/", pipeline.Run)
	mux.HandleFunc("/healthz", healthzHandler)

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      mux,
		TLSConfig:    tlsCfg,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// ── Graceful shutdown ─────────────────────────────────────────────────────
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		slog.Info("trust gateway starting", "addr", cfg.ListenAddr, "tls", true)
		certFile := env("GATEWAY_TLS_CERT", "")
		keyFile := env("GATEWAY_TLS_KEY", "")
		var listenErr error
		if certFile != "" && keyFile != "" {
			// Pre-read cert+key via retry to work around macOS Docker Desktop
			// VirtioFS EDEADLK: bind-mounted files return "resource deadlock avoided"
			// for several minutes after container start. Reading into memory here
			// avoids the kernel re-read that ListenAndServeTLS would trigger.
			certPEM, err := readFileRetry(certFile, 60, 5*time.Second)
			if err != nil {
				slog.Error("server error", "error", fmt.Errorf("read TLS cert %s: %w", certFile, err))
				os.Exit(1)
			}
			keyPEM, err := readFileRetry(keyFile, 60, 5*time.Second)
			if err != nil {
				slog.Error("server error", "error", fmt.Errorf("read TLS key %s: %w", keyFile, err))
				os.Exit(1)
			}
			cert, err := tls.X509KeyPair(certPEM, keyPEM)
			if err != nil {
				slog.Error("server error", "error", fmt.Errorf("parse TLS cert/key: %w", err))
				os.Exit(1)
			}
			srv.TLSConfig.Certificates = append(srv.TLSConfig.Certificates, cert)
			listenErr = srv.ListenAndServeTLS("", "")
		} else {
			srv.TLSConfig = nil
			slog.Warn("no server TLS cert configured — running HTTP (dev only)")
			listenErr = srv.ListenAndServe()
		}
		if listenErr != nil && listenErr != http.ErrServerClosed {
			slog.Error("server error", "error", listenErr)
			os.Exit(1)
		}
	}()

	<-stop
	slog.Info("shutting down gracefully")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("shutdown error", "error", err)
	}
	slog.Info("gateway stopped")
}

// healthzHandler is a liveness probe. It runs no checks and exposes no tool. On the
// metrics listener it is plain HTTP; on the main listener TLS still needs a client cert.
func healthzHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// Ensure tls package is referenced (used by mtlsChk.tlsConfig above).
var _ = tls.VersionTLS12

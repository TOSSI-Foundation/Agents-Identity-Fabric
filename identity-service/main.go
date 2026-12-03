// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// readFileRetry wraps os.ReadFile with retry on EDEADLK ("resource deadlock
// avoided"). macOS Docker Desktop VirtioFS returns this transiently on newly
// bind-mounted files for several minutes after container creation.
func readFileRetry(path string, maxRetries int, delay time.Duration) ([]byte, error) {
	for i := 0; i < maxRetries; i++ {
		data, err := os.ReadFile(path)
		if err == nil {
			return data, nil
		}
		if strings.Contains(err.Error(), "resource deadlock") && i < maxRetries-1 {
			slog.Warn("bind-mount not ready, retrying", "path", path, "attempt", i+1, "delay", delay)
			time.Sleep(delay)
			continue
		}
		return nil, err
	}
	return nil, os.ErrDeadlineExceeded
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}

	// Explicit pre-flight: provisioner cert+key must be present and readable.
	// Service refuses to start in degraded state without enrollment capability.
	// Retry on EDEADLK: macOS Docker Desktop VirtioFS occasionally returns
	// "resource deadlock avoided" on bind-mounted files for ~5-10 minutes after
	// container creation. Retry with backoff; hard-fail on any other error.
	if _, err := readFileRetry(cfg.ProvisionerCertPath, 60, 5*time.Second); err != nil {
		slog.Error("provisioner cert missing — run scripts/bootstrap-provisioner.sh first",
			"path", cfg.ProvisionerCertPath, "err", err)
		os.Exit(1)
	}
	if _, err := readFileRetry(cfg.ProvisionerKeyPath, 60, 5*time.Second); err != nil {
		slog.Error("provisioner key missing — run scripts/bootstrap-provisioner.sh first",
			"path", cfg.ProvisionerKeyPath, "err", err)
		os.Exit(1)
	}

	ca, err := newFabricCA(cfg.CAURL, cfg.CAName, cfg.CATLSCert, cfg.CAAdminSecret)
	if err != nil {
		slog.Error("Fabric CA client init failed", "err", err)
		os.Exit(1)
	}

	fab, err := newFabricLedger(cfg)
	if err != nil {
		slog.Error("Fabric Gateway init failed", "err", err)
		os.Exit(1)
	}
	defer fab.Close()

	wallet, err := NewWallet(cfg.WalletDir, cfg.WalletPassphrase)
	if err != nil {
		slog.Error("wallet init failed", "err", err)
		os.Exit(1)
	}

	svc := NewService(ca, fab, wallet)

	tlsCfg, err := serverTLSConfig(cfg)
	if err != nil {
		slog.Error("control-plane mTLS config failed", "err", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      newRouter(svc, cfg),
		TLSConfig:    tlsCfg,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	if tlsCfg == nil {
		slog.Warn("identity-service listening over PLAIN HTTP with no client authentication — " +
			"acceptable only on a trusted loopback in development; set IDENTITY_TLS_CERT/KEY, " +
			"IDENTITY_CLIENT_CA and IDENTITY_ALLOWED_CLIENT_CNS to require mTLS")
	}
	slog.Info("identity-service listening",
		"addr", cfg.ListenAddr,
		"channel", cfg.ChannelName,
		"mspID", cfg.MSPID,
		"mtls", tlsCfg != nil,
	)

	serve := srv.ListenAndServe
	if tlsCfg != nil {
		// Cert/key are already loaded into tlsCfg.Certificates; the empty paths tell
		// ListenAndServeTLS to use them rather than re-read from disk.
		serve = func() error { return srv.ListenAndServeTLS("", "") }
	}
	if err := serve(); err != nil && err != http.ErrServerClosed {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}

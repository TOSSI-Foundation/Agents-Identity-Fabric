// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strings"
)

// serverTLSConfig builds the mutual-TLS config for the identity-service control
// API, or returns nil when the material is absent (local development over plain
// HTTP on a trusted loopback).
//
// FAIL-CLOSED: if the variables ARE set but the files cannot be loaded, that is a
// fatal error rather than a silent downgrade to HTTP. The identity-service is the
// most privileged component in the system — it holds the provisioner identity that
// can write to every chaincode — so a control plane that quietly stops requiring
// client certificates is far worse than one that refuses to start.
//
// Beyond requiring a valid client cert from the configured CA, the connection is
// pinned to an allowlist of Subject CommonNames (IDENTITY_ALLOWED_CLIENT_CNS):
// a valid *agent* cert from the same CA is NOT sufficient to call the control API.
// This mirrors the CN-pin the mcp-demo tool server applies to the gateway.
func serverTLSConfig(cfg *config) (*tls.Config, error) {
	if cfg.TLSCertPath == "" || cfg.TLSKeyPath == "" || cfg.ClientCAPath == "" {
		return nil, nil
	}

	cert, err := tls.LoadX509KeyPair(cfg.TLSCertPath, cfg.TLSKeyPath)
	if err != nil {
		return nil, fmt.Errorf("load server keypair: %w", err)
	}

	caPEM, err := os.ReadFile(cfg.ClientCAPath)
	if err != nil {
		return nil, fmt.Errorf("read client CA %s: %w", cfg.ClientCAPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("no certificates found in %s", cfg.ClientCAPath)
	}

	allowed := allowedClientCNs(cfg.AllowedClientCNs)
	if len(allowed) == 0 {
		return nil, fmt.Errorf("mTLS enabled but IDENTITY_ALLOWED_CLIENT_CNS is empty — refusing to accept any client would be a footgun, and accepting every CA-issued cert (including agent certs) would defeat the control-plane boundary")
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		MinVersion:   tls.VersionTLS13,
		// Chain validity is checked by RequireAndVerifyClientCert; this pins WHICH
		// validated identities are acceptable.
		VerifyPeerCertificate: func(_ [][]byte, chains [][]*x509.Certificate) error {
			for _, chain := range chains {
				if len(chain) == 0 {
					continue
				}
				cn := chain[0].Subject.CommonName
				if _, ok := allowed[cn]; ok {
					return nil
				}
			}
			return fmt.Errorf("client certificate CN not in allowlist")
		},
	}, nil
}

// allowedClientCNs parses a comma-separated CN allowlist into a set, trimming
// whitespace and dropping empties.
func allowedClientCNs(raw string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, cn := range strings.Split(raw, ",") {
		cn = strings.TrimSpace(cn)
		if cn != "" {
			set[cn] = struct{}{}
		}
	}
	return set
}

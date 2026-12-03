// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// mTLSCheck implements mTLSChecker.
// It verifies the client certificate against the Fabric CA root and extracts
// the agent DID from the certificate Subject.CommonName.
//
// FAIL-CLOSED: any error (missing cert, chain verify failure, malformed CN)
// returns a non-nil error → caller returns 401. There is no fallback path.
type mTLSCheck struct {
	caPool *x509.CertPool
}

// newMTLSChecker loads the CA cert from path and builds a cert pool.
// Hard-fails if the cert cannot be loaded or parsed.
func newMTLSChecker(caCertPath string) (*mTLSCheck, error) {
	caBytes, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("read CA cert %s: %w", caCertPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		return nil, fmt.Errorf("no valid certificates in %s", caCertPath)
	}
	return &mTLSCheck{caPool: pool}, nil
}

// tlsConfig returns a *tls.Config that requires and verifies client certs
// against the Fabric CA root. Use this when creating the TLS HTTP server.
func (m *mTLSCheck) tlsConfig() *tls.Config {
	return &tls.Config{
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  m.caPool,
		// TLS 1.3 floor: hybrid ML-KEM key agreement (X25519MLKEM768, on by default
		// in Go 1.24+) is TLS 1.3-only. A 1.2 floor lets a client negotiate it away.
		MinVersion: tls.VersionTLS13,
	}
}

// Check verifies the client certificate from the TLS state and extracts the
// agent DID.
//
// DID extraction: Fabric CA encodes the enrollment ID in the cert Subject.CommonName
// as "agent-<uuid>" (set by identity-service/service.go pkix.Name{CommonName: "agent-"+agentID}).
// We reconstruct the DID as "did:fabric:agent:<uuid>" by stripping the "agent-" prefix.
//
// FAIL-CLOSED: missing TLS state, no peer cert, chain verify fail, or unrecognised
// CN format → return error (deny).
func (m *mTLSCheck) Check(r *http.Request) (agentDID string, certPEM []byte, err error) {
	// ── FAIL-CLOSED: no TLS state means not an mTLS connection ──────────────
	if r.TLS == nil {
		return "", nil, fmt.Errorf("no TLS connection")
	}
	if len(r.TLS.PeerCertificates) == 0 {
		return "", nil, fmt.Errorf("no client certificate presented")
	}

	cert := r.TLS.PeerCertificates[0]

	// ── FAIL-CLOSED: verify cert chain against Fabric CA root ────────────────
	// This catches expired certs and a wrong CA. There is no CRL or OCSP check here.
	opts := x509.VerifyOptions{
		Roots:     m.caPool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if _, err := cert.Verify(opts); err != nil {
		return "", nil, fmt.Errorf("certificate chain verification failed: %w", err)
	}

	// ── Extract agent DID from CN ─────────────────────────────────────────────
	cn := cert.Subject.CommonName
	if cn == "" {
		return "", nil, fmt.Errorf("certificate has empty CommonName")
	}

	var did string
	if strings.HasPrefix(cn, "agent-") {
		// Fabric CA enrollment ID format: "agent-<uuid>"
		// Reconstruct DID: "did:fabric:agent:<uuid>"
		uuid := strings.TrimPrefix(cn, "agent-")
		did = "did:fabric:agent:" + uuid
	} else if strings.HasPrefix(cn, "did:fabric:") {
		// Cert was issued with DID directly in CN
		did = cn
	} else {
		return "", nil, fmt.Errorf("CommonName %q is not a recognised agent format (expected 'agent-<uuid>' or 'did:fabric:...')", cn)
	}

	// Encode cert back to PEM for downstream use.
	certPEMBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})

	return did, certPEMBytes, nil
}

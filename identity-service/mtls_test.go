// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// mtlsTestCA is a tiny in-memory CA for exercising the control-plane mTLS pin.
type mtlsTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	der  []byte
}

func newTestCA(t *testing.T) *mtlsTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &mtlsTestCA{cert: cert, key: key, der: der}
}

// issue returns a PEM cert+key leaf with the given CN, signed by the CA.
func (ca *mtlsTestCA) issue(t *testing.T, cn string, server bool) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.DNSNames = []string{"localhost"}
		tmpl.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	} else {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return
}

func writeTemp(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// startMTLSServer stands up an httptest TLS server using the exact serverTLSConfig
// the service uses, returning its URL and the CA cert PEM for building clients.
func startMTLSServer(t *testing.T, allowedCNs string) (url string, caPEM []byte, ca *mtlsTestCA) {
	t.Helper()
	ca = newTestCA(t)
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.der})
	dir := t.TempDir()

	srvCert, srvKey := ca.issue(t, "identity-service", true)
	cfg := &config{
		TLSCertPath:      writeTemp(t, dir, "srv.crt", srvCert),
		TLSKeyPath:       writeTemp(t, dir, "srv.key", srvKey),
		ClientCAPath:     writeTemp(t, dir, "ca.crt", caPEM),
		AllowedClientCNs: allowedCNs,
	}
	tlsCfg, err := serverTLSConfig(cfg)
	if err != nil {
		t.Fatalf("serverTLSConfig: %v", err)
	}
	if tlsCfg == nil {
		t.Fatal("expected mTLS config, got nil")
	}

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	ts.TLS = tlsCfg
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts.URL, caPEM, ca
}

// clientWith builds an HTTP client presenting the given client cert (or none) and
// trusting the test CA for the server side.
func clientWith(t *testing.T, caPEM, certPEM, keyPEM []byte) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	tc := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}
	if certPEM != nil {
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		tc.Certificates = []tls.Certificate{cert}
	}
	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tc},
	}
}

func TestControlPlaneMTLS_AllowlistedCN_Accepted(t *testing.T) {
	url, caPEM, ca := startMTLSServer(t, "system-provisioner, aif-tooling")
	cPEM, kPEM := ca.issue(t, "system-provisioner", false)
	resp, err := clientWith(t, caPEM, cPEM, kPEM).Get(url)
	if err != nil {
		t.Fatalf("allowlisted CN should connect: %v", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
}

func TestControlPlaneMTLS_NoClientCert_Rejected(t *testing.T) {
	url, caPEM, _ := startMTLSServer(t, "system-provisioner")
	_, err := clientWith(t, caPEM, nil, nil).Get(url)
	if err == nil {
		t.Fatal("connection without a client cert must be refused")
	}
}

func TestControlPlaneMTLS_WrongCN_Rejected(t *testing.T) {
	// A perfectly valid, CA-issued cert — but an agent's CN, not a control-plane
	// caller. This is the core boundary: a valid agent cert must NOT reach the API.
	url, caPEM, ca := startMTLSServer(t, "system-provisioner")
	cPEM, kPEM := ca.issue(t, "did:fabric:agent:some-agent", false)
	_, err := clientWith(t, caPEM, cPEM, kPEM).Get(url)
	if err == nil {
		t.Fatal("a CA-issued cert with a non-allowlisted CN must be refused")
	}
}

func TestServerTLSConfig_DisabledWhenUnset(t *testing.T) {
	cfg := &config{} // no TLS paths
	tc, err := serverTLSConfig(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tc != nil {
		t.Fatal("expected nil (plain HTTP) when TLS material is absent")
	}
}

func TestServerTLSConfig_EmptyAllowlist_FailsClosed(t *testing.T) {
	ca := newTestCA(t)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.der})
	dir := t.TempDir()
	srvCert, srvKey := ca.issue(t, "identity-service", true)
	cfg := &config{
		TLSCertPath:      writeTemp(t, dir, "srv.crt", srvCert),
		TLSKeyPath:       writeTemp(t, dir, "srv.key", srvKey),
		ClientCAPath:     writeTemp(t, dir, "ca.crt", caPEM),
		AllowedClientCNs: "   ", // whitespace only → empty set
	}
	if _, err := serverTLSConfig(cfg); err == nil {
		t.Fatal("mTLS with an empty CN allowlist must be a fatal config error")
	}
}

// TestRolesRequireMTLS: a configured role with no mTLS material is a startup error,
// not a silently-open control plane. This is the load-bearing half of per-endpoint
// authorization — the handler wrapper is the easy half. Over plain HTTP there is no
// client certificate, so requireCN would have nothing to authorize against and a
// deployment could believe roles were enforced while every request arrived
// anonymous. Same posture as the partial-TLS check next to it in loadConfig.
func TestRolesRequireMTLS(t *testing.T) {
	// Cleared explicitly: loadConfig reads the ambient environment, and a developer
	// with control-plane mTLS exported would otherwise satisfy the guard and turn
	// this into a test that passes without asserting anything.
	t.Setenv("IDENTITY_TLS_CERT", "")
	t.Setenv("IDENTITY_TLS_KEY", "")
	t.Setenv("IDENTITY_CLIENT_CA", "")
	t.Setenv("WALLET_PASSPHRASE", "x")
	t.Setenv("IDENTITY_REVOKE_CNS", "prov-revoke")
	if _, err := loadConfig(); err == nil {
		t.Fatal("roles without control-plane mTLS must fail startup")
	}
}

// TestRolesWithMTLS_Accepted is the control for the above: the guard must refuse
// roles-without-mTLS specifically, not roles in general. loadConfig only reads the
// env strings — the files are opened later, by serverTLSConfig — so placeholder
// paths are enough to exercise the branch.
func TestRolesWithMTLS_Accepted(t *testing.T) {
	t.Setenv("WALLET_PASSPHRASE", "x")
	t.Setenv("IDENTITY_TLS_CERT", "/tls/server.crt")
	t.Setenv("IDENTITY_TLS_KEY", "/tls/server.key")
	t.Setenv("IDENTITY_CLIENT_CA", "/tls/client-ca.crt")
	t.Setenv("IDENTITY_WRITE_CNS", "prov-write")
	t.Setenv("IDENTITY_REVOKE_CNS", "prov-revoke")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("roles with control-plane mTLS must start: %v", err)
	}
	if cfg.WriteCNs != "prov-write" || cfg.RevokeCNs != "prov-revoke" {
		t.Fatalf("role allowlists not loaded: write=%q revoke=%q", cfg.WriteCNs, cfg.RevokeCNs)
	}
}

// TestRoleWithNoCNs_FailsClosed: a role set to a value that parses to no Common
// Names is a startup error, not a silently ungated endpoint. requireCN reads an
// empty allowlist as "role not configured" and passes the handler through, so
// without this guard IDENTITY_WRITE_CNS=" " would look configured to the operator
// and be absent in the router. Mirrors TestServerTLSConfig_EmptyAllowlist_FailsClosed.
func TestRoleWithNoCNs_FailsClosed(t *testing.T) {
	for _, raw := range []string{"   ", ",", " , "} {
		t.Setenv("WALLET_PASSPHRASE", "x")
		t.Setenv("IDENTITY_TLS_CERT", "/tls/server.crt")
		t.Setenv("IDENTITY_TLS_KEY", "/tls/server.key")
		t.Setenv("IDENTITY_CLIENT_CA", "/tls/client-ca.crt")
		t.Setenv("IDENTITY_WRITE_CNS", raw)
		if _, err := loadConfig(); err == nil {
			t.Fatalf("IDENTITY_WRITE_CNS=%q names no CN and must fail startup", raw)
		}
	}
}

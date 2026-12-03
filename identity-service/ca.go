// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
)

// fabricCA is a Fabric CA client.
// Register uses fabric-ca-client exec (avoids reimplementing BCCSP token auth).
// Enroll uses HTTP Basic Auth (no token needed).
type fabricCA struct {
	baseURL     string
	caName      string
	tlsCertPath string
	adminMSPDir string // written by enrollAdmin at startup; read by Register execs
	httpCl      *http.Client
}

type caEnrollBody struct {
	CertificateRequest string `json:"certificate_request"`
}

type caResp[T any] struct {
	Result  T                          `json:"result"`
	Success bool                       `json:"success"`
	Errors  []struct{ Message string } `json:"errors"`
}

type caEnrollResult struct {
	Cert string `json:"Cert"` // base64(PEM)
}

// newFabricCA enrolls the CA bootstrap admin via fabric-ca-client to obtain a
// signing identity, then returns a client ready to register and enroll agents.
func newFabricCA(baseURL, caName, tlsCertPath, adminSecret string) (*fabricCA, error) {
	tlsRaw, err := os.ReadFile(tlsCertPath)
	if err != nil {
		return nil, fmt.Errorf("read CA TLS cert: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(tlsRaw) {
		return nil, fmt.Errorf("no valid certs in CA TLS cert file: %s", tlsCertPath)
	}

	adminMSPDir := "/tmp/ca-admin-msp"
	if err := enrollAdmin(baseURL, caName, tlsCertPath, adminSecret, adminMSPDir); err != nil {
		return nil, fmt.Errorf("enroll CA admin: %w", err)
	}

	return &fabricCA{
		baseURL:     baseURL,
		caName:      caName,
		tlsCertPath: tlsCertPath,
		adminMSPDir: adminMSPDir,
		httpCl: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: pool},
			},
		},
	}, nil
}

// enrollAdmin runs fabric-ca-client enroll to produce a signing MSP at mspDir.
// Called once at startup; the resulting cert/key are reused for all Register calls.
func enrollAdmin(caURL, caName, tlsCert, adminSecret, mspDir string) error {
	enrollURL := strings.Replace(caURL, "https://", "https://admin:"+adminSecret+"@", 1)
	args := []string{
		"enroll",
		"-u", enrollURL,
		"--tls.certfiles", tlsCert,
		"--mspdir", mspDir,
	}
	if caName != "" {
		args = append(args, "--caname", caName)
	}
	cmd := exec.Command("fabric-ca-client", args...)
	cmd.Env = append(os.Environ(), "FABRIC_CA_HOME=/tmp/fca-home")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, truncate(out, 400))
	}
	return nil
}

// Register registers a new client identity with the Fabric CA.
// Custom attrs (role/scope/did/owner) are intentionally omitted — they contain
// colons which fabric-ca-client's attr parser rejects, and they are authoritative
// on the Fabric ledger and wallet, not in CA cert attributes.
func (c *fabricCA) Register(id, secret, _, _, _, _ string) error {
	args := []string{
		"register",
		"--id.name", id,
		"--id.secret", secret,
		"--id.type", "client",
		"--mspdir", c.adminMSPDir,
		"-u", c.baseURL,
		"--tls.certfiles", c.tlsCertPath,
	}
	if c.caName != "" {
		args = append(args, "--caname", c.caName)
	}
	cmd := exec.Command("fabric-ca-client", args...)
	cmd.Env = append(os.Environ(), "FABRIC_CA_HOME=/tmp/fca-home")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("CA register: %w: %s", err, truncate(out, 300))
	}
	return nil
}

// Enroll issues a certificate for the given enrollmentID using HTTP Basic Auth.
// Returns the signed certificate as PEM bytes.
func (c *fabricCA) Enroll(id, secret string, csrPEM []byte) ([]byte, error) {
	raw, err := json.Marshal(caEnrollBody{CertificateRequest: string(csrPEM)})
	if err != nil {
		return nil, err
	}

	req, _ := http.NewRequest(http.MethodPost, c.baseURL+"/api/v1/enroll", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(id, secret)
	if c.caName != "" {
		req.Header.Set("CA-Name", c.caName)
	}

	resp, err := c.httpCl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("CA enroll: %w", err)
	}
	defer resp.Body.Close()
	respRaw, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("CA enroll HTTP %d: %s", resp.StatusCode, truncate(respRaw, 200))
	}
	var out caResp[caEnrollResult]
	if err := json.Unmarshal(respRaw, &out); err != nil {
		return nil, fmt.Errorf("CA enroll parse response: %w", err)
	}
	if !out.Success {
		if len(out.Errors) > 0 {
			return nil, fmt.Errorf("CA enroll: %s", out.Errors[0].Message)
		}
		return nil, fmt.Errorf("CA enroll: unknown error")
	}

	// Cert field is base64(PEM)
	certPEM, err := base64.StdEncoding.DecodeString(out.Result.Cert)
	if err != nil {
		return nil, fmt.Errorf("decode CA enroll cert: %w", err)
	}
	return certPEM, nil
}

// parsePrivateKey handles both SEC1 ("EC PRIVATE KEY") and PKCS#8 ("PRIVATE KEY") PEM blocks.
func parsePrivateKey(pemBytes []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("no PEM block found in key material")
	}
	switch block.Type {
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		s, ok := k.(crypto.Signer)
		if !ok {
			return nil, fmt.Errorf("PKCS8 key does not implement crypto.Signer")
		}
		return s, nil
	default:
		return nil, fmt.Errorf("unsupported PEM block type: %s", block.Type)
	}
}

func truncate(b []byte, max int) string {
	if len(b) > max {
		return string(b[:max]) + "…"
	}
	return string(b)
}

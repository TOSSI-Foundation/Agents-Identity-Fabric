// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
)

type config struct {
	ListenAddr string

	// Provisioner identity — used for Fabric chaincode submissions.
	// Must be present and valid at startup; service refuses to start otherwise.
	ProvisionerCertPath string
	ProvisionerKeyPath  string

	// CA admin identity — enrolled at startup via fabric-ca-client.
	// The bootstrap admin (username "admin", secret CAAdminSecret) has
	// hf.Registrar.Roles:* and is used for all Register calls.
	CAAdminSecret string

	// Fabric CA
	CAURL     string // e.g. https://localhost:7054
	CAName    string
	CATLSCert string // ca-cert.pem (CA:TRUE), used as TLS root for CA connections

	// Fabric peer (gRPC gateway)
	PeerEndpoint string
	PeerTLSCert  string
	MSPID        string
	ChannelName  string

	// Encrypted agent credential wallet
	WalletDir        string
	WalletPassphrase string // required; never logged

	// Control-plane mTLS. When TLSCertPath/TLSKeyPath/ClientCAPath are all set,
	// the API listener requires a client certificate issued by ClientCAPath whose
	// Subject CN is in AllowedClientCNs. When unset, the service listens over plain
	// HTTP (development on a trusted loopback only). Setting some-but-not-all, or
	// enabling mTLS with an empty allowlist, is a fatal startup error.
	TLSCertPath      string
	TLSKeyPath       string
	ClientCAPath     string
	AllowedClientCNs string // comma-separated Subject CommonName allowlist

	// Per-endpoint control-plane authorization. Each is a comma-separated Subject
	// CN allowlist. The CN pin in mtls.go answers "is this the control plane?";
	// these answer "may this control-plane identity do THIS?". Revocation is
	// separated from the additive operations because it is the fleet-wide kill
	// switch: registering an agent still leaves it bounded by the ledger and the
	// policy, revoking one withdraws authority outright.
	//
	// FAIL-CLOSED: setting either requires mTLS. Over plain HTTP there is no CN to
	// authorize against, so roles + no mTLS is a startup error, never a bypass.
	WriteCNs  string // POST /agents, POST /delegations, POST /agents/{id}/delegations
	RevokeCNs string // POST /agents/{id}/revoke
}

func loadConfig() (*config, error) {
	c := &config{
		ListenAddr: env("LISTEN_ADDR", ":8080"),

		ProvisionerCertPath: env("PROVISIONER_CERT_PATH", "keystore/provisioner-cert.pem"),
		ProvisionerKeyPath:  env("PROVISIONER_KEY_PATH", "keystore/provisioner-key.pem"),

		CAAdminSecret: env("CA_ADMIN_SECRET", "adminpw"), // dev default; must equal the SecurityOrg CA bootstrap password

		CAURL:     env("CA_URL", "https://localhost:7054"),
		CAName:    env("CA_NAME", "ca-securityorg"),
		CATLSCert: env("CA_TLS_CERT", "../network/organizations/fabric-ca/securityorg/ca-cert.pem"),

		PeerEndpoint: env("PEER_ENDPOINT", "localhost:7051"),
		PeerTLSCert: env("PEER_TLS_CERT",
			"../network/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt"),
		MSPID:       env("MSP_ID", "SecurityOrgMSP"),
		ChannelName: env("CHANNEL_NAME", "agent-trust-channel"),

		WalletDir:        env("WALLET_DIR", "keystore/agents"),
		WalletPassphrase: os.Getenv("WALLET_PASSPHRASE"), // required; changing it makes existing wallet files unreadable

		TLSCertPath:      os.Getenv("IDENTITY_TLS_CERT"),
		TLSKeyPath:       os.Getenv("IDENTITY_TLS_KEY"),
		ClientCAPath:     os.Getenv("IDENTITY_CLIENT_CA"),
		AllowedClientCNs: os.Getenv("IDENTITY_ALLOWED_CLIENT_CNS"),

		WriteCNs:  os.Getenv("IDENTITY_WRITE_CNS"),  // comma-separated; each CN must also be in IDENTITY_ALLOWED_CLIENT_CNS
		RevokeCNs: os.Getenv("IDENTITY_REVOKE_CNS"), // same rule; unset disables the role check for revoke
	}

	// mTLS is all-or-nothing: partial material is a misconfiguration that would
	// otherwise silently downgrade the control plane to plain HTTP.
	tlsSet := 0
	for _, v := range []string{c.TLSCertPath, c.TLSKeyPath, c.ClientCAPath} {
		if v != "" {
			tlsSet++
		}
	}
	if tlsSet != 0 && tlsSet != 3 {
		return nil, fmt.Errorf("IDENTITY_TLS_CERT, IDENTITY_TLS_KEY, and IDENTITY_CLIENT_CA must be set together (got %d of 3)", tlsSet)
	}

	// FAIL-CLOSED: per-endpoint roles are authorized against the client certificate
	// CN, which only exists under mTLS. Starting with roles configured and no mTLS
	// would present as "authorization is on" while every request arrived with no
	// identity to check — the exact silent downgrade the block above refuses.
	if (c.WriteCNs != "" || c.RevokeCNs != "") && tlsSet != 3 {
		return nil, fmt.Errorf("IDENTITY_WRITE_CNS/IDENTITY_REVOKE_CNS require control-plane mTLS; there is no client identity to authorize over plain HTTP")
	}

	// FAIL-CLOSED: a role set to something that names no CN at all. requireCN reads
	// an empty allowlist as "role not configured" and returns the handler unwrapped,
	// so " " or "," would read as authorization-on to the operator and be
	// authorization-off in the router — the worst of the three states, because it is
	// silent. serverTLSConfig refuses the identical footgun for
	// IDENTITY_ALLOWED_CLIENT_CNS (mtls.go); refuse it here for the same reason.
	// Leaving a role unset is how you disable it.
	if (c.WriteCNs != "" && len(allowedClientCNs(c.WriteCNs)) == 0) ||
		(c.RevokeCNs != "" && len(allowedClientCNs(c.RevokeCNs)) == 0) {
		return nil, fmt.Errorf("IDENTITY_WRITE_CNS/IDENTITY_REVOKE_CNS must name at least one Common Name when set; leave a role unset to disable it")
	}

	if c.WalletPassphrase == "" {
		return nil, fmt.Errorf("WALLET_PASSPHRASE env var is required")
	}

	return c, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

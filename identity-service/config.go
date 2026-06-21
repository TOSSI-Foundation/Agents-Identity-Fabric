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
}

func loadConfig() (*config, error) {
	c := &config{
		ListenAddr: env("LISTEN_ADDR", ":8080"),

		ProvisionerCertPath: env("PROVISIONER_CERT_PATH", "keystore/provisioner-cert.pem"),
		ProvisionerKeyPath:  env("PROVISIONER_KEY_PATH", "keystore/provisioner-key.pem"),

		CAAdminSecret: env("CA_ADMIN_SECRET", "adminpw"),

		CAURL:     env("CA_URL", "https://localhost:7054"),
		CAName:    env("CA_NAME", "ca-securityorg"),
		CATLSCert: env("CA_TLS_CERT", "../network/organizations/fabric-ca/securityorg/ca-cert.pem"),

		PeerEndpoint: env("PEER_ENDPOINT", "localhost:7051"),
		PeerTLSCert: env("PEER_TLS_CERT",
			"../network/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt"),
		MSPID:       env("MSP_ID", "SecurityOrgMSP"),
		ChannelName: env("CHANNEL_NAME", "agent-trust-channel"),

		WalletDir:        env("WALLET_DIR", "keystore/agents"),
		WalletPassphrase: os.Getenv("WALLET_PASSPHRASE"),

		TLSCertPath:      os.Getenv("IDENTITY_TLS_CERT"),
		TLSKeyPath:       os.Getenv("IDENTITY_TLS_KEY"),
		ClientCAPath:     os.Getenv("IDENTITY_CLIENT_CA"),
		AllowedClientCNs: os.Getenv("IDENTITY_ALLOWED_CLIENT_CNS"),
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

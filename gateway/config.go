// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// config holds all runtime configuration for the trust gateway.
// Values are loaded from environment variables with sane defaults for local dev.
type config struct {
	// HTTP listener
	ListenAddr string // default :9090

	// Metrics listener — plain HTTP, separate from ListenAddr because the main
	// listener requires a client X.509 cert (mTLS) and Prometheus has none.
	// Optional: metrics are operational telemetry, not part of the trust model.
	MetricsAddr string // default :9091

	// Downstream MCP server to proxy allowed requests to
	DownstreamURL string // default http://localhost:8181

	// Optional per-tool routing table (action -> backend URL). Empty = every
	// action proxies to DownstreamURL, unchanged from before this existed.
	ToolRoutesPath string

	// Fabric CA root cert — used as mTLS trust anchor for client cert verification
	FabricCARootCert string

	// Fabric Gateway identity — provisioner cert+key for chaincode queries
	ProvisionerCertPath string
	ProvisionerKeyPath  string

	// Fabric peer gRPC endpoint
	PeerEndpoint string
	PeerTLSCert  string
	MSPID        string
	ChannelName  string

	// Keycloak OAuth AS
	KeycloakURL          string
	KeycloakRealm        string
	KeycloakClientID     string // gateway's own client ID for introspection auth
	KeycloakClientSecret string // required, no default: KEYCLOAK_GATEWAY_SECRET from gateway/.env

	// OPA policy bundle directory
	OPABundlePath string

	// Cache + timing
	HLFCacheTTL        time.Duration // ledger answer reuse; adds up to this much to revocation delay
	DPoPMaxAge         time.Duration // RFC 9449 proof freshness window
	MaxDelegationDepth int           // compiled in, no env var; see the value in loadConfig

	// MaxBodyBytes caps how much of a request body is buffered for parameter-level
	// authorization. A body over the cap is REJECTED, not truncated — evaluating a
	// policy against half a JSON document would be worse than refusing it, and
	// truncation is exactly how a parameter constraint gets silently bypassed.
	MaxBodyBytes int64

	// Downstream mTLS: client credentials the gateway presents to the MCP tool
	// server, and the CA it trusts for the server's certificate. When set, the
	// gateway proxies over mutual TLS, which is what makes "the MCP server accepts
	// connections only from the gateway" an enforced property rather than a
	// deployment assumption (docs/THREAT_MODEL.md §3).
	DownstreamClientCert string
	DownstreamClientKey  string
	DownstreamCA         string

	// Trust anchor selection — which backend answers "is this agent still
	// authorized, and what does its delegation grant?". "fabric" is the multi-org
	// ordered ledger; "polled" is the single-trusted-service baseline every
	// competing system uses. Both implement fabricChecker, so the rest of the
	// pipeline is identical and a measured difference is attributable to the
	// backend rather than to the policy path. See polledanchor.go.
	TrustAnchor            string
	RevocationServiceURL   string
	RevocationPollInterval time.Duration
	RevocationMaxStaleness time.Duration
}

// loadConfig reads all config from environment variables.
// Hard-fails if any required field is missing.
func loadConfig() (*config, error) {
	c := &config{
		ListenAddr:     env("LISTEN_ADDR", ":9090"),
		MetricsAddr:    env("METRICS_ADDR", ":9091"),
		DownstreamURL:  env("DOWNSTREAM_URL", "http://localhost:8181"),
		ToolRoutesPath: env("TOOL_ROUTES_PATH", ""),

		FabricCARootCert: env("FABRIC_CA_ROOT_CERT",
			"../network/organizations/fabric-ca/securityorg/ca-cert.pem"),

		ProvisionerCertPath: env("PROVISIONER_CERT_PATH",
			"../identity-service/keystore/provisioner-cert.pem"),
		ProvisionerKeyPath: env("PROVISIONER_KEY_PATH",
			"../identity-service/keystore/provisioner-key.pem"),

		PeerEndpoint: env("PEER_ENDPOINT", "localhost:7051"),
		PeerTLSCert: env("PEER_TLS_CERT",
			"../network/organizations/peerOrganizations/securityorg.example.com/peers/peer0.securityorg.example.com/tls/ca.crt"),
		MSPID:       env("MSP_ID", "SecurityOrgMSP"),
		ChannelName: env("CHANNEL_NAME", "agent-trust-channel"),

		KeycloakURL:          env("KEYCLOAK_URL", "http://localhost:8080"),
		KeycloakRealm:        env("KEYCLOAK_REALM", "agent-identity"),
		KeycloakClientID:     env("KEYCLOAK_CLIENT_ID", "gateway-introspect"),
		KeycloakClientSecret: os.Getenv("KEYCLOAK_GATEWAY_SECRET"),

		OPABundlePath: env("OPA_BUNDLE_PATH", "../policy"),

		// HLF_CACHE_TTL (passed through from the root .env by docker-compose.yml)
		// sets how long a ledger answer is reused. 0s queries the ledger on every
		// request; a longer TTL lowers ledger load and lengthens revocation delay.
		HLFCacheTTL:        envDuration("HLF_CACHE_TTL", 25*time.Second),
		DPoPMaxAge:         envDuration("DPOP_MAX_AGE", 60*time.Second),
		MaxDelegationDepth: 3,       // longest chain accepted. To raise it: edit, rebuild the gateway, and mint root edges with max_delegation_depth >= the new value
		MaxBodyBytes:       1 << 20, // 1 MiB; a larger body is refused with 400 before policy runs

		// Empty here (plain proxying); docker-compose.yml sets them to the provisioner
		// cert and key and mcp-demo's self-signed cert. The tool server pins the CN.
		DownstreamClientCert: env("DOWNSTREAM_CLIENT_CERT", ""),
		DownstreamClientKey:  env("DOWNSTREAM_CLIENT_KEY", ""),
		DownstreamCA:         env("DOWNSTREAM_CA", ""),

		TrustAnchor:          env("TRUST_ANCHOR", "fabric"),
		RevocationServiceURL: env("REVOCATION_SERVICE_URL", "http://revocation-service:8183"),
		// TRUST_ANCHOR=polled only: how often cmd/revocation-service is pulled, and how
		// old the last good snapshot may be before every request is denied.
		RevocationPollInterval: envDuration("REVOCATION_POLL_INTERVAL", 5*time.Second),
		RevocationMaxStaleness: envDuration("REVOCATION_MAX_STALENESS", 30*time.Second),
	}

	// FAIL-CLOSED: an unrecognised backend name is a startup error, never a silent
	// fallback. A typo in a sweep script must not produce a full set of results
	// quietly attributed to the wrong backend.
	if c.TrustAnchor != "fabric" && c.TrustAnchor != "polled" {
		return nil, fmt.Errorf("TRUST_ANCHOR must be \"fabric\" or \"polled\", got %q", c.TrustAnchor)
	}

	if c.KeycloakClientSecret == "" {
		return nil, fmt.Errorf("KEYCLOAK_GATEWAY_SECRET env var is required")
	}

	// Token introspection sends the gateway's client secret (HTTP Basic) and the
	// agent's access token to Keycloak. Over plain HTTP that is cleartext. We
	// deliberately ALLOW http:// only when KEYCLOAK_URL points at an internal
	// target (loopback, a bare docker service name, or a private IP) — the MVP
	// runs Keycloak on the internal docker network. We REFUSE to start if it is
	// http:// to a host that looks externally reachable, so a misconfiguration
	// can't silently leak the secret to the public internet.
	if err := validateIntrospectionURL(c.KeycloakURL); err != nil {
		return nil, err
	}

	return c, nil
}

// validateIntrospectionURL enforces TLS for the Keycloak introspection endpoint
// unless the target is plainly internal. https is always fine. http is allowed only
// for loopback, single-label hostnames (docker service names like "keycloak"), and
// RFC1918/ULA private addresses. Any other http host is rejected at startup.
func validateIntrospectionURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("KEYCLOAK_URL is not a valid URL: %w", err)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme != "http" {
		return fmt.Errorf("KEYCLOAK_URL must be http or https, got %q", u.Scheme)
	}

	host := u.Hostname()
	if isInternalHost(host) {
		return nil
	}
	return fmt.Errorf("KEYCLOAK_URL uses http:// with non-internal host %q — token introspection would send the gateway client secret in cleartext; use https:// for an externally reachable Keycloak", host)
}

// isInternalHost reports whether host is a loopback address, a single-label
// hostname (e.g. a docker-compose service name), or a private/ULA IP.
func isInternalHost(host string) bool {
	if host == "" || host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	// Bare single-label name with no dots → internal service name (e.g. "keycloak").
	return !strings.Contains(host, ".")
}

// env returns the value of the environment variable named key, or def if not set.
func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envDuration parses a Go duration string (e.g. "5s", "250ms") from the environment.
// An unset variable uses def. An UNPARSEABLE value also uses def and warns rather
// than failing startup: these knobs exist for experiment sweeps, and a typo in a
// sweep script should not take the gateway down. Note "0s" is a valid, meaningful
// value (no caching) and is distinct from unset.
func envDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		slog.Warn("ignoring unparseable duration env var", "key", key, "value", v, "default", def)
		return def
	}
	return d
}

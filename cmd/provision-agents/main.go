// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// provision-agents: reads agent manifests and provisions each agent through
// the full identity pipeline: Fabric CA X.509 cert + Keycloak OAuth2 client.
// Writes agent.crt, agent.key (0600), agent.env, agent.json to
// agents/provisioned/<name>/ for each successfully provisioned agent.
//
// Usage (make provision runs this through scripts/provision.sh, which also exports
// AIF_IDENTITY_URL, AIF_IDENTITY_CLIENT_CERT, AIF_IDENTITY_CLIENT_KEY and
// AIF_IDENTITY_CA for the identity-service mTLS client):
//
//	cd cmd/provision-agents && go run . --root "$(git rev-parse --show-toplevel)" [flags]
//
// Flags:
//
//	--agents-dir    directory containing *.yaml manifests  (default: "agents/")
//	--reprovision   revoke + recreate agents that already exist
//	--root          repo root for resolving relative paths  (default: ".")
//	--tool-endpoints path to tool-endpoints.yaml           (default: "cmd/provision-agents/tool-endpoints.yaml")
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ─── Colours ─────────────────────────────────────────────────────────────────

const (
	cReset  = "\033[0m"
	cBold   = "\033[1m"
	cDim    = "\033[2m"
	cRed    = "\033[0;31m"
	cGreen  = "\033[0;32m"
	cYellow = "\033[1;33m"
	cBlue   = "\033[0;34m"
	cCyan   = "\033[0;36m"
)

// ─── Manifest ────────────────────────────────────────────────────────────────

// Manifest describes an agent to provision. See docs/AGENT_MANIFEST.md.
type Manifest struct {
	Name                   string              `yaml:"name"`
	DisplayName            string              `yaml:"display_name"`
	Provider               string              `yaml:"provider"`
	Model                  string              `yaml:"model"`
	Scope                  []string            `yaml:"scope"`
	Tools                  []string            `yaml:"tools"`
	MaxDelegationDepth     int                 `yaml:"max_delegation_depth"`
	DelegationExpiresHours int                 `yaml:"delegation_expires_hours"`
	Owner                  string              `yaml:"owner"`
	Tags                   []map[string]string `yaml:"tags"`
	Source                 string              `yaml:"source"`
}

// ─── Tool endpoints ───────────────────────────────────────────────────────────

type ToolEndpoint struct {
	Method      string `yaml:"method"`
	URL         string `yaml:"url"`
	Description string `yaml:"description"`
}

type ToolConfig struct {
	GatewayBaseURL string                  `yaml:"gateway_base_url"`
	Tools          map[string]ToolEndpoint `yaml:"tools"`
}

// ─── Identity service ─────────────────────────────────────────────────────────

type identityResp struct {
	AgentID string `json:"agent_id"`
	DID     string `json:"did"`
	Cert    string `json:"cert"`
	Key     string `json:"key"` // returned exactly once — write immediately, never log
}

type agentRecord struct {
	DID    string `json:"did"`
	Status string `json:"status"`
}

// ─── Keycloak Admin API ───────────────────────────────────────────────────────

type kcTokenResp struct {
	AccessToken string `json:"access_token"`
}

type kcScope struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type kcClientObj struct {
	ID       string `json:"id"`
	ClientID string `json:"clientId"`
}

type kcSecretResp struct {
	Value string `json:"value"` // never log
}

// ─── Provisioned record (agent.json) ─────────────────────────────────────────

type provRecord struct {
	Name                   string   `json:"name"`
	DisplayName            string   `json:"display_name"`
	AgentID                string   `json:"agent_id"`
	DID                    string   `json:"did"`
	Provider               string   `json:"provider"`
	Scope                  []string `json:"scope"`
	Owner                  string   `json:"owner"`
	MaxDelegationDepth     int      `json:"max_delegation_depth"`
	DelegationExpiresHours int      `json:"delegation_expires_hours"`
	KeycloakClientID       string   `json:"keycloak_client_id"`
	ProvisionedAt          string   `json:"provisioned_at"`
}

// ─── App config ───────────────────────────────────────────────────────────────

type appConfig struct {
	AgentsDir         string
	Reprovision       bool
	RootDir           string
	ToolEndpointsPath string
	IdentitySvcURL    string
	KeycloakURL       string
	Realm             string
	AdminUser         string
	AdminPassword     string // never print
}

// ─── Banner ───────────────────────────────────────────────────────────────────

func printBanner() {
	fmt.Printf("\n")
	fmt.Printf("%s%s  ╔═══════════════════════════════════════════════════════════════╗%s\n", cBold, cCyan, cReset)
	fmt.Printf("%s%s  ║                                                               ║%s\n", cBold, cCyan, cReset)
	fmt.Printf("%s%s  ║%s%s    A G E N T   I D E N T I T Y   F A B R I C               %s%s%s║%s\n", cBold, cCyan, cReset, cBold, cReset, cBold, cCyan, cReset)
	fmt.Printf("%s%s  ║%s%s    Cryptographic Trust Layer for AI Agents                  %s%s%s║%s\n", cBold, cCyan, cReset, cDim, cReset, cBold, cCyan, cReset)
	fmt.Printf("%s%s  ║                                                               ║%s\n", cBold, cCyan, cReset)
	fmt.Printf("%s%s  ╚═══════════════════════════════════════════════════════════════╝%s\n", cBold, cCyan, cReset)
	fmt.Printf("\n")
	fmt.Printf("  %s[PROVISION-AGENTS]%s  Reading manifests and provisioning identities.\n\n", cBlue, cReset)
}

// ─── Config loading ───────────────────────────────────────────────────────────

func parseFlagsAndConfig() (appConfig, error) {
	agentsDir := flag.String("agents-dir", "agents/", "directory containing *.yaml manifests")
	reprovision := flag.Bool("reprovision", false, "revoke and recreate already-active agents")
	root := flag.String("root", ".", "repo root for resolving relative paths")
	toolEndpoints := flag.String("tool-endpoints", "cmd/provision-agents/tool-endpoints.yaml", "path to tool-endpoints.yaml")
	flag.Parse()

	envPath := filepath.Join(*root, "oauth", ".env")
	env, err := readEnvFile(envPath)
	if err != nil {
		return appConfig{}, fmt.Errorf("cannot read %s: %w\n  Run 'make setup' or 'bash scripts/configure-secrets.sh' first.", envPath, err)
	}

	adminUser := env["KEYCLOAK_ADMIN"]
	if adminUser == "" {
		adminUser = "admin"
	}
	adminPass := env["KEYCLOAK_ADMIN_PASSWORD"]
	if adminPass == "" {
		return appConfig{}, fmt.Errorf("KEYCLOAK_ADMIN_PASSWORD not set in %s\n  Run 'bash scripts/configure-secrets.sh' to configure secrets.", envPath)
	}

	return appConfig{
		AgentsDir:         filepath.Join(*root, *agentsDir),
		Reprovision:       *reprovision,
		RootDir:           *root,
		ToolEndpointsPath: filepath.Join(*root, *toolEndpoints),
		IdentitySvcURL:    identityBaseURL(),
		KeycloakURL:       "http://localhost:8080",
		Realm:             "agent-identity",
		AdminUser:         adminUser,
		AdminPassword:     adminPass, // never print this
	}, nil
}

func readEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			continue
		}
		val := line[idx+1:]
		// Strip a matching outer pair of single or double quotes (common in .env files
		// written by tooling). Unmatched or inner quotes are left as-is.
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		result[line[:idx]] = val
	}
	return result, nil
}

// ─── Manifest loading ─────────────────────────────────────────────────────────

func loadManifest(path, root string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("YAML parse error: %w", err)
	}
	// If source is set, load name/display_name from the source file's frontmatter.
	if m.Source != "" {
		srcPath := filepath.Join(root, m.Source)
		if fm, ferr := parseFrontmatter(srcPath); ferr == nil {
			if m.Name == "" {
				m.Name = fm["name"]
			}
			if m.DisplayName == "" {
				m.DisplayName = fm["description"]
			}
		}
		// Non-fatal if source file is missing — continue with manifest values.
	}
	if m.DisplayName == "" {
		m.DisplayName = m.Name
	}
	return &m, nil
}

func parseFrontmatter(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content := string(data)
	if !strings.HasPrefix(content, "---") {
		return nil, fmt.Errorf("no frontmatter found")
	}
	rest := content[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil, fmt.Errorf("no closing frontmatter delimiter")
	}
	block := rest[:end]
	var fm map[string]string
	if err := yaml.Unmarshal([]byte(block), &fm); err != nil {
		return nil, err
	}
	return fm, nil
}

func validateManifest(m *Manifest, path string) []string {
	var errs []string
	if m.Name == "" {
		errs = append(errs, "name is required")
	}
	if len(m.Scope) == 0 {
		errs = append(errs, "scope must contain at least one value")
	}
	if m.Owner == "" {
		errs = append(errs, "owner is required")
	}
	for _, s := range m.Scope {
		if strings.Contains(s, ":") {
			errs = append(errs, fmt.Sprintf("scope %q uses colon notation — use underscore (e.g. %q)", s, strings.ReplaceAll(s, ":", "_")))
		}
	}
	return errs
}

// ─── Health check ─────────────────────────────────────────────────────────────

func checkHealth(cfg appConfig) error {
	code, body, err := doReq("GET", cfg.IdentitySvcURL+"/health", "", nil, "")
	if err != nil {
		return fmt.Errorf("identity service unreachable at %s\n  Is the stack up? Run 'make up' first.", cfg.IdentitySvcURL)
	}
	if code != 200 {
		if strings.Contains(string(body), "HTTP request to an HTTPS server") {
			return fmt.Errorf("identity service at %s requires TLS, but was contacted over plain HTTP\n  Set all three of AIF_IDENTITY_CLIENT_CERT, AIF_IDENTITY_CLIENT_KEY and AIF_IDENTITY_CA\n  (see identity-service/tls/) — setting the cert alone also switches the default URL to https://localhost:8082.", cfg.IdentitySvcURL)
		}
		return fmt.Errorf("identity service returned HTTP %d — expected 200", code)
	}

	code, _, err = doReq("GET", cfg.KeycloakURL+"/realms/"+cfg.Realm, "", nil, "")
	if err != nil {
		return fmt.Errorf("Keycloak unreachable at %s\n  Is the stack up? Run 'make up' first.", cfg.KeycloakURL)
	}
	if code != 200 {
		return fmt.Errorf("Keycloak realm %q returned HTTP %d — expected 200", cfg.Realm, code)
	}
	return nil
}

// ─── Keycloak Admin API ───────────────────────────────────────────────────────

func getAdminToken(cfg appConfig) (string, error) {
	form := url.Values{
		"grant_type": {"password"},
		"client_id":  {"admin-cli"},
		"username":   {cfg.AdminUser},
		"password":   {cfg.AdminPassword}, // never logged
	}
	resp, err := http.PostForm(cfg.KeycloakURL+"/realms/master/protocol/openid-connect/token", form)
	if err != nil {
		return "", fmt.Errorf("Keycloak token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read Keycloak token response body: %w", err)
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("Keycloak admin auth returned HTTP %d (check KEYCLOAK_ADMIN_PASSWORD)", resp.StatusCode)
	}
	var tok kcTokenResp
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", fmt.Errorf("cannot parse Keycloak token response: %w", err)
	}
	return tok.AccessToken, nil
}

var kcToken string

func kcReq(cfg appConfig, method, rawURL string, body []byte, contentType string) (int, []byte, error) {
	send := func() (int, []byte, error) {
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(body)
		}
		return doReq(method, rawURL, kcToken, r, contentType)
	}
	code, data, err := send()
	if err != nil || code != http.StatusUnauthorized {
		return code, data, err
	}
	if kcToken, err = getAdminToken(cfg); err != nil {
		return 0, nil, fmt.Errorf("Keycloak admin token expired mid-run and could not be refreshed: %w", err)
	}
	return send()
}

func kcJSONReq(cfg appConfig, method, rawURL string, body interface{}) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, fmt.Errorf("marshal request: %w", err)
	}
	return kcReq(cfg, method, rawURL, b, "application/json")
}

func listKcScopes(cfg appConfig) ([]kcScope, error) {
	_, body, err := kcReq(cfg, "GET", cfg.KeycloakURL+"/admin/realms/"+cfg.Realm+"/client-scopes", nil, "")
	if err != nil {
		return nil, err
	}
	var scopes []kcScope
	if err := json.Unmarshal(body, &scopes); err != nil {
		return nil, fmt.Errorf("cannot parse scope list: %w", err)
	}
	return scopes, nil
}

func createKcScope(cfg appConfig, name string) (string, error) {
	payload := map[string]interface{}{
		"name":     name,
		"protocol": "openid-connect",
		"attributes": map[string]string{
			"include.in.token.scope": "true",
		},
	}
	code, _, err := kcJSONReq(cfg, "POST", cfg.KeycloakURL+"/admin/realms/"+cfg.Realm+"/client-scopes", payload)
	if err != nil {
		return "", err
	}
	// Keycloak returns the created scope ID in the Location header, but doJSONReq
	// doesn't expose it. Re-fetch the scope list and find by name.
	if code != 201 {
		return "", fmt.Errorf("create scope %q returned HTTP %d", name, code)
	}
	// Re-list to get the new ID.
	scopes, err := listKcScopes(cfg)
	if err != nil {
		return "", err
	}
	for _, s := range scopes {
		if s.Name == name {
			return s.ID, nil
		}
	}
	return "", fmt.Errorf("scope %q not found after creation", name)
}

func ensureKcScope(cfg appConfig, name string, existing []kcScope) (string, error) {
	for _, s := range existing {
		if s.Name == name {
			return s.ID, nil
		}
	}
	return createKcScope(cfg, name)
}

func findKcClient(cfg appConfig, clientID string) (string, error) {
	endpoint := cfg.KeycloakURL + "/admin/realms/" + cfg.Realm + "/clients?clientId=" + url.QueryEscape(clientID)
	_, body, err := kcReq(cfg, "GET", endpoint, nil, "")
	if err != nil {
		return "", err
	}
	var clients []kcClientObj
	if err := json.Unmarshal(body, &clients); err != nil {
		return "", fmt.Errorf("cannot parse client list: %w", err)
	}
	for _, c := range clients {
		if c.ClientID == clientID {
			return c.ID, nil
		}
	}
	return "", nil
}

func deleteKcClient(cfg appConfig, uuid string) error {
	code, _, err := kcReq(cfg, "DELETE", cfg.KeycloakURL+"/admin/realms/"+cfg.Realm+"/clients/"+uuid, nil, "")
	if err != nil {
		return err
	}
	if code != 204 {
		return fmt.Errorf("delete client returned HTTP %d", code)
	}
	return nil
}

// createKcClient creates the Keycloak OAuth2 client for the agent.
// Returns the internal Keycloak UUID. If the client already exists, returns
// its existing UUID without error (idempotent).
func createKcClient(cfg appConfig, m *Manifest) (string, bool, error) {
	payload := map[string]interface{}{
		"clientId":                  m.Name,
		"name":                      m.DisplayName,
		"enabled":                   true,
		"serviceAccountsEnabled":    true,
		"publicClient":              false,
		"standardFlowEnabled":       false,
		"implicitFlowEnabled":       false,
		"directAccessGrantsEnabled": false,
		"protocol":                  "openid-connect",
		"fullScopeAllowed":          false,
		"attributes": map[string]string{
			"dpop_bound_access_tokens": "true",
		},
	}
	code, _, err := kcJSONReq(cfg, "POST", cfg.KeycloakURL+"/admin/realms/"+cfg.Realm+"/clients", payload)
	if err != nil {
		return "", false, err
	}
	if code == 201 {
		// Newly created — find UUID by listing.
		uuid, err := findKcClient(cfg, m.Name)
		if err != nil || uuid == "" {
			return "", false, fmt.Errorf("client %q created but UUID not found: %v", m.Name, err)
		}
		return uuid, true, nil
	}
	if code == 409 {
		// Already exists — reuse.
		uuid, err := findKcClient(cfg, m.Name)
		if err != nil || uuid == "" {
			return "", false, fmt.Errorf("client %q exists but UUID not found: %v", m.Name, err)
		}
		return uuid, false, nil
	}
	return "", false, fmt.Errorf("create Keycloak client returned HTTP %d", code)
}

func addAudienceMapper(cfg appConfig, clientUUID string) error {
	payload := map[string]interface{}{
		"name":           "gateway-audience",
		"protocol":       "openid-connect",
		"protocolMapper": "oidc-audience-mapper",
		"config": map[string]string{
			"included.client.audience": "gateway-introspect",
			"id.token.claim":           "false",
			"access.token.claim":       "true",
		},
	}
	endpoint := cfg.KeycloakURL + "/admin/realms/" + cfg.Realm + "/clients/" + clientUUID + "/protocol-mappers/models"
	code, _, err := kcJSONReq(cfg, "POST", endpoint, payload)
	if err != nil {
		return err
	}
	if code == 201 || code == 409 {
		return nil // created or already exists
	}
	return fmt.Errorf("add audience mapper returned HTTP %d", code)
}

func assignScopeToClient(cfg appConfig, clientUUID, scopeID string) error {
	endpoint := cfg.KeycloakURL + "/admin/realms/" + cfg.Realm + "/clients/" + clientUUID + "/optional-client-scopes/" + scopeID
	code, _, err := kcReq(cfg, "PUT", endpoint, nil, "")
	if err != nil {
		return err
	}
	if code == 204 {
		return nil
	}
	return fmt.Errorf("assign scope returned HTTP %d", code)
}

func getKcClientSecret(cfg appConfig, clientUUID string) (string, error) {
	endpoint := cfg.KeycloakURL + "/admin/realms/" + cfg.Realm + "/clients/" + clientUUID + "/client-secret"
	_, body, err := kcReq(cfg, "GET", endpoint, nil, "")
	if err != nil {
		return "", err
	}
	var sec kcSecretResp
	if err := json.Unmarshal(body, &sec); err != nil {
		return "", fmt.Errorf("cannot parse client secret response: %w", err)
	}
	if sec.Value == "" {
		return "", fmt.Errorf("Keycloak returned empty client secret for client UUID %s", clientUUID)
	}
	return sec.Value, nil // never log this value
}

// ─── Identity service ─────────────────────────────────────────────────────────

func callIdentityService(cfg appConfig, m *Manifest) (*identityResp, error) {
	payload := map[string]string{
		"role":  m.Name,
		"scope": strings.Join(m.Scope, " "),
		"owner": m.Owner,
	}
	code, body, err := doJSONReq("POST", cfg.IdentitySvcURL+"/agents", "", payload)
	if err != nil {
		return nil, fmt.Errorf("identity service POST /agents failed: %w", err)
	}
	if code != 201 {
		return nil, fmt.Errorf("identity service returned HTTP %d: %s", code, strings.TrimSpace(string(body)))
	}
	var resp identityResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("cannot parse identity response: %w", err)
	}
	if resp.AgentID == "" || resp.Key == "" {
		return nil, fmt.Errorf("identity service response missing agent_id or key")
	}
	return &resp, nil
}

// recordDelegation returns the depth the ledger derived for this edge (no
// longer a caller-supplied value — see delegationchain.RecordDelegation).
func recordDelegation(cfg appConfig, did, owner string, maxDepth int, scope, expiresAt string) (int, error) {
	payload := map[string]interface{}{
		"agent_did":     did,
		"from_identity": owner,
		"scope":         scope,
		"max_depth":     maxDepth,
		"expires_at":    expiresAt,
	}
	code, body, err := doJSONReq("POST", cfg.IdentitySvcURL+"/delegations", "", payload)
	if err != nil {
		return 0, fmt.Errorf("POST /delegations failed: %w", err)
	}
	if code != 201 {
		return 0, fmt.Errorf("POST /delegations returned HTTP %d: %s", code, strings.TrimSpace(string(body)))
	}
	var resp struct {
		Depth int `json:"depth"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("cannot parse delegation response: %w", err)
	}
	return resp.Depth, nil
}

func revokeIdentityAgent(cfg appConfig, agentID string) error {
	payload := map[string]string{"reason": "reprovisioned"}
	code, body, err := doJSONReq("POST", cfg.IdentitySvcURL+"/agents/"+agentID+"/revoke", "", payload)
	if err != nil {
		return err
	}
	if code != 204 {
		return fmt.Errorf("revoke returned HTTP %d: %s", code, strings.TrimSpace(string(body)))
	}
	return nil
}

// checkAgentStatus returns "active", "revoked", "notfound", or "error".
// "error" is returned on network failure or an unexpected HTTP status (not 200/404),
// indicating the identity service is unreachable or misbehaving. Callers must treat
// "error" as an abort condition — do not re-provision on service error (fail-closed).
func checkAgentStatus(cfg appConfig, agentID string) string {
	code, body, err := doReq("GET", cfg.IdentitySvcURL+"/agents/"+agentID, "", nil, "")
	if err != nil {
		return "error"
	}
	if code == 404 {
		return "notfound"
	}
	if code != 200 {
		return "error"
	}
	var rec agentRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return "error"
	}
	return rec.Status
}

// ─── Provisioned record ───────────────────────────────────────────────────────

func loadProvRecord(dir string) (*provRecord, error) {
	data, err := os.ReadFile(filepath.Join(dir, "agent.json"))
	if err != nil {
		return nil, err // not provisioned yet
	}
	var rec provRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// ─── Output file writing ──────────────────────────────────────────────────────

func writeOutputFiles(dir string, m *Manifest, idResp *identityResp, secret, rootDir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("cannot create output directory: %w", err)
	}

	// agent.crt — PEM certificate (readable by the process owner)
	if err := os.WriteFile(filepath.Join(dir, "agent.crt"), []byte(idResp.Cert), 0644); err != nil {
		return fmt.Errorf("write agent.crt: %w", err)
	}

	// agent.key — PEM private key (0600, agent process owner only)
	keyPath := filepath.Join(dir, "agent.key")
	if err := os.WriteFile(keyPath, []byte(idResp.Key), 0600); err != nil {
		return fmt.Errorf("write agent.key: %w", err)
	}
	// Immediately verify permissions — fail loudly if wrong.
	info, err := os.Stat(keyPath)
	if err != nil {
		return fmt.Errorf("stat agent.key after write: %w", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		return fmt.Errorf("SECURITY: agent.key has permissions %o (expected 0600) — aborting", perm)
	}

	// agent.env — shell-sourceable credentials (0600)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve absolute path: %w", err)
	}
	envContent := fmt.Sprintf(
		"AGENT_CLIENT_ID=%s\n"+
			"AGENT_CLIENT_SECRET=%s\n"+ // secret, never print in logs
			"KEYCLOAK_TOKEN_URL=%s\n"+
			"IDENTITY_SERVICE_URL=%s\n"+
			"AGENT_DID=%s\n"+
			// Quoted: the scope list contains spaces and paths may too, and
			// `set -a; source agent.env` must work in bash. Both SDK parsers
			// strip one layer of surrounding quotes.
			"AGENT_SCOPE=\"%s\"\n"+
			"AGENT_CERT_PATH=\"%s\"\n"+
			"AGENT_KEY_PATH=\"%s\"\n"+
			// GATEWAY_URL is consumed by the aif-client SDK (sdk/python). The
			// gateway serves a self-signed dev TLS cert; the SDK verifies it by
			// auto-discovering gateway/tls/server.crt (walking up from this
			// file), or via an explicit GATEWAY_CA_PATH / AIF_GATEWAY_CA.
			"GATEWAY_URL=%s\n",
		m.Name,
		secret, // written to file only — never logged
		"http://localhost:8080/realms/agent-identity/protocol/openid-connect/token",
		identityBaseURL(), // the URL this run used: https when the control-plane client cert is set
		idResp.DID,
		strings.Join(m.Scope, " "),
		filepath.Join(absDir, "agent.crt"),
		filepath.Join(absDir, "agent.key"),
		"https://localhost:9090",
	)
	envPath := filepath.Join(dir, "agent.env")
	if err := os.WriteFile(envPath, []byte(envContent), 0600); err != nil {
		return fmt.Errorf("write agent.env: %w", err)
	}

	// agent.json — non-secret metadata, no key or secret
	maxDepth := m.MaxDelegationDepth
	if maxDepth == 0 {
		maxDepth = 1
	}
	expHours := m.DelegationExpiresHours
	if expHours == 0 {
		expHours = 24
	}
	rec := provRecord{
		Name:                   m.Name,
		DisplayName:            m.DisplayName,
		AgentID:                idResp.AgentID,
		DID:                    idResp.DID,
		Provider:               m.Provider,
		Scope:                  m.Scope,
		Owner:                  m.Owner,
		MaxDelegationDepth:     maxDepth,
		DelegationExpiresHours: expHours,
		KeycloakClientID:       m.Name,
		ProvisionedAt:          time.Now().UTC().Format(time.RFC3339),
	}
	jsonData, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal agent.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), jsonData, 0644); err != nil {
		return fmt.Errorf("write agent.json: %w", err)
	}
	return nil
}

// ─── Tool endpoints ───────────────────────────────────────────────────────────

func loadToolConfig(path string) (*ToolConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg ToolConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func printToolSummary(m *Manifest, tools *ToolConfig) {
	if tools == nil || len(m.Tools) == 0 {
		return
	}
	fmt.Printf("      %sGateway endpoints:%s\n", cDim, cReset)
	for _, toolName := range m.Tools {
		if ep, ok := tools.Tools[toolName]; ok {
			fmt.Printf("        %s%-8s%s  %s\n", cDim, ep.Method, cReset, ep.URL)
		}
	}
}

// printConnectSnippet prints the real, ready-to-run command for each of the
// three ways to call the gateway -- replaces a prior version of this output
// that told every developer to hand-roll DPoP+mTLS themselves (~200 lines of
// crypto the SDK already does). Real agent name, real path, no placeholders.
func printConnectSnippet(name string) {
	envPath := fmt.Sprintf("agents/provisioned/%s/agent.env", name)
	fmt.Printf("      %sConnect:%s\n", cDim, cReset)
	fmt.Printf("        Python code you wrote   AIFAgent.from_env(%q).call(\"<tool>\", {...})\n", envPath)
	fmt.Printf("        any other language/curl python3 -m aif_client.proxy --env %s --port 4001\n", envPath)
	fmt.Printf("        Claude Desktop / Cursor  python3 -m aif_client.mcp_bridge --env %s\n", envPath)
}

// ─── Git check ────────────────────────────────────────────────────────────────

func verifyOutputGitignored(root string) {
	if err := checkGitignored(root, filepath.Join("agents", "provisioned")); err != nil {
		fmt.Printf("  %s⚠%s  agents/provisioned/ is not gitignored — private keys may be committed!\n", cYellow, cReset)
		fmt.Printf("     Add 'agents/provisioned/' to .gitignore before committing.\n\n")
	}
}

// checkGitignored reads .gitignore and does a best-effort pattern check for
// the given path (relative to root). Only used for the safety warning; not a
// full gitignore spec implementation.
func checkGitignored(root, path string) error {
	gi, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		// Treat a missing or unreadable .gitignore as NOT ignored — better to
		// warn the operator than to silently allow potential key commits.
		return fmt.Errorf("cannot read .gitignore: %w", err)
	}
	normalised := strings.TrimSuffix(path, "/")
	for _, line := range strings.Split(string(gi), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		if strings.TrimSuffix(line, "/") == normalised {
			return nil // explicitly ignored
		}
	}
	return fmt.Errorf("not found in .gitignore")
}

// ─── HTTP helpers ─────────────────────────────────────────────────────────────

// doJSONReq makes an HTTP request with JSON body and returns (statusCode, responseBody, error).
// body may be nil for GET/DELETE. Never log body contents — may contain secrets.
func doJSONReq(method, rawURL, token string, body interface{}) (int, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	return doReq(method, rawURL, token, bodyReader, "application/json")
}

func doReq(method, rawURL, token string, body io.Reader, contentType string) (int, []byte, error) {
	req, err := http.NewRequest(method, rawURL, body)
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := clientForURL(rawURL, identityTargetURL).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

// identityTargetURL is the identity-service base URL, set in run() so doReq can
// route those requests through the mTLS client. Empty until run() sets it.
var identityTargetURL string

// ─── Main provisioning logic ──────────────────────────────────────────────────

func run(cfg appConfig) error {
	// Set a global timeout on all HTTP calls made by this tool. Without this,
	// a hung Keycloak or identity service connection blocks indefinitely.
	http.DefaultClient.Timeout = 30 * time.Second

	// Control-plane mTLS for identity-service (loopback). Fail-closed on partial
	// or unreadable cert material; nil client → plain HTTP when unconfigured.
	if err := initIdentityClient(); err != nil {
		return err
	}
	identityTargetURL = cfg.IdentitySvcURL

	printBanner()

	fmt.Printf("  %s→%s  Checking stack health...\n", cBlue, cReset)
	if err := checkHealth(cfg); err != nil {
		return err
	}
	fmt.Printf("  %s✓%s  Identity service and Keycloak are reachable.\n\n", cGreen, cReset)

	fmt.Printf("  %s→%s  Authenticating to Keycloak admin API...\n", cBlue, cReset)
	var err error
	if kcToken, err = getAdminToken(cfg); err != nil {
		return err
	}
	fmt.Printf("  %s✓%s  Keycloak admin token acquired.\n\n", cGreen, cReset)

	existingScopes, err := listKcScopes(cfg)
	if err != nil {
		return fmt.Errorf("cannot list Keycloak client scopes: %w", err)
	}

	tools, err := loadToolConfig(cfg.ToolEndpointsPath)
	if err != nil {
		fmt.Printf("  %s⚠%s  Cannot load tool endpoints from %s: %v (tool summary will be skipped)\n\n", cYellow, cReset, cfg.ToolEndpointsPath, err)
	}

	verifyOutputGitignored(cfg.RootDir)

	// Scan manifests directory.
	entries, err := os.ReadDir(cfg.AgentsDir)
	if err != nil {
		return fmt.Errorf("cannot read agents directory %s: %w", cfg.AgentsDir, err)
	}
	var manifests []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") && !strings.HasPrefix(e.Name(), "_") {
			manifests = append(manifests, filepath.Join(cfg.AgentsDir, e.Name()))
		}
	}
	if len(manifests) == 0 {
		fmt.Printf("  %s⚠%s  No *.yaml manifest files found in %s\n", cYellow, cReset, cfg.AgentsDir)
		fmt.Printf("       Copy agents/_template.yaml into agents/ and edit as needed.\n\n")
		return nil
	}

	fmt.Printf("  Found %d manifest(s) in %s\n\n", len(manifests), cfg.AgentsDir)

	succeeded, skipped, failed := 0, 0, 0

	for _, path := range manifests {
		base := filepath.Base(path)
		fmt.Printf("  %s─── %s%s\n", cBold, base, cReset)

		m, err := loadManifest(path, cfg.RootDir)
		if err != nil {
			fmt.Printf("  %s✗%s  Load error: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}

		if errs := validateManifest(m, path); len(errs) > 0 {
			for _, e := range errs {
				fmt.Printf("  %s✗%s  Validation: %s\n", cRed, cReset, e)
			}
			fmt.Printf("\n")
			failed++
			continue
		}

		outDir := filepath.Join(cfg.RootDir, "agents", "provisioned", m.Name)

		// Check if already provisioned.
		rec, _ := loadProvRecord(outDir)
		if rec != nil {
			status := checkAgentStatus(cfg, rec.AgentID)
			envExists := fileExists(filepath.Join(outDir, "agent.env"))

			if status == "error" {
				fmt.Printf("  %s✗%s  Identity service unreachable or returned unexpected status for %s — aborting this agent to avoid creating a duplicate identity.\n\n", cRed, cReset, rec.AgentID)
				failed++
				continue
			}

			if status == "active" && envExists && !cfg.Reprovision {
				fmt.Printf("  %s→%s  Already provisioned (agent_id: %s) — skipping.\n", cBlue, cReset, rec.AgentID)
				fmt.Printf("       Use --reprovision to recreate.\n\n")
				skipped++
				continue
			}

			if status == "active" && envExists && cfg.Reprovision {
				fmt.Printf("  %s→%s  Revoking existing agent %s...\n", cBlue, cReset, rec.AgentID)
				if err := revokeIdentityAgent(cfg, rec.AgentID); err != nil {
					// Revocation failure is fatal: proceeding would create a second active
					// identity for the same agent, leaving both valid simultaneously.
					fmt.Printf("  %s✗%s  Revoke failed — aborting reprovision to avoid duplicate active identities: %v\n\n", cRed, cReset, err)
					failed++
					continue
				}
				existingUUID, findErr := findKcClient(cfg, m.Name)
				if findErr != nil {
					fmt.Printf("  %s⚠%s  Cannot look up Keycloak client for deletion: %v (continuing — orphaned KC client may need manual cleanup)\n", cYellow, cReset, findErr)
				} else if existingUUID != "" {
					fmt.Printf("  %s→%s  Deleting Keycloak client %s...\n", cBlue, cReset, m.Name)
					if err := deleteKcClient(cfg, existingUUID); err != nil {
						// KC client deletion failure is non-fatal: the Fabric identity is already
						// revoked. A stale KC client cannot obtain a valid token because the Fabric
						// ledger check will deny it. Log for operator awareness.
						fmt.Printf("  %s⚠%s  Delete Keycloak client failed (non-fatal — agent is revoked on ledger): %v\n", cYellow, cReset, err)
					}
				}
			}

			if status == "active" && !envExists {
				fmt.Printf("  %s⚠%s  agent.json exists but agent.env is missing (partial failure?).\n", cYellow, cReset)
				fmt.Printf("       Use --reprovision to recreate from scratch.\n\n")
				failed++
				continue
			}
		}

		// Provision identity (Fabric CA cert + ledger registration).
		fmt.Printf("  %s→%s  Enrolling with identity service...\n", cBlue, cReset)
		idResp, err := callIdentityService(cfg, m)
		if err != nil {
			fmt.Printf("  %s✗%s  Identity service error: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}
		fmt.Printf("  %s✓%s  Enrolled: agent_id=%s did=%s\n", cGreen, cReset, idResp.AgentID, idResp.DID)

		// Record delegation chain entry.
		maxDepth := m.MaxDelegationDepth
		if maxDepth == 0 {
			maxDepth = 1
		}
		expHours := m.DelegationExpiresHours
		if expHours == 0 {
			expHours = 24
		}
		expiresAt := time.Now().UTC().Add(time.Duration(expHours) * time.Hour).Format(time.RFC3339)
		depth, err := recordDelegation(cfg, idResp.DID, m.Owner, maxDepth, strings.Join(m.Scope, " "), expiresAt)
		if err != nil {
			// Delegation record is required: without it the gateway's ValidateChain check
			// will deny every request from this agent. An agent enrolled without a
			// delegation record appears provisioned but is non-functional at runtime, and
			// subsequent runs without --reprovision will silently skip it.
			fmt.Printf("  %s✗%s  Delegation record failed — aborting: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}
		fmt.Printf("  %s✓%s  Delegation recorded (depth=%d, max=%d, expires=%s)\n", cGreen, cReset, depth, maxDepth, expiresAt)

		// Ensure all required scopes exist in Keycloak.
		scopeIDs := make([]string, 0, len(m.Scope))
		for _, scopeName := range m.Scope {
			id, err := ensureKcScope(cfg, scopeName, existingScopes)
			if err != nil {
				fmt.Printf("  %s⚠%s  Scope %q: %v\n", cYellow, cReset, scopeName, err)
				continue
			}
			scopeIDs = append(scopeIDs, id)
			// Keep existingScopes fresh so subsequent manifests can find this scope.
			found := false
			for _, s := range existingScopes {
				if s.ID == id {
					found = true
					break
				}
			}
			if !found {
				existingScopes = append(existingScopes, kcScope{ID: id, Name: scopeName})
			}
		}

		// Create (or find) Keycloak client.
		fmt.Printf("  %s→%s  Provisioning Keycloak client %q...\n", cBlue, cReset, m.Name)
		clientUUID, isNew, err := createKcClient(cfg, m)
		if err != nil {
			fmt.Printf("  %s✗%s  Keycloak client error: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}
		if isNew {
			fmt.Printf("  %s✓%s  Keycloak client created (uuid=%s)\n", cGreen, cReset, clientUUID)
		} else {
			fmt.Printf("  %s→%s  Keycloak client already exists (uuid=%s)\n", cBlue, cReset, clientUUID)
		}

		// Add gateway-audience mapper (idempotent — 409 = already exists).
		if err := addAudienceMapper(cfg, clientUUID); err != nil {
			fmt.Printf("  %s⚠%s  Audience mapper: %v\n", cYellow, cReset, err)
		} else {
			fmt.Printf("  %s✓%s  Gateway-audience mapper present.\n", cGreen, cReset)
		}

		// Assign scopes as optional client scopes.
		for i, scopeID := range scopeIDs {
			if err := assignScopeToClient(cfg, clientUUID, scopeID); err != nil {
				fmt.Printf("  %s⚠%s  Assign scope %q: %v\n", cYellow, cReset, m.Scope[i], err)
			}
		}
		fmt.Printf("  %s✓%s  Scopes assigned: %s\n", cGreen, cReset, strings.Join(m.Scope, ", "))

		// Get client secret (never logged).
		secret, err := getKcClientSecret(cfg, clientUUID)
		if err != nil {
			fmt.Printf("  %s✗%s  Cannot retrieve client secret: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}

		// Write all output files.
		if err := writeOutputFiles(outDir, m, idResp, secret, cfg.RootDir); err != nil {
			fmt.Printf("  %s✗%s  Write output files: %v\n\n", cRed, cReset, err)
			failed++
			continue
		}

		// Wipe sensitive values from memory (Go GC will eventually collect,
		// but zeroing the string content is a best-effort measure).
		secret = strings.Repeat("x", len(secret))
		_ = secret

		fmt.Printf("  %s✓%s  Output written to agents/provisioned/%s/\n", cGreen, cReset, m.Name)
		fmt.Printf("      agent.crt  agent.key (0600)  agent.env (0600)  agent.json\n")
		printToolSummary(m, tools)
		printConnectSnippet(m.Name)
		fmt.Printf("\n")
		succeeded++
	}

	// Summary.
	fmt.Printf("  %s─── Summary ───────────────────────────────────────────────────%s\n", cBold, cReset)
	fmt.Printf("  %s✓%s  Provisioned: %d\n", cGreen, cReset, succeeded)
	if skipped > 0 {
		fmt.Printf("  %s→%s  Skipped:     %d  (already active)\n", cBlue, cReset, skipped)
	}
	if failed > 0 {
		fmt.Printf("  %s✗%s  Failed:      %d\n", cRed, cReset, failed)
	}
	fmt.Printf("\n")

	if failed > 0 {
		return fmt.Errorf("%d manifest(s) failed to provision", failed)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func main() {
	cfg, err := parseFlagsAndConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "\n  %s✗  Error:%s %v\n\n", cRed, cReset, err)
		os.Exit(1)
	}
	if err := run(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "\n  %s✗  Error:%s %v\n\n", cRed, cReset, err)
		os.Exit(1)
	}
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// agentManifest mirrors agents/_template.yaml's shape.
type agentManifest struct {
	Name                   string   `yaml:"name"`
	DisplayName            string   `yaml:"display_name"`
	Provider               string   `yaml:"provider"`
	Model                  string   `yaml:"model"`
	Scope                  []string `yaml:"scope"`
	Tools                  []string `yaml:"tools"`
	MaxDelegationDepth     int      `yaml:"max_delegation_depth"`
	DelegationExpiresHours int      `yaml:"delegation_expires_hours"`
	Owner                  string   `yaml:"owner"`
}

// provisionedAgent mirrors the fields of agent.json this CLI needs.
// identity-service's revoke route takes the bare agent_id, NOT the full
// DID -- it builds "did:fabric:agent:"+id internally (identity-service/
// service.go's RevokeAgent), so posting the DID double-prefixes it and 400s.
type provisionedAgent struct {
	AgentID string `json:"agent_id"`
	DID     string `json:"did"`
}

// identityServiceURL and the HTTP client used to reach identity-service are
// resolved at call time from the AIF_IDENTITY_* env vars (see idclient.go), so
// the control-plane mTLS material is picked up when present.

func cmdAgent(root string, args []string) error {
	usage := "usage: aif agent add <name> --tools a,b --owner x [--yes]\n" +
		"       aif agent <file.yaml>... [--yes]  (provision existing manifests)\n" +
		"       aif agent revoke <file.yaml>...\n" +
		"       aif agent remove <file.yaml>..."
	if len(args) < 1 {
		return fmt.Errorf("%s", usage)
	}
	switch args[0] {
	case "add":
		return cmdAgentAdd(root, args[1:])
	case "revoke":
		return cmdAgentRevoke(root, args[1:], false)
	case "remove":
		return cmdAgentRevoke(root, args[1:], true)
	default:
		return cmdAgentProvision(root, args)
	}
}

func cmdAgentAdd(root string, args []string) error {
	fs := flag.NewFlagSet("agent add", flag.ExitOnError)
	tools := fs.String("tools", "", "comma-separated tool names (required)")
	owner := fs.String("owner", "", "owner email (required)")
	provider := fs.String("provider", "custom", "informational only")
	model := fs.String("model", "", "informational only")
	maxDepth := fs.Int("max-depth", 1, "max delegation depth")
	yes := fs.Bool("yes", false, "skip the provisioning confirmation prompt")
	fs.Parse(reorder(args))

	rest := fs.Args()
	if len(rest) != 1 {
		return fmt.Errorf("usage: aif agent add <name> --tools a,b --owner x")
	}
	name := rest[0]
	if *tools == "" || *owner == "" {
		return fmt.Errorf("--tools and --owner are required")
	}

	path := filepath.Join(root, "agents", name+".yaml")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists -- refusing to overwrite", path)
	}

	toolList := strings.Split(*tools, ",")
	for i := range toolList {
		toolList[i] = strings.TrimSpace(toolList[i])
	}

	m := agentManifest{
		Name:                   name,
		DisplayName:            name,
		Provider:               *provider,
		Model:                  *model,
		Scope:                  toolList,
		Tools:                  toolList,
		MaxDelegationDepth:     *maxDepth,
		DelegationExpiresHours: 720,
		Owner:                  *owner,
	}
	if err := writeYAML(path, m); err != nil {
		return err
	}
	fmt.Printf("wrote %s\n", path)

	return runMake(root, "provision", makeArgs(*yes)...)
}

// manifestName turns a bare name, a filename, or a path into the manifest's
// name -- "DU_agent", "DU_agent.yaml", and "agents/DU_agent.yaml" all mean
// the same agent.
func manifestName(f string) string {
	return strings.TrimSuffix(filepath.Base(f), ".yaml")
}

// cmdAgentProvision confirms each named manifest exists, then runs
// `make provision` (or `make provision-reprovision` with --reprovision).
// scripts/provision.sh always scans every agents/*.yaml -- there's no
// selective-provision mode in the underlying script -- so this can't scope
// to just the named files; it only checks they're there first, then runs
// the same full scan every other provision path already uses.
//
// --reprovision matters whenever a manifest changes after its first
// provision (e.g. a new tool added to scope): plain `make provision` skips
// any agent already active, so the new scope never takes effect without it.
func cmdAgentProvision(root string, args []string) error {
	var files []string
	reprovision := false
	yes := false
	for _, a := range args {
		switch a {
		case "--reprovision":
			reprovision = true
		case "--yes", "-y":
			yes = true
		default:
			files = append(files, a)
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("usage: aif agent <file.yaml>... [--reprovision] [--yes|-y]")
	}
	for _, f := range files {
		path := filepath.Join(root, "agents", manifestName(f)+".yaml")
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("%s not found (looked for %s) -- write it first, e.g. cp agents/_template.yaml %s", f, path, path)
		}
	}
	target := "provision"
	if reprovision {
		target = "provision-reprovision"
	}
	fmt.Printf("provisioning everything in agents/*.yaml (includes %s)\n", strings.Join(files, ", "))
	return runMake(root, target, makeArgs(yes)...)
}

// cmdAgentRevoke revokes each named agent on the ledger via identity-service --
// the same call scripts/measure-revocation.sh makes, minus its propagation
// benchmark and polling (that script times ledger confirmation; it isn't a
// plain revoke). remove=true additionally deletes the manifest and the
// provisioned credentials, for full teardown after a test.
func cmdAgentRevoke(root string, files []string, remove bool) error {
	verb := "revoke"
	if remove {
		verb = "remove"
	}
	if len(files) == 0 {
		return fmt.Errorf("usage: aif agent %s <file.yaml>...", verb)
	}
	client, err := identityClient(root, 10*time.Second)
	if err != nil {
		return err
	}
	idURL := identityBaseURL(root)
	for _, f := range files {
		name := manifestName(f)
		provDir := filepath.Join(root, "agents", "provisioned", name)
		data, err := os.ReadFile(filepath.Join(provDir, "agent.json"))
		if err != nil {
			return fmt.Errorf("%s: not provisioned (%s)", name, err)
		}
		var rec provisionedAgent
		if err := json.Unmarshal(data, &rec); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}

		body, _ := json.Marshal(map[string]string{"reason": "aif agent " + verb})
		resp, err := client.Post(idURL+"/agents/"+rec.AgentID+"/revoke", "application/json", bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("%s: identity-service unreachable at %s: %w", name, idURL, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return fmt.Errorf("%s: revoke failed, HTTP %d", name, resp.StatusCode)
		}
		fmt.Printf("revoked %s (did=%s)\n", name, rec.DID)

		if !remove {
			continue
		}
		if err := os.RemoveAll(provDir); err != nil {
			return err
		}
		manifestPath := filepath.Join(root, "agents", name+".yaml")
		if err := os.Remove(manifestPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		fmt.Printf("removed %s and %s\n", manifestPath, provDir)
	}
	return nil
}

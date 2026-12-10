// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

func cmdDoctor(root string) error {
	client := &http.Client{Timeout: 3 * time.Second}

	// identity-service may be behind control-plane mTLS on loopback; use the
	// mTLS-aware client + URL so the health probe reflects the real access path.
	idClient, err := identityClient(root, 3*time.Second)
	if err != nil {
		idClient = client // fall back to plain probe; the check will just report failure
	}

	// KC_URL_MGMT: Keycloak's management address, as scripts/provision.sh reads it (the Kubernetes deploy moves the port)
	kcMgmt := os.Getenv("KC_URL_MGMT")
	if kcMgmt == "" {
		kcMgmt = "http://localhost:9000"
	}
	check("Keycloak", func() error { return getOK(client, kcMgmt+"/health/ready") })
	check("identity-service", func() error { return getOK(idClient, identityBaseURL(root)+"/health") })
	check("gateway", func() error { return getOK(client, "http://localhost:9091/metrics") })

	provisioned, err := filepath.Glob(filepath.Join(root, "agents", "provisioned", "*", "agent.json"))
	if err != nil {
		provisioned = nil
	}
	fmt.Printf("  %s  %d agent(s) provisioned\n", statusIcon(true), len(provisioned))

	data, err := os.ReadFile(toolEndpointsPath(root))
	if err != nil {
		fmt.Printf("  %s  tool-endpoints.yaml unreadable: %v\n", statusIcon(false), err)
		return nil
	}
	var cfg toolConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		fmt.Printf("  %s  tool-endpoints.yaml invalid: %v\n", statusIcon(false), err)
		return nil
	}
	seen := map[string]bool{}
	for tool, ep := range cfg.Tools {
		if ep.URL == "" || seen[ep.URL] {
			continue
		}
		seen[ep.URL] = true
		name := fmt.Sprintf("tool backend for %s (%s)", tool, ep.URL)
		check(name, func() error { return getOK(client, ep.URL) })
	}
	return nil
}

func check(name string, fn func() error) {
	err := fn()
	fmt.Printf("  %s  %s\n", statusIcon(err == nil), name)
	if err != nil {
		fmt.Printf("        %v\n", err)
	}
}

func statusIcon(ok bool) string {
	if ok {
		return "OK  "
	}
	return "FAIL"
}

func getOK(client *http.Client, url string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

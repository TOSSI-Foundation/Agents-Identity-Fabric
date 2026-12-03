// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// toolEndpoint mirrors cmd/provision-agents/main.go's ToolEndpoint --
// same file, same schema, edited in place. MCPCommand is an INPUT-only
// field for bulk routing files (aif tool <file>.yaml): an entry that sets
// it gets resolved to a real adapter URL before ever being written back to
// tool-endpoints.yaml -- the real file only ever stores a url, same as a
// single `aif tool add --mcp-command` already did.
type toolEndpoint struct {
	Method      string `yaml:"method,omitempty"`
	URL         string `yaml:"url,omitempty"`
	MCPCommand  string `yaml:"mcp_command,omitempty"`
	Description string `yaml:"description,omitempty"`
}

type toolConfig struct {
	GatewayBaseURL string                  `yaml:"gateway_base_url"`
	Tools          map[string]toolEndpoint `yaml:"tools"`
}

func toolEndpointsPath(root string) string {
	return filepath.Join(root, "cmd", "provision-agents", "tool-endpoints.yaml")
}

// leadingComment returns every leading line that's a comment or blank,
// stopping at the first real content line. Used to preserve a YAML file's
// header comment across a yaml.Marshal round trip, which drops comments.
func leadingComment(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	end := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			break
		}
		end += len(line)
	}
	return []byte(data[:end])
}

func cmdTool(root string, args []string) error {
	if len(args) == 2 && args[0] == "stop" {
		pid, err := stopDaemon(root, "mcp-adapter", args[1])
		if err != nil {
			return err
		}
		if pid == 0 {
			fmt.Printf("%s: not running\n", args[1])
			return nil
		}
		fmt.Printf("stopped %s (was pid %d)\n", args[1], pid)
		return nil
	}
	if len(args) >= 1 && args[0] == "add" {
		return cmdToolAdd(root, args[1:])
	}
	if len(args) >= 1 {
		return cmdToolBulk(root, args)
	}
	return fmt.Errorf("usage: aif tool add <name> --url <backend>\n" +
		"       aif tool add <name> --mcp-command \"...\"\n" +
		"       aif tool <routes-file.yaml>...\n" +
		"       aif tool stop <name>")
}

func cmdToolAdd(root string, args []string) error {
	fs := flag.NewFlagSet("tool add", flag.ExitOnError)
	url := fs.String("url", "", "backend base URL, no path")
	mcpCommand := fs.String("mcp-command", "", "launch a real MCP server behind aif_client.mcp_adapter, instead of a plain HTTP --url")
	fs.Parse(reorder(args))

	rest := fs.Args()
	if len(rest) != 1 {
		return fmt.Errorf("usage: aif tool add <name> --url <backend>")
	}
	name := rest[0]
	if *url == "" && *mcpCommand == "" {
		return fmt.Errorf("either --url or --mcp-command is required")
	}
	if *url != "" && *mcpCommand != "" {
		return fmt.Errorf("pass one of --url or --mcp-command, not both")
	}

	backendURL := *url
	if *mcpCommand != "" {
		adapterURL, err := startMCPAdapter(root, name, *mcpCommand)
		if err != nil {
			return err
		}
		backendURL = adapterURL
	}

	if err := mergeToolRoutes(root, map[string]string{name: backendURL}); err != nil {
		return err
	}
	fmt.Printf("added %s -> %s in %s\n", name, backendURL, toolEndpointsPath(root))
	fmt.Println("set TOOL_ROUTES_PATH=/app/tool-routes.yaml in .env to activate per-tool routing")
	return nil
}

// cmdToolBulk reads one or more routing files -- each shaped exactly like
// tool-endpoints.yaml itself, a `tools:` map -- and merges every entry into
// the real tool-endpoints.yaml in one pass. Mirrors `aif agent <file>.yaml`:
// same "bare file path means bulk-apply from a file" shape, for the same
// reason -- writing out N `aif tool add` calls by hand doesn't scale past a
// couple of tools.
func cmdToolBulk(root string, files []string) error {
	resolved := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		var cfg toolConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		for name, ep := range cfg.Tools {
			if ep.URL == "" && ep.MCPCommand == "" {
				return fmt.Errorf("%s: tool %q has neither url nor mcp_command", f, name)
			}
			if ep.URL != "" && ep.MCPCommand != "" {
				return fmt.Errorf("%s: tool %q has both url and mcp_command -- pick one", f, name)
			}
			if ep.MCPCommand != "" {
				adapterURL, err := startMCPAdapter(root, name, ep.MCPCommand)
				if err != nil {
					return fmt.Errorf("%s: tool %q: %w", f, name, err)
				}
				resolved[name] = adapterURL
			} else {
				resolved[name] = ep.URL
			}
		}
	}
	if len(resolved) == 0 {
		return fmt.Errorf("no tools found in %s", strings.Join(files, ", "))
	}
	if err := mergeToolRoutes(root, resolved); err != nil {
		return err
	}
	for name, url := range resolved {
		fmt.Printf("added %s -> %s\n", name, url)
	}
	fmt.Printf("(%d route(s) written to %s)\n", len(resolved), toolEndpointsPath(root))
	fmt.Println("set TOOL_ROUTES_PATH=/app/tool-routes.yaml in .env to activate per-tool routing")
	return nil
}

// mergeToolRoutes merges name->url pairs into tool-endpoints.yaml in one
// read-modify-write pass, preserving the file's header comment (yaml.Marshal
// drops comments) -- shared by the single (`aif tool add`) and bulk
// (`aif tool <file>.yaml`) paths so there's exactly one place this file
// actually gets written.
func mergeToolRoutes(root string, entries map[string]string) error {
	path := toolEndpointsPath(root)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg toolConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return err
	}
	if cfg.Tools == nil {
		cfg.Tools = map[string]toolEndpoint{}
	}
	for name, url := range entries {
		cfg.Tools[name] = toolEndpoint{URL: url}
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	// yaml.Marshal drops comments -- reattach the file's original header
	// (everything before the first non-comment, non-blank line) so this
	// never silently deletes the file's own documentation.
	out = append(leadingComment(data), out...)
	return os.WriteFile(path, out, 0644)
}

// startMCPAdapter backgrounds aif_client.mcp_adapter in front of a real MCP
// server (--mcp-command) and returns the plain-HTTP URL it's now listening
// on, so it can be registered as this tool's backend the same way a
// hand-run --url would be.
//
// Deliberately plain HTTP, not mTLS, even though the adapter supports
// --tls-cert/--tls-key/--client-ca: gateway/checker.go's loadToolRoutes
// gives every per-tool route the SAME shared Transport as DOWNSTREAM_URL
// (one DOWNSTREAM_CA for the whole gateway, not one per tool) -- so an
// adapter with its own self-signed cert would only verify if that one
// shared CA already happened to be its cert, which `aif tool add` cannot
// safely assume or wire up on its own. mTLS on this leg is still possible,
// it's just a manual DOWNSTREAM_CA setup today (docs/DEPLOYMENT.md), the
// same as it already is for a hand-run adapter or any other tool server.
func startMCPAdapter(root, name, mcpCommand string) (string, error) {
	ip, err := hostIP()
	if err != nil {
		return "", fmt.Errorf("determining an address the gateway container can reach on this host: %w", err)
	}

	if st, alive := readAliveDaemon(root, "mcp-adapter", name); alive {
		url := fmt.Sprintf("http://%s:%d", ip, st.Port)
		fmt.Printf("mcp-adapter for %q already running: pid %d, %s\n", name, st.PID, url)
		return url, nil
	}
	port, err := freePort()
	if err != nil {
		return "", fmt.Errorf("finding a free port: %w", err)
	}
	args := []string{"-m", "aif_client.mcp_adapter", "--port", fmt.Sprint(port), "--mcp-command", mcpCommand}
	st, err := spawnDaemon(root, "mcp-adapter", name, "python3", args, filepath.Join(root, "sdk", "python"), port)
	if err != nil {
		return "", err
	}
	url := fmt.Sprintf("http://%s:%d", ip, st.Port)
	fmt.Printf("started aif_client.mcp_adapter for %q: pid %d, %s  (log: %s)\n", name, st.PID, url, daemonLogPath(root, "mcp-adapter", name))
	fmt.Printf("aif tool stop %s to stop it\n", name)
	return url, nil
}

// hostIP returns an address other machines -- or, same thing here, the
// gateway's own Docker container reaching back out -- can use to reach this
// host. The adapter binds 0.0.0.0, so it's already listening on this
// address; 127.0.0.1 in the registered URL was the bug (that's the gateway
// container's own loopback, not the host's, the same class of mistake this
// whole session's manual DOWNSTREAM_URL/GATEWAY_URL/KEYCLOAK_TOKEN_URL fixes
// were). Determined by asking the OS which local address it would route a
// packet to a public address through -- no packet is actually sent, this
// never leaves the machine.
func hostIP() (string, error) {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "", err
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

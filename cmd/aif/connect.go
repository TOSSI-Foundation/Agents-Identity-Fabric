// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

var validTargets = map[string]bool{
	"python": true, "node": true, "claude": true, "cursor": true, "curl": true,
}

func cmdConnect(root string, args []string) error {
	if len(args) == 2 && args[0] == "stop" {
		return stopProxy(root, args[1])
	}
	if len(args) != 2 || !validTargets[args[0]] {
		return fmt.Errorf("usage: aif connect <python|node|claude|cursor|curl> <agent>\n       aif connect stop <agent>")
	}
	target, agent := args[0], args[1]
	envPath := filepath.Join("agents", "provisioned", agent, "agent.env")
	if _, err := os.Stat(filepath.Join(root, envPath)); err != nil {
		return fmt.Errorf("%s not found -- run `aif agent %s.yaml` (or `aif agent add %s ...`) first", envPath, agent, agent)
	}

	switch target {
	case "python":
		fmt.Printf("AIFAgent.from_env(%q).call(\"<tool>\", {...})\n", envPath)
	case "node", "curl":
		return startProxy(root, agent, envPath)
	case "claude", "cursor":
		fmt.Printf("python3 -m aif_client.mcp_bridge --env %s\n", envPath)
		entry := map[string]any{
			"command": "python3",
			"args":    []string{"-m", "aif_client.mcp_bridge", "--env", envPath},
		}
		writeHostConfig(target, entry)
		fmt.Printf("Restart %s to pick this up -- it spawns the bridge itself from this config; aif does not run it for you.\n", hostAppName(target))
	}
	return nil
}

func hostAppName(target string) string {
	if target == "claude" {
		return "Claude Desktop"
	}
	return "Cursor"
}

// startProxy backgrounds sdk/python/aif_client/proxy.py for this agent if
// one isn't already running, so "aif connect curl <agent>" alone leaves a
// live endpoint -- no separate python3 command for the caller to run or
// remember. Port is OS-assigned (not a fixed default) so N agents connected
// this way never collide with each other.
func startProxy(root, agent, envPath string) error {
	if st, alive := readAliveDaemon(root, "proxy", agent); alive {
		fmt.Printf("already running: pid %d, http://127.0.0.1:%d\n", st.PID, st.Port)
		fmt.Printf("curl -X POST http://127.0.0.1:%d/<tool>\n", st.Port)
		return nil
	}

	port, err := freePort()
	if err != nil {
		return fmt.Errorf("finding a free port: %w", err)
	}
	args := []string{"-m", "aif_client.proxy", "--env", filepath.Join(root, envPath), "--port", strconv.Itoa(port)}
	st, err := spawnDaemon(root, "proxy", agent, "python3", args, filepath.Join(root, "sdk", "python"), port)
	if err != nil {
		return err
	}

	fmt.Printf("started: pid %d, http://127.0.0.1:%d  (log: %s)\n", st.PID, st.Port, daemonLogPath(root, "proxy", agent))
	fmt.Printf("curl -X POST http://127.0.0.1:%d/<tool>\n", st.Port)
	fmt.Printf("aif connect stop %s to stop it\n", agent)
	return nil
}

func stopProxy(root, agent string) error {
	pid, err := stopDaemon(root, "proxy", agent)
	if err != nil {
		return err
	}
	if pid == 0 {
		fmt.Printf("%s: not running\n", agent)
		return nil
	}
	fmt.Printf("stopped %s (was pid %d)\n", agent, pid)
	return nil
}

// writeHostConfig merges {"mcpServers": {"aif": entry}} into the host's
// config file, preserving any other keys/servers already there -- a blind
// overwrite would destroy every other MCP server the user has configured.
// Only macOS's path is well-known enough to write to at all; Linux/Windows
// locations vary too much by install method to guess safely.
func writeHostConfig(target string, entry map[string]any) {
	home, err := os.UserHomeDir()
	if err != nil || runtime.GOOS != "darwin" {
		printPasteBlock(entry)
		return
	}
	var path string
	switch target {
	case "claude":
		path = filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	case "cursor":
		path = filepath.Join(home, ".cursor", "mcp.json")
	}

	cfg := map[string]any{}
	if existing, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(existing, &cfg); err != nil {
			fmt.Printf("(%s exists but isn't valid JSON -- not touching it, paste this in by hand)\n", path)
			printPasteBlock(entry)
			return
		}
	}
	servers, _ := cfg["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers["aif"] = entry
	cfg["mcpServers"] = servers

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		fmt.Printf("(couldn't create %s: %v)\n", filepath.Dir(path), err)
		printPasteBlock(entry)
		return
	}
	out, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, out, 0644); err != nil {
		fmt.Printf("(couldn't write %s: %v)\n", path, err)
		printPasteBlock(entry)
		return
	}
	fmt.Printf("wrote %s (merged, existing entries preserved)\n", path)
}

func printPasteBlock(entry map[string]any) {
	data, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"aif": entry}}, "", "  ")
	fmt.Println(string(data))
}

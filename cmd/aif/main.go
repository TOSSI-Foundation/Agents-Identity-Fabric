// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command aif wraps the existing make targets and scripts in one binary.
// It is an orchestration layer, not a reimplementation -- every subcommand
// either shells out to something already correct and tested, or does a
// small, well-scoped piece of new work (writing a manifest, editing a
// routing file, health-checking known endpoints).
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "aif:", err)
		os.Exit(1)
	}

	args := os.Args[2:]
	var runErr error
	switch os.Args[1] {
	case "setup":
		runErr = runMake(root, "setup")
	case "up":
		runErr = runMake(root, "up")
	case "down":
		runErr = runMake(root, "down")
	case "status":
		runErr = runMake(root, "status")
	case "validate":
		runErr = runMake(root, "validate-agents")
	case "agent":
		runErr = cmdAgent(root, args)
	case "tool":
		runErr = cmdTool(root, args)
	case "connect":
		runErr = cmdConnect(root, args)
	case "doctor":
		runErr = cmdDoctor(root)
	default:
		usage()
		os.Exit(1)
	}

	if runErr != nil {
		fmt.Fprintln(os.Stderr, "aif:", runErr)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `aif -- Agent Identity Fabric CLI

  aif setup                      one-time: install prerequisites, generate secrets
  aif up | down | status         lifecycle, wraps make
  aif agent add <name> --tools a,b --owner x [--provider p] [--model m] [--max-depth n] [--yes]
  aif agent <file.yaml>... [--reprovision] [--yes]   provision existing manifest(s)
  aif agent revoke <file.yaml>...
  aif agent remove <file.yaml>...   revoke + delete the manifest and credentials
  aif tool add <name> --url <backend>
  aif tool add <name> --mcp-command "..."   front a real MCP server with
                                  aif_client.mcp_adapter, running in the
                                  background (plain HTTP -- see docs for mTLS)
  aif tool <routes-file.yaml>...   bulk-add every route in one or more
                                  files shaped like tool-endpoints.yaml
                                  (url: or mcp_command: per entry)
  aif tool stop <name>           stop a backgrounded mcp-adapter
  aif connect <python|node|claude|cursor|curl> <agent>   curl/node start a
                                  background proxy sidecar; claude/cursor
                                  write host config (restart the host app)
  aif connect stop <agent>       stop the background proxy sidecar
  aif doctor                     health-check the whole stack
  aif validate                   manifest <-> routing <-> policy cross-check`)
}

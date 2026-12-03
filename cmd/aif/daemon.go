// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// daemonState is the on-disk record of a backgrounded process aif started on
// a caller's behalf -- e.g. an agent's proxy sidecar (kind "proxy") or a real
// MCP server's REST adapter (kind "mcp-adapter"). Lets a second call detect
// one's already running instead of spawning a duplicate, and lets `stop`
// find it to kill. Shared by cmd/aif/connect.go and cmd/aif/tool.go so this
// process-management logic exists once, not once per caller.
type daemonState struct {
	PID  int `json:"pid"`
	Port int `json:"port"`
}

func stateDir(root string) string { return filepath.Join(root, ".aif") }

func daemonStatePath(root, kind, name string) string {
	return filepath.Join(stateDir(root), name+"."+kind+".json")
}

func daemonLogPath(root, kind, name string) string {
	return filepath.Join(stateDir(root), name+"."+kind+".log")
}

// readAliveDaemon reads the saved state for name/kind and confirms the
// process is still actually running -- a stale file left by a crash/reboot
// must not block a fresh start or be reported as a live instance.
func readAliveDaemon(root, kind, name string) (daemonState, bool) {
	var st daemonState
	data, err := os.ReadFile(daemonStatePath(root, kind, name))
	if err != nil {
		return st, false
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, false
	}
	proc, err := os.FindProcess(st.PID)
	if err != nil {
		return st, false
	}
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return st, false
	}
	return st, true
}

// freePort asks the kernel for a currently-unused localhost port instead of
// hardcoding one, so N background instances started this way never collide.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// spawnDaemon runs cmdName as a detached background process, verifies it's
// still alive a moment later (Start() only confirms fork+exec succeeded, not
// that the program ran cleanly past its own startup), and records {pid,
// port} to .aif/<name>.<kind>.json. On failure it returns the tail of the
// process's own log instead of a bare exit-status error.
func spawnDaemon(root, kind, name, cmdName string, args []string, workDir string, port int) (daemonState, error) {
	if err := os.MkdirAll(stateDir(root), 0755); err != nil {
		return daemonState{}, err
	}
	logFile, err := os.Create(daemonLogPath(root, kind, name))
	if err != nil {
		return daemonState{}, err
	}
	defer logFile.Close()

	cmd := exec.Command(cmdName, args...)
	cmd.Dir = workDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // detach -- survives aif's own exit
	if err := cmd.Start(); err != nil {
		return daemonState{}, fmt.Errorf("starting %s: %w", kind, err)
	}

	// Wait for the child rather than probing it with signal 0: a child that has
	// already exited but was never reaped is a zombie, and signal 0 still
	// succeeds on a zombie, so a crashed proxy would be reported as started.
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
		tail, _ := os.ReadFile(daemonLogPath(root, kind, name))
		return daemonState{}, fmt.Errorf("%s exited immediately -- %s:\n%s", kind, daemonLogPath(root, kind, name), tail)
	case <-time.After(400 * time.Millisecond):
	}

	st := daemonState{PID: cmd.Process.Pid, Port: port}
	data, _ := json.Marshal(st)
	if err := os.WriteFile(daemonStatePath(root, kind, name), data, 0644); err != nil {
		return daemonState{}, err
	}
	return st, nil
}

// stopDaemon signals a running instance to stop and clears its state file.
// Returns pid=0 (no error) when nothing was running -- stopping twice is not
// a failure.
func stopDaemon(root, kind, name string) (int, error) {
	st, alive := readAliveDaemon(root, kind, name)
	if !alive {
		os.Remove(daemonStatePath(root, kind, name))
		return 0, nil
	}
	proc, err := os.FindProcess(st.PID)
	if err != nil {
		return 0, err
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return 0, fmt.Errorf("stopping pid %d: %w", st.PID, err)
	}
	os.Remove(daemonStatePath(root, kind, name))
	return st.PID, nil
}

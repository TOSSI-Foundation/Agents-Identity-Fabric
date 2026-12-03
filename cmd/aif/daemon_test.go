// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// A process that dies during startup must be reported as a failure, not recorded
// as running. Probing with signal 0 got this wrong, because an unreaped child is
// a zombie and signal 0 still succeeds on it.
func TestSpawnDaemon_ReportsImmediateExit(t *testing.T) {
	root := t.TempDir()
	_, err := spawnDaemon(root, "proxy", "dies", "sh", []string{"-c", "echo boom; exit 3"}, root, 0)
	if err == nil || !strings.Contains(err.Error(), "exited immediately") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want an 'exited immediately' error carrying the log tail, got %v", err)
	}
	if _, statErr := os.Stat(daemonStatePath(root, "proxy", "dies")); !os.IsNotExist(statErr) {
		t.Fatalf("no state file may be written for a process that exited, stat err=%v", statErr)
	}
}

func TestSpawnDaemon_RecordsARunningProcess(t *testing.T) {
	root := t.TempDir()
	st, err := spawnDaemon(root, "proxy", "lives", "sleep", []string{"5"}, root, 4242)
	if err != nil {
		t.Fatalf("spawnDaemon: %v", err)
	}
	defer syscall.Kill(st.PID, syscall.SIGKILL)
	if st.PID == 0 || st.Port != 4242 {
		t.Fatalf("unexpected state %+v", st)
	}
	if _, statErr := os.Stat(daemonStatePath(root, "proxy", "lives")); statErr != nil {
		t.Fatalf("state file missing: %v", statErr)
	}
}

// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// repoRoot walks up from the working directory looking for a Makefile,
// same trick git uses for .git -- lets aif be run from any subdirectory.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "Makefile")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no Makefile found in %s or any parent directory", dir)
		}
		dir = parent
	}
}

// makeArgs turns the --yes flag into the make variable the provision targets
// forward to scripts/provision.sh. Without it the script blocks on its [y/N]
// prompt, which has no stdin under CI, a hook, or any non-interactive caller.
func makeArgs(yes bool) []string {
	if !yes {
		return nil
	}
	return []string{"ARGS=--yes"}
}

// runMake runs `make <target>` in root, streaming output straight through.
// Extra args are passed to make verbatim -- in practice `ARGS=...`, which the
// provision targets forward to scripts/provision.sh.
func runMake(root, target string, extra ...string) error {
	cmd := exec.Command("make", append([]string{target}, extra...)...)
	cmd.Dir = root
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

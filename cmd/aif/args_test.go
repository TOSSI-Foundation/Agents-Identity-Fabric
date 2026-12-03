// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"testing"
)

// parseAdd runs the same flag set as `aif agent add` over reorder's output.
func parseAdd(t *testing.T, args ...string) (name, tools, owner string, yes bool) {
	t.Helper()
	fs := flag.NewFlagSet("agent add", flag.ContinueOnError)
	tf := fs.String("tools", "", "")
	of := fs.String("owner", "", "")
	yf := fs.Bool("yes", false, "")
	if err := fs.Parse(reorder(args)); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	if fs.NArg() != 1 {
		t.Fatalf("parse %v: want one positional name, got %v", args, fs.Args())
	}
	return fs.Arg(0), *tf, *of, *yf
}

func TestReorder_FlagOrderDoesNotMatter(t *testing.T) {
	cases := [][]string{
		{"foo", "--tools", "a,b", "--owner", "x", "--yes"},
		{"foo", "--tools", "a,b", "--yes", "--owner", "x"},
		{"--yes", "foo", "--tools", "a,b", "--owner", "x"},
		{"foo", "--tools=a,b", "--owner=x", "--yes"},
	}
	for _, c := range cases {
		name, tools, owner, yes := parseAdd(t, c...)
		if name != "foo" || tools != "a,b" || owner != "x" || !yes {
			t.Errorf("%v: got name=%q tools=%q owner=%q yes=%v", c, name, tools, owner, yes)
		}
	}
}

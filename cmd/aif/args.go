// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

import "strings"

// boolFlags are the flags that take no value. reorder must not treat the token
// after one of them as its value.
var boolFlags = map[string]bool{"--yes": true}

// reorder moves every --flag (and its value) to the front and everything
// else to the back, so flag.Parse can handle "aif tool add NAME --url X" --
// stdlib flag.Parse stops at the first non-flag token and would otherwise
// treat "--url" and "X" as positional args instead of a flag. A value flag
// consumes the next token unless it is written as --flag=value; a boolean flag
// listed in boolFlags never does, so flags can appear in any order.
func reorder(args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 2 && a[:2] == "--" {
			flags = append(flags, a)
			if !boolFlags[a] && !strings.Contains(a, "=") && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

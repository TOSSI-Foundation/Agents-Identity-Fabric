package main

// reorder moves every --flag (and its value) to the front and everything
// else to the back, so flag.Parse can handle "aif tool add NAME --url X" --
// stdlib flag.Parse stops at the first non-flag token and would otherwise
// treat "--url" and "X" as positional args instead of a flag. Assumes every
// flag takes a value (true for every flag this CLI has); a bare boolean
// flag would need a different rule.
func reorder(args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 2 && a[:2] == "--" {
			flags = append(flags, a)
			if i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

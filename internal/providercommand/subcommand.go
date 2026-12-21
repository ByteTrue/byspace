package providercommand

import "slices"

// BeforeSubcommand returns the wrapper/global-option prefix before a session
// subcommand. Callers name the CLI's value-taking options so their values cannot
// be mistaken for the subcommand; boolean flags and --option=value stay intact.
// If no subcommand is present, the entire prefix is retained. The input is not modified.
func BeforeSubcommand(args []string, subcommand string, valueOptions ...string) []string {
	for i := 0; i < len(args); i++ {
		if slices.Contains(valueOptions, args[i]) {
			i++
			continue
		}
		if args[i] == subcommand {
			return args[:i]
		}
	}
	return args
}

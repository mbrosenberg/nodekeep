// Package envflag lets environment variables provide defaults for flags.
package envflag

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
)

// Parse parses args. Flags that are not among them take their value from the
// environment variable named by prefix and the flag, so that with prefix
// "NODEKEEP_" the flag "public-url" reads NODEKEEP_PUBLIC_URL. Those in except have no
// variable. Arguments that are not flags are an error.
func Parse(flags *flag.FlagSet, args []string, prefix string, except ...string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })

	var firstErr error
	flags.VisitAll(func(f *flag.Flag) {
		if slices.Contains(except, f.Name) {
			return
		}
		name := prefix + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		value := os.Getenv(name)
		if given[f.Name] || value == "" || firstErr != nil {
			return
		}
		if err := flags.Set(f.Name, value); err != nil {
			firstErr = fmt.Errorf("invalid value %q for %s: %w", value, name, err)
		}
	})
	if firstErr == nil && flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return firstErr
}

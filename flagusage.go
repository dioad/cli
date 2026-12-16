package cli

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// FlagUsageOpt is a functional option for CheckFlagUsage.
type FlagUsageOpt func(*flagUsageOptions)

type flagUsageOptions struct {
	exemptPrefixes []string
}

// WithExemptFlagPrefixes makes CheckFlagUsage skip the flags whose names start
// with one of prefixes, such as those of a config type from another module that
// has no descriptions yet.
func WithExemptFlagPrefixes(prefixes ...string) FlagUsageOpt {
	return func(o *flagUsageOptions) {
		o.exemptPrefixes = append(o.exemptPrefixes, prefixes...)
	}
}

// CheckFlagUsage returns one message, of the form "command path --flag:
// problem", for each visible flag in cmd's tree whose usage text is
// defective: it has none, or it gives a "(default ...)" that --help already
// prints. A consumer can guard its CLI with
//
//	require.Empty(t, cli.CheckFlagUsage(rootCmd))
//
// Hidden and deprecated flags are not reported, since --help does not list them.
func CheckFlagUsage(cmd *cobra.Command, opts ...FlagUsageOpt) []string {
	var options flagUsageOptions
	for _, opt := range opts {
		opt(&options)
	}

	var problems []string
	visitVisibleFlags(cmd, func(c *cobra.Command, f *pflag.Flag) {
		if slices.ContainsFunc(options.exemptPrefixes, func(p string) bool { return strings.HasPrefix(f.Name, p) }) {
			return
		}
		flag := c.CommandPath() + " --" + f.Name
		switch {
		case f.Usage == "":
			problems = append(problems, flag+": no usage text")
		case spellsOutDefault(f.Usage) && printsDefault(f):
			problems = append(problems, flag+": usage text gives a default that --help already prints")
		}
	})

	return problems
}

// UndocumentedFlags returns the visible flags in cmd's tree that have no usage
// text, as "command path --flag" strings. CheckFlagUsage also reports other
// defects of usage text.
//
// Hidden and deprecated flags are not reported, since --help does not list them.
func UndocumentedFlags(cmd *cobra.Command) []string {
	var missing []string
	visitVisibleFlags(cmd, func(c *cobra.Command, f *pflag.Flag) {
		if f.Usage == "" {
			missing = append(missing, c.CommandPath()+" --"+f.Name)
		}
	})

	return missing
}

// visitVisibleFlags calls visit for each flag --help lists for cmd and its
// descendants, once, under the command that defines it.
func visitVisibleFlags(cmd *cobra.Command, visit func(*cobra.Command, *pflag.Flag)) {
	// LocalFlags, unlike Flags, has the command's persistent flags before it
	// has run, and does not repeat its parents' after.
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Hidden && f.Deprecated == "" {
			visit(cmd, f)
		}
	})
	for _, child := range cmd.Commands() {
		visitVisibleFlags(child, visit)
	}
}

func spellsOutDefault(usage string) bool {
	return strings.Contains(usage, "(default ") || strings.Contains(usage, "(default:")
}

// printsDefault reports whether --help adds f's default to its usage text,
// which pflag does unless the default is a zero value. pflag does not export
// that test, so ask it to render the flag without its usage.
func printsDefault(f *pflag.Flag) bool {
	bare := *f
	bare.Usage = ""
	set := pflag.NewFlagSet("", pflag.ContinueOnError)
	set.AddFlag(&bare)

	return strings.Contains(set.FlagUsages(), "(default ")
}

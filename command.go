package cli

import (
	"context"
	"fmt"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
	"github.com/urfave/sflags"
)

// NewCommand creates a new Cobra command with type-safe configuration handling.
//
// It wraps the provided Cobra command with automatic configuration loading,
// populating flags from the config struct, and executing the command with
// configuration management.
//
// A flag is named after its field's mapstructure key path, so --log-level sets
// log.level; see registerConfigFlags. Set a flag tag name on a field to choose
// its flag name instead. If the config is a KeyRenamer, a flag is also accepted
// under the names its key had, hidden and deprecated.
func NewCommand[T any](cmd *cobra.Command, runFunc func(context.Context, *T) error, defaultConfig *T, opts ...CommandOpt) *cobra.Command {
	cmd.RunE = CobraRunE(runFunc)

	if err := registerConfigFlags(cmd.Flags(), defaultConfig, sflags.InheritDeprecated(), sflags.InheritHidden()); err != nil {
		panic(fmt.Sprintf("cli: failed to register flags from config type: %v", err))
	}

	addRenamedFlags(cmd.Flags(), renamesOf(defaultConfig))

	for _, opt := range opts {
		opt(cmd)
	}

	return cmd
}

// CommandOpt is a functional option for customizing a Cobra command.
type CommandOpt func(*cobra.Command)

// WithConfigFlag adds a --config/-c flag to the command for specifying a config file path.
func WithConfigFlag(defaultConfigFile string) func(*cobra.Command) {
	return func(cmd *cobra.Command) {
		cmd.Flags().StringP("config", "c", defaultConfigFile, "config file")
	}
}

// WithGlobalZerologLevel returns a CommandOpt that sets the global zerolog log level.
func WithGlobalZerologLevel(level zerolog.Level) CommandOpt {
	return func(_ *cobra.Command) {
		zerolog.SetGlobalLevel(level)
	}
}

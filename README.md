# CLI - Cobra Command Framework with Viper Configuration

A lightweight Go library that simplifies building CLI applications with [Cobra](https://github.com/spf13/cobra) commands and [Viper](https://github.com/spf13/viper) configuration management. It provides sensible defaults for configuration loading, structured logging, and type-safe command execution.

## Features

- **Type-safe command builders** using Go generics for zero-boilerplate command setup
- **Automatic configuration loading** from files, environment variables, and flags
- **Structured logging** with [zerolog](https://github.com/rs/zerolog) and file rotation support
- **Context management** for passing application metadata through command execution
- **Flexible command options** for customizing command behavior

## Installation

```bash
go get github.com/dioad/cli
```

## Quick Start

### Basic Command with Configuration

```go
package main

import (
	"context"
	"fmt"
	"github.com/dioad/cli"
	"github.com/spf13/cobra"
)

type AppConfig struct {
	Name    string `mapstructure:"name"`
	Version string `mapstructure:"version"`
}

func main() {
	cfg := &AppConfig{
		Name:    "myapp",
		Version: "1.0.0",
	}

	cmd := &cobra.Command{
		Use:   "greet",
		Short: "Greet the user",
	}

	// Register command with type-safe config handling
	cli.NewCommand(cmd, greetCommand, cfg)

	err := cmd.Execute()
	if err != nil {
		panic(err)
	}
}

func greetCommand(ctx context.Context, cfg *AppConfig) error {
	fmt.Printf("Hello from %s v%s\n", cfg.Name, cfg.Version)
	return nil
}
```

### With Configuration File

Configuration files are loaded from multiple locations in order of precedence:

1. Path specified by `--config` flag
2. Environment variables with prefix `APPNAME_`
3. User config directory: `$HOME/.config/{orgName}/{appName}/config.yaml`
4. System config: `/etc/{orgName}/{appName}/config.yaml`
5. Current directory: `./config.yaml`

Example `config.yaml`:

```yaml
name: myapp
version: 1.0.0
log:
  level: debug
  file: "~/.myapp/logs/app.log"
  max-size: 100    # MB
  max-age: 7       # days
  max-backups: 3
  compress: true
```

## Core Components

### Command Builder

Create Cobra commands with type-safe configuration:

```go
func NewCommand[T any](
	cmd *cobra.Command,
	runFunc func(context.Context, *T) error,
	defaultConfig *T,
	opts ...CommandOpt,
) *cobra.Command
```

Each field of the config gets a flag, named after its config key. A value
written as one string but held in a struct, such as a `util.MaskedString`, has
none unless its type is itself a flag value, so set a secret in the config file
or the environment.

**Example:**

```go
type ServerConfig struct {
	Port int    `mapstructure:"port"`
	Host string `mapstructure:"host"`
}

cfg := &ServerConfig{Port: 8080, Host: "localhost"}

cmd := cli.NewCommand(
	&cobra.Command{
		Use:   "serve",
		Short: "Start the server",
	},
	func(ctx context.Context, cfg *ServerConfig) error {
		fmt.Printf("Starting server on %s:%d\n", cfg.Host, cfg.Port)
		return nil
	},
	cfg,
	cli.WithConfigFlag("config.yaml"),
)
```

### Configuration Management

#### InitViperConfig

Initialize Viper with flag parsing and config loading:

```go
type Config struct {
	Debug   bool   `mapstructure:"debug"`
	LogFile string `mapstructure:"log-file"`
}

cfg := &Config{}
err := cli.InitViperConfig("myorg", "myapp", cfg)
if err != nil {
	panic(err)
}
```

#### InitConfig

Load configuration from files and environment with Cobra command context:

```go
func InitConfig(
	orgName, appName string,
	cmd *cobra.Command,
	cfgFile string,
	cfg interface{},
) (*CommonConfig, error)
```

Returns `CommonConfig` with logging configuration and populates the provided config struct.

### Path Helpers

Get default paths for configuration and persistence:

```go
// Get user's config directory
configPath, err := cli.DefaultConfigPath("myorg", "myapp")

// Get persistence directory (uses /persist in Docker)
persistPath, err := cli.DefaultPersistencePath("myorg", "myapp")

// Get full config file path
configFile, err := cli.DefaultConfigFile("myorg", "myapp", "config")
```

### Context Management

Store and retrieve application metadata through context:

```go
ctx := cli.Context(
	context.Background(),
	cli.SetOrgName("myorg"),
	cli.SetAppName("myapp"),
)

// Later, retrieve from context
orgName := cli.getOrgName(ctx)
appName := cli.getAppName(ctx)
```

### Logging

The `logging` subpackage provides structured logging via zerolog:

```go
import "github.com/dioad/cli/logging"
import "github.com/rs/zerolog/log"

// Configure logging from config
loggingCfg := logging.Config{
	Level:      "debug",
	File:       "~/.myapp/logs/app.log",
	MaxSize:    100,
	MaxBackups: 3,
	Compress:   true,
}

logging.ConfigureCmdLogger(loggingCfg)

// Use structured logging
log.Info().
	Str("user", "alice").
	Int("count", 42).
	Msg("operation completed")
```

**Log Levels:** `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic`

## Architecture Overview

```
Package cli
├── Command Building (NewCommand, CommandOpt)
├── Config Management (InitViperConfig, InitConfig)
├── Path Helpers (DefaultConfigPath, DefaultPersistencePath)
├── Context Management (SetOrgName, SetAppName)
└── Cobra Integration (CobraRunE, CobraRunEWithConfig)

Package logging
├── Configuration (Config struct)
├── Level Management (ConfigureLogLevel)
├── Output Management (ConfigureLogOutput, ConfigureLogFileOutput)
└── Logging Options (WithDefaultLogLevel)
```

## Common Patterns

### Multi-Level Commands

```go
rootCmd := &cobra.Command{Use: "app"}
ctx := cli.Context(
	context.Background(),
	cli.SetOrgName("myorg"),
	cli.SetAppName("myapp"),
)
rootCmd.SetContext(ctx)

// Add subcommands
rootCmd.AddCommand(
	cli.NewCommand(
		&cobra.Command{Use: "start"},
		startCommand,
		&ServerConfig{},
		cli.WithConfigFlag("config.yaml"),
	),
)
```

### Environment Variable Override

All configuration values can be overridden via environment variables using the format:

```
{APPNAME}_{SECTION}_{FIELD}
```

Example:
```bash
MYAPP_LOG_LEVEL=debug MYAPP_PORT=9000 ./myapp
```

### Renamed keys

When you rename a config key, implement `cli.KeyRenamer` on the config type to
keep the old name working in files, presets, environment variables and flags.
Each old name in use is reported as a warning. See
[Renaming a key](doc/config-keys.md#renaming-a-key).

### Presets

A preset is a named group of settings that belong together, such as an
environment's identity provider and endpoint, or the handful of settings a
feature needs. Choosing one sets those keys below the config file, the
environment and flags, so anything set explicitly still wins:

1. flag
2. environment variable
3. config file
4. presets (a later preset replaces an earlier one)
5. flag and Go defaults

```go
presets, err := cli.NewPresetSet(
	cli.Preset{Name: "nonprod", Summary: "lab environment", Values: map[string]any{
		"identity": map[string]any{"url": "https://idp.lab.example"},
	}},
	cli.Preset{Name: "dev", Summary: "development settings", Shorthand: "dev", Values: map[string]any{
		"log": map[string]any{"level": "debug"},
	}},
)

cmd := cli.NewCommand(&cobra.Command{Use: "start"}, start, &ServerConfig{},
	cli.WithPresets(presets))
```

The command then takes `--preset nonprod,dev` (or `--preset nonprod --preset dev`),
`MYAPP_PRESET=nonprod`, or a list in the config file:

```yaml
preset: [nonprod]
```

A flag replaces the environment's and the file's list. A preset that sets
`dev` as its `Shorthand` also adds `--dev`, unless the command already has a
flag of that name. Presets that declare each other in `Conflicts` cannot be
chosen together, and an unknown name is an error listing the available ones.
Startup logs each preset applied with the keys it set.

- `Default: true` (`default: true` in a preset file) makes a preset apply
  whenever the command runs, before any preset chosen by name, so its values
  are the command's defaults. A preset chosen by name that conflicts with a
  default one, in either direction, replaces it: with `nonprod` as the default
  and `Conflicts: ["nonprod"]` on `prod`, `--preset prod` gives production and
  none of nonprod's values. Two default presets must not conflict.
- `Compute` gives a preset values that are only known at startup, such as an
  address of the machine; they replace the static values of the same key. It
  can call `cli.ExplicitKey(ctx, "some.key")` to find out whether the operator
  already set a key by flag, environment variable or config file, and return
  nothing for it, so a value the operator chose is never blocked by a
  computation that fails or guesses.
- `LoadPresetFS` and `LoadPresetDir` read presets from YAML, so a service can
  ship its environments as embedded data and let a user directory add or
  override them. Pass the lists to `NewPresetSet` in that order; a later preset
  of the same name replaces an earlier one.
- `WithConfigPresets(presets)` on `NewConfigCommand` makes `config validate`
  and `config show` use the configuration a preset builds, with the same
  `--preset` and shorthand flags and the file's `preset` list. `preset` is not an unknown key
  to the strict file check on a command that takes presets.

`config show` prints the configuration a service would run with, and where each
value comes from, in the order of precedence above (a flag given to the service
itself is not known to it):

```console
$ myapp config show --preset nonprod
# Effective configuration. Flags given to the service itself are not shown.
identity:
    url: https://idp.lab.example # preset nonprod
log:
    level: debug # file
```

A value is `default`, `file`, `preset <name>` or `env <VARIABLE>` (with
`WithConfigEnvPrefix`). A secret held in a `util.MaskedString` is masked, including one in a
list or map of blocks. Each field of a list item reports the source of the list.

A preset file looks like this:

```yaml
summary: Lab environment.
shorthand: nonprod      # optional: adds --nonprod
conflicts: [prod]       # optional
values:
  identity:
    url: https://idp.lab.example
```

### Docker Support

The library automatically detects Docker environments:

```go
if cli.IsDocker() {
	// Use /persist and /config directories
}
```

Configuration and persistence paths default to container volumes when running in Docker.

## Examples

See the `example/` directory for a complete working example demonstrating logging configuration and level testing.

[`examples/config-command`](examples/config-command/README.md) shows a service with
`config validate`, `config example`, `config schema` and `config show`
subcommands, from `cli.NewConfigCommand`. [Config keys for Dioad services](doc/config-keys.md)
records the key vocabulary the services share and how keys, flags and
environment variables relate.

## Dependencies

- [spf13/cobra](https://github.com/spf13/cobra) - CLI framework
- [spf13/viper](https://github.com/spf13/viper) - Configuration management
- [spf13/pflag](https://github.com/spf13/pflag) - Command-line flag parsing
- [rs/zerolog](https://github.com/rs/zerolog) - Structured logging
- [dioad/util](https://github.com/dioad/util) - Utility functions

## License

See LICENSE file for details.

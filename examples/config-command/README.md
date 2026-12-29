# config-command

A small service command with the three `config` subcommands that
`cli.NewConfigCommand` provides. Its `run` command prints a greeting and exits,
so the example starts no long-lived process.

```console
$ go run ./examples/config-command config example
# what to say
greeting: hello
# how many times to say it
repeat: 1
# how long to keep running after a stop request
shutdown-drain-delay: 5s
# address of the management listener
management-listen-address: 127.0.0.1:4444
```

`config validate` checks a file without running the service, and reports every
problem together. For a file with a misspelt key and a value `Validate` rejects:

```console
$ cat greeter.yaml
greeting: hi
repeat: 0
management-listen-adress: ":1"

$ go run ./examples/config-command config validate --config greeter.yaml
greeter.yaml:
  management-listen-adress: unknown key
  repeat must be at least 1, got 0
Error: greeter.yaml: 2 configuration problem(s) found (environment overrides applied)
```

The example passes `cli.WithConfigEnvPrefix("greeter")`, so `config validate`
applies the environment variables `run` would, and says so. With `GREETER_REPEAT=2`
set, the file above has one problem, not two. `--ignore-env` checks the file by
itself:

```console
$ GREETER_REPEAT=2 go run ./examples/config-command config validate --config greeter.yaml --ignore-env
greeter.yaml:
  management-listen-adress: unknown key
  repeat must be at least 1, got 0
Error: greeter.yaml: 2 configuration problem(s) found (environment overrides not applied)
```

`config schema` prints a JSON Schema for editors and validators.

`config show` prints the configuration `run` would use and where each value
comes from, so you can see which of a default, the file or an environment
variable won:

```console
$ GREETER_REPEAT=2 go run ./examples/config-command config show
# Effective configuration. Flags given to the service itself are not shown.
# what to say
greeting: hello # default
# how many times to say it
repeat: 2 # env GREETER_REPEAT
# how long to keep running after a stop request
shutdown-drain-delay: 5s # default
# address of the management listener
management-listen-address: 127.0.0.1:4444 # default
```

The flags follow the config keys: `management-listen-address` is
`--management-listen-address` on `run`. See
[Config keys for Dioad services](../../doc/config-keys.md) for the vocabulary.

`main_test.go` runs each of these commands.

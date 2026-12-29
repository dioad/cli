# Config keys for Dioad services

Dioad services share one vocabulary for config keys, so an operator who knows
one service can read another's config. `dioad/connect`'s servers set the
convention; this page records it. The same keys are the flag and environment
names: see [Keys, flags and environment variables](#keys-flags-and-environment-variables).

A runnable service that follows these rules, with `config validate`,
`config example` and `config schema`, is in
[`examples/config-command`](../examples/config-command/README.md).

## Vocabulary

| Setting | Key | Notes |
|---|---|---|
| Logging | `log.*` | `log.level`, `log.file`, `log.use-local-time`, and so on. Provided by `cli.CommonConfig`. |
| Management listener | `management-listen-address` | Address for health, metrics and status. An empty address disables the listener. |
| TLS for the management listener | `management-tls-server` | TLS settings for this listener. |
| Unauthenticated management listener beyond loopback | `management-allow-unauthenticated-non-loopback` | Allows this listener to bind beyond loopback without client authentication. |
| PROXY protocol on the management listener | `management-enable-proxy-protocol` | Accept a PROXY protocol header from the upstream proxy. |
| Prometheus metrics | `enable-prometheus-metrics` | Serve metrics on the management listener. |
| Diagnostics | `enable-debug` | Expose pprof and verbose diagnostics for development. |
| TLS for a listener | `tls-server` | Not `tls-server-config`: the type says it is config. |
| TLS for an outbound connection | `tls-client` | Not `tls-client-config`. |
| Time to keep serving after a stop request | `shutdown-drain-delay` | A duration (`5s`) between failing readiness and closing the listeners. |
| Event broker | `event-broker` | A block with `broker-url` and `tls-client`, shared by the eventbroker SDK's `service.PublisherConfig` and `service.SubscriberConfig`. |
| Named groups of settings | `preset` | A list of preset names (`preset: [nonprod]`), also `--preset a,b` and `<APP>_PRESET`. Presets set keys below the file, the environment and flags. See [Presets](../README.md#presets). |
| Listening without authentication | `allow-unauthenticated`, and `allow-unauthenticated-non-loopback` | The second, narrower key lets a listener that is not on loopback run without authentication. Without it, such a listener is rejected unless the TLS config requires client certificates. Set it only when the network in front of the listener is trusted. |

To use the management and shutdown keys, embed
[`http.OperationsConfig`](https://pkg.go.dev/github.com/dioad/net/http#OperationsConfig)
with `mapstructure:",squash"`, as `connect-server` does. This puts the keys at
the top level. The `connect` agent has a separate `management` block for its
own local listener, which it converts to `OperationsConfig`.

## Keys, flags and environment variables

A setting has one name, derived from its config key:

| Config key | Flag | Environment variable (`<APP>` is the app name) |
|---|---|---|
| `log.level` | `--log-level` | `<APP>_LOG_LEVEL` |
| `management-listen-address` | `--management-listen-address` | `<APP>_MANAGEMENT_LISTEN_ADDRESS` |
| `cors-allowed-origins` | `--cors-allowed-origins` | `<APP>_CORS_ALLOWED_ORIGINS` |

`cli.NewCommand` names a flag after its field's `mapstructure` key path, and
binds it to that key, so the flag, the file and the environment all set the
same value. A struct squashed into its parent (`mapstructure:",squash"`) adds
no prefix. To choose a flag's name yourself, give the field a `flag:"name"`
tag; its children are then prefixed with it.

A variable sets its setting whether or not the config file lists the key,
including a setting with no flag, such as a secret, and one inside an optional
block. An empty variable sets nothing. A map, or a list of blocks, cannot be
given by a variable. A map has no flag either: write it in the config file.

Flags generated under older names, such as `--logging-level`, are still
accepted as hidden, deprecated aliases.

## Writing a config type

- Give every field a `mapstructure` key in kebab-case and a `desc` tag. The
  `desc` is the flag's help text, the comment in `config example` and the
  description in `config schema`.
- Implement `cli.Validator` (`Validate() error`), reporting problems with
  `configcheck.Collector` so each names its key path.
- Add `cli.NewConfigCommand(kind, newConfig)` to the service's root command, so
  operators can check a file with `config validate` before starting the service.
  Pass `cli.WithConfigEnvPrefix(appName)` so it applies the environment
  variables the service does at startup; without it, it checks the file alone,
  and reports a secret the environment supplies as missing.
- If the config refers to files it can only be fully checked against, implement
  `cli.ReferenceChecker`; `config validate` then reports each file's problems
  under that file's path.
- To get the same findings as errors, for a test or for a command that loads a
  config itself, call `cli.CheckConfigFile`. `cli.WithoutReferenceChecks()`
  checks the file without what it refers to.
- Guard the help text in a test: `require.Empty(t, cli.CheckFlagUsage(root))`.
  It reports a flag with no usage text, and one whose usage text gives a default
  that `--help` already prints. `cli.WithExemptFlagPrefixes` leaves out flags
  from a config type you cannot yet describe.

## Renaming a key

To rename a key without breaking existing files, implement `cli.KeyRenamer` on
the type of the whole config file and list the rename:

```go
func (c *Config) RenamedKeys() []configcheck.Rename {
	return []configcheck.Rename{
		{From: "events.event-broker.url", To: "events.broker-url"},
		{From: "services[].type", To: "services[].kind", Values: map[string]string{"dns": "domain"}},
	}
}
```

`Values` lists values that changed along with the key. `From` can name a whole
block. Add new renames to the end of the list, because they apply in order.
Remove the old field from the struct: while it's there, its flag and
environment variable set the old field and not the new one.

The old name then works in a config file, a preset file, an environment
variable and a flag:

| Where | What the operator sees |
|---|---|
| Startup | A warning in the log for each old name in a file, a preset or a variable. |
| `config validate` | The same warnings after the result. The file is still valid. |
| `config show` | The same warnings at the top, and each value under its new key. |
| An old flag | A message naming the new flag. The old flag isn't in `--help`. |

- If a file sets both the old key and the new one, it's invalid, because either
  could be the one that was meant.
- If both the old variable and the new one are set, the new one is used, with a
  warning.
- A subcommand that reads part of the file into a smaller type gets the renames
  from the type it passes to `cli.WithStrictConfigFile`.
- `config example` and `config schema` list only the new names, so an editor
  that uses the schema marks an old one as unknown.
- `InitViperConfig` and `InitViperConfigWithFlagSet` don't apply renames.

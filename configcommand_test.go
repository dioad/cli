package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/cli"
	"github.com/dioad/util"
)

type tlsBlock struct {
	CertFile string `desc:"path to the certificate" mapstructure:"cert-file"`
}

type serviceConfig struct {
	ListenAddress string            `desc:"address to listen on" mapstructure:"listen-address"`
	Workers       int               `desc:"number of workers" mapstructure:"workers"`
	DrainDelay    time.Duration     `desc:"how long to keep serving after a stop request" mapstructure:"drain-delay"`
	Origins       []string          `desc:"origins allowed by CORS" mapstructure:"cors-allowed-origins"`
	TLS           tlsBlock          `mapstructure:"tls-server"`
	Labels        map[string]string `desc:"free-form labels" mapstructure:"labels"`
	Ignored       string            `mapstructure:"-"`
}

func newServiceConfig() cli.Validator {
	return &serviceConfig{ListenAddress: ":8080", Workers: 4, DrainDelay: 5 * time.Second}
}

func (c *serviceConfig) Validate() error {
	if c.Workers < 1 {
		return errors.New("workers must be at least 1")
	}

	return nil
}

func runConfigCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()

	return runConfigCommandFor(t, newServiceConfig, nil, args...)
}

func runConfigCommandFor(t *testing.T, newConfig func() cli.Validator, opts []cli.ConfigCommandOpt, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", newConfig, opts...))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"config"}, args...))
	err := root.Execute()

	return out.String(), err
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := t.TempDir() + "/svc.yaml"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestConfigValidate_AcceptsAGoodFile(t *testing.T) {
	t.Parallel()
	path := writeConfig(t, "listen-address: ':9000'\nworkers: 2\n")

	out, err := runConfigCommand(t, "validate", "--config", path)

	require.NoError(t, err)
	assert.Equal(t, path+" is valid (environment overrides not applied)\n", out)
}

func TestConfigValidate_ReportsEveryProblemTogether(t *testing.T) {
	t.Parallel()
	path := writeConfig(t, "workers: 0\nlisten-adress: ':1'\ntls-server:\n  cert: x\n")

	out, err := runConfigCommand(t, "validate", "--config", path)

	require.ErrorContains(t, err, "3 configuration problem(s) found")
	assert.Contains(t, out, "listen-adress", "a misspelt key is named")
	assert.Contains(t, out, "tls-server.cert", "an unknown nested key is reported with its full path")
	assert.Contains(t, out, "workers must be at least 1", "a setting Validate rejects is reported with them")
}

func TestConfigValidate_ReportsAFileThatCannotBeRead(t *testing.T) {
	t.Parallel()

	_, err := runConfigCommand(t, "validate", "--config", t.TempDir()+"/missing.yaml")

	require.ErrorContains(t, err, "reading config file")
}

func TestConfigValidate_UsesTheDefaultFile(t *testing.T) {
	t.Parallel()
	path := writeConfig(t, "workers: 3\n")
	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", newServiceConfig, cli.WithConfigCommandFile(path)))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"config", "validate"})

	require.NoError(t, root.Execute())
	assert.Equal(t, path+" is valid (environment overrides not applied)\n", out.String())
}

func TestConfigExample_ListsEverySettingWithItsDescriptionAndDefault(t *testing.T) {
	t.Parallel()

	out, err := runConfigCommand(t, "example")

	require.NoError(t, err)
	assert.Equal(t, `# address to listen on
listen-address: :8080
# number of workers
workers: 4
# how long to keep serving after a stop request
drain-delay: 5s
# origins allowed by CORS
cors-allowed-origins: []
tls-server:
    # path to the certificate
    cert-file: ""
# free-form labels
labels: {}
`, out)
}

func TestConfigExample_IsAValidConfigFile(t *testing.T) {
	t.Parallel()
	out, err := runConfigCommand(t, "example")
	require.NoError(t, err)

	validated, err := runConfigCommand(t, "validate", "--config", writeConfig(t, out))

	require.NoError(t, err, validated)
}

func TestConfigSchema_DescribesEachKeyAndRejectsOthers(t *testing.T) {
	t.Parallel()

	out, err := runConfigCommand(t, "schema")

	require.NoError(t, err)
	var schema struct {
		Type                 string                    `json:"type"`
		AdditionalProperties bool                      `json:"additionalProperties"`
		Properties           map[string]map[string]any `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &schema))
	assert.Equal(t, "object", schema.Type)
	assert.False(t, schema.AdditionalProperties, "an unknown key is rejected")
	assert.Equal(t, "string", schema.Properties["listen-address"]["type"])
	assert.Equal(t, "address to listen on", schema.Properties["listen-address"]["description"])
	assert.Equal(t, "integer", schema.Properties["workers"]["type"])
	assert.Equal(t, "string", schema.Properties["drain-delay"]["type"], "a duration is written as a string")
	assert.Equal(t, "array", schema.Properties["cors-allowed-origins"]["type"])
	assert.Equal(t, "object", schema.Properties["tls-server"]["type"])
	assert.NotContains(t, schema.Properties, "Ignored")
}

func TestConfigCommand_ExampleAndSchemaCanBeSuppliedByTheService(t *testing.T) {
	t.Parallel()
	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", newServiceConfig,
		cli.WithConfigExample(func() ([]byte, error) { return []byte("custom example\n"), nil }),
		cli.WithConfigSchema(func() ([]byte, error) { return []byte("{}\n"), nil }),
	))

	for args, want := range map[string]string{"example": "custom example\n", "schema": "{}\n"} {
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"config", args})
		require.NoError(t, root.Execute())
		assert.Equal(t, want, out.String())
	}
}

func TestConfigCommand_HelpCanBeExtendedByTheService(t *testing.T) {
	t.Parallel()
	opts := []cli.ConfigCommandOpt{
		cli.WithConfigValidateHelp("Plugin config blocks are not checked."),
		cli.WithConfigExampleHelp("Tunnel types come from the installed plugins."),
		cli.WithConfigSchemaHelp("The schema does not cover plugin config blocks."),
	}

	for subcommand, want := range map[string]string{
		"validate": "Plugin config blocks are not checked.",
		"example":  "Tunnel types come from the installed plugins.",
		"schema":   "The schema does not cover plugin config blocks.",
	} {
		out, err := runConfigCommandFor(t, newServiceConfig, opts, subcommand, "--help")

		require.NoError(t, err)
		assert.Contains(t, out, "svc config file", "%s keeps its own help", subcommand)
		assert.Contains(t, out, want, "%s adds the service's text", subcommand)
	}
}

func TestConfigSchema_PrintsAVariantWhenItsFlagIsGiven(t *testing.T) {
	t.Parallel()
	opts := []cli.ConfigCommandOpt{
		cli.WithConfigSchema(func() ([]byte, error) { return []byte("main\n"), nil }),
		cli.WithConfigSchemaVariant("discovery-file", "print the schema of a discovery file",
			func() ([]byte, error) { return []byte("discovery\n"), nil }),
		cli.WithConfigSchemaVariant("manifest", "print the schema of a plugin manifest",
			func() ([]byte, error) { return []byte("manifest\n"), nil }),
	}

	t.Run("no flag prints the config file's schema", func(t *testing.T) {
		t.Parallel()
		out, err := runConfigCommandFor(t, newServiceConfig, opts, "schema")

		require.NoError(t, err)
		assert.Equal(t, "main\n", out)
	})

	t.Run("a variant's flag prints that variant", func(t *testing.T) {
		t.Parallel()
		out, err := runConfigCommandFor(t, newServiceConfig, opts, "schema", "--manifest")

		require.NoError(t, err)
		assert.Equal(t, "manifest\n", out)
	})

	t.Run("the flag is described in the help", func(t *testing.T) {
		t.Parallel()
		out, err := runConfigCommandFor(t, newServiceConfig, opts, "schema", "--help")

		require.NoError(t, err)
		assert.Contains(t, out, "print the schema of a discovery file")
	})

	t.Run("two variants cannot be asked for together", func(t *testing.T) {
		t.Parallel()
		_, err := runConfigCommandFor(t, newServiceConfig, opts, "schema", "--manifest", "--discovery-file")

		require.ErrorContains(t, err, "none of the others can be")
	})
}

func ExampleNewConfigCommand() {
	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", newServiceConfig))

	file, _ := os.CreateTemp("", "svc-*.yaml")
	defer func() { _ = os.Remove(file.Name()) }()
	_, _ = file.WriteString("workers: 0\nlisten-adress: ':1'\n")
	_ = file.Close()

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"config", "validate", "--config", file.Name()})
	_ = root.Execute()

	fmt.Print(strings.ReplaceAll(out.String(), file.Name(), "svc.yaml"))
	// Output:
	// svc.yaml:
	//   listen-adress: unknown key
	//   workers must be at least 1
	// Error: svc.yaml: 2 configuration problem(s) found (environment overrides not applied)
}

type showConfig struct {
	Listen   string            `desc:"address to listen on" mapstructure:"listen"`
	Workers  int               `desc:"number of workers" mapstructure:"workers"`
	Drain    time.Duration     `desc:"drain delay" mapstructure:"drain-delay"`
	Token    util.MaskedString `desc:"api token" mapstructure:"token"`
	TLS      *tlsBlock         `desc:"tls" mapstructure:"tls"`
	Identity tlsBlock          `mapstructure:"identity"`
}

func (c *showConfig) Validate() error { return nil }

func newShowConfig() cli.Validator {
	return &showConfig{Listen: ":8080", Workers: 4, Drain: 5 * time.Second}
}

func TestConfigShow_SaysWhereEachValueComesFrom(t *testing.T) {
	set, err := cli.NewPresetSet(cli.Preset{Name: "lab", Values: map[string]any{"workers": 9, "identity": map[string]any{"cert-file": "lab.pem"}, "listen": ":lab"}})
	require.NoError(t, err)
	path := writeConfig(t, "listen: ':file'\ntoken: hunter2\n")
	t.Setenv("SHOWTEST_WORKERS", "12")

	out, err := runConfigCommandFor(t, newShowConfig,
		[]cli.ConfigCommandOpt{cli.WithConfigEnvPrefix("showtest"), cli.WithConfigPresets(set)},
		"show", "--config", path, "--preset", "lab")

	require.NoError(t, err, out)
	assert.Contains(t, out, "listen: :file # file")
	assert.Contains(t, out, "workers: 12 # env SHOWTEST_WORKERS")
	assert.Contains(t, out, "cert-file: lab.pem # preset lab")
	assert.Contains(t, out, "drain-delay: 5s # default")
	assert.Contains(t, out, "tls: null # default (not set)")
	assert.NotContains(t, out, "hunter2", "a secret is masked")
	assert.Contains(t, out, "token:")
}

func TestConfigShow_IgnoreEnvLeavesTheEnvironmentOut(t *testing.T) {
	t.Setenv("SHOWTEST_WORKERS", "12")

	out, err := runConfigCommandFor(t, newShowConfig,
		[]cli.ConfigCommandOpt{cli.WithConfigEnvPrefix("showtest")},
		"show", "--ignore-env")

	require.NoError(t, err, out)
	assert.Contains(t, out, "workers: 4 # default")
}

func TestConfigShow_RejectsAnUnreadableFile(t *testing.T) {
	_, err := runConfigCommandFor(t, newShowConfig, nil, "show", "--config", t.TempDir()+"/absent.yaml")

	require.ErrorContains(t, err, "reading config file")
}

// deprecatedKeys mirrors oidc.ValidatorConfig's unexported embedded struct.
type deprecatedKeys struct {
	OldIssuer string `mapstructure:"old_issuer"`
}

type validatorBlock struct {
	deprecatedKeys `mapstructure:",squash"`

	Issuer string            `desc:"expected issuer" mapstructure:"issuer"`
	Secret util.MaskedString `mapstructure:"secret"`
}

type validatorListConfig struct {
	Validators []validatorBlock          `mapstructure:"validators"`
	Pointers   []*validatorBlock         `mapstructure:"pointers"`
	Named      map[string]validatorBlock `mapstructure:"named"`
}

func (c *validatorListConfig) Validate() error { return nil }

func newValidatorListConfig() cli.Validator { return &validatorListConfig{} }

func TestConfigShow_WalksCollectionsOfStructs(t *testing.T) {
	t.Parallel()
	path := writeConfig(t, `
validators:
  - issuer: https://one.example
    secret: hunter2
pointers:
  - issuer: https://two.example
  -
named:
  three:
    issuer: https://three.example
    secret: hunter3
`)

	out, err := runConfigCommandFor(t, newValidatorListConfig, nil, "show", "--config", path)

	require.NoError(t, err, out)
	assert.Contains(t, out, "issuer: https://one.example # file")
	assert.Contains(t, out, "issuer: https://two.example # file")
	assert.Contains(t, out, "issuer: https://three.example # file")
	assert.Contains(t, out, "old_issuer:")
	assert.Regexp(t, `secret: .*\*.* # file`, out)
	assert.NotContains(t, out, "hunter")
}

func TestConfigExample_WalksCollectionsOfStructs(t *testing.T) {
	t.Parallel()

	out, err := cli.ConfigExample(&validatorListConfig{
		Validators: []validatorBlock{{Issuer: "https://one.example", Secret: *util.NewMaskedString("hunter2")}},
		Named:      map[string]validatorBlock{"two": {Issuer: "https://two.example"}},
	})

	require.NoError(t, err)
	assert.Contains(t, string(out), "issuer: https://one.example")
	assert.Contains(t, string(out), "issuer: https://two.example")
	assert.Contains(t, string(out), "# expected issuer")
	assert.NotContains(t, string(out), "hunter2")
}

func TestConfigShow_DoesNotPanicOnAValueItCannotEncode(t *testing.T) {
	t.Parallel()
	newConfig := func() cli.Validator { return &anyConfig{Extra: []any{validatorBlock{}}} }

	out, err := runConfigCommandFor(t, newConfig, nil, "show")

	require.NoError(t, err, out)
	assert.Contains(t, out, "extra: (cannot be shown) # default")
}

type anyConfig struct {
	Extra any `mapstructure:"extra"`
}

func (c *anyConfig) Validate() error { return nil }

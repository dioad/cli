package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/cli"
	"github.com/dioad/config/configcheck"
)

type renamedService struct {
	Name string `mapstructure:"name"`
	Kind string `mapstructure:"kind"`
}

type renamedEvents struct {
	BrokerURL string   `desc:"broker address" mapstructure:"broker-url"`
	Mode      string   `desc:"delivery mode"  mapstructure:"mode"`
	Topics    []string `desc:"topics"         mapstructure:"topics"`
}

// renamedConfig once had the block "publisher", now "events", in which
// "url" became "broker-url".
type renamedConfig struct {
	Events   renamedEvents    `mapstructure:"events"`
	Services []renamedService `mapstructure:"services"`
	Port     int              `desc:"port" mapstructure:"port"`
}

func (c *renamedConfig) Validate() error { return nil }

func (c *renamedConfig) RenamedKeys() []configcheck.Rename {
	return []configcheck.Rename{
		{From: "publisher", To: "events"},
		{From: "events.url", To: "events.broker-url"},
		{From: "events.delivery", To: "events.mode", Values: map[string]string{"dns": "domain"}},
		{From: "services[].type", To: "services[].kind", Values: map[string]string{"dns": "domain"}},
	}
}

func newRenamedConfig() cli.Validator { return &renamedConfig{} }

// eventsOnly is the part of renamedConfig's file that a subcommand reads.
type eventsOnly struct {
	Events renamedEvents `mapstructure:"events"`
}

const oldNames = `
publisher:
  url: nats://file
  delivery: dns
services:
  - name: web
    type: dns
`

// loadRenamed loads content with InitConfig.
func loadRenamed(t *testing.T, content string) (renamedConfig, error) {
	t.Helper()
	var cfg renamedConfig
	_, err := cli.InitConfig("testorg", "renametest", newTestCmd(t, writeConfig(t, content)), &cfg, cli.WithoutLogging())

	return cfg, err
}

func showRenamed(t *testing.T, content string, opts ...cli.ConfigCommandOpt) string {
	t.Helper()
	opts = append(opts, cli.WithConfigEnvPrefix("renametest"))
	out, err := runConfigCommandFor(t, newRenamedConfig, opts, "show", "--config", writeConfig(t, content))
	require.NoError(t, err, out)

	return out
}

func validateRenamed(t *testing.T, content string) (string, error) {
	t.Helper()
	path := writeConfig(t, content)
	out, err := runConfigCommandFor(t, newRenamedConfig, []cli.ConfigCommandOpt{cli.WithConfigEnvPrefix("renametest")}, "validate", "--config", path)

	return strings.ReplaceAll(out, path, "svc.yaml"), err
}

// captureLog returns what the global logger writes during the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&out)
	t.Cleanup(func() { log.Logger = previous })

	return &out
}

func TestRenamedKeys_InitConfigAcceptsAFileWithOldNames(t *testing.T) {
	logged := captureLog(t)

	cfg, err := loadRenamed(t, oldNames)

	require.NoError(t, err)
	assert.Equal(t, renamedConfig{
		Events:   renamedEvents{BrokerURL: "nats://file", Mode: "domain"},
		Services: []renamedService{{Name: "web", Kind: "domain"}},
	}, cfg)
	assert.Equal(t, 4, strings.Count(logged.String(), `"level":"warn"`), logged.String())
	assert.Contains(t, logged.String(), "services[0].type: is deprecated, use services[0].kind")
}

func TestRenamedKeys_InitConfigSaysNothingAboutAFileWithNewNames(t *testing.T) {
	logged := captureLog(t)

	cfg, err := loadRenamed(t, "events:\n  broker-url: nats://file\n")

	require.NoError(t, err)
	assert.Equal(t, "nats://file", cfg.Events.BrokerURL)
	assert.Empty(t, logged.String())
}

func TestRenamedKeys_InitConfigRejectsBothNamesInOneFile(t *testing.T) {
	_, err := loadRenamed(t, "events:\n  url: nats://old\n  broker-url: nats://new\n")

	require.ErrorContains(t, err, "events.url: is the old name of events.broker-url, which is also set")
}

func TestRenamedKeys_OldVariables(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want renamedEvents
		logs string
	}{
		{
			name: "replace the file's value",
			env:  map[string]string{"RENAMETEST_EVENTS_URL": "nats://env"},
			want: renamedEvents{BrokerURL: "nats://env"},
			logs: "environment variable RENAMETEST_EVENTS_URL is deprecated, use RENAMETEST_EVENTS_BROKER_URL",
		},
		{
			name: "work under every name the key had",
			env:  map[string]string{"RENAMETEST_PUBLISHER_URL": "nats://env"},
			want: renamedEvents{BrokerURL: "nats://env"},
			logs: "environment variable RENAMETEST_PUBLISHER_URL is deprecated, use RENAMETEST_EVENTS_BROKER_URL",
		},
		{
			name: "give way to the new variable",
			env:  map[string]string{"RENAMETEST_EVENTS_URL": "nats://old", "RENAMETEST_EVENTS_BROKER_URL": "nats://new"},
			want: renamedEvents{BrokerURL: "nats://new"},
			logs: "RENAMETEST_EVENTS_URL is deprecated, and is ignored because RENAMETEST_EVENTS_BROKER_URL is set",
		},
		{
			name: "take the values the old name took",
			env:  map[string]string{"RENAMETEST_PUBLISHER_DELIVERY": "dns"},
			want: renamedEvents{BrokerURL: "nats://file", Mode: "domain"},
			logs: `with the value \"domain\" in place of \"dns\"`,
		},
		{
			name: "set nothing when empty",
			env:  map[string]string{"RENAMETEST_EVENTS_URL": ""},
			want: renamedEvents{BrokerURL: "nats://file"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, value := range tt.env {
				t.Setenv(name, value)
			}
			logged := captureLog(t)

			cfg, err := loadRenamed(t, "events:\n  broker-url: nats://file\n")

			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Events)
			if tt.logs == "" {
				assert.Empty(t, logged.String())
			} else {
				assert.Contains(t, logged.String(), tt.logs)
				assert.Equal(t, 1, strings.Count(logged.String(), "\n"), "one warning for each variable")
			}
		})
	}
}

func TestRenamedKeys_AnOldVariableIsReadAsTheNewOneIs(t *testing.T) {
	for _, value := range []string{"a", "a,b", "a b"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("RENAMETEST_EVENTS_TOPICS", value)
			byNew, _, err := runRenamed(t, "")
			require.NoError(t, err)

			t.Setenv("RENAMETEST_EVENTS_TOPICS", "")
			t.Setenv("RENAMETEST_PUBLISHER_TOPICS", value)
			byOld, _, err := runRenamed(t, "")
			require.NoError(t, err)

			assert.NotEmpty(t, byNew.Topics)
			assert.Equal(t, byNew, byOld)
		})
	}
}

// swappedConfig gave the name "address" to another setting.
type swappedConfig struct {
	Address string `mapstructure:"address"`
	Listen  string `mapstructure:"listen"`
}

func (c *swappedConfig) RenamedKeys() []configcheck.Rename {
	return []configcheck.Rename{{From: "address", To: "listen"}}
}

func TestRenamedKeys_AVariableOfACurrentKeyIsNotAnOldOne(t *testing.T) {
	t.Setenv("RENAMETEST_ADDRESS", "public.example")

	var cfg swappedConfig
	_, err := cli.InitConfig("testorg", "renametest", newTestCmd(t, ""), &cfg, cli.WithoutLogging())

	require.NoError(t, err)
	assert.Equal(t, swappedConfig{Address: "public.example"}, cfg)
}

// runRenamed runs a command whose config is a renamedConfig.
func runRenamed(t *testing.T, content string, args ...string) (renamedEvents, string, error) {
	t.Helper()
	var got renamedEvents
	var out bytes.Buffer
	cmd := cli.NewCommand(&cobra.Command{Use: "svc", SilenceUsage: true, SilenceErrors: true},
		func(_ context.Context, c *renamedConfig) error {
			got = c.Events

			return nil
		},
		&renamedConfig{}, cli.WithConfigFlag(writeConfig(t, content)), cli.WithStrictConfigFile[renamedConfig]())
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(cli.Context(t.Context(), cli.SetOrgName("testorg"), cli.SetAppName("renametest")))

	return got, out.String(), err
}

func TestRenamedKeys_OldFlagsReplaceTheVariableAndTheFile(t *testing.T) {
	t.Setenv("RENAMETEST_EVENTS_URL", "nats://env")

	got, out, err := runRenamed(t, oldNames, "--events-url", "nats://flag", "--publisher-delivery", "dns")

	require.NoError(t, err)
	assert.Equal(t, renamedEvents{BrokerURL: "nats://flag", Mode: "domain"}, got)
	assert.Contains(t, out, "--events-url has been deprecated, use --events-broker-url")
}

func TestRenamedKeys_OldFlagsAreNotInTheHelp(t *testing.T) {
	_, out, err := runRenamed(t, "", "--help")

	require.NoError(t, err)
	assert.Contains(t, out, "--events-broker-url")
	assert.NotContains(t, out, "--events-url")
	assert.NotContains(t, out, "--publisher")
}

func TestRenamedKeys_TheStrictCheckReportsAConflictWithTheOtherProblems(t *testing.T) {
	_, _, err := runRenamed(t, "events:\n  url: old\n  broker-url: new\nprot: 1\n")

	assert.Equal(t, []configcheck.Finding{
		{Path: "events.url", Message: "is the old name of events.broker-url, which is also set: remove events.url"},
		{Path: "prot", Message: "unknown key"},
	}, requireFindings(t, err))
}

func TestRenamedKeys_ASubcommandUsesTheRenamesOfTheWholeFile(t *testing.T) {
	t.Setenv("RENAMETEST_PUBLISHER_TOPICS", "a")
	var got eventsOnly
	cmd := cli.NewCommand(&cobra.Command{Use: "sub", SilenceUsage: true, SilenceErrors: true},
		func(_ context.Context, c *eventsOnly) error {
			got = *c

			return nil
		},
		&eventsOnly{}, cli.WithConfigFlag(writeConfig(t, oldNames)), cli.WithStrictConfigFile[renamedConfig]())
	cmd.SetArgs([]string{"--publisher-delivery", "direct"})
	cmd.SetErr(&bytes.Buffer{})

	err := cmd.ExecuteContext(cli.Context(t.Context(), cli.SetOrgName("testorg"), cli.SetAppName("renametest")))

	require.NoError(t, err)
	assert.Equal(t, renamedEvents{BrokerURL: "nats://file", Mode: "direct", Topics: []string{"a"}}, got.Events)
}

func TestRenamedKeys_ConfigValidateWarnsWithoutFailing(t *testing.T) {
	t.Setenv("RENAMETEST_PUBLISHER_TOPICS", "a")

	out, err := validateRenamed(t, "events:\n  url: nats://file\n")

	require.NoError(t, err)
	assert.Equal(t, `svc.yaml is valid (environment overrides applied)
Deprecated settings, which still work:
  events.url: is deprecated, use events.broker-url
  environment variable RENAMETEST_PUBLISHER_TOPICS is deprecated, use RENAMETEST_EVENTS_TOPICS
`, out)
}

func TestRenamedKeys_ConfigValidateCountsOnlyProblems(t *testing.T) {
	t.Parallel()

	out, err := validateRenamed(t, "events:\n  url: old\n  broker-url: new\n  delivery: dns\nprot: 1\n")

	require.ErrorContains(t, err, "2 configuration problem(s) found")
	assert.Equal(t, `svc.yaml:
  events.url: is the old name of events.broker-url, which is also set: remove events.url
  prot: unknown key
Deprecated settings, which still work:
  events.delivery: is deprecated, use events.mode with the value "domain" in place of "dns"
Error: svc.yaml: 2 configuration problem(s) found (environment overrides applied)
`, out)
}

func TestRenamedKeys_ConfigShowNamesTheSourceOfEachValue(t *testing.T) {
	t.Setenv("RENAMETEST_PUBLISHER_DELIVERY", "dns")

	out := showRenamed(t, "events:\n  url: nats://file\n")

	assert.Contains(t, out, "broker-url: nats://file # file")
	assert.Contains(t, out, "mode: domain # env RENAMETEST_PUBLISHER_DELIVERY")
	assert.Contains(t, out, "#   events.url: is deprecated, use events.broker-url\n")
}

func TestRenamedKeys_PresetsMayUseOldNames(t *testing.T) {
	t.Parallel()
	set, err := cli.NewPresetSet(cli.Preset{Name: "lab", Default: true, Values: map[string]any{
		"publisher": map[string]any{"url": "nats://lab", "delivery": "dns"},
		"port":      9,
	}})
	require.NoError(t, err)

	out := showRenamed(t, "events:\n  mode: direct\n", cli.WithConfigPresets(set))

	assert.Contains(t, out, "broker-url: nats://lab # preset lab")
	assert.Contains(t, out, "mode: direct # file")
	assert.Contains(t, out, "port: 9 # preset lab")
	assert.Contains(t, out, "preset lab: publisher: is deprecated, use events")
}

func TestRenamedKeys_DecodeConfigFileAcceptsOldNames(t *testing.T) {
	t.Parallel()
	var cfg renamedConfig

	require.NoError(t, cli.DecodeConfigFile(writeConfig(t, oldNames), &cfg))

	assert.Equal(t, "nats://file", cfg.Events.BrokerURL)
	assert.Equal(t, []renamedService{{Name: "web", Kind: "domain"}}, cfg.Services)
}

type brokerConfig struct {
	BrokerURL string `mapstructure:"broker-url"`
}

func (c *brokerConfig) Validate() error { return nil }

// RenamedKeys keeps files that call the setting "url" working.
func (c *brokerConfig) RenamedKeys() []configcheck.Rename {
	return []configcheck.Rename{{From: "url", To: "broker-url"}}
}

func ExampleKeyRenamer() {
	file, _ := os.CreateTemp("", "svc-*.yaml")
	defer func() { _ = os.Remove(file.Name()) }()
	_, _ = file.WriteString("url: nats://broker.example\n")
	_ = file.Close()

	var out bytes.Buffer
	cfg := &brokerConfig{}
	if err := cli.ValidateConfigFile(&out, file.Name(), cfg); err != nil {
		fmt.Println(err)
	}

	fmt.Print(strings.ReplaceAll(out.String(), file.Name(), "svc.yaml"))
	fmt.Println(cfg.BrokerURL)
	// Output:
	// svc.yaml is valid (environment overrides not applied)
	// Deprecated settings, which still work:
	//   url: is deprecated, use broker-url
	// nats://broker.example
}

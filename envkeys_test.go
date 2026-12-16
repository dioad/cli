package cli_test

import (
	"context"
	"net"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/cli"
	"github.com/dioad/util"
)

type hopBlock struct {
	Secret util.MaskedString `flag:"-" mapstructure:"previous-secret"`
}

type unflaggedConfig struct {
	Section struct {
		Secret string `flag:"-" mapstructure:"secret"`
	} `mapstructure:"section"`
	Hop     *hopBlock         `flag:"-" mapstructure:"hop"`
	Network net.IPNet         `flag:"-" mapstructure:"network"`
	Labels  map[string]string `flag:"-" mapstructure:"labels"`
	Retries int               `flag:"-" mapstructure:"retries"`
}

func (c *unflaggedConfig) Validate() error { return nil }

func newUnflaggedConfig() cli.Validator { return &unflaggedConfig{Retries: 3} }

func TestInitConfig_ReadsAVariableForAKeyNothingElseMentions(t *testing.T) {
	t.Setenv("APP_SECTION_SECRET", "from-env")
	t.Setenv("APP_HOP_PREVIOUS_SECRET", "hop-env")
	t.Setenv("APP_NETWORK", "10.0.0.0/8")
	t.Setenv("APP_LABELS", "ignored")

	var cfg unflaggedConfig
	_, err := cli.InitConfig("dioad", "app", newTestCmd(t, writeYAML(t, "retries: 1\n")), &cfg, cli.WithoutLogging())

	require.NoError(t, err)
	assert.Equal(t, "from-env", cfg.Section.Secret)
	require.NotNil(t, cfg.Hop, "a variable sets a setting in an optional block")
	assert.Equal(t, "hop-env", cfg.Hop.Secret.UnmaskedString())
	assert.Equal(t, "10.0.0.0/8", cfg.Network.String())
	assert.Nil(t, cfg.Labels)
}

func TestInitConfig_AnUnsetVariableSetsNothing(t *testing.T) {
	t.Setenv("APP_SECTION_SECRET", "")

	cfg := unflaggedConfig{Retries: 3}
	_, err := cli.InitConfig("dioad", "app", newTestCmd(t, writeYAML(t, "{}\n")), &cfg, cli.WithoutLogging())

	require.NoError(t, err)
	assert.Empty(t, cfg.Section.Secret)
	assert.Nil(t, cfg.Hop)
	assert.Equal(t, 3, cfg.Retries)
}

func TestInitConfig_AKeyWithoutAVariableIsNotExplicit(t *testing.T) {
	t.Setenv("APP_RETRIES", "7")
	explicit := map[string]bool{}
	set, err := cli.NewPresetSet(cli.Preset{Name: "probe", Default: true, Compute: func(ctx context.Context) (map[string]any, error) {
		explicit["retries"] = cli.ExplicitKey(ctx, "retries")
		explicit["section.secret"] = cli.ExplicitKey(ctx, "section.secret")

		return nil, nil
	}})
	require.NoError(t, err)

	var loaded *unflaggedConfig
	cmd := cli.NewCommand(&cobra.Command{Use: "app"}, func(_ context.Context, c *unflaggedConfig) error {
		loaded = c

		return nil
	}, &unflaggedConfig{}, cli.WithConfigFlag(writeYAML(t, "{}\n")), cli.WithPresets(set))
	cmd.SetArgs(nil)
	require.NoError(t, cmd.ExecuteContext(cli.Context(context.Background(), cli.SetOrgName("dioad"), cli.SetAppName("app"))))

	require.NotNil(t, loaded)
	assert.Equal(t, map[string]bool{"retries": true, "section.secret": false}, explicit)
}

func TestConfigShow_AgreesWithInitConfigOnAKeyTheFileDoesNotList(t *testing.T) {
	t.Setenv("APP_SECTION_SECRET", "from-env")
	t.Setenv("APP_HOP_PREVIOUS_SECRET", "hop-env")
	t.Setenv("APP_LABELS", "ignored")
	path := writeConfig(t, "{}\n")

	out, err := runConfigCommandFor(t, newUnflaggedConfig,
		[]cli.ConfigCommandOpt{cli.WithConfigEnvPrefix("app")}, "show", "--config", path)

	require.NoError(t, err, out)
	assert.Contains(t, out, "secret: from-env # env APP_SECTION_SECRET")
	assert.Contains(t, out, "# env APP_HOP_PREVIOUS_SECRET")
	assert.NotContains(t, out, "hop-env", "a secret is masked")
	assert.Contains(t, out, "retries: 3 # default")
	assert.Contains(t, out, "labels: {} # default")
}

func TestConfigShow_ShowsASecretAsOneMaskedValue(t *testing.T) {
	t.Parallel()
	path := writeConfig(t, "hop:\n  previous-secret: hunter2\n")

	out, err := runConfigCommandFor(t, newUnflaggedConfig, nil, "show", "--config", path)

	require.NoError(t, err, out)
	assert.Regexp(t, `previous-secret: .*\*.* # file`, out)
	assert.NotContains(t, out, "hunter2")
}

type secretDefaultConfig struct {
	Token util.MaskedString `mapstructure:"token"`
}

func (c *secretDefaultConfig) Validate() error { return nil }

func newSecretDefaultConfig() cli.Validator {
	return &secretDefaultConfig{Token: *util.NewMaskedString("hunter2")}
}

func TestConfigCommand_TreatsASecretAsOneString(t *testing.T) {
	t.Parallel()

	t.Run("schema", func(t *testing.T) {
		t.Parallel()
		out, err := runConfigCommandFor(t, newSecretDefaultConfig, nil, "schema")

		require.NoError(t, err, out)
		assert.Contains(t, out, `"token": {
      "type": "string"
    }`)
	})

	t.Run("example", func(t *testing.T) {
		t.Parallel()
		out, err := runConfigCommandFor(t, newSecretDefaultConfig, nil, "example")

		require.NoError(t, err, out)
		assert.Regexp(t, `^token: .*\*`, out)
		assert.NotContains(t, out, "hunter2")
		assert.NotContains(t, out, "config:")
	})
}

func TestConfigValidate_AppliesAVariableForAKeyTheFileDoesNotList(t *testing.T) {
	t.Setenv(secretEnvVar, "from-env")
	path := writeConfig(t, "{}\n")

	out, err := runConfigCommandFor(t, newSecretConfig, withSecretEnv(), "validate", "--config", path)

	require.NoError(t, err, out)
}

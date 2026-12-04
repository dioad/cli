package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/cli"
)

type presetTLS struct {
	CertFile string `mapstructure:"cert-file"`
}

type presetConfig struct {
	cli.CommonConfig `mapstructure:",squash"`

	Endpoint string      `desc:"server endpoint" mapstructure:"endpoint"`
	Debug    bool        `desc:"debug mode" mapstructure:"debug"`
	Listen   string      `desc:"listen address" mapstructure:"listen"`
	TLS      *presetTLS  `desc:"tls" mapstructure:"tls"`
	Nested   presetBlock `mapstructure:"nested"`
}

type presetBlock struct {
	Enabled bool `desc:"enabled" mapstructure:"enabled"`
}

func (c *presetConfig) Validate() error {
	if c.Endpoint == "" {
		return errors.New("endpoint is required")
	}

	return nil
}

func testPresets(t *testing.T, extra ...cli.Preset) *cli.PresetSet {
	t.Helper()
	set, err := cli.NewPresetSet(append([]cli.Preset{
		{Name: "nonprod", Summary: "lab environment", Values: map[string]any{"endpoint": "https://lab.example", "listen": ":1"}, Conflicts: []string{"prod"}},
		{Name: "prod", Summary: "production", Values: map[string]any{"endpoint": "https://prod.example"}, Conflicts: []string{"nonprod"}},
		{Name: "dev", Summary: "development", Shorthand: "dev", Values: map[string]any{"debug": true, "nested": map[string]any{"enabled": true}, "tls": map[string]any{"cert-file": "dev.pem"}}},
	}, extra...)...)
	require.NoError(t, err)

	return set
}

// runPresetCommand runs a command that takes presets and returns the config it
// was given.
func runPresetCommand(t *testing.T, set *cli.PresetSet, configFile string, args ...string) (*presetConfig, error) {
	t.Helper()

	var got presetConfig
	cmd := cli.NewCommand(
		&cobra.Command{Use: "svc", SilenceUsage: true, SilenceErrors: true},
		func(_ context.Context, c *presetConfig) error { got = *c; return nil },
		&presetConfig{Listen: ":default"},
		cli.WithConfigFlag(configFile),
		cli.WithPresets(set),
	)
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	ctx := cli.Context(t.Context(), cli.SetOrgName("testorg"), cli.SetAppName("presettest"))

	return &got, cmd.ExecuteContext(ctx)
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "svc.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	return path
}

func TestPresets_SitBetweenTheConfigFileAndTheDefaults(t *testing.T) {
	set := testPresets(t)

	tests := map[string]struct {
		file     string
		env      string
		args     []string
		endpoint string
		listen   string
	}{
		"preset beats the flag default":    {args: []string{"--preset", "nonprod"}, endpoint: "https://lab.example", listen: ":1"},
		"later preset wins":                {args: []string{"--preset", "nonprod,dev"}, endpoint: "https://lab.example", listen: ":1"},
		"config file beats the preset":     {file: "endpoint: https://file.example\n", args: []string{"--preset", "nonprod"}, endpoint: "https://file.example", listen: ":1"},
		"environment beats the file":       {file: "endpoint: https://file.example\n", env: "https://env.example", args: []string{"--preset", "nonprod"}, endpoint: "https://env.example", listen: ":1"},
		"flag beats everything":            {file: "endpoint: https://file.example\n", env: "https://env.example", args: []string{"--preset", "nonprod", "--endpoint", "https://flag.example"}, endpoint: "https://flag.example", listen: ":1"},
		"no preset leaves the Go default":  {file: "endpoint: x\n", listen: ":default", endpoint: "x"},
		"presets named in the config file": {file: "preset: [nonprod]\n", endpoint: "https://lab.example", listen: ":1"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if test.env != "" {
				t.Setenv("PRESETTEST_ENDPOINT", test.env)
			}
			file := ""
			if test.file != "" {
				file = writeFile(t, test.file)
			}
			args := test.args
			if file != "" {
				args = append([]string{"--config", file}, args...)
			}

			got, err := runPresetCommand(t, set, "", args...)

			require.NoError(t, err)
			assert.Equal(t, test.endpoint, got.Endpoint)
			assert.Equal(t, test.listen, got.Listen)
		})
	}
}

func TestPresets_ChosenByEnvironment(t *testing.T) {
	t.Setenv("PRESETTEST_PRESET", "nonprod,dev")

	got, err := runPresetCommand(t, testPresets(t), "")

	require.NoError(t, err)
	assert.Equal(t, "https://lab.example", got.Endpoint)
	assert.True(t, got.Debug)
}

func TestPresets_FlagReplacesTheConfigFilesList(t *testing.T) {
	file := writeFile(t, "preset: [nonprod]\n")

	got, err := runPresetCommand(t, testPresets(t), "", "--config", file, "--preset", "prod")

	require.NoError(t, err)
	assert.Equal(t, "https://prod.example", got.Endpoint)
}

func TestPresets_FillNestedBlocksAndPointers(t *testing.T) {
	got, err := runPresetCommand(t, testPresets(t), "", "--preset", "nonprod,dev")

	require.NoError(t, err)
	assert.True(t, got.Nested.Enabled)
	require.NotNil(t, got.TLS, "a pointer block a preset fills is kept")
	assert.Equal(t, "dev.pem", got.TLS.CertFile)

	got, err = runPresetCommand(t, testPresets(t), "", "--preset", "nonprod")
	require.NoError(t, err)
	assert.Nil(t, got.TLS, "a pointer block nothing sets stays nil")
}

func TestPresets_ShorthandFlagSelectsAPreset(t *testing.T) {
	got, err := runPresetCommand(t, testPresets(t), "", "--preset", "nonprod", "--dev")

	require.NoError(t, err)
	assert.True(t, got.Debug)
	assert.Equal(t, "https://lab.example", got.Endpoint)
}

func TestPresets_ShorthandIsSkippedWhenTheFlagExists(t *testing.T) {
	set, err := cli.NewPresetSet(cli.Preset{Name: "debug-mode", Shorthand: "debug", Values: map[string]any{"endpoint": "preset"}})
	require.NoError(t, err)

	got, err := runPresetCommand(t, set, "", "--debug")

	require.NoError(t, err)
	assert.True(t, got.Debug, "--debug is still the config's own flag")
	assert.Empty(t, got.Endpoint, "the colliding shorthand does not select the preset")
}

func TestPresets_RejectConflictsAndUnknownNames(t *testing.T) {
	set := testPresets(t)

	_, err := runPresetCommand(t, set, "", "--preset", "nonprod,prod")
	require.ErrorContains(t, err, `presets "nonprod" and "prod" cannot be used together`)

	_, err = runPresetCommand(t, set, "", "--preset", "staging")
	require.ErrorContains(t, err, `unknown preset "staging"`)
	assert.ErrorContains(t, err, "available presets are nonprod, prod, dev")
}

func TestPresets_ComputedValuesReplaceStaticOnes(t *testing.T) {
	set := testPresets(t, cli.Preset{
		Name:   "lan",
		Values: map[string]any{"listen": "static", "endpoint": "e"},
		Compute: func(context.Context) (map[string]any, error) {
			return map[string]any{"listen": "10.0.0.5:4445"}, nil
		},
	})

	got, err := runPresetCommand(t, set, "", "--preset", "lan")
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.5:4445", got.Listen)

	failing := testPresets(t, cli.Preset{Name: "broken", Compute: func(context.Context) (map[string]any, error) {
		return nil, errors.New("no private address")
	}})
	_, err = runPresetCommand(t, failing, "", "--preset", "broken")
	require.ErrorContains(t, err, `preset "broken": no private address`)
}

func TestPresets_StrictConfigFileAcceptsThePresetKey(t *testing.T) {
	var got presetConfig
	cmd := cli.NewCommand(
		&cobra.Command{Use: "svc", SilenceUsage: true, SilenceErrors: true},
		func(_ context.Context, c *presetConfig) error { got = *c; return nil },
		&presetConfig{},
		cli.WithStrictConfigFile[presetConfig](),
		cli.WithPresets(testPresets(t)),
	)
	cmd.SetArgs([]string{"--config", writeFile(t, "preset: [nonprod]\n")})
	cmd.Flags().String("config", "", "")

	err := cmd.ExecuteContext(cli.Context(t.Context(), cli.SetOrgName("testorg"), cli.SetAppName("presettest")))

	require.NoError(t, err)
	assert.Equal(t, "https://lab.example", got.Endpoint)
}

func TestNewPresetSet_Validates(t *testing.T) {
	t.Parallel()

	_, err := cli.NewPresetSet(cli.Preset{Name: "Bad Name"})
	require.ErrorContains(t, err, "invalid preset name")

	_, err = cli.NewPresetSet(cli.Preset{Name: "a", Conflicts: []string{"missing"}})
	require.ErrorContains(t, err, `unknown preset "missing"`)

	_, err = cli.NewPresetSet(cli.Preset{Name: "a", Shorthand: "x"}, cli.Preset{Name: "b", Shorthand: "x"})
	require.ErrorContains(t, err, "both use the shorthand flag --x")

	set, err := cli.NewPresetSet(
		cli.Preset{Name: "a", Values: map[string]any{"k": 1}},
		cli.Preset{Name: "b"},
		cli.Preset{Name: "a", Values: map[string]any{"k": 2}},
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, set.Names())
	assert.Equal(t, 2, set.Presets()[0].Values["k"], "a later preset of the same name replaces the earlier one")
}

func TestLoadPresets(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"presets/nonprod.yaml": {Data: []byte("summary: Lab.\nshorthand: lab\nconflicts: [prod]\nvalues:\n  identity:\n    url: https://idp.example\n")},
		"presets/prod.yml":     {Data: []byte("summary: Prod.\n")},
		"presets/notes.txt":    {Data: []byte("ignored")},
	}

	presets, err := cli.LoadPresetFS(fsys, "presets")

	require.NoError(t, err)
	require.Len(t, presets, 2)
	assert.Equal(t, "nonprod", presets[0].Name)
	assert.Equal(t, "Lab.", presets[0].Summary)
	assert.Equal(t, "lab", presets[0].Shorthand)
	assert.Equal(t, []string{"prod"}, presets[0].Conflicts)
	assert.Equal(t, map[string]any{"identity": map[string]any{"url": "https://idp.example"}}, presets[0].Values)

	_, err = cli.ParsePreset("bad", []byte("surprise: true\n"))
	require.Error(t, err, "an unknown key in a preset file is an error")

	missing, err := cli.LoadPresetDir(filepath.Join(t.TempDir(), "absent"))
	require.NoError(t, err)
	assert.Empty(t, missing, "a directory that does not exist holds no presets")
}

func TestConfigValidate_AppliesPresets(t *testing.T) {
	set := testPresets(t)
	file := writeFile(t, "listen: ':9'\n")

	run := func(args ...string) (string, error) {
		root := &cobra.Command{Use: "svc"}
		root.AddCommand(cli.NewConfigCommand("svc", func() cli.Validator { return &presetConfig{} }, cli.WithConfigPresets(set)))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"config", "validate", "--config", file}, args...))
		err := root.Execute()

		return out.String(), err
	}

	out, err := run()
	require.Error(t, err, "without a preset the endpoint is missing")
	assert.Contains(t, out, "endpoint is required")

	out, err = run("--preset", "nonprod")
	require.NoError(t, err, out)

	out, err = run("--preset", "prod", "--dev")
	require.NoError(t, err, out)

	_, err = run("--preset", "nonprod,prod")
	require.ErrorContains(t, err, "cannot be used together")
}

func TestConfigValidate_ReadsThePresetListFromTheFile(t *testing.T) {
	set := testPresets(t)
	file := writeFile(t, "preset: [nonprod]\n")

	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", func() cli.Validator { return &presetConfig{} }, cli.WithConfigPresets(set)))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"config", "validate", "--config", file})

	require.NoError(t, root.Execute(), out.String())
}

func ExampleWithPresets() {
	type config struct {
		Endpoint string `desc:"server endpoint" mapstructure:"endpoint"`
		Debug    bool   `desc:"debug mode" mapstructure:"debug"`
	}

	presets, _ := cli.NewPresetSet(
		cli.Preset{Name: "nonprod", Summary: "lab environment", Values: map[string]any{"endpoint": "https://lab.example"}},
		cli.Preset{Name: "dev", Summary: "development settings", Shorthand: "dev", Values: map[string]any{"debug": true}},
	)

	cmd := cli.NewCommand(
		&cobra.Command{Use: "svc"},
		func(_ context.Context, c *config) error {
			fmt.Println(c.Endpoint, c.Debug)
			return nil
		},
		&config{Endpoint: "https://default.example"},
		cli.WithPresets(presets),
	)
	cmd.SetArgs([]string{"--preset", "nonprod", "--dev"})
	_ = cmd.ExecuteContext(cli.Context(context.Background(), cli.SetOrgName("example"), cli.SetAppName("svc")))
	// Output:
	// https://lab.example true
}

func defaultedPresets(t *testing.T) *cli.PresetSet {
	t.Helper()
	set, err := cli.NewPresetSet(
		cli.Preset{Name: "nonprod", Default: true, Conflicts: []string{"prod"}, Values: map[string]any{"endpoint": "https://lab.example", "listen": ":lab"}},
		cli.Preset{Name: "prod", Conflicts: []string{"nonprod"}, Values: map[string]any{"endpoint": "https://prod.example"}},
		cli.Preset{Name: "dev", Values: map[string]any{"debug": true, "listen": ":dev"}},
	)
	require.NoError(t, err)

	return set
}

func TestDefaultPresets_ApplyWithoutBeingChosen(t *testing.T) {
	got, err := runPresetCommand(t, defaultedPresets(t), "")

	require.NoError(t, err)
	assert.Equal(t, "https://lab.example", got.Endpoint)
	assert.Equal(t, ":lab", got.Listen)
}

func TestDefaultPresets_ChosenPresetsLayerOnTop(t *testing.T) {
	got, err := runPresetCommand(t, defaultedPresets(t), "", "--preset", "dev")

	require.NoError(t, err)
	assert.Equal(t, "https://lab.example", got.Endpoint, "the default still applies")
	assert.Equal(t, ":dev", got.Listen, "a chosen preset overrides the default's values")
	assert.True(t, got.Debug)
}

func TestDefaultPresets_AreReplacedByAConflictingChoice(t *testing.T) {
	got, err := runPresetCommand(t, defaultedPresets(t), "", "--preset", "prod")

	require.NoError(t, err, "choosing prod replaces the default nonprod rather than conflicting with it")
	assert.Equal(t, "https://prod.example", got.Endpoint)
	assert.Equal(t, ":default", got.Listen, "none of the replaced default's values remain")
}

func TestDefaultPresets_ChoosingTheDefaultByNameChangesNothing(t *testing.T) {
	got, err := runPresetCommand(t, defaultedPresets(t), "", "--preset", "nonprod")

	require.NoError(t, err)
	assert.Equal(t, "https://lab.example", got.Endpoint)
}

func TestDefaultPresets_FileAndFlagsStillWin(t *testing.T) {
	file := writeFile(t, "endpoint: https://file.example\n")

	got, err := runPresetCommand(t, defaultedPresets(t), "", "--config", file, "--listen", ":flag")

	require.NoError(t, err)
	assert.Equal(t, "https://file.example", got.Endpoint)
	assert.Equal(t, ":flag", got.Listen)
}

func TestNewPresetSet_RejectsConflictingDefaults(t *testing.T) {
	t.Parallel()

	_, err := cli.NewPresetSet(
		cli.Preset{Name: "a", Default: true, Conflicts: []string{"b"}},
		cli.Preset{Name: "b", Default: true},
	)

	require.ErrorContains(t, err, `default presets "a" and "b" conflict`)
}

func TestParsePreset_ReadsDefault(t *testing.T) {
	t.Parallel()

	p, err := cli.ParsePreset("nonprod", []byte("default: true\n"))

	require.NoError(t, err)
	assert.True(t, p.Default)
}

func TestPresets_ComputeSeesKeysTheOperatorSet(t *testing.T) {
	compute := func(ctx context.Context) (map[string]any, error) {
		if cli.ExplicitKey(ctx, "listen") {
			return nil, nil
		}

		return nil, errors.New("cannot pick an address")
	}
	set, err := cli.NewPresetSet(cli.Preset{Name: "lan", Values: map[string]any{"endpoint": "e"}, Compute: compute})
	require.NoError(t, err)

	_, err = runPresetCommand(t, set, "", "--preset", "lan")
	require.ErrorContains(t, err, "cannot pick an address")

	got, err := runPresetCommand(t, set, "", "--preset", "lan", "--listen", ":flag")
	require.NoError(t, err, "a flag counts as explicit")
	assert.Equal(t, ":flag", got.Listen)

	t.Setenv("PRESETTEST_LISTEN", ":env")
	got, err = runPresetCommand(t, set, "", "--preset", "lan")
	require.NoError(t, err, "an environment variable counts as explicit")
	assert.Equal(t, ":env", got.Listen)
}

func TestPresets_ComputeSeesKeysTheFileSet(t *testing.T) {
	set, err := cli.NewPresetSet(cli.Preset{Name: "lan", Values: map[string]any{"endpoint": "e"}, Compute: func(ctx context.Context) (map[string]any, error) {
		if cli.ExplicitKey(ctx, "listen") {
			return nil, nil
		}

		return nil, errors.New("cannot pick an address")
	}})
	require.NoError(t, err)
	file := writeFile(t, "listen: ':file'\n")

	got, err := runPresetCommand(t, set, "", "--config", file, "--preset", "lan")
	require.NoError(t, err)
	assert.Equal(t, ":file", got.Listen)

	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", func() cli.Validator { return &presetConfig{} }, cli.WithConfigPresets(set)))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"config", "validate", "--config", file, "--preset", "lan"})
	require.NoError(t, root.Execute(), out.String())

	root = &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", func() cli.Validator { return &presetConfig{} }, cli.WithConfigPresets(set)))
	out.Reset()
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"config", "show", "--config", file, "--preset", "lan"})
	require.NoError(t, root.Execute(), out.String())
	assert.Contains(t, out.String(), "listen: :file # file")
}

func TestConfigShow_NamesTheDefaultPreset(t *testing.T) {
	root := &cobra.Command{Use: "svc"}
	root.AddCommand(cli.NewConfigCommand("svc", func() cli.Validator { return &presetConfig{} }, cli.WithConfigPresets(defaultedPresets(t))))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"config", "show"})

	require.NoError(t, root.Execute())

	assert.Contains(t, out.String(), "endpoint: https://lab.example # preset nonprod")
}

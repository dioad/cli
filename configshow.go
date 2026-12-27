package cli

import (
	"context"
	"encoding"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"

	"github.com/dioad/config/configcheck"
)

// Where a value shown by "config show" came from.
const (
	sourceDefault = "default"
	sourceFile    = "file"
	sourceEnv     = "env"
	sourcePreset  = "preset"
)

func (c *configCommand) showCommand(kind string, newConfig func() Validator) *cobra.Command {
	long := fmt.Sprintf(`Print the configuration the %[1]s would run with, and where each value comes
from: its default, the config file, a preset, or an environment variable.

Values are resolved as the %[1]s resolves them at startup, in this order of
precedence: environment variable, config file, preset, default. A flag given
to the %[1]s itself is not known here and is not shown. A secret is masked.`, kind)

	cmd := &cobra.Command{
		Use:          "show",
		Short:        fmt.Sprintf("Print the effective %s config with the source of each value", kind),
		Long:         withHelp(long, c.envShowHelp()),
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options := validateConfigFileOptions{}
			if c.envPrefix != "" {
				ignoreEnv, err := cmd.Flags().GetBool(ignoreEnvFlag)
				if err != nil {
					return err
				}
				if !ignoreEnv {
					options.envPrefix = c.envPrefix
				}
			}
			if c.presets != nil {
				flagged, err := cmd.Flags().GetStringSlice(PresetKey)
				if err != nil {
					return err
				}
				options.presets = c.presets
				options.presetNames = splitPresetNames(flagged)
				options.presetExtra = presetNames(viper.New(), cmd.Flags())
			}

			return showConfig(cmd.OutOrStdout(), cmd.Flag("config").Value.String(), newConfig(), options)
		},
	}
	cmd.Flags().StringP("config", "c", c.defaultFile, "config file to read")
	if c.presets != nil {
		registerPresetFlags(cmd.Flags(), c.presets)
	}
	if c.envPrefix != "" {
		cmd.Flags().Bool(ignoreEnvFlag, false, "show the file and presets by themselves, without environment variable overrides")
	}

	return cmd
}

func (c *configCommand) envShowHelp() string {
	if c.envPrefix == "" {
		return "Environment variables are not applied."
	}

	return fmt.Sprintf("Environment variables override settings as they do at startup: %s overrides section.some-key. Use --%s to leave them out.",
		envVarName(c.envPrefix, "section.some-key"), ignoreEnvFlag)
}

// showConfig resolves cfg, a pointer to a config struct holding its defaults,
// from the file at path (when not empty), the presets and the environment in
// options, and writes it as YAML with the source of each value as a comment.
func showConfig(w io.Writer, path string, cfg any, options validateConfigFileOptions) error {
	root, ok := structValue(reflect.ValueOf(cfg))
	if !ok {
		return fmt.Errorf("cli: config show needs a pointer to a struct, got %T", cfg)
	}

	// The defaults stay in cfg, which is decoded over, as InitConfig does:
	// viper is told only the keys, so the environment can set them.
	v := viper.New()
	var envKeys []string
	if options.envPrefix != "" {
		configureEnv(v, options.envPrefix)
		var err error
		if envKeys, err = bindEnvKeys(v, reflect.TypeOf(cfg)); err != nil {
			return err
		}
	}

	renames := renamesOf(cfg)
	var fileKeys []string
	var deprecated []configcheck.Finding
	if path != "" {
		var err error
		if deprecated, err = readRenamed(v, configPath(path), renames); err != nil {
			return fmt.Errorf("reading config file: %w", err)
		}
		fileOnly := viper.New()
		if _, err = readRenamed(fileOnly, configPath(path), renames); err != nil {
			return fmt.Errorf("reading config file: %w", err)
		}
		fileKeys = fileOnly.AllKeys()
	}

	var oldVariables map[string]string
	if options.envPrefix != "" {
		used, warnings, err := applyOldVariables(v, options.envPrefix, envKeys, renames)
		if err != nil {
			return err
		}
		oldVariables = used
		deprecated = append(deprecated, warnings...)
	}

	s := &showSources{envPrefix: options.envPrefix, envKeys: envKeys, oldVariables: oldVariables, fileKeys: fileKeys, presetOf: map[string]string{}}
	if options.presets != nil {
		names := options.presetNames
		if len(names) == 0 {
			names = presetNames(v, pflag.NewFlagSet("", pflag.ContinueOnError))
		}
		names = append(slices.Clone(names), options.presetExtra...)
		applied, err := options.presets.apply(context.Background(), v, names, s.explicit, renames)
		if err != nil {
			return err
		}
		deprecated = append(deprecated, presetWarnings(applied)...)
		for _, a := range applied {
			for _, key := range a.keys {
				s.presetOf[key] = a.name
			}
		}
	}

	if err := UnmarshalConfig(v, cfg); err != nil {
		return err
	}

	node := s.structNode(root, "")
	node.HeadComment = "Effective configuration. Flags given to the service itself are not shown."
	if text := strings.TrimSuffix(warningText(deprecated), "\n"); text != "" {
		node.HeadComment += "\n" + text
	}
	out, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("cli: rendering config: %w", err)
	}
	_, err = w.Write(out)

	return err
}

func indirect(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return v
		}
		v = v.Elem()
	}

	return v
}

// isStringerStruct reports whether v is a struct that renders itself as a
// string, as a masked secret does.
func isStringerStruct(v reflect.Value) bool {
	if v.Kind() != reflect.Struct {
		return false
	}
	_, ok := v.Interface().(fmt.Stringer)

	return ok
}

// showSources says where each key of a resolved config came from.
type showSources struct {
	envPrefix string
	envKeys   []string
	// oldVariables names the environment variable that set a key, for a key
	// set by one named after its old name.
	oldVariables map[string]string
	fileKeys     []string
	presetOf     map[string]string
	// listSource, inside a list, is where the list came from. The file's keys
	// do not index lists, so an item's fields cannot be looked up.
	listSource string
}

func (s *showSources) structNode(v reflect.Value, prefix string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, f := range configFields(v) {
		key := prefix + f.key
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: f.key, HeadComment: f.desc}
		node.Content = append(node.Content, keyNode, s.valueNode(f.value, key))
	}

	return node
}

func (s *showSources) valueNode(v reflect.Value, key string) *yaml.Node {
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null", LineComment: sourceDefault + " (not set)"}
	}
	if inner, ok := structValue(v); ok && !isStringerStruct(inner) {
		return s.structNode(inner, key+".")
	}

	v = indirect(v)
	if holdsStructs(v) {
		items := *s
		if v.Kind() != reflect.Map {
			items.listSource = s.source(key)
		}

		return collectionNode(v, func(item reflect.Value, suffix string) *yaml.Node {
			return items.valueNode(item, key+suffix)
		})
	}

	var value any
	switch {
	case isStringerStruct(v):
		value = v.Interface().(fmt.Stringer).String()
	case v.Type() != durationType && v.Type().Implements(textMarshaler):
		text, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err == nil {
			value = string(text)
		}
	}
	if value == nil {
		value = scalarOrCollection(v)
	}
	node := encodeNode(value)
	node.LineComment = s.source(key)

	return node
}

var textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()

// explicit reports whether key was set by the environment or the file, which
// is what a preset's Compute function may ask.
func (s *showSources) explicit(key string) bool {
	return s.oldVariables[key] != "" || s.fromEnv(key) || hasKey(s.fileKeys, key)
}

// fromEnv reports whether key's environment variable gives it its value. It
// does for a key of the config type, and for one the file lists, as viper
// overrides any key it knows.
func (s *showSources) fromEnv(key string) bool {
	if s.envPrefix == "" || os.Getenv(envVarName(s.envPrefix, key)) == "" {
		return false
	}

	return slices.Contains(s.envKeys, key) || hasKey(s.fileKeys, key)
}

// source names where the value of key came from, in the order of precedence.
func (s *showSources) source(key string) string {
	if s.listSource != "" {
		return s.listSource
	}
	if s.fromEnv(key) {
		return sourceEnv + " " + envVarName(s.envPrefix, key)
	}
	if name := s.oldVariables[key]; name != "" {
		return sourceEnv + " " + name
	}
	if hasKey(s.fileKeys, key) {
		return sourceFile
	}
	for k, name := range s.presetOf {
		if k == key || strings.HasPrefix(k, key+".") {
			return sourcePreset + " " + name
		}
	}

	return sourceDefault
}

func hasKey(keys []string, key string) bool {
	return slices.ContainsFunc(keys, func(k string) bool { return k == key || strings.HasPrefix(k, key+".") })
}

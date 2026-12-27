package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"

	"github.com/dioad/config/configcheck"
)

const (
	// PresetKey is the config key, flag and environment variable suffix
	// (<APP>_PRESET) that name the presets to apply.
	PresetKey = "preset"

	// presetShorthandAnnotation marks a shorthand flag, and names the preset
	// it selects.
	presetShorthandAnnotation = "dioad-cli-preset"
)

var presetNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Preset is a named group of config values that are set together. Choosing a
// preset is the same as having set those keys at a precedence below the config
// file, the environment and flags, so anything set explicitly still wins.
type Preset struct {
	// Name is how the preset is chosen: lowercase letters, digits and hyphens.
	Name string

	// Summary says in one line what the preset is for. It appears in help.
	Summary string

	// Shorthand, when set, registers a boolean flag of that name that selects
	// the preset, so --dev means --preset dev. It is skipped for a command
	// that already has a flag of that name.
	Shorthand string

	// Conflicts names presets that cannot be chosen with this one.
	Conflicts []string

	// Default makes the preset apply whenever the command runs, before any
	// preset chosen by name, so its values are the command's defaults. A preset
	// chosen by name that conflicts with a default preset, in either direction,
	// replaces it instead of being an error: a default environment gives way to
	// the environment you ask for. Two default presets must not conflict.
	Default bool

	// Values are the config keys the preset sets. Keys may be nested maps or
	// dotted paths, as in a config file.
	Values map[string]any

	// Compute returns values that cannot be known until the command starts,
	// such as an address of the machine. They are applied after Values and
	// replace any of the same key. It can ask ExplicitKey whether the operator
	// has already set a key by flag, environment variable or config file, and
	// leave it out of the result, so a value the operator chose is never
	// blocked by a computation that fails or guesses.
	Compute func(ctx context.Context) (map[string]any, error)
}

// PresetSet is the presets a command offers. Build one with NewPresetSet and
// pass it to WithPresets and, for "config validate", WithConfigPresets.
type PresetSet struct {
	presets []Preset
}

// NewPresetSet checks presets and returns them as a set. A preset that has the
// same name as an earlier one replaces it, so a user's presets can be listed
// after a service's built-in ones to override them.
func NewPresetSet(presets ...Preset) (*PresetSet, error) {
	var kept []Preset
	for _, p := range presets {
		if !presetNamePattern.MatchString(p.Name) {
			return nil, fmt.Errorf("cli: invalid preset name %q: use lowercase letters, digits and hyphens", p.Name)
		}
		if p.Shorthand != "" && !presetNamePattern.MatchString(p.Shorthand) {
			return nil, fmt.Errorf("cli: preset %q has an invalid shorthand flag name %q", p.Name, p.Shorthand)
		}
		p.Values = flattenKeys(p.Values)
		if i := slices.IndexFunc(kept, func(k Preset) bool { return k.Name == p.Name }); i >= 0 {
			kept[i] = p
			continue
		}
		kept = append(kept, p)
	}

	set := &PresetSet{presets: kept}
	for _, p := range kept {
		for _, other := range kept {
			if p.Default && other.Default && slices.Contains(p.Conflicts, other.Name) {
				return nil, fmt.Errorf("cli: default presets %q and %q conflict", p.Name, other.Name)
			}
		}
	}
	shorthands := map[string]string{}
	for _, p := range kept {
		for _, c := range p.Conflicts {
			if set.lookup(c) == nil {
				return nil, fmt.Errorf("cli: preset %q conflicts with unknown preset %q", p.Name, c)
			}
		}
		if p.Shorthand == "" {
			continue
		}
		if other, dup := shorthands[p.Shorthand]; dup {
			return nil, fmt.Errorf("cli: presets %q and %q both use the shorthand flag --%s", other, p.Name, p.Shorthand)
		}
		shorthands[p.Shorthand] = p.Name
	}

	return set, nil
}

// Names returns the preset names in the order they were given.
func (s *PresetSet) Names() []string {
	names := make([]string, len(s.presets))
	for i, p := range s.presets {
		names[i] = p.Name
	}

	return names
}

// Presets returns the presets in the order they were given.
func (s *PresetSet) Presets() []Preset {
	return slices.Clone(s.presets)
}

func (s *PresetSet) lookup(name string) *Preset {
	for i := range s.presets {
		if s.presets[i].Name == name {
			return &s.presets[i]
		}
	}

	return nil
}

// presetFile is the YAML shape of a preset on disk.
type presetFile struct {
	Summary   string         `yaml:"summary"`
	Shorthand string         `yaml:"shorthand"`
	Conflicts []string       `yaml:"conflicts"`
	Default   bool           `yaml:"default"`
	Values    map[string]any `yaml:"values"`
}

// ParsePreset reads a preset from YAML of the form
//
//	summary: What the preset is for.
//	shorthand: dev          # optional
//	conflicts: [prod]       # optional
//	default: true           # optional: apply without being chosen
//	values:
//	  log:
//	    level: debug
//
// The preset's name is given by the caller, normally the file's name.
func ParsePreset(name string, data []byte) (Preset, error) {
	var f presetFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Preset{}, fmt.Errorf("cli: preset %q: %w", name, err)
	}

	return Preset{Name: name, Summary: f.Summary, Shorthand: f.Shorthand, Conflicts: f.Conflicts, Default: f.Default, Values: f.Values}, nil
}

// LoadPresetFS reads every .yaml and .yml file in dir of fsys as a preset named
// after the file, in file-name order. Use it with an embedded file system to
// ship a service's presets as data.
func LoadPresetFS(fsys fs.FS, dir string) ([]Preset, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("cli: reading presets: %w", err)
	}

	var presets []Preset
	for _, e := range entries {
		ext := path.Ext(e.Name())
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("cli: reading preset %s: %w", e.Name(), err)
		}
		p, err := ParsePreset(strings.TrimSuffix(e.Name(), ext), data)
		if err != nil {
			return nil, err
		}
		presets = append(presets, p)
	}

	return presets, nil
}

// LoadPresetDir is LoadPresetFS for a directory on disk. A directory that does
// not exist holds no presets and is not an error.
func LoadPresetDir(dir string) ([]Preset, error) {
	presets, err := LoadPresetFS(os.DirFS(dir), ".")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return presets, err
}

// WithPresets adds a --preset flag, and a shorthand flag for each preset that
// asks for one and does not collide with a flag the command already has. The
// presets chosen, by flag, by <APP>_PRESET, or by the config file's preset
// list, are applied by InitConfig before the configuration is decoded.
//
// Presets are applied with viper's SetDefault, so the order of precedence is
// flag, environment, config file, presets (a later preset replacing an earlier
// one), then flag and Go defaults. Choosing presets that conflict is an error.
//
// It must be passed to NewCommand, after the config's own options.
func WithPresets(set *PresetSet) CommandOpt {
	return func(cmd *cobra.Command) {
		registerPresetFlags(cmd.Flags(), set)
		withRunOption(func(o *runOptions) { o.presets = set })(cmd)
	}
}

// registerPresetFlags adds --preset and the shorthand flags to flags.
func registerPresetFlags(flags *pflag.FlagSet, set *PresetSet) {
	if flags.Lookup(PresetKey) == nil {
		flags.StringSlice(PresetKey, nil, "apply named presets of settings (comma separated, later wins): "+set.describe())
	}
	for _, p := range set.presets {
		if p.Shorthand == "" || flags.Lookup(p.Shorthand) != nil {
			continue
		}
		flags.Bool(p.Shorthand, false, "same as --preset "+p.Name+": "+p.Summary)
		_ = flags.SetAnnotation(p.Shorthand, presetShorthandAnnotation, []string{p.Name})
	}
}

// describe lists the presets for the --preset flag's usage.
func (s *PresetSet) describe() string {
	parts := make([]string, len(s.presets))
	for i, p := range s.presets {
		parts[i] = p.Name
		if p.Default {
			parts[i] += " [default]"
		}
		if p.Summary != "" {
			parts[i] += " (" + p.Summary + ")"
		}
	}

	return strings.Join(parts, "; ")
}

// presetNames returns the presets asked for: the --preset flag, the
// environment or the config file's list (whichever viper finds first), then the
// shorthand flags that were set, in command-line order of the set's presets.
func presetNames(v *viper.Viper, flags *pflag.FlagSet) []string {
	names := splitPresetNames(v.GetStringSlice(PresetKey))

	flags.VisitAll(func(f *pflag.Flag) {
		preset := annotation(f, presetShorthandAnnotation)
		if preset != "" && f.Changed && f.Value.String() == "true" {
			names = append(names, preset)
		}
	})

	return names
}

// splitPresetNames splits comma separated entries into names, so
// <APP>_PRESET=a,b works as well as --preset a --preset b.
func splitPresetNames(entries []string) []string {
	var names []string
	for _, entry := range entries {
		for n := range strings.SplitSeq(entry, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}

	return names
}

// appliedPreset records what applying one preset set, for the startup log.
type appliedPreset struct {
	name string
	keys []string
	// warnings are the old keys the preset uses.
	warnings []configcheck.Finding
}

// presetWarnings returns the warnings of every preset in applied, each naming
// its preset.
func presetWarnings(applied []appliedPreset) []configcheck.Finding {
	var warnings []configcheck.Finding
	for _, a := range applied {
		for _, w := range a.warnings {
			warnings = append(warnings, configcheck.Finding{Message: fmt.Sprintf("preset %s: %s", a.name, w)})
		}
	}

	return warnings
}

// explicitKeyContextKey carries the function ExplicitKey calls.
type explicitKeyContextKey struct{}

// ExplicitKey reports whether the operator has set key, a dotted config key,
// by flag, environment variable or config file, as opposed to a default or a
// preset. A Preset's Compute function calls it with the context it is given.
// It reports false for a context that did not come from a preset.
func ExplicitKey(ctx context.Context, key string) bool {
	explicit, _ := ctx.Value(explicitKeyContextKey{}).(func(string) bool)

	return explicit != nil && explicit(strings.ToLower(key))
}

// apply sets the values of the default presets and then the named presets as
// defaults in v, in order. explicit reports whether a key was set by a flag,
// the environment or the config file. Old keys in a preset are moved to their
// new names by renames.
func (s *PresetSet) apply(ctx context.Context, v *viper.Viper, names []string, explicit func(string) bool, renames []configcheck.Rename) ([]appliedPreset, error) {
	named := make([]*Preset, 0, len(names))
	for _, name := range names {
		p := s.lookup(name)
		if p == nil {
			return nil, fmt.Errorf("unknown preset %q: available presets are %s", name, strings.Join(s.Names(), ", "))
		}
		named = append(named, p)
	}
	for _, p := range named {
		for _, other := range named {
			if slices.Contains(p.Conflicts, other.Name) {
				return nil, fmt.Errorf("presets %q and %q cannot be used together", p.Name, other.Name)
			}
		}
	}

	chosen := s.defaultsNotReplacedBy(named)
	chosen = append(chosen, named...)

	if ctx == nil {
		ctx = context.Background()
	}
	if explicit == nil {
		explicit = func(string) bool { return false }
	}
	ctx = context.WithValue(ctx, explicitKeyContextKey{}, explicit)

	applied := make([]appliedPreset, 0, len(chosen))
	for _, p := range chosen {
		values := p.Values
		if p.Compute != nil {
			computed, err := p.Compute(ctx)
			if err != nil {
				return nil, fmt.Errorf("preset %q: %w", p.Name, err)
			}
			values = mergeKeys(values, flattenKeys(computed))
		}
		values, warnings, err := renamePreset(values, renames)
		if err != nil {
			return nil, fmt.Errorf("preset %q: %w", p.Name, err)
		}
		keys := make([]string, 0, len(values))
		for key, value := range values {
			v.SetDefault(key, value)
			keys = append(keys, key)
		}
		slices.Sort(keys)
		applied = append(applied, appliedPreset{name: p.Name, keys: keys, warnings: warnings})
	}

	return applied, nil
}

// defaultsNotReplacedBy returns the default presets that no preset in named
// replaces: one that is itself named, or that conflicts with a named preset.
func (s *PresetSet) defaultsNotReplacedBy(named []*Preset) []*Preset {
	var defaults []*Preset
	for i := range s.presets {
		d := &s.presets[i]
		if !d.Default {
			continue
		}
		replaced := slices.ContainsFunc(named, func(p *Preset) bool {
			return p.Name == d.Name || slices.Contains(p.Conflicts, d.Name) || slices.Contains(d.Conflicts, p.Name)
		})
		if !replaced {
			defaults = append(defaults, d)
		}
	}

	return defaults
}

// logApplied reports the presets in effect and the keys each set.
func logApplied(applied []appliedPreset) {
	for _, a := range applied {
		log.Info().Str("preset", a.name).Strs("keys", a.keys).Msg("preset applied")
	}
}

// flattenKeys turns nested maps into dotted keys, so a preset written as a
// config file section sets the same keys the file would.
func flattenKeys(values map[string]any) map[string]any {
	flat := make(map[string]any, len(values))
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, val := range m {
			key := strings.ToLower(k)
			if prefix != "" {
				key = prefix + "." + key
			}
			if nested, ok := val.(map[string]any); ok && len(nested) > 0 {
				walk(key, nested)
				continue
			}
			flat[key] = val
		}
	}
	walk("", values)

	return flat
}

func mergeKeys(base, over map[string]any) map[string]any {
	merged := make(map[string]any, len(base)+len(over))
	maps.Copy(merged, base)
	maps.Copy(merged, over)

	return merged
}

package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/dioad/config/configcheck"
)

// KeyRenamer is implemented by a config type some of whose keys have been
// renamed, so that what was written for the old keys keeps working: config
// files, preset files, environment variables and flags. InitConfig,
// DecodeConfigFile, "config validate" and "config show" all apply the renames.
//
// Implement it on the type of the whole config file. A subcommand that reads
// part of that file into a smaller type gets the renames from the type it
// passes to WithStrictConfigFile.
//
// Remove the field for the old key from the type. While it is there, the old
// flag and environment variable set that field and not the new one.
//
// InitConfig logs a warning for each old name in use, and "config validate" and
// "config show" print it. An old key set together with its new one in the same
// file is an error, because either could be the one that was meant. An old
// environment variable set together with its new one is ignored, with a
// warning, so both can be set while a deployment moves from one to the other.
type KeyRenamer interface {
	// RenamedKeys returns the renames in the order they were made.
	RenamedKeys() []configcheck.Rename
}

// renamesOf returns the renames of cfg, a pointer to a config struct, or none
// if it isn't a KeyRenamer.
func renamesOf(cfg any) []configcheck.Rename {
	if r, ok := cfg.(KeyRenamer); ok {
		return r.RenamedKeys()
	}

	return nil
}

// readRenamed points v at a config file with configure and reads it, moving
// each renamed key to its new name. It returns a warning for each old key.
//
// An old key set together with its new one is a *configcheck.Error. v then has
// the new key's value, so the rest of the file can still be checked. Any other
// error is the one viper gives for a file it can't find or read.
func readRenamed(v *viper.Viper, configure func(*viper.Viper), renames []configcheck.Rename) ([]configcheck.Finding, error) {
	if len(renames) == 0 {
		configure(v)

		return nil, v.ReadInConfig()
	}

	// v can't drop a key it has read, and also answers with flags and the
	// environment, so the file is read by itself first.
	file := viper.New()
	configure(file)
	if err := file.ReadInConfig(); err != nil {
		return nil, err
	}

	settings, warnings, err := configcheck.ApplyRenames(file.AllSettings(), renames)
	if settings == nil {
		return nil, err
	}

	return warnings, errors.Join(err, v.MergeConfigMap(settings))
}

// configPath returns a configure function for readRenamed that reads the file
// at path.
func configPath(path string) func(*viper.Viper) {
	return func(v *viper.Viper) { v.SetConfigFile(path) }
}

// applyOldVariables gives v the values of the environment variables named
// after the old names of keys. Call it after the config file is read: the
// values replace the file's, as those of the new variables do. It returns the
// variable that set each key, and a warning for each old variable that is set.
func applyOldVariables(v *viper.Viper, appName string, keys []string, renames []configcheck.Rename) (map[string]string, []configcheck.Finding, error) {
	if len(renames) == 0 {
		return nil, nil, nil
	}

	current := make(map[string]bool, len(keys))
	for _, key := range keys {
		current[envVarName(appName, key)] = true
	}

	used := map[string]string{}
	var warnings []configcheck.Finding
	for _, key := range keys {
		newName := envVarName(appName, key)
		setBy := ""
		if os.Getenv(newName) != "" {
			setBy = newName
		}

		for _, old := range oldKeys(key, renames) {
			oldName := envVarName(appName, old.key)
			value := os.Getenv(oldName)
			// A name that a current key also has means that key.
			if value == "" || current[oldName] || oldName == setBy {
				continue
			}
			if setBy != "" {
				warnings = append(warnings, configcheck.Finding{Message: fmt.Sprintf(
					"environment variable %s is deprecated, and is ignored because %s is set: remove %s", oldName, setBy, oldName)})

				continue
			}

			message := fmt.Sprintf("environment variable %s is deprecated, use %s", oldName, newName)
			changed := old.newValue(value)
			if changed != value {
				message += fmt.Sprintf(" with the value %q in place of %q", changed, value)
			}
			if err := v.MergeConfigMap(nestedKey(key, changed)); err != nil {
				return nil, nil, fmt.Errorf("cli: applying environment variable %s: %w", oldName, err)
			}
			warnings = append(warnings, configcheck.Finding{Message: message})
			used[key], setBy = oldName, oldName
		}
	}

	return used, warnings, nil
}

// nestedKey returns settings that hold only value, at the dotted key.
func nestedKey(key string, value any) map[string]any {
	parts := strings.Split(key, ".")
	for _, part := range slices.Backward(parts[1:]) {
		value = map[string]any{part: value}
	}

	return map[string]any{parts[0]: value}
}

// oldKey is a name a setting used to have.
type oldKey struct {
	key string
	// values are the changes made to the setting's values since, oldest first.
	values []map[string]string
}

// newValue returns what value, written for the old key, is now.
func (k oldKey) newValue(value string) string {
	for _, changes := range k.values {
		if changed, ok := changes[value]; ok {
			value = changed
		}
	}

	return value
}

// oldKeys returns the names key has had, newest first. It undoes the renames
// from the last to the first, as each uses the names the ones before it gave.
// A rename inside a list or map is left out: such a setting has no flag or
// environment variable.
func oldKeys(key string, renames []configcheck.Rename) []oldKey {
	names := []oldKey{{key: strings.ToLower(key)}}
	for _, r := range slices.Backward(renames) {
		if strings.Contains(r.From, "[]") {
			continue
		}
		from, to := strings.ToLower(r.From), strings.ToLower(r.To)
		for _, name := range slices.Clone(names) {
			rest, ok := strings.CutPrefix(name.key, to)
			if !ok || (rest != "" && rest[0] != '.') {
				continue
			}
			old := oldKey{key: from + rest, values: name.values}
			if rest == "" && len(r.Values) > 0 {
				old.values = append([]map[string]string{r.Values}, name.values...)
			}
			names = append(names, old)
		}
	}

	return names[1:]
}

// addRenamedFlags registers, for each flag in flags that is named after a
// renamed key, a hidden and deprecated alias under each name it had.
func addRenamedFlags(flags *pflag.FlagSet, renames []configcheck.Rename) {
	if len(renames) == 0 {
		return
	}

	var named []*pflag.Flag
	flags.VisitAll(func(f *pflag.Flag) {
		// A flag whose name the config's author chose doesn't follow its key.
		if key := annotation(f, configKeyAnnotation); key != "" && f.Name == flagName(key) {
			named = append(named, f)
		}
	})

	for _, f := range named {
		for _, old := range oldKeys(annotation(f, configKeyAnnotation), renames) {
			if flags.Lookup(flagName(old.key)) != nil {
				continue
			}
			value := f.Value
			if len(old.values) > 0 {
				value = renamedValue{Value: f.Value, old: old}
			}
			addAlias(flags, f, flagName(old.key), value)
		}
	}
}

// flagName returns the name of the flag generated for a dotted key.
func flagName(key string) string {
	return strings.ReplaceAll(key, ".", "-")
}

// renamedValue is the value of a flag under an old name, which takes the
// values that name took.
type renamedValue struct {
	pflag.Value

	old oldKey
}

// Set sets the flag to what value is now.
func (v renamedValue) Set(value string) error {
	return v.Value.Set(v.old.newValue(value))
}

// renamePreset moves each renamed key in values, a preset's flattened
// settings, to its new name.
func renamePreset(values map[string]any, renames []configcheck.Rename) (map[string]any, []configcheck.Finding, error) {
	if len(renames) == 0 {
		return values, nil, nil
	}

	nested := viper.New()
	if err := nested.MergeConfigMap(mergeKeys(nil, values)); err != nil {
		return nil, nil, err
	}
	renamed, warnings, err := configcheck.ApplyRenames(nested.AllSettings(), renames)
	if err != nil {
		return nil, nil, err
	}
	if len(warnings) == 0 {
		return values, nil, nil
	}

	return flattenKeys(renamed), warnings, nil
}

// logDeprecated logs each deprecated setting in use.
func logDeprecated(warnings []configcheck.Finding) {
	for _, w := range warnings {
		log.Warn().Str("setting", w.String()).Msg("deprecated setting in use")
	}
}

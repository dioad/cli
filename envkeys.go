package cli

import (
	"fmt"
	"net"
	"reflect"

	"github.com/spf13/viper"

	"github.com/dioad/util"
)

// bindEnvKeys tells v about every setting the config type t has, so the
// environment can set one that no file, default or flag mentions: viper's
// AutomaticEnv overrides only the keys it already knows. It returns the keys.
//
// BindEnv, unlike SetDefault, leaves v.IsSet false for a key whose variable is
// unset or empty, so a bound key does not count as set by the operator.
func bindEnvKeys(v *viper.Viper, t reflect.Type) ([]string, error) {
	keys := envKeys(t, "", map[reflect.Type]bool{})
	for _, key := range keys {
		if err := v.BindEnv(key); err != nil {
			return nil, fmt.Errorf("cli: binding environment variable for %q: %w", key, err)
		}
	}

	return keys, nil
}

// envKeys returns the dotted keys under prefix that one environment variable
// can give a value, for the fields of t. It follows the type rather than a
// value, so it includes the settings of optional (nil pointer) blocks. Maps
// and lists of blocks are left out: a single variable cannot express them.
// seen holds the types being walked, to stop at a recursive one.
func envKeys(t reflect.Type, prefix string, seen map[reflect.Type]bool) []string {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || isEnvLeaf(t) || seen[t] {
		return nil
	}
	seen[t] = true
	defer delete(seen, t)

	var keys []string
	for _, f := range configFields(reflect.New(t).Elem()) {
		key := prefix + f.key
		elem := f.field.Type
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		switch elem.Kind() {
		case reflect.Map, reflect.Func, reflect.Chan:
		case reflect.Struct:
			if isEnvLeaf(elem) {
				keys = append(keys, key)
				continue
			}
			keys = append(keys, envKeys(elem, key+".", seen)...)
		case reflect.Slice, reflect.Array:
			item := elem.Elem()
			for item.Kind() == reflect.Pointer {
				item = item.Elem()
			}
			if item.Kind() == reflect.Map || (item.Kind() == reflect.Struct && !isEnvLeaf(item)) {
				continue
			}
			keys = append(keys, key)
		default:
			keys = append(keys, key)
		}
	}

	return keys
}

var maskedStringType = reflect.TypeFor[util.MaskedString]()

// isEnvLeaf reports whether struct type t is written as a single string: it
// unmarshals itself from text, or configcheck.DecodeHook builds it from one. A
// secret is named here because not every version of util.MaskedString
// unmarshals itself.
func isEnvLeaf(t reflect.Type) bool {
	return isScalarStruct(t) || t == maskedStringType || t == reflect.TypeFor[net.IPNet]()
}

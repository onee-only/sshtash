// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package host

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"github.com/onee-only/sshtash/internal/plugin"
)

// decode decodes table, a plugin's configuration table as read, over into,
// what the plugin's Config returned: strictly, as the rest of the
// configuration is.
func decode(name string, table any, into any) error {
	fields, ok := table.(map[string]any)
	if !ok {
		return fmt.Errorf("config: plugins.%s is not a table", name)
	}
	if into == nil {
		if len(fields) > 0 {
			return fmt.Errorf("config: plugins.%s: %s takes no configuration", name, name)
		}
		return nil
	}
	if v := reflect.ValueOf(into); v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("plugin %s: Config is %T, not a pointer to a struct", name, into)
	}
	// Written out again, to be read as the rest of the file is.
	raw, err := toml.Marshal(fields)
	if err != nil {
		return fmt.Errorf("config: plugins.%s: %w", name, err)
	}
	if err := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields().Decode(into); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return fmt.Errorf("config: plugins.%s: unknown keys:\n%s", name, strict.String())
		}
		return fmt.Errorf("config: plugins.%s: %w", name, err)
	}
	if v, ok := into.(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("config: plugins.%s: %w", name, err)
		}
	}
	return nil
}

// unknown is the names in tables no plugin of built has, sorted.
func unknown(tables map[string]any, built []plugin.Manifest) []string {
	var out []string
	for name := range tables {
		if !slices.ContainsFunc(built, func(m plugin.Manifest) bool { return m.Name == name }) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

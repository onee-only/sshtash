// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
)

// decode decodes table, a plugin's configuration table as read, over into,
// what the plugin's Config returned: strictly, as the rest of the
// configuration is. Paths in it are made relative to dir.
func decode(name string, table any, into any, dir string) error {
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
	resolvePaths(reflect.ValueOf(into).Elem(), dir)
	if v, ok := into.(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("config: plugins.%s: %w", name, err)
		}
	}
	return nil
}

var pathType = reflect.TypeFor[api.Path]()

// resolvePaths makes every relative api.Path in v, a struct, its fields'
// structs, slices and maps, relative to dir.
func resolvePaths(v reflect.Value, dir string) {
	if dir == "" {
		return
	}
	switch {
	case v.Type() == pathType:
		if p := v.String(); p != "" && !filepath.IsAbs(p) && v.CanSet() {
			v.SetString(filepath.Join(dir, p))
		}
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				resolvePaths(v.Field(i), dir)
			}
		}
	case v.Kind() == reflect.Pointer && !v.IsNil():
		resolvePaths(v.Elem(), dir)
	case v.Kind() == reflect.Slice || v.Kind() == reflect.Array:
		for i := range v.Len() {
			resolvePaths(v.Index(i), dir)
		}
	case v.Kind() == reflect.Map:
		// A map's values are not addressable: each is resolved in a copy,
		// set back.
		for _, k := range v.MapKeys() {
			c := reflect.New(v.Type().Elem()).Elem()
			c.Set(v.MapIndex(k))
			resolvePaths(c, dir)
			v.SetMapIndex(k, c)
		}
	}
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

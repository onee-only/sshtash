// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package load

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/utils/config"
)

// String adds to cmd a flag, name, bound to the string of the configuration
// to points at: given, it is set over the file (Loader.Config). Its default
// is config.Default's.
func String(cmd *cobra.Command, name, usage string, to func(*config.Config) *string) {
	bind(cmd, name, usage, "string", to, func(s string) (string, error) { return s, nil })
}

// Int is String, for an int.
func Int(cmd *cobra.Command, name, usage string, to func(*config.Config) *int) {
	bind(cmd, name, usage, "int", to, strconv.Atoi)
}

// Data adds to cmd --data, bound to the data directory.
func Data(cmd *cobra.Command) {
	String(cmd, "data", "directory to keep the catalog (sshtash.db) and the repositories (repos/) in, created if missing",
		func(c *config.Config) *string { return &c.Storage.Data })
}

// binding is a flag's value bound to the configuration.
type binding interface {
	apply(*config.Config)
}

// bind adds to cmd the flag name, of kind, parsed by parse and bound to
// what to points at.
func bind[T any](cmd *cobra.Command, name, usage, kind string, to func(*config.Config) *T, parse func(string) (T, error)) {
	d := config.Default()
	cmd.Flags().Var(&field[T]{
		v:     *to(&d),
		kind:  kind,
		to:    to,
		parse: parse,
	}, name, usage)
}

// field is the value of a flag bound to the configuration.
type field[T any] struct {
	v     T
	kind  string
	to    func(*config.Config) *T
	parse func(string) (T, error)
}

func (f *field[T]) String() string { return fmt.Sprint(f.v) }

func (f *field[T]) Type() string { return f.kind }

func (f *field[T]) Set(s string) error {
	v, err := f.parse(s)
	if err != nil {
		return err
	}
	f.v = v
	return nil
}

func (f *field[T]) apply(c *config.Config) { *f.to(c) = f.v }

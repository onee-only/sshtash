// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Duration is a duration in a plugin's configuration, written as
// time.ParseDuration reads it: "90s", "1h30m".
type Duration time.Duration

// UnmarshalText reads a Duration.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("%q is not a duration (e.g. \"30s\", \"1h\")", b)
	}
	*d = Duration(v)
	return nil
}

// MarshalText writes a Duration.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// Size is a number of bytes in a plugin's configuration: an integer, or a
// string with a unit, "512KiB", "2GiB", "10MB".
type Size int64

var sizeUnits = []struct {
	suffix string
	n      int64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40},
	{"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
}

// UnmarshalText reads a Size.
func (s *Size) UnmarshalText(b []byte) error {
	text := strings.TrimSpace(string(b))
	mult := int64(1)
	for _, u := range sizeUnits {
		if num, ok := strings.CutSuffix(text, u.suffix); ok {
			text, mult = strings.TrimSpace(num), u.n
			break
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mult {
		return fmt.Errorf("%q is not a size (e.g. 1048576, \"512KiB\", \"2GiB\")", b)
	}
	*s = Size(n * mult)
	return nil
}

// MarshalText writes a Size, in bytes.
func (s Size) MarshalText() ([]byte, error) { return []byte(strconv.FormatInt(int64(s), 10)), nil }

// Path is a path in a plugin's configuration. Relative, it is taken as
// relative to the configuration file's directory, as the paths in the rest
// of the configuration are.
type Path string

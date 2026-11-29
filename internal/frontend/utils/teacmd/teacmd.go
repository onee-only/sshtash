// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package teacmd works on bubbletea's commands as a whole: a command, and
// those of the batches and sequences it makes, which the runtime runs in
// turn.
package teacmd

import (
	"reflect"

	tea "charm.land/bubbletea/v2"
)

// teaPkg is bubbletea's package: its messages are the runtime's.
var teaPkg = reflect.TypeFor[tea.BatchMsg]().PkgPath()

// cmdType is tea.Cmd's type: the runtime's batches and sequences are
// slices of it.
var cmdType = reflect.TypeFor[tea.Cmd]()

// Runtime reports whether msg is the runtime's own: a batch, a sequence, a
// clipboard to set, a window title, …, rather than a reply.
func Runtime(msg tea.Msg) bool {
	t := reflect.TypeOf(msg)
	if t == nil {
		return false
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.PkgPath() == teaPkg
}

// Leaves is cmd with every command it comes to run through run: cmd, and
// those of the batches and sequences they make, which keep their kind.
// run runs the command it is given, and returns its message, or another.
func Leaves(cmd tea.Cmd, run func(tea.Cmd) tea.Msg) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := run(cmd)
		if msg == nil || !Runtime(msg) {
			return msg
		}
		// tea.BatchMsg, and the sequence tea.Sequence makes, whose type is
		// the runtime's own: the same, of the commands run through run.
		v := reflect.ValueOf(msg)
		if v.Kind() == reflect.Slice && v.Type().Elem() == cmdType {
			out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			for i := range v.Len() {
				c, _ := v.Index(i).Interface().(tea.Cmd)
				out.Index(i).Set(reflect.ValueOf(Leaves(c, run)))
			}
			return out.Interface()
		}
		return msg
	}
}

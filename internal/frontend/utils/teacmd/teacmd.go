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

// cmdType is tea.Cmd's type: the runtime's batches and sequences are
// slices of it.
var cmdType = reflect.TypeFor[tea.Cmd]()

// runtime are the types of the messages Runtime takes for the runtime's:
// batches and sequences, and what a tab may have the terminal do that is
// no input to the program, nor ends it, nor runs anything.
var runtime = typesOf(
	tea.BatchMsg{},
	tea.Sequence(none, none)(),
	tea.SetClipboard("")(),
	tea.SetPrimaryClipboard("")(),
	tea.RequestWindowSize(),
	tea.Println("")(),
)

func none() tea.Msg { return nil }

func typesOf(msgs ...tea.Msg) map[reflect.Type]bool {
	out := map[reflect.Type]bool{}
	for _, msg := range msgs {
		out[reflect.TypeOf(msg)] = true
	}
	return out
}

// Runtime reports whether msg is the runtime's own, which a command's
// reply is passed on to it as: a batch, a sequence, a clipboard to set.
// What else is the runtime's — a key, a paste, a size, quitting, a raw
// sequence, a process to run — is not: from a command, it is a reply like
// any other, which is not the runtime's to act on.
func Runtime(msg tea.Msg) bool {
	if msg == nil {
		return false
	}
	return runtime[reflect.TypeOf(msg)]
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

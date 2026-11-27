// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package drive runs a Bubble Tea model without a terminal, for tests and
// benchmarks: commands run synchronously, in the calling goroutine, and the
// messages they yield are fed straight back into the model, or, with Hold,
// kept until the test delivers them, in the order it chooses.
//
// A model is anything whose Update returns its own type: a tea.Model, or a
// screen such as the detail screen, whose Update returns its concrete type.
//
// Commands must return promptly: one that ticks (a blinking cursor, for
// example) would be run again for every message it yields.
package drive

import (
	tea "charm.land/bubbletea/v2"
)

// Model is a model drive can run: Update returns the model it became.
type Model[M any] interface {
	Update(tea.Msg) (M, tea.Cmd)
}

// Run executes cmd and feeds every message it yields back into m, flattening
// batches, until no command is left. It returns the final model.
func Run[M Model[M]](m M, cmd tea.Cmd) M {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			m = Run(m, c)
		}
	default:
		return Send(m, msg)
	}
	return m
}

// Send delivers msg to m and runs whatever it starts.
func Send[M Model[M]](m M, msg tea.Msg) M {
	m, cmd := m.Update(msg)
	return Run(m, cmd)
}

// Press sends key presses, named as tea.KeyPressMsg.String reports them
// ("enter", "esc", "j"), one at a time.
func Press[M Model[M]](m M, keys ...string) M {
	for _, k := range keys {
		m = Send(m, Key(k))
	}
	return m
}

// Replies runs cmd, and the commands of any batch it yields, returning the
// messages they yield in order without delivering them: replies a test
// holds back, to deliver late with Send.
func Replies(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var msgs []tea.Msg
		for _, c := range msg {
			msgs = append(msgs, Replies(c)...)
		}
		return msgs
	default:
		return []tea.Msg{msg}
	}
}

// Held drives a model whose replies wait to be delivered. The commands the
// model starts run at once, as with Run, but the messages they yield are
// held, the way replies still on their way would be, until Deliver hands
// them to the model. A test can so deliver them late, or out of order, or
// change the model's state before they arrive.
type Held[M Model[M]] struct {
	m    M
	held []tea.Msg
}

// Hold starts holding m's replies, those of cmd first.
func Hold[M Model[M]](m M, cmd tea.Cmd) *Held[M] {
	return &Held[M]{m: m, held: Replies(cmd)}
}

// Model is the model as it stands.
func (h *Held[M]) Model() M { return h.m }

// Len is how many replies are held.
func (h *Held[M]) Len() int { return len(h.held) }

// Send delivers msg to the model now, holding the replies of what it starts.
func (h *Held[M]) Send(msg tea.Msg) {
	m, cmd := h.m.Update(msg)
	h.m = m
	h.held = append(h.held, Replies(cmd)...)
}

// Press sends key presses, as Press does.
func (h *Held[M]) Press(keys ...string) {
	for _, k := range keys {
		h.Send(Key(k))
	}
}

// Deliver delivers the replies held now, at the indices given, in that
// order; the replies of what they start are held after the rest. An index
// may be given once; replies not given stay held.
func (h *Held[M]) Deliver(order ...int) {
	held := h.held
	given := make([]bool, len(held))
	for _, i := range order {
		if given[i] {
			panic("drive: a reply delivered twice")
		}
		given[i] = true
	}
	h.held = nil
	for i, msg := range held {
		if !given[i] {
			h.held = append(h.held, msg)
		}
	}
	for _, i := range order {
		h.Send(held[i])
	}
}

// Settle delivers every held reply, oldest first, and the replies of what
// they start, until none is left, as Run would have.
func (h *Held[M]) Settle() M {
	for len(h.held) > 0 {
		h.Deliver(0)
	}
	return h.m
}

// Orders returns every order in which n replies can arrive: each
// permutation of 0…n-1. Mean n to be small; there are n! of them.
func Orders(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var orders [][]int
	for _, rest := range Orders(n - 1) {
		for at := 0; at <= len(rest); at++ {
			o := make([]int, 0, n)
			o = append(o, rest[:at]...)
			o = append(o, n-1)
			orders = append(orders, append(o, rest[at:]...))
		}
	}
	return orders
}

// Key is the key press with the given name.
func Key(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	}
	r := []rune(name)
	return tea.KeyPressMsg{Code: r[0], Text: name}
}

// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package drive runs a Bubble Tea model without a terminal, for tests and
// benchmarks: the messages the commands it starts yield are fed back into
// the model, in an order of their own, or, with Hold, kept until the test
// delivers them, in the order it chooses.
//
// A model is anything whose Update returns its own type: a tea.Model, or a
// screen such as the detail screen, whose Update returns its concrete type.
//
// Commands must return promptly: one that ticks (a blinking cursor, for
// example) would be run again for every message it yields.
package drive

import (
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Model is a model drive can run: Update returns the model it became.
type Model[M any] interface {
	Update(tea.Msg) (M, tea.Cmd)
}

// Run executes cmd and feeds every message it yields back into m, flattening
// batches and sequences, until no command is left. It returns the final
// model.
//
// Each command runs in a goroutine of its own, as Bubble Tea runs it: those
// of a batch all at once, those of a sequence one after the other, each
// once the one before has returned. Their messages are delivered one at a
// time all the same, in the order the batch or sequence has them, so a
// test sees the same order every run; but a command still running as the
// model takes another's message runs alongside, and a closure that reads
// what Update writes, or that a command of the same batch writes, is a
// race that -race finds.
func Run[M Model[M]](m M, cmd tea.Cmd) M {
	if cmd == nil {
		return m
	}
	out := newStream()
	go func() {
		defer out.close()
		exec(cmd, out, true)
	}()
	for i := 0; ; i++ {
		msg, ok := out.at(i, nil)
		if !ok {
			return m
		}
		if p, ok := msg.(panicked); ok {
			panic(p.v)
		}
		m = Send(m, msg)
	}
}

// exec runs cmd, and the commands of a batch or sequence it yields, as
// Bubble Tea does, putting the messages they yield to out: in the order the
// batch or sequence has them if ordered, else as they come. It returns once
// they all have: a sequence's next command starts only then.
func exec(cmd tea.Cmd, out *stream, ordered bool) {
	msg := run(cmd)
	cmds, batch, ok := commands(msg)
	switch {
	case !ok:
		if msg != nil {
			out.put(msg)
		}
	case batch && !ordered:
		var wg sync.WaitGroup
		for _, c := range cmds {
			wg.Go(func() { exec(c, out, false) })
		}
		wg.Wait()
	case batch:
		each := make([]*stream, len(cmds))
		for i, c := range cmds {
			each[i] = newStream()
			go func() {
				defer each[i].close()
				exec(c, each[i], true)
			}()
		}
		for _, s := range each {
			for i := 0; ; i++ {
				msg, ok := s.at(i, nil)
				if !ok {
					break
				}
				out.put(msg)
			}
		}
	default:
		for _, c := range cmds {
			exec(c, out, ordered)
		}
	}
}

// stream is the messages commands yield, as they do, until it is closed.
type stream struct {
	mu   sync.Mutex
	more chan struct{} // closed by the next put or close
	msgs []tea.Msg
	done bool
}

func newStream() *stream { return &stream{more: make(chan struct{})} }

func (s *stream) put(msg tea.Msg) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msg)
	close(s.more)
	s.more = make(chan struct{})
}

func (s *stream) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done = true
	close(s.more)
	s.more = make(chan struct{})
}

// at waits for the i-th message; false if the stream closes before it, or
// stop is.
func (s *stream) at(i int, stop <-chan time.Time) (tea.Msg, bool) {
	for {
		s.mu.Lock()
		msgs, done, more := s.msgs, s.done, s.more
		s.mu.Unlock()
		switch {
		case i < len(msgs):
			return msgs[i], true
		case done:
			return nil, false
		}
		select {
		case <-more:
		case <-stop:
			return nil, false
		}
	}
}

// panicked is what a command that panicked yields: the panic, to go on in
// the test's goroutine, which fails the test as it would have.
type panicked struct{ v any }

// run is cmd's message, nil for no command, or its panic.
func run(cmd tea.Cmd) (msg tea.Msg) {
	if cmd == nil {
		return nil
	}
	defer func() {
		if v := recover(); v != nil {
			msg = panicked{v}
		}
	}()
	return cmd()
}

// cmdsType is the type of a list of commands: what tea.Batch and
// tea.Sequence yield, as types of their own.
var (
	cmdsType  = reflect.TypeFor[[]tea.Cmd]()
	batchType = reflect.TypeFor[tea.BatchMsg]()
)

// commands are the commands msg holds, if it is a batch or a sequence, and
// which it is.
func commands(msg tea.Msg) (cmds []tea.Cmd, batch, ok bool) {
	if msg == nil {
		return nil, false, false
	}
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || !v.Type().ConvertibleTo(cmdsType) {
		return nil, false, false
	}
	return v.Convert(cmdsType).Interface().([]tea.Cmd), v.Type() == batchType, true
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

// Type types text, a key press for each character, as Press sends them.
func Type[M Model[M]](m M, text string) M {
	for _, c := range text {
		m = Send(m, tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	return m
}

// Replies runs cmd, and the commands of any batch or sequence it yields,
// returning the messages they yield in order without delivering them:
// replies a test holds back, to deliver late with Send.
func Replies(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if cmds, _, ok := commands(msg); ok {
		var msgs []tea.Msg
		for _, c := range cmds {
			msgs = append(msgs, Replies(c)...)
		}
		return msgs
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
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

// Key is the key press with the given name, as tea.KeyPressMsg.String
// writes it: "enter", "j", "ctrl+c", "shift+tab", "alt+enter". It panics on
// a name it does not know.
func Key(name string) tea.KeyPressMsg {
	var mod tea.KeyMod
	rest := name
	for {
		prefix, after, ok := strings.Cut(rest, "+")
		if !ok || after == "" {
			break
		}
		switch prefix {
		case "ctrl":
			mod |= tea.ModCtrl
		case "alt":
			mod |= tea.ModAlt
		case "shift":
			mod |= tea.ModShift
		default:
			panic("drive: no key named " + strconv.Quote(name))
		}
		rest = after
	}
	k, ok := named[rest]
	if !ok {
		r := []rune(rest)
		if len(r) != 1 {
			panic("drive: no key named " + strconv.Quote(name))
		}
		k = tea.KeyPressMsg{Code: r[0], Text: rest}
	}
	if mod != 0 {
		// A key pressed with a modifier types nothing.
		k.Mod, k.Text = mod, ""
	}
	return k
}

// named are the keys that are not a character, by name.
var named = map[string]tea.KeyPressMsg{
	"enter":     {Code: tea.KeyEnter},
	"esc":       {Code: tea.KeyEscape},
	"tab":       {Code: tea.KeyTab},
	"up":        {Code: tea.KeyUp},
	"down":      {Code: tea.KeyDown},
	"left":      {Code: tea.KeyLeft},
	"right":     {Code: tea.KeyRight},
	"home":      {Code: tea.KeyHome},
	"end":       {Code: tea.KeyEnd},
	"pgup":      {Code: tea.KeyPgUp},
	"pgdown":    {Code: tea.KeyPgDown},
	"space":     {Code: tea.KeySpace, Text: " "},
	"backspace": {Code: tea.KeyBackspace},
	"delete":    {Code: tea.KeyDelete},
}

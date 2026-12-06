// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package drive

import (
	"fmt"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// counter counts the keys it sees, and on "b" starts a batch of two
// commands, the second of which starts one more.
type counter struct{ keys, msgs int }

type ping struct{}

func (c counter) Init() tea.Cmd  { return nil }
func (c counter) View() tea.View { return tea.NewView("") }
func (c counter) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		c.keys++
		if msg.String() == "b" {
			pong := func() tea.Msg { return ping{} }
			return c, tea.Batch(pong, func() tea.Msg { return tea.BatchMsg{pong} })
		}
	case ping:
		c.msgs++
	}
	return c, nil
}

func TestPressRunsCommands(t *testing.T) {
	m := Press(tea.Model(counter{}), "a", "b", "enter").(counter)
	if m.keys != 3 || m.msgs != 2 {
		t.Errorf("keys %d msgs %d, want 3 and 2", m.keys, m.msgs)
	}
}

func TestKeyNames(t *testing.T) {
	for _, name := range []string{
		"enter", "esc", "tab", "shift+tab", "up", "down", "left", "right", "space", "j", "q", ":", "+",
		"home", "end", "pgup", "pgdown", "backspace", "delete", "ctrl+c", "alt+enter", "ctrl+shift+left",
	} {
		if got := Key(name).String(); got != name {
			t.Errorf("Key(%q).String() = %q", name, got)
		}
	}
	if k := Key("ctrl+c"); k.Text != "" || k.Code != 'c' || k.Mod != tea.ModCtrl {
		t.Errorf("ctrl+c = %+v, typing %q", k, k.Text)
	}
	for _, name := range []string{"", "ctrl+", "hyper+a", "nope"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Key(%q) did not panic", name)
				}
			}()
			Key(name)
		}()
	}
}

// TestSequences checks the commands of a sequence are run, in order, as
// those of a batch are; and held as replies.
func TestSequences(t *testing.T) {
	var (
		mu  sync.Mutex
		ran []int
	)
	step := func(i int) tea.Cmd {
		return func() tea.Msg {
			mu.Lock()
			defer mu.Unlock()
			ran = append(ran, i)
			return ping{}
		}
	}
	cmd := tea.Sequence(step(1), tea.Batch(step(2), step(3)), tea.Sequence(step(4)))
	m := Run(tea.Model(counter{}), cmd).(counter)
	if r := fmt.Sprint(ran); m.msgs != 4 || r != "[1 2 3 4]" && r != "[1 3 2 4]" {
		t.Errorf("%d messages, ran %v; want 4, 1 first, the batch, 4 last", m.msgs, ran)
	}
	if msgs := Replies(cmd); len(msgs) != 4 {
		t.Errorf("replies %v, want 4", msgs)
	}
}

// loader loads on every key, numbering its requests, and shows the reply to
// the newest one only, as the screens do.
type loader struct {
	latest int   // the newest request's number
	shown  int   // the number of the reply shown
	got    []int // the numbers of the replies delivered, in order
}

type loaded struct{ id int }

func (l loader) Update(msg tea.Msg) (loader, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		l.latest++
		id := l.latest
		return l, func() tea.Msg { return loaded{id} }
	case loaded:
		l.got = append(l.got, msg.id)
		if msg.id == l.latest {
			l.shown = msg.id
		}
	}
	return l, nil
}

func TestHeldRepliesWait(t *testing.T) {
	h := Hold(loader{}, nil)
	h.Press("a", "b", "c")
	if h.Len() != 3 || h.Model().got != nil {
		t.Fatalf("%d replies held, %v delivered; want 3 held and none delivered", h.Len(), h.Model().got)
	}
	h.Deliver(2, 0)
	if got := h.Model().got; len(got) != 2 || got[0] != 3 || got[1] != 1 || h.Len() != 1 {
		t.Fatalf("delivered %v with %d held; want [3 1] and 1 held", got, h.Len())
	}
	if m := h.Settle(); len(m.got) != 3 || m.got[2] != 2 || h.Len() != 0 {
		t.Errorf("after settling: delivered %v, %d held", m.got, h.Len())
	}
}

// TestHeldBatches checks a batch's replies are held one by one, the replies
// of what they start after them.
func TestHeldBatches(t *testing.T) {
	h := Hold(tea.Model(counter{}), nil)
	h.Press("b")
	if h.Len() != 2 {
		t.Fatalf("%d replies held for a batch of two, want 2", h.Len())
	}
	if m := h.Settle().(counter); m.msgs != 2 {
		t.Errorf("%d replies delivered, want 2", m.msgs)
	}
}

// TestOrdersIndependent is the test the screens' stale replies want: in
// whatever order the replies arrive, the newest request's is shown.
func TestOrdersIndependent(t *testing.T) {
	orders := Orders(3)
	if len(orders) != 6 {
		t.Fatalf("%d orders of 3, want 6", len(orders))
	}
	seen := map[[3]int]bool{}
	for _, order := range orders {
		seen[[3]int(order)] = true
		h := Hold(loader{}, nil)
		h.Press("a", "b", "c")
		h.Deliver(order...)
		if m := h.Model(); m.shown != 3 {
			t.Errorf("order %v showed reply %d, want 3", order, m.shown)
		}
	}
	if len(seen) != 6 {
		t.Errorf("Orders(3) repeats orders: %v", orders)
	}
}

func TestReplies(t *testing.T) {
	m, cmd := loader{}.Update(Key("a"))
	late := Replies(cmd)
	m = Press(m, "b")
	if len(late) != 1 || len(m.got) != 1 {
		t.Fatalf("%d replies held, %d delivered; want 1 and 1", len(late), len(m.got))
	}
	if m = Send(m, late[0]); m.shown != 2 || m.got[1] != 1 {
		t.Errorf("the late reply was shown, or not delivered: shown %d, delivered %v", m.shown, m.got)
	}
	if Replies(nil) != nil {
		t.Error("a nil command has replies")
	}
}

// recorder keeps the messages it is given, in order.
type recorder struct{ got []int }

func (r recorder) Update(msg tea.Msg) (recorder, tea.Cmd) {
	if n, ok := msg.(int); ok {
		r.got = append(r.got, n)
	}
	return r, nil
}

// TestRunConcurrently checks the commands of a batch run at once, as Bubble
// Tea runs them, their messages delivered in the batch's order all the
// same; and that a sequence goes on only once a batch in it is done.
func TestRunConcurrently(t *testing.T) {
	first, second := make(chan struct{}), make(chan struct{})
	var after bool
	cmd := tea.Sequence(
		tea.Batch(
			func() tea.Msg { <-second; return 1 },
			func() tea.Msg { close(second); <-first; return 2 },
			func() tea.Msg { close(first); return 3 },
		),
		func() tea.Msg { after = true; return 4 },
	)
	if got := Run(recorder{}, cmd).got; fmt.Sprint(got) != "[1 2 3 4]" || !after {
		t.Errorf("delivered %v, want [1 2 3 4]", got)
	}
}

// TestRunPanics checks a command's panic goes on in the test's goroutine.
func TestRunPanics(t *testing.T) {
	defer func() {
		if v := recover(); v != "boom" {
			t.Errorf("recovered %v, want boom", v)
		}
	}()
	Run(recorder{}, tea.Batch(func() tea.Msg { return 1 }, func() tea.Msg { panic("boom") }))
	t.Error("Run did not panic")
}

// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bufio"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-smtp"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
)

// TestSource checks connections are counted against their IPv4 address,
// or their IPv6 /64.
func TestSource(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.1:25":              "192.0.2.1",
		"[::ffff:192.0.2.1]:25":     "192.0.2.1",
		"[2001:db8:1:2:3:4:5:6]:25": "2001:db8:1:2::/64",
		"[2001:db8:1:2:ffff::1]:25": "2001:db8:1:2::/64",
		"[2001:db8:1:3::1]:25":      "2001:db8:1:3::/64",
		"[fe80::1%eth0]:25":         "fe80::/64",
	} {
		a, err := net.ResolveTCPAddr("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		if got := source(a); got != want {
			t.Errorf("source(%s) = %s, want %s", addr, got, want)
		}
	}
}

// TestLimit checks a connection over the limit of its source, or of all,
// is told so and closed, and one closed frees its place.
func TestLimit(t *testing.T) {
	for _, c := range []struct {
		name           string
		perSource, all int
	}{
		{"per source", 2, 10},
		{"in all", 10, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ll := limit(l, c.perSource, c.all)
			defer func() { _ = ll.Close() }()
			accepted := make(chan net.Conn, 10)
			go func() {
				for {
					conn, err := ll.Accept()
					if err != nil {
						return
					}
					accepted <- conn
				}
			}()
			dial := func() net.Conn {
				conn, err := net.Dial("tcp", l.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				return conn
			}
			var held []net.Conn
			for range 2 {
				dial()
				held = append(held, <-accepted)
			}
			over := dial()
			_ = over.SetReadDeadline(time.Now().Add(5 * time.Second))
			line, _ := bufio.NewReader(over).ReadString('\n')
			if !strings.HasPrefix(line, "421 ") {
				t.Errorf("over the limit: %q", line)
			}
			_ = held[0].Close()
			dial()
			select {
			case conn := <-accepted:
				_ = conn.Close()
			case <-time.After(5 * time.Second):
				t.Error("a place freed was not taken")
			}
			_ = held[1].Close()
		})
	}
}

// TestBusy checks a message is put off, not read, while as many as may be
// are being read.
func TestBusy(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.SMTP.Timeout = pluginapi.Duration(50 * time.Millisecond) })
	for range defaults().Limits.Reading {
		f.d.reading <- struct{}{}
	}
	r, err := f.d.recipient("proj@forge.example")
	if err != nil {
		t.Fatal(err)
	}
	s := &session{d: f.d, ctx: t.Context(), to: []rcpt{r}}
	read := false
	err = s.Data(readerFunc(func([]byte) (int, error) { read = true; return 0, errors.New("read") }))
	var se *smtp.SMTPError
	if !errors.As(err, &se) || se.Code != 451 || read {
		t.Errorf("busy: %v, read %v", err, read)
	}
	for range defaults().Limits.Reading {
		<-f.d.reading
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

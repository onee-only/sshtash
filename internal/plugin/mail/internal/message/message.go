// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package message reads a mail as the mail plugin's daemon takes it: who
// sent it, what it replies to, its text, and, if it is a patch as git
// format-patch writes one, the patch: its prefix ([PATCH v2 1/3]), commit
// message, author and diff.
package message

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // the charsets mail is written in
	"github.com/emersion/go-message/mail"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// MaxText is how much of a message's text is kept as its text: what is
// past it is cut.
const MaxText = 1 << 20

// Message is a mail, read.
type Message struct {
	MessageID  string
	InReplyTo  []string
	References []string

	From    api.Person
	To, Cc  []api.Person
	Date    time.Time
	Subject string // as written, decoded

	// Title is the subject without its "Re:" and its prefixes in brackets,
	// and Reply whether it had a "Re:".
	Title string
	Reply bool
	// Prefix is what the brackets said.
	Prefix Prefix

	// Text is the text of it, decoded: its text/plain part, or its HTML
	// one, tags taken out, if it has no other.
	Text string

	// Auto is whether no one wrote it: an auto-reply, a bounce, a list's
	// mail (Auto-Submitted, Precedence).
	Auto bool
	// ListID is its List-Id, if it has one.
	ListID string
	// Loop is its X-Sshtash-Loop, set on what the daemon sends.
	Loop string
	// Repeated are the fields of its header saying who sent it, to whom
	// and what it is that it has more than once, which a mail should not:
	// which of them a signature is of is not which is read, so none is
	// taken to be its sender's (see Single).
	Repeated []string

	// Patch is the patch in it, if it is one.
	Patch *Patch
}

// Prefix is what a subject's brackets say, as format-patch writes them:
// [PATCH v2 1/3], [RFC PATCH], [PATCH feature/x].
type Prefix struct {
	Patch bool // PATCH is one of the words
	RFC   bool
	// Version is the vN, 1 if there is none.
	Version int
	// Index and Total are the i/n, 0 and 0 if there is none.
	Index, Total int
	// Tags are the other words.
	Tags []string
}

// Patch is a patch, as git format-patch mails it.
type Patch struct {
	// Author and Date are the patch's: the in-body From: and Date: lines,
	// if there are any, else the mail's.
	Author api.Person
	Date   time.Time
	// Message is its commit message: the title and the body over "---".
	Message string
	// Diff is the diff, from its first "diff --git", and attachments' that
	// are patches.
	Diff string
	// Files is how many files it changes.
	Files int
	// Base is the base-commit: it names, if it does.
	Base string
}

// Single are the fields a mail has at most once (RFC 5322, section 3.6).
var Single = []string{"From", "Sender", "Reply-To", "To", "Cc", "Subject", "Date", "Message-ID", "In-Reply-To", "References"}

// Parse reads a mail.
func Parse(raw []byte) (*Message, error) {
	// Not mail.CreateReader, which has no reader for a mail in an encoding
	// it does not know: such a mail is read as it is.
	e, err := gomessage.Read(bytes.NewReader(raw))
	if err != nil && !gomessage.IsUnknownCharset(err) && !gomessage.IsUnknownEncoding(err) {
		return nil, fmt.Errorf("message: %w", err)
	}
	r := mail.NewReader(e)
	h := r.Header
	m := &Message{}
	for _, k := range Single {
		if len(h.Values(k)) > 1 {
			m.Repeated = append(m.Repeated, k)
		}
	}
	m.MessageID, _ = h.MessageID()
	m.InReplyTo, _ = h.MsgIDList("In-Reply-To")
	m.References, _ = h.MsgIDList("References")
	if from, err := h.AddressList("From"); err == nil && len(from) > 0 {
		m.From = person(from[0])
	} else if p, ok := looseAddress(h.Get("From")); ok {
		m.From = p
	}
	m.From.Name = clip(m.From.Name)
	m.To, m.Cc = people(&h, "To"), people(&h, "Cc")
	m.Date, _ = h.Date()
	m.Subject, _ = h.Subject()
	if m.Subject == "" {
		m.Subject = h.Get("Subject")
	}
	m.Subject = clip(m.Subject)
	m.Title, m.Reply, m.Prefix = Subject(m.Subject)
	m.ListID = h.Get("List-Id")
	m.Loop = h.Get("X-Sshtash-Loop")
	auto := strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted")))
	prec := strings.ToLower(strings.TrimSpace(h.Get("Precedence")))
	m.Auto = (auto != "" && auto != "no") || prec == "bulk" || prec == "junk" || prec == "auto_reply" ||
		h.Get("X-Autoreply") != "" || h.Get("X-Autorespond") != ""

	text, patches, err := bodies(r)
	if err != nil {
		return nil, err
	}
	if len(text) > MaxText {
		text = text[:MaxText]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	m.Text = text
	m.Patch = findPatch(m, patches)
	return m, nil
}

// bodies is a mail's text, and its attachments that are patches.
func bodies(r *mail.Reader) (text string, patches []string, err error) {
	var plain, htmlText []string
	for {
		p, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !gomessage.IsUnknownCharset(err) && !gomessage.IsUnknownEncoding(err) {
			if len(plain)+len(htmlText) > 0 {
				break // what was read, of a mail broken past it
			}
			return "", nil, fmt.Errorf("message: %w", err)
		}
		if p == nil {
			break
		}
		body, err := io.ReadAll(io.LimitReader(p.Body, 4*MaxText))
		if err != nil {
			continue
		}
		var ctype, name string
		attachment := false
		switch ph := p.Header.(type) {
		case *mail.InlineHeader:
			ctype, _, _ = ph.ContentType()
		case *mail.AttachmentHeader:
			ctype, _, _ = ph.ContentType()
			name, _ = ph.Filename()
			attachment = true
		}
		s := toValid(body)
		switch {
		case ctype == "text/x-patch" || ctype == "text/x-diff" || ctype == "application/x-patch" ||
			strings.HasSuffix(name, ".patch") || strings.HasSuffix(name, ".diff"):
			patches = append(patches, s)
		case attachment:
		case ctype == "" || ctype == "text/plain":
			plain = append(plain, s)
		case ctype == "text/html":
			htmlText = append(htmlText, stripHTML(s))
		}
	}
	switch {
	case len(plain) > 0:
		text = strings.Join(plain, "\n")
	case len(htmlText) > 0:
		text = strings.Join(htmlText, "\n")
	}
	return normalize(text), patches, nil
}

// normalize makes a text's line endings "\n".
func normalize(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// toValid is b as UTF-8: bytes that are not replaced.
func toValid(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "�")
}

var (
	htmlDrop  = regexp.MustCompile(`(?is)<(script|style|head)[^>]*>.*?</(script|style|head)>`)
	htmlBreak = regexp.MustCompile(`(?i)<(br|/p|/div|/li|/tr|/h[1-6])[^>]*>`)
	htmlTag   = regexp.MustCompile(`(?s)<[^>]*>`)
	blankRuns = regexp.MustCompile(`\n{3,}`)
)

// stripHTML is HTML's text, roughly: its tags out, its entities read, a
// line for each block.
func stripHTML(s string) string {
	s = htmlDrop.ReplaceAllString(s, "")
	s = htmlBreak.ReplaceAllString(s, "\n")
	s = htmlTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	lines := strings.Split(normalize(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t ")
	}
	return strings.TrimSpace(blankRuns.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func person(a *mail.Address) api.Person {
	return api.Person{Name: strings.TrimSpace(a.Name), Addr: strings.ToLower(strings.TrimSpace(a.Address))}
}

func people(h *mail.Header, key string) []api.Person {
	list, err := h.AddressList(key)
	if err != nil {
		return nil
	}
	out := make([]api.Person, 0, len(list))
	for _, a := range list {
		out = append(out, person(a))
	}
	return out
}

var angleAddr = regexp.MustCompile(`<([^<>@\s]+@[^<>@\s]+)>`)

// looseAddress reads an address the strict parser would not, as mail in
// the wild has: the part in angle brackets.
func looseAddress(s string) (api.Person, bool) {
	if m := angleAddr.FindStringSubmatch(s); m != nil {
		name := strings.Trim(strings.TrimSpace(s[:max(strings.IndexByte(s, '<'), 0)]), `"`)
		return api.Person{Name: name, Addr: strings.ToLower(m[1])}, true
	}
	if s = strings.TrimSpace(s); strings.Count(s, "@") == 1 && !strings.ContainsAny(s, " <>") {
		return api.Person{Addr: strings.ToLower(s)}, true
	}
	return api.Person{}, false
}

var (
	versionWord = regexp.MustCompile(`^[vV](\d{1,4})$`)
	indexWord   = regexp.MustCompile(`^(\d{1,5})/(\d{1,5})$`)
	replyWord   = regexp.MustCompile(`(?i)^(re|aw|sv|antw|fwd?)\s*:\s*`)
)

// Subject reads a subject: its title, without the "Re:"s and the brackets
// before it; whether it had a "Re:"; and what the brackets said.
func Subject(s string) (title string, reply bool, p Prefix) {
	p.Version = 1
	s = strings.TrimSpace(s)
	for {
		if m := replyWord.FindString(s); m != "" {
			reply = true
			s = strings.TrimSpace(s[len(m):])
			continue
		}
		if !strings.HasPrefix(s, "[") {
			break
		}
		end := strings.IndexByte(s, ']')
		if end < 0 {
			break
		}
		for w := range strings.FieldsSeq(s[1:end]) {
			switch upper := strings.ToUpper(w); {
			case upper == "PATCH":
				p.Patch = true
			case upper == "RFC":
				p.RFC = true
			case versionWord.MatchString(w):
				p.Version, _ = strconv.Atoi(versionWord.FindStringSubmatch(w)[1])
				p.Version = max(p.Version, 1)
			case indexWord.MatchString(w):
				m := indexWord.FindStringSubmatch(w)
				p.Index, _ = strconv.Atoi(m[1])
				p.Total, _ = strconv.Atoi(m[2])
			default:
				p.Tags = append(p.Tags, w)
			}
		}
		s = strings.TrimSpace(s[end+1:])
	}
	return s, reply, p
}

var (
	scissors   = regexp.MustCompile(`(?m)^\s*-+\s*(>8|8<)\s*-+.*$`)
	baseCommit = regexp.MustCompile(`(?m)^base-commit: ([0-9a-f]{7,64})\s*$`)
	diffStart  = regexp.MustCompile(`(?m)^diff --git `)
)

// findPatch is the patch in m, nil if it is none: a mail whose subject says
// PATCH, with a diff in it. A cover letter, [PATCH 0/n], has no diff but
// says its base.
func findPatch(m *Message, attached []string) *Patch {
	if !m.Prefix.Patch {
		return nil
	}
	text := m.Text
	if loc := scissors.FindStringIndex(text); loc != nil {
		text = strings.TrimLeft(text[loc[1]:], "\n")
	}
	p := &Patch{Author: m.From, Date: m.Date}
	title := m.Title
	text = inBody(text, p, &title)

	body, diff := text, ""
	if loc := diffStart.FindStringIndex(text); loc != nil {
		body, diff = text[:loc[0]], text[loc[0]:]
	}
	for _, a := range attached {
		diff += normalize(a)
		if !strings.HasSuffix(diff, "\n") {
			diff += "\n"
		}
	}
	if b := baseCommit.FindStringSubmatch(m.Text); b != nil {
		p.Base = b[1]
	}
	// The message is over the "---" before the diffstat.
	if i := strings.Index(body, "\n---\n"); i >= 0 {
		body = body[:i]
	} else if strings.HasPrefix(body, "---\n") {
		body = ""
	}
	p.Message = strings.TrimSpace(title + "\n\n" + strings.TrimSpace(body))

	if diff != "" {
		// What follows the last file's diff: the signature, "-- \n2.x".
		if i := strings.LastIndex(diff, "\n-- \n"); i >= 0 {
			diff = diff[:i+1]
		}
		files, _, err := gitdiff.Parse(strings.NewReader(diff))
		if err != nil || len(files) == 0 {
			diff = ""
		} else {
			p.Files = len(files)
		}
	}
	p.Diff = diff
	if p.Diff == "" && m.Prefix.Index != 0 {
		return nil // says it is a patch of a series, and has none
	}
	if p.Diff == "" && m.Prefix.Total == 0 {
		return nil // no cover letter either: [PATCH] with no diff
	}
	return p
}

// inBody reads the headers a patch's body may start with, From:, Date: and
// Subject:, then a blank line, as git am does, into p and title, and
// returns what is after them.
func inBody(text string, p *Patch, title *string) string {
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && lines[i] == "" {
		i++
	}
	start := i
	var from, date, subject string
	for ; i < len(lines); i++ {
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			break
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(key) {
		case "from":
			from = value
		case "date":
			date = value
		case "subject":
			subject = value
		default:
			ok = false
		}
		if !ok {
			break
		}
	}
	if i == start || (i < len(lines) && lines[i] != "") {
		return text // no headers, or no blank line after them
	}
	if a, err := mail.ParseAddress(from); err == nil {
		p.Author = person(a)
	} else if lp, ok := looseAddress(from); ok {
		p.Author = lp
	}
	if d, err := gitdiff.ParsePatchDate(date); err == nil && date != "" {
		p.Date = d
	}
	if subject != "" {
		*title, _, _ = Subject(subject)
	}
	return strings.TrimLeft(strings.Join(lines[i:], "\n"), "\n")
}

// Domain is the domain of addr, lower-case.
func Domain(addr string) string {
	_, d, ok := strings.Cut(strings.ToLower(addr), "@")
	if !ok {
		return ""
	}
	return strings.TrimSuffix(strings.Trim(d, "[] "), ".")
}

// MaxField is the most of a subject, or a sender's name, that is read: as
// long as a line of a header may be (RFC 5322, 2.1.1). Each is kept with
// every message, and a thread's summary; read whole, one message's could
// be as large as the message.
const MaxField = 998

// clip is s cut at MaxField bytes, and not within a character.
func clip(s string) string {
	if len(s) <= MaxField {
		return s
	}
	return strings.ToValidUTF8(s[:MaxField], "")
}

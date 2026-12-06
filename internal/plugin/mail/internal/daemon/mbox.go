// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/emersion/go-message/textproto"
	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// getMbox writes a thread as an mbox: every message of it the viewer may
// see, as it came, as an mboxrd, as public-inbox archives write a thread
// for a mail reader; or, asked for its patches, its latest version's
// patches, in order, as git format-patch writes them for git am, with no
// line quoted (see writeMboxMessage). A version with patches yet to come,
// or hidden, is not written: it would apply in part.
func (d *Daemon) getMbox(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	patches := r.URL.Query().Get("patch") == "1"
	var t *threadRec
	err := d.store.db.View(func(tx *bolt.Tx) (err error) {
		_, t, err = visible(tx, q)
		return err
	})
	if err != nil {
		reply(w, nil, err)
		return
	}
	var hashes []string
	shown := func(hash string) bool {
		for _, m := range t.Messages {
			if m.Hash == hash {
				return m.Hidden == "" || q.admin
			}
		}
		return false
	}
	if patches {
		if t.Kind != api.Patch || len(t.Series) == 0 {
			http.Error(w, "an issue, not a patch", http.StatusUnprocessableEntity)
			return
		}
		v := t.Series[len(t.Series)-1]
		for i, hash := range v.Patches {
			if hash == "" || !shown(hash) {
				http.Error(w, fmt.Sprintf("v%d is missing %d/%d", v.N, i+1, len(v.Patches)), http.StatusConflict)
				return
			}
		}
		hashes = v.Patches
	} else {
		for _, m := range t.Messages {
			if shown(m.Hash) {
				hashes = append(hashes, m.Hash)
			}
		}
	}
	w.Header().Set("Content-Type", api.MboxType)
	bw := bufio.NewWriter(w)
	for _, hash := range hashes {
		raw, err := d.store.read("raw", hash)
		if err != nil {
			d.log.Error("reading a message to export", "hash", hash, "error", err)
			return // the client sees the mbox cut short
		}
		if err := writeMboxMessage(bw, raw, !patches); err != nil {
			return
		}
	}
	_ = bw.Flush()
}

// exported is whether a message exported, or relayed, keeps the field k
// (canonical): what says who wrote it, when, of what, in reply to what, and
// how its body is written. The rest, how it came and to whom, which would
// tell others' addresses and where its sender mailed from, or steer
// replies away from the thread, it loses.
func exported(k string) bool {
	switch k {
	case "From", "Date", "Subject", "Message-Id", "In-Reply-To", "References", "Mime-Version":
		return true
	}
	return strings.HasPrefix(k, "Content-")
}

// fromLine is the separator before each message of an mbox.
const fromLine = "From mboxrd@z Thu Jan  1 00:00:00 1970\n"

// quoted are the lines an mboxrd quotes: any that could be taken for a
// separator, with the ">"s before it, which a reader takes one off.
var quoted = regexp.MustCompile(`(?m)^(>*From )`)

// writeMboxMessage writes the message raw to w as an mbox message: its
// exported fields, then its body, lines ending in "\n". As an mboxrd (rd),
// a line of it that could be taken for a separator is quoted; else none
// is, as git format-patch quotes none, so that git am, which takes only a
// line that looks like a separator, date and all, for one, reads back
// every other as it is, without being told the mbox is an mboxrd.
func writeMboxMessage(w io.Writer, raw []byte, rd bool) error {
	br := bufio.NewReader(bytes.NewReader(raw))
	h, err := textproto.ReadHeader(br)
	if err != nil {
		return err
	}
	for f := h.Fields(); f.Next(); {
		if !exported(f.Key()) { // canonical
			f.Del()
		}
	}
	var b bytes.Buffer
	if err := textproto.WriteHeader(&b, h); err != nil {
		return err
	}
	head := b.String()
	body, err := io.ReadAll(br)
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	if rd {
		text = quoted.ReplaceAllString(text, ">$1")
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err = io.WriteString(w, fromLine+strings.ReplaceAll(head, "\r\n", "\n")+text+"\n")
	return err
}

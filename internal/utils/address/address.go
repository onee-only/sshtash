// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package address reads what a client asks for by the command it gives SSH:
// a repository, perhaps at a revision, and in it a path or a plugin's item,
// to be shown or written raw:
//
//	<repo>[@<rev>][:<n>[.patch]] [--path=<path>] [--raw]
//
// and writes it back the same way, for a link to it.
package address

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/relpath"
)

// Target is what a command asks for.
type Target struct {
	// Repo is the repository's name, as it was written but for a leading
	// "/" and a trailing ".git", which a clone address may have; it is
	// looked up in any case.
	Repo string
	// Rev is the revision, a branch, a tag or a commit hash's prefix; ""
	// for HEAD's.
	Rev string
	// Item is a plugin's item, an issue or a patch say; the zero Item for
	// none.
	Item Item
	// Path is a path in the revision's tree, cleaned, without a leading
	// "/"; "" for its root.
	Path string
	// Raw asks for it as it is, not to be shown: a file's bytes, a
	// directory's names, an item as its plugin writes it.
	Raw bool
}

// ErrUsage is wrapped by every error Parse returns: the command is not an
// address.
var ErrUsage = errors.New("usage: <repo>[@<rev>][:<n>[.patch]] [--path=<path>] [--raw]")

// Parse reads args, the command split as a shell would, as a Target.
func Parse(args []string) (Target, error) {
	var t Target
	var addr []string
	var hasPath bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--raw":
			t.Raw = true
		case a == "--path" || strings.HasPrefix(a, "--path="):
			if hasPath {
				return Target{}, usage("--path is given once")
			}
			hasPath = true
			p, ok := strings.CutPrefix(a, "--path=")
			if !ok {
				if i++; i == len(args) {
					return Target{}, usage("--path needs a path")
				}
				p = args[i]
			}
			t.Path = relpath.Clean(p)
		case a == "--":
			addr = append(addr, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "-"):
			return Target{}, usage(fmt.Sprintf("there is no flag %s", a))
		default:
			addr = append(addr, a)
		}
	}
	switch len(addr) {
	case 0:
		return Target{}, usage("no repository is named")
	case 1:
	default:
		return Target{}, usage("one repository is named")
	}
	if err := t.parseAddr(addr[0]); err != nil {
		return Target{}, err
	}
	if !t.Item.IsZero() && hasPath {
		return Target{}, usage(fmt.Sprintf(":%s has no paths", t.Item))
	}
	return t, nil
}

// parseAddr reads <repo>[@<rev>][:<item>] into t. A name has neither "@"
// nor ":", nor has a ref name or a hash a ":".
func (t *Target) parseAddr(s string) error {
	s, item, hasItem := strings.Cut(s, ":")
	repo, rev, hasRev := strings.Cut(s, "@")
	t.Repo = metadata.NameOf(repo)
	if t.Repo == "" || strings.Contains(t.Repo, "/") {
		return usage(fmt.Sprintf("%q is no repository's name", repo))
	}
	if hasRev {
		if rev == "" {
			return usage("@ needs a revision")
		}
		t.Rev = rev
	}
	if hasItem {
		it, err := ParseItem(item)
		if err != nil {
			return err
		}
		t.Item = it
	}
	return nil
}

// ParseItem reads <n>[.patch].
func ParseItem(s string) (Item, error) {
	num, suffix, _ := strings.Cut(s, ".")
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 || num[0] == '+' || num[0] == '0' {
		return Item{}, usage(fmt.Sprintf(":%s is not :<n>[.patch]", s))
	}
	it := Item{Num: n}
	switch {
	case suffix == "patch":
		it.Patch = true
	case strings.Contains(s, "."):
		return Item{}, usage(fmt.Sprintf(":%s is not :<n>[.patch]", s))
	}
	return it, nil
}

func usage(why string) error { return fmt.Errorf("%w (%s)", ErrUsage, why) }

// Args is t as a command's arguments, which Parse reads back as t.
func (t Target) Args() []string {
	addr := t.Repo
	if t.Rev != "" {
		addr += "@" + t.Rev
	}
	if !t.Item.IsZero() {
		addr += ":" + t.Item.String()
	}
	args := []string{addr}
	if t.Path != "" {
		args = append(args, "--path="+t.Path)
	}
	if t.Raw {
		args = append(args, "--raw")
	}
	return args
}

// Command is how a client runs ssh to have t from the server at host
// (host or host:port, as a clone address has it): with -t to be shown, else
// raw (t.Raw). It is for a
// POSIX shell, quoted for it and, inside that, for the server, which splits
// the command it is given as a shell would.
func (t Target) Command(host string) string {
	words := []string{"ssh"}
	if !t.Raw {
		words = append(words, "-t")
	}
	if h, port, err := net.SplitHostPort(host); err == nil {
		if port != "22" {
			words = append(words, "-p", port)
		}
		host = h
	}
	words = append(words, quote(host))
	// What the server is given is the words after the host joined by
	// spaces, which it splits again: each is quoted for it, and that
	// once more for the client's shell (neither changes a word of only
	// safe characters, as most are).
	for _, a := range t.Args() {
		words = append(words, quote(quote(a)))
	}
	return strings.Join(words, " ")
}

// quote is s as one word to a POSIX shell: as it is if no character of it
// is special, else in single quotes.
func quote(s string) string {
	if s != "" && strings.Trim(s, safe) == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// safe are the characters no POSIX shell treats specially, wherever they
// are in a word.
const safe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789@%+=:,./_-"

// Item is a plugin's item of a repository, as an address names it after the
// repository's name: ":3" is item 3, an issue or a patch, say, and
// ":3.patch" its patches alone. Which plugin's it is, the plugin that has
// it says (see ext.Linker and plugin.Hooks.Export).
type Item struct {
	Num   int
	Patch bool
}

// IsZero reports whether it is no item.
func (it Item) IsZero() bool { return it == Item{} }

// String is it as an address has it, after the ":".
func (it Item) String() string {
	s := strconv.Itoa(it.Num)
	if it.Patch {
		s += ".patch"
	}
	return s
}

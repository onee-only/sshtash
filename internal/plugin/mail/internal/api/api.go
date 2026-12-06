// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package api is what the mail plugin and its daemon, sshtash-mail, say to
// each other: the paths the daemon answers, over HTTP (see
// internal/plugin/utils/remote), and what is sent along them, as JSON. sshtash
// asks; the daemon answers.
package api

import (
	"strings"
	"time"
)

// Plugin and Protocol are what the daemon answers Hello with.
const (
	Plugin   = "mail"
	Protocol = 5
)

// The paths the daemon answers.
const (
	// PathRepos, PUT []Repo: the repositories there are, all of them, as
	// sshtash has them; answered with Repos.
	PathRepos = "/v1/repos"
	// PathFeed is the daemon's events (Event), to follow.
	PathFeed = "/v1/feed"
	// PathThreads, GET ?repo=&kind=&state=&hidden=&before=&limit=&admin=:
	// a repository's threads of a kind, newest first (Threads); of a
	// state, if one is asked for; those hidden too, if hidden=1 and the
	// admin asks; numbered below before, if it is asked for; and at most
	// limit of them, if it is.
	PathThreads = "/v1/threads"
	// PathThread, GET ?repo=&num=&after=&admin=: a thread (Thread), and a
	// page of its messages: from its first, or from the one after the
	// message after (by ID); More if there are more after them. A
	// message's Text may be Truncated: PathMessage has it whole.
	PathThread = "/v1/thread"
	// PathMessage, GET ?repo=&num=&id=&admin=: a message of a thread
	// (Message), by ID, its text whole.
	PathMessage = "/v1/message"
	// PathVersion, GET ?repo=&num=&version=&admin=: a version of a patch
	// thread's series (Series).
	PathVersion = "/v1/version"
	// PathMbox, GET ?repo=&num=&admin=[&patch=1]: a thread as an mbox
	// (MboxType), its messages' fields that do not say who wrote them and
	// when dropped: every message, as an mboxrd, or with patch, its latest
	// version's patches alone, quoting no line, as git am takes them. 422 for patch=1 of an issue,
	// 409 for a version some patches of which have not come, or are
	// hidden; the reason is the body.
	PathMbox = "/v1/mbox"
	// PathState, POST StateRequest: the admin opens or closes a thread.
	PathState = "/v1/state"
	// PathHide, POST HideRequest: the admin hides a thread or a message of
	// it, or shows it again.
	PathHide = "/v1/hide"
	// PathRead, POST ReadRequest: the admin has read a thread.
	PathRead = "/v1/read"
	// PathAccepts, GET ?repo=: what a repository takes by mail
	// (RepoAccepts); POST RepoAccepts: the admin sets it, answered with
	// it.
	PathAccepts = "/v1/accepts"
)

// MboxType is the media type of an mbox.
const MboxType = "application/mbox"

// Repo is a repository, as sshtash tells the daemon of it. Only a public
// one is mailed to.
type Repo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Public bool   `json:"public"`
}

// Repos is the daemon's answer to PathRepos: the domain it is mailed at,
// and each public repository's counts, and what it takes, by ID.
type Repos struct {
	Domain  string             `json:"domain"`
	Counts  map[string]Counts  `json:"counts"`
	Accepts map[string]Accepts `json:"accepts"`
}

// Accepts is what a repository takes by mail that opens a thread: replies
// to its threads, and new versions of its series, it takes whatever it
// is, and so it does whatever the admin mails. Mail it does not take is
// refused as it is sent, and not kept.
type Accepts string

const (
	// AcceptsNone takes nothing new: a repository's, until the admin says
	// otherwise ("" is it too).
	AcceptsNone Accepts = "none"
	// AcceptsIssues takes issues, plain mail, and refuses patches.
	AcceptsIssues Accepts = "issues"
	// AcceptsAll takes issues and patches.
	AcceptsAll Accepts = "all"
)

// Known reports whether a is one of the Accepts.
func (a Accepts) Known() bool {
	return a == AcceptsNone || a == AcceptsIssues || a == AcceptsAll
}

// OrNone is a, or AcceptsNone if it is "".
func (a Accepts) OrNone() Accepts {
	if a == "" {
		return AcceptsNone
	}
	return a
}

// RepoAccepts is what the repository Repo, by ID, takes by mail.
type RepoAccepts struct {
	Repo    string  `json:"repo"`
	Accepts Accepts `json:"accepts"`
}

// Counts is how many open threads a repository has, of those anyone may
// see, and how many threads the admin has not read.
type Counts struct {
	Issues  int `json:"issues"`
	Patches int `json:"patches"`
	Unread  int `json:"unread"`
}

// Kind is what a thread is.
type Kind string

const (
	Issue Kind = "issue"
	Patch Kind = "patch"
)

// State is whether a thread is open.
type State string

const (
	Open   State = "open"
	Closed State = "closed"
)

// Hidden is why a thread or a message is hidden from anyone but the admin:
// "" for not hidden.
type Hidden string

const (
	// Unwanted is hidden, that is all.
	Unwanted Hidden = "unwanted"
	// Spam is hidden, and so is what its sender mails from then on.
	Spam Hidden = "spam"
)

// Person is someone who mailed.
type Person struct {
	Name string `json:"name,omitempty"`
	Addr string `json:"addr"`
}

// String is the person as a mail address is written: the name, or the
// address if there is none.
func (p Person) String() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Addr
}

// Threads is some of a repository's threads, as listed.
type Threads struct {
	Items []Summary `json:"items"`
	// More is whether there are more after them.
	More bool `json:"more"`
}

// Summary is a thread, as listed.
type Summary struct {
	Num     int       `json:"num"`
	Kind    Kind      `json:"kind"`
	Title   string    `json:"title"`
	Author  Person    `json:"author"`
	Opened  time.Time `json:"opened"`
	Updated time.Time `json:"updated"`
	State   State     `json:"state"`
	Hidden  Hidden    `json:"hidden,omitempty"`
	// Verified is whether the mail that opened it is the sender's, as
	// DKIM or SPF says.
	Verified bool `json:"verified"`
	// Comments is how many messages it has besides its opening and the
	// patches.
	Comments int `json:"comments"`
	// Versions is how many versions of the series a patch thread has, and
	// Patches how many patches the latest one has.
	Versions int `json:"versions,omitempty"`
	Patches  int `json:"patches,omitempty"`
	// Unread is whether the admin has not read it since its last message.
	Unread bool `json:"unread,omitempty"`
}

// Thread is a thread, with its messages.
type Thread struct {
	Summary
	// Address is where to mail it: a reply there joins it.
	Address  string    `json:"address"`
	Messages []Message `json:"messages"`
	// More is whether the thread has messages after Messages, for another
	// page.
	More     bool      `json:"more,omitempty"`
	Versions []Version `json:"versions,omitempty"`
}

// MessageKind is what a message is to its thread.
type MessageKind string

const (
	// Opening is the message that opened an issue.
	Opening MessageKind = "opening"
	// Comment is a reply.
	Comment MessageKind = "comment"
	// Cover is a series' cover letter ([PATCH 0/n]).
	Cover MessageKind = "cover"
	// PatchMessage is a patch of a series.
	PatchMessage MessageKind = "patch"
	// Auto is a message no one wrote: an auto-reply, a bounce.
	Auto MessageKind = "auto"
)

// Message is a message of a thread.
type Message struct {
	ID      string      `json:"id"` // the hash it is kept under
	Kind    MessageKind `json:"kind"`
	From    Person      `json:"from"`
	Date    time.Time   `json:"date"`
	Subject string      `json:"subject"`
	Text    string      `json:"text"` // its text, decoded
	// Truncated is whether Text is but the start of it.
	Truncated bool   `json:"truncated,omitempty"`
	Verified  bool   `json:"verified"`
	Admin     bool   `json:"admin,omitempty"`
	Hidden    Hidden `json:"hidden,omitempty"`
	// Version and Index are a patch's or a cover's, in its series.
	Version int `json:"version,omitempty"`
	Index   int `json:"index,omitempty"`
}

// Version is a version of a series.
type Version struct {
	N int `json:"n"`
	// Total is how many patches it has, and Have how many of them came.
	Total int `json:"total"`
	Have  int `json:"have"`
	// Tags are the words of its subject prefix that are not PATCH, RFC,
	// vN or i/n: a branch to apply it to, perhaps.
	Tags []string `json:"tags,omitempty"`
	// Base is the commit it says it applies to (base-commit:), if it does.
	Base     string    `json:"base,omitempty"`
	Received time.Time `json:"received"`
}

// Series is a version of a series, its patches as they came.
type Series struct {
	Version
	Patches []SeriesPatch `json:"patches"`
}

// SeriesPatch is a patch of a series.
type SeriesPatch struct {
	Index   int       `json:"index"`
	Title   string    `json:"title"`
	Author  Person    `json:"author"`
	Date    time.Time `json:"date"`
	Message string    `json:"message"` // its commit message
	Diff    string    `json:"diff"`    // the diff, as mailed
}

// Event is what happened in the daemon, on its feed.
type Event struct {
	Repo  string `json:"repo"`
	Num   int    `json:"num"`
	Kind  Kind   `json:"kind"`
	Event string `json:"event"` // opened, commented, revised, state, hidden, read
	// Counts are the repository's, after it.
	Counts Counts `json:"counts"`
}

// The events.
const (
	Opened    = "opened"
	Commented = "commented"
	Revised   = "revised"
	Changed   = "state"
	Hid       = "hidden"
	Read      = "read"
)

// StateRequest opens or closes a thread.
type StateRequest struct {
	Repo  string `json:"repo"`
	Num   int    `json:"num"`
	State State  `json:"state"`
}

// HideRequest hides a thread, or one of its messages if Message is set, or
// with Hidden "" shows it again.
type HideRequest struct {
	Repo    string `json:"repo"`
	Num     int    `json:"num"`
	Message string `json:"message,omitempty"`
	Hidden  Hidden `json:"hidden"`
}

// ReadRequest marks a thread read.
type ReadRequest struct {
	Repo string `json:"repo"`
	Num  int    `json:"num"`
}

// FoldName is the key of a repository's name in any case, as sshtash finds
// a repository by its name (metadata.FoldName, which the agent's tests
// check it is): the daemon finds its repositories by name alike.
func FoldName(name string) string { return strings.ToLower(name) }

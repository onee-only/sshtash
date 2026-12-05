// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/pktline"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// packClient is the client end of an UploadPack exchange run in the
// background: requests go to in, replies come from out, and done yields what
// UploadPack returned.
type packClient struct {
	in   *io.PipeWriter
	out  *bufio.Reader
	done chan error
}

func startUploadPack(tb testing.TB, r *Repository, gitProtocol string) *packClient {
	tb.Helper()
	return startPack(tb, r.UploadPack, gitProtocol)
}

// startPack runs the exchange serve, UploadPack or ReceivePack, in the
// background.
func startPack(tb testing.TB, serve func(context.Context, io.Reader, io.WriteCloser, string) error, gitProtocol string) *packClient {
	tb.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &packClient{in: inW, out: bufio.NewReader(outR), done: make(chan error, 1)}
	go func() {
		err := serve(context.Background(), inR, outW, gitProtocol)
		_ = outW.CloseWithError(err)
		c.done <- err
	}()
	tb.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return c
}

// lines reads pkt-lines up to the next flush or delimiter.
func (c *packClient) lines(tb testing.TB) []string {
	tb.Helper()
	var got []string
	for {
		l, p, err := pktline.ReadLine(c.out)
		if err != nil {
			tb.Fatalf("reading pkt-line: %v", err)
		}
		if l == pktline.Flush || l == pktline.Delim {
			return got
		}
		got = append(got, strings.TrimSuffix(string(p), "\n"))
	}
}

func (c *packClient) send(tb testing.TB, lines ...string) {
	tb.Helper()
	for _, s := range lines {
		var err error
		switch s {
		case "":
			err = pktline.WriteFlush(c.in)
		case "delim":
			err = pktline.WriteDelim(c.in)
		default:
			_, err = pktline.Writeln(c.in, s)
		}
		if err != nil {
			tb.Fatalf("writing %q: %v", s, err)
		}
	}
}

// advertised maps each ref name in a version 0 advertisement to its hash.
func advertised(lines []string) map[string]string {
	refs := map[string]string{}
	for _, l := range lines {
		l, _, _ = strings.Cut(l, "\x00") // the first line carries capabilities
		hash, name, _ := strings.Cut(l, " ")
		refs[name] = hash
	}
	return refs
}

func build(tb testing.TB, fixture func(billy.Filesystem, string) *git_util.Builder) (*Repository, *git_util.Builder) {
	tb.Helper()
	fs := memfs.New()
	b := fixture(fs, "repo")
	if err := b.Err(); err != nil {
		tb.Fatalf("fixture: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		tb.Fatalf("Open: %v", err)
	}
	return r, b
}

func TestUploadPackAdvertisesRefs(t *testing.T) {
	r, b := build(t, git_util.Tagged)
	c := startUploadPack(t, r, "")

	refs := advertised(c.lines(t))
	head := b.Head().String()
	for _, name := range []string{"HEAD", "refs/heads/" + b.DefaultBranch(), "refs/tags/v0.2.0^{}"} {
		if refs[name] != head {
			t.Errorf("%s = %q, want HEAD %s", name, refs[name], head)
		}
	}
	if _, ok := refs["refs/tags/v0.1.0"]; !ok {
		t.Errorf("refs/tags/v0.1.0 not advertised: %v", refs)
	}

	// A client that wants nothing ends the exchange with a flush.
	c.send(t, "")
	if err := <-c.done; err != nil {
		t.Errorf("UploadPack = %v, want nil", err)
	}
}

// TestUploadPackSendsPack fetches HEAD as a version 0 client without
// capabilities would: the reply is a NAK, then the pack as it is.
func TestUploadPackSendsPack(t *testing.T) {
	r, b := build(t, git_util.LinearHistory)
	c := startUploadPack(t, r, "")
	c.lines(t)

	c.send(t, "want "+b.Head().String(), "", "done")
	if got := c.line(t); got != "NAK" {
		t.Fatalf("reply = %q, want NAK", got)
	}
	pack, err := io.ReadAll(c.out)
	if err != nil {
		t.Fatalf("reading pack: %v", err)
	}
	if err := <-c.done; err != nil {
		t.Fatalf("UploadPack = %v, want nil", err)
	}
	if !bytes.HasPrefix(pack, []byte("PACK")) || len(pack) < 12 {
		t.Fatalf("pack starts %q, want PACK", pack[:min(len(pack), 12)])
	}
	// Four commits, each with a tree and at least one blob.
	if n := binary.BigEndian.Uint32(pack[8:12]); n < 12 {
		t.Errorf("pack holds %d objects, want at least 12", n)
	}
}

// line reads a single pkt-line.
func (c *packClient) line(tb testing.TB) string {
	tb.Helper()
	_, p, err := pktline.ReadLine(c.out)
	if err != nil {
		tb.Fatalf("reading pkt-line: %v", err)
	}
	return strings.TrimSuffix(string(p), "\n")
}

func TestUploadPackVersion2(t *testing.T) {
	r, b := build(t, git_util.Branched)
	c := startUploadPack(t, r, "version=2")

	caps := c.lines(t)
	if len(caps) == 0 || caps[0] != "version 2" {
		t.Fatalf("capabilities = %q, want version 2 first", caps)
	}

	c.send(t, "command=ls-refs", "delim", "symrefs", "")
	refs := c.lines(t)
	wantHead := b.Head().String() + " HEAD symref-target:refs/heads/" + b.DefaultBranch()
	if len(refs) == 0 || refs[0] != wantHead {
		t.Errorf("ls-refs = %q, want %q first", refs, wantHead)
	}

	_ = c.in.Close()
	if err := <-c.done; err != nil {
		t.Errorf("UploadPack = %v, want nil", err)
	}
}

// TestUploadPackEmpty serves a repository with no commits, which a client
// clones as an empty repository.
func TestUploadPackEmpty(t *testing.T) {
	fs := memfs.New()
	if err := git_util.InitEmptyRepo(fs, "repo"); err != nil {
		t.Fatalf("InitEmptyRepo: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c := startUploadPack(t, r, "")
	c.lines(t)
	c.send(t, "")
	if err := <-c.done; err != nil {
		t.Errorf("UploadPack = %v, want nil", err)
	}
}

func TestUploadPackCanceled(t *testing.T) {
	r, _ := build(t, git_util.LinearHistory)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var out bytes.Buffer
	err := r.UploadPack(ctx, strings.NewReader(""), nopWriteCloser{&out}, "")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("UploadPack = %v, want context.Canceled", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q, want nothing", out.String())
	}
}

// TestReceivePack pushes the deletion of a tag, which needs no pack: the
// refs are advertised, the update made and reported.
func TestReceivePack(t *testing.T) {
	r, b := build(t, git_util.Tagged)
	c := startPack(t, r.ReceivePack, "")
	refs := advertised(c.lines(t))
	tag := refs["refs/tags/v0.1.0"]
	if refs["refs/heads/"+b.DefaultBranch()] != b.Head().String() || tag == "" {
		t.Fatalf("advertised %v", refs)
	}

	c.send(t, tag+" "+plumbing.ZeroHash.String()+" refs/tags/v0.1.0\x00report-status", "")
	if got := c.lines(t); strings.Join(got, ", ") != "unpack ok, ok refs/tags/v0.1.0" {
		t.Errorf("report = %q", got)
	}
	if err := <-c.done; err != nil {
		t.Fatalf("ReceivePack = %v", err)
	}
	if _, err := r.repo.Reference("refs/tags/v0.1.0", false); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		t.Errorf("the tag is still there: %v", err)
	}
	if _, err := r.repo.Reference("refs/tags/v0.2.0", false); err != nil {
		t.Errorf("the other tag went: %v", err)
	}
}

func TestReceivePackCanceled(t *testing.T) {
	r, _ := build(t, git_util.Tagged)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if err := r.ReceivePack(ctx, strings.NewReader(""), nopWriteCloser{&out}, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("ReceivePack = %v, want context.Canceled", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q, want nothing", out.String())
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// BenchmarkUploadPack serves a clone of a 120-commit history: the
// advertisement, then a pack of every object.
func BenchmarkUploadPack(b *testing.B) {
	r, built := build(b, git_util.LongHistory)
	head := built.Head().String()
	for b.Loop() {
		c := startUploadPack(b, r, "")
		c.lines(b)
		c.send(b, "want "+head, "", "done")
		c.line(b)
		if _, err := io.Copy(io.Discard, c.out); err != nil {
			b.Fatal(err)
		}
		if err := <-c.done; err != nil {
			b.Fatal(err)
		}
	}
}

// TestReceivePackChecked checks each ref is asked about before it is
// changed, with what it is changed from and to, and that a refusal leaves
// the ref, telling the client why.
func TestReceivePackChecked(t *testing.T) {
	r, _ := build(t, git_util.Tagged)
	var asked []RefUpdate
	check := func(u RefUpdate) error {
		asked = append(asked, u)
		if u.Name == "refs/tags/v0.1.0" {
			return errors.New("tags stay")
		}
		return nil
	}
	c := startPack(t, func(ctx context.Context, in io.Reader, out io.WriteCloser, proto string) error {
		return r.ReceivePackChecked(ctx, in, out, proto, check)
	}, "")
	refs := advertised(c.lines(t))
	one, two := refs["refs/tags/v0.1.0"], refs["refs/tags/v0.2.0"]
	zero := plumbing.ZeroHash.String()
	c.send(t, one+" "+zero+" refs/tags/v0.1.0\x00report-status", two+" "+zero+" refs/tags/v0.2.0", "")
	if got := c.lines(t); strings.Join(got, ", ") != "unpack ok, ng refs/tags/v0.1.0 tags stay, ok refs/tags/v0.2.0" {
		t.Errorf("report = %q", got)
	}
	if err := <-c.done; err != nil {
		t.Fatalf("ReceivePackChecked = %v", err)
	}
	want := []RefUpdate{{Name: "refs/tags/v0.1.0", Old: one}, {Name: "refs/tags/v0.2.0", Old: two}}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %+v, want %+v", asked, want)
	}
	if _, err := r.repo.Reference("refs/tags/v0.1.0", false); err != nil {
		t.Errorf("the refused tag went: %v", err)
	}
	if _, err := r.repo.Reference("refs/tags/v0.2.0", false); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		t.Errorf("the other tag stayed: %v", err)
	}
}

// TestReceivePackHeadDeletion pushes the deletion of two branches at once:
// the one HEAD points at is refused, so a repository keeps a default branch,
// while the other goes.
func TestReceivePackHeadDeletion(t *testing.T) {
	r, b := build(t, git_util.Branched)
	head := "refs/heads/" + b.DefaultBranch()
	branches, err := r.Branches(context.Background())
	if err != nil {
		t.Fatalf("Branches: %v", err)
	}
	var other string
	for _, ref := range branches {
		if ref.Full != head {
			other = ref.Full
		}
	}
	if other == "" {
		t.Fatalf("the fixture has no branch besides %s: %v", head, branches)
	}
	c := startPack(t, r.ReceivePack, "")
	refs := advertised(c.lines(t))
	zero := plumbing.ZeroHash.String()
	c.send(t,
		refs[head]+" "+zero+" "+head+"\x00report-status",
		refs[other]+" "+zero+" "+other,
		"")
	report := strings.Join(c.lines(t), ", ")
	want := "unpack ok, ng " + head + " deletion of the default branch prohibited, ok " + other
	if report != want {
		t.Errorf("report = %q, want %q", report, want)
	}
	if err := <-c.done; err != nil {
		t.Fatalf("ReceivePack = %v", err)
	}
	if _, err := r.repo.Reference(plumbing.ReferenceName(head), false); err != nil {
		t.Errorf("the default branch went: %v", err)
	}
	if _, err := r.repo.Reference(plumbing.ReferenceName(other), false); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		t.Errorf("the other branch stayed: %v", err)
	}
}

// failingFS is fs, failing to remove what ends with name.
type failingFS struct {
	billy.Filesystem
	name string
}

var errDisk = errors.New("the disk failed")

func (f failingFS) Chroot(p string) (billy.Filesystem, error) {
	c, err := f.Filesystem.Chroot(p)
	if err != nil {
		return nil, err
	}
	return failingFS{c, f.name}, nil
}

func (f failingFS) Remove(p string) error {
	if strings.HasSuffix(p, f.name) {
		return errDisk
	}
	return f.Filesystem.Remove(p)
}

// TestReceivePackFailure checks a ref that could not be written fails the
// push, though the first ref was the client's to be refused; and a push
// whose refs are only refused does not fail.
func TestReceivePackFailure(t *testing.T) {
	fs := memfs.New()
	if err := git_util.Tagged(fs, "repo").Err(); err != nil {
		t.Fatal(err)
	}
	r, err := Open(failingFS{fs, "v0.2.0"}, "repo")
	if err != nil {
		t.Fatal(err)
	}
	check := func(u RefUpdate) error {
		if u.Name == "refs/tags/v0.1.0" {
			return errors.New("tags stay")
		}
		return nil
	}
	c := startPack(t, func(ctx context.Context, in io.Reader, out io.WriteCloser, proto string) error {
		return r.ReceivePackChecked(ctx, in, out, proto, check)
	}, "")
	refs := advertised(c.lines(t))
	one, two := refs["refs/tags/v0.1.0"], refs["refs/tags/v0.2.0"]
	zero := plumbing.ZeroHash.String()
	c.send(t, one+" "+zero+" refs/tags/v0.1.0\x00report-status", two+" "+zero+" refs/tags/v0.2.0", "")
	c.lines(t)
	if err := <-c.done; !errors.Is(err, errDisk) {
		t.Errorf("ReceivePackChecked = %v, want the disk's failure", err)
	}
}

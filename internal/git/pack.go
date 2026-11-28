// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"io"

	"github.com/go-git/go-git/v6/plumbing/transport"
)

// UploadPack serves one git-upload-pack exchange, the server side of a clone,
// fetch or ls-remote: it advertises the repository's refs on out, then reads
// the client's request from in and sends back the pack it asks for. The
// protocol version comes from gitProtocol, the client's GIT_PROTOCOL value
// ("version=2"); empty means version 0.
//
// out is closed when the exchange ends, which tells the client the server is
// done; in is not closed. A fetch waits for a slot of its own (see packSlots)
// and stops when ctx is done.
func (r *Repository) UploadPack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	release, err := acquire(ctx, packSlots)
	if err != nil {
		return err
	}
	defer release()

	return transport.UploadPack(ctx, r.repo.Storer, io.NopCloser(in), out,
		&transport.UploadPackRequest{GitProtocol: gitProtocol})
}

// ReceivePack serves one git-receive-pack exchange, the server side of a
// push: it advertises the repository's refs on out, then reads the client's
// ref updates and the pack carrying their objects from in, stores them, and
// reports on each update. The protocol version comes from gitProtocol, as for
// UploadPack.
//
// Any update the client asks for is made, a forced one or a deletion too;
// the caller decides who may push. Two pushes to the same repository must
// not run at once: the caller serializes them. out is closed when the
// exchange ends; in is not. A push waits for a slot as a fetch does, and
// stops when ctx is done.
func (r *Repository) ReceivePack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	release, err := acquire(ctx, packSlots)
	if err != nil {
		return err
	}
	defer release()

	return transport.ReceivePack(ctx, r.repo.Storer, io.NopCloser(in), out,
		&transport.ReceivePackRequest{GitProtocol: gitProtocol})
}

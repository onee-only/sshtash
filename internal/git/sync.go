// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"slices"
	"strings"

	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage"
	"github.com/go-git/go-git/v6/storage/memory"

	"github.com/onee-only/sshtash/internal/git/remote"
)

// A remote, and how to reach it, are remote's.
type (
	Remote              = remote.Remote
	Auth                = remote.Auth
	BasicAuth           = remote.BasicAuth
	KeyAuth             = remote.KeyAuth
	Endpoint            = remote.Endpoint
	UnknownHostError    = remote.UnknownHostError
	HostKeyChangedError = remote.HostKeyChangedError
)

var (
	// HTTPBasic and SSHKey are a Remote's Auth (see remote's).
	HTTPBasic = remote.HTTPBasic
	SSHKey    = remote.SSHKey
	// ErrRemoteURL is a URL that is no Remote's.
	ErrRemoteURL = remote.ErrRemoteURL
)

// RemoteRef is a ref a remote has: Hash, or Target for a symbolic one
// (HEAD, most often).
type RemoteRef struct {
	Name, Hash, Target string
}

// SyncOptions is how Push and Fetch bring the branches and tags of one
// repository to the other.
type SyncOptions struct {
	// Force changes a ref that has moved elsewhere than ahead: a branch
	// rewritten, a tag moved. Without it, such a ref is left, and said so.
	Force bool
	// Prune deletes the refs the other repository does not have.
	Prune bool
	// MaxSize is how much Fetch may read from the remote, 0 for no limit:
	// over it, nothing is fetched (ErrTooLarge).
	MaxSize int64
	// FollowHead has Fetch point HEAD where the remote's does.
	FollowHead bool
}

// RefResult is what became of a ref Push or Fetch was to change: Old is
// where it was, New where it is now ("" for absent). Err says why it is not
// where it was to be, "" if it is.
type RefResult struct {
	Name, Old, New string
	Err            string
}

var (
	// ErrRemoteEmpty is a fetch from a remote with no refs, which is not
	// made, so a mirror of it is not emptied.
	ErrRemoteEmpty = errors.New("git: the remote repository is empty")
	// ErrLocalEmpty is a push of a repository with no branches or tags,
	// which is not made, so the remote is not emptied.
	ErrLocalEmpty = errors.New("git: the repository has no branches or tags to push")
)

// mirrored is the refs that are synced: the branches and the tags.
var mirrored = []string{"refs/heads/", "refs/tags/"}

func isMirrored(name string) bool {
	return slices.ContainsFunc(mirrored, func(p string) bool { return strings.HasPrefix(name, p) })
}

// refspecs are the refspecs syncing the mirrored refs.
func refspecs(force bool) []config.RefSpec {
	var specs []config.RefSpec
	for _, p := range mirrored {
		spec := p + "*:" + p + "*"
		if force {
			spec = "+" + spec
		}
		specs = append(specs, config.RefSpec(spec))
	}
	return specs
}

// remoteName is what the remotes sshtash makes for an operation are named:
// nothing of them is kept.
const remoteName = "sshtash"

// maxListed is how much LsRemote and Push read from a remote at most: its
// refs, and what it says of a push. A remote that says more is
// ErrTooLarge.
const maxListed = 32 << 20

// LsRemote lists the refs rem has. An empty remote has none.
func LsRemote(ctx context.Context, rem Remote) ([]RemoteRef, error) {
	c, err := remote.Connect(rem, maxListed)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return listRefs(ctx, c, rem)
}

func listRefs(ctx context.Context, c *remote.Conn, rem Remote) ([]RemoteRef, error) {
	r := gogit.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: remoteName, URLs: []string{rem.URL}})
	refs, err := r.ListContext(ctx, &gogit.ListOptions{ClientOptions: c.Options})
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil, nil
	}
	if err != nil {
		return nil, c.Fail(err)
	}
	out := make([]RemoteRef, 0, len(refs))
	for _, ref := range refs {
		rr := RemoteRef{Name: ref.Name().String()}
		if ref.Type() == plumbing.SymbolicReference {
			rr.Target = ref.Target().String()
		} else {
			rr.Hash = ref.Hash().String()
		}
		out = append(out, rr)
	}
	return out, nil
}

// hashes is the mirrored refs of refs, by name.
func hashes(refs []RemoteRef) map[string]string {
	out := map[string]string{}
	for _, r := range refs {
		if r.Hash != "" && isMirrored(r.Name) {
			out[r.Name] = r.Hash
		}
	}
	return out
}

// Refs is every ref under refs/ the repository has, by name, each the hash
// it names, as it is (an annotated tag's own, not its commit's).
func (r *Repository) Refs(ctx context.Context) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	iter, err := r.storage.IterReferences()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() == plumbing.HashReference && ref.Name().IsUnderRefs() {
			out[ref.Name().String()] = ref.Hash().String()
		}
		return nil
	})
	return out, err
}

// mirroredRefs is the repository's branches and tags, by name.
func (r *Repository) mirroredRefs(ctx context.Context) (map[string]string, error) {
	all, err := r.Refs(ctx)
	if err != nil {
		return nil, err
	}
	for name := range all {
		if !isMirrored(name) {
			delete(all, name)
		}
	}
	return all, nil
}

// Push brings rem's branches and tags to the repository's, as opts says,
// and returns the refs it was to change. A ref the remote refused is a
// RefResult's Err, not Push's error, which is for the push as a whole. A
// repository with no branches or tags is not pushed (ErrLocalEmpty): that
// would empty the remote.
func (r *Repository) Push(ctx context.Context, rem Remote, opts SyncOptions) ([]RefResult, error) {
	local, err := r.mirroredRefs(ctx)
	if err != nil {
		return nil, err
	}
	if len(local) == 0 {
		return nil, ErrLocalEmpty
	}
	c, err := remote.Connect(rem, maxListed)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	listed, err := listRefs(ctx, c, rem)
	if err != nil {
		return nil, err
	}
	before := hashes(listed)

	specs := refspecs(true)
	kept := map[string]string{} // a ref left, and why
	if !opts.Force {
		// Each ref that may go, by name: go-git refuses the whole push
		// for one that needs forcing.
		specs = nil
		for _, name := range sortedKeys(local) {
			switch theirs := before[name]; {
			case theirs == local[name]:
			case theirs == "" || r.isAhead(name, theirs, local[name]):
				specs = append(specs, config.RefSpec(name+":"+name))
			default:
				kept[name] = "the remote's has moved elsewhere: not forced"
			}
		}
		if opts.Prune {
			for name := range before {
				if _, ok := local[name]; !ok {
					specs = append(specs, config.RefSpec(":"+name))
				}
			}
		}
	}

	var refused packp.CommandStatusErr
	if len(specs) > 0 {
		remote := gogit.NewRemote(r.storage, &config.RemoteConfig{Name: remoteName, URLs: []string{rem.URL}})
		err = remote.PushContext(ctx, &gogit.PushOptions{
			RemoteName: remoteName, RefSpecs: specs, Prune: opts.Prune && opts.Force, ClientOptions: c.Options,
		})
		switch {
		case err == nil, errors.Is(err, gogit.NoErrAlreadyUpToDate):
		case errors.As(err, &refused):
			// The first ref refused: what became of each is listed next.
		default:
			return nil, c.Fail(err)
		}
	}

	listed, err = listRefs(ctx, c, rem)
	if err != nil {
		return nil, err
	}
	after := hashes(listed)
	var results []RefResult
	for _, name := range sortedKeys(union(local, before, after)) {
		want, wanted := local[name]
		if !wanted && !opts.Prune {
			continue // theirs alone, and left so
		}
		res := RefResult{Name: name, Old: before[name], New: after[name]}
		switch {
		case kept[name] != "":
			res.Err = kept[name]
		case res.New == want:
		case refused.ReferenceName.String() == name:
			res.Err = "refused: " + refused.Status
		case want == "":
			res.Err = "not deleted"
		default:
			res.Err = "not updated"
		}
		if res.Old != res.New || res.Err != "" {
			results = append(results, res)
		}
	}
	return results, nil
}

// isAhead reports whether the ref name may go from theirs to ours without
// forcing: a branch whose commit theirs is an ancestor of ours. A tag never
// may, as git has it.
func (r *Repository) isAhead(name, theirs, ours string) bool {
	if !strings.HasPrefix(name, "refs/heads/") {
		return false
	}
	old, err := r.repo.CommitObject(plumbing.NewHash(theirs))
	if err != nil {
		return false // not ours: theirs has what we have not
	}
	ahead, err := r.repo.CommitObject(plumbing.NewHash(ours))
	if err != nil {
		return false
	}
	ok, err := old.IsAncestor(ahead)
	return err == nil && ok
}

// Fetch brings the repository's branches and tags to rem's, as opts says,
// and returns the refs that changed: however far it got, if it failed. The caller has the repository to
// itself (see repos.Manager.Write): Fetch writes to it. An empty remote is
// not fetched from (ErrRemoteEmpty): that would empty the repository.
func (r *Repository) Fetch(ctx context.Context, rem Remote, opts SyncOptions) ([]RefResult, error) {
	c, err := remote.Connect(rem, opts.MaxSize)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	listed, err := listRefs(ctx, c, rem)
	if err != nil {
		return nil, err
	}
	if len(hashes(listed)) == 0 {
		return nil, ErrRemoteEmpty
	}
	before, err := r.mirroredRefs(ctx)
	if err != nil {
		return nil, err
	}

	// Through a storage of its own, as a push is received (see
	// ReceivePack): written to, go-git closes the packs it has open.
	push := r.pushStorage()
	push.protectHead = false // a mirror follows its remote's HEAD, not its own
	err = fetchInto(ctx, push, rem, c, opts)
	err = errors.Join(err, push.Close(), r.kin.reindex())
	if err == nil && opts.FollowHead {
		err = r.followHead(listed)
	}

	// What changed, however far the fetch got.
	after, afterErr := r.mirroredRefs(context.WithoutCancel(ctx))
	if afterErr != nil {
		return nil, errors.Join(err, afterErr)
	}
	var results []RefResult
	for _, name := range sortedKeys(union(before, after)) {
		if before[name] != after[name] {
			results = append(results, RefResult{Name: name, Old: before[name], New: after[name]})
		}
	}
	return results, err
}

func fetchInto(ctx context.Context, st storage.Storer, rem Remote, c *remote.Conn, opts SyncOptions) error {
	remote := gogit.NewRemote(st, &config.RemoteConfig{Name: remoteName, URLs: []string{rem.URL}})
	err := remote.FetchContext(ctx, &gogit.FetchOptions{
		RemoteName: remoteName, RefSpecs: refspecs(opts.Force), ClientOptions: c.Options,
		Force: opts.Force, Prune: opts.Prune, Tags: plumbing.NoTags,
	})
	if errors.Is(err, gogit.NoErrAlreadyUpToDate) {
		return nil
	}
	return c.Fail(err)
}

// followHead points HEAD at the branch the remote's, in listed, names, if
// the repository has it.
func (r *Repository) followHead(listed []RemoteRef) error {
	i := slices.IndexFunc(listed, func(ref RemoteRef) bool { return ref.Name == "HEAD" })
	if i < 0 || !strings.HasPrefix(listed[i].Target, "refs/heads/") {
		return nil
	}
	target := plumbing.ReferenceName(listed[i].Target)
	if _, err := r.storage.Reference(target); err != nil {
		return nil //nolint:nilerr // a branch not fetched: HEAD stays
	}
	if head, err := r.storage.Reference(plumbing.HEAD); err == nil && head.Target() == target {
		return nil
	}
	return r.storage.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, target))
}

func union(maps ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

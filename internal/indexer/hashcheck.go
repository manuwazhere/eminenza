package indexer

import (
	"context"
	"errors"
)

// The hash of a release found without one, read from its .torrent (message
// 485, B, and 492): a candidate copy of a torrent of the item, sent or
// discarded, is confirmed or told apart by it, never by its name and size.

// HashChecker reads the hashes of a release by downloading its .torrent
// with an integrated indexer: never from Prowlarr. The .torrent goes
// nowhere and is not kept.
type HashChecker interface {
	// Integrated reports whether CheckHash can read r: a release of an
	// integrated indexer.
	Integrated(r Release) bool
	// CheckHash returns the hashes of the torrent of r. Its errors carry no
	// address and no key: they can be logged as they are.
	CheckHash(ctx context.Context, r Release) (Hashes, error)
}

// HashSource is the release to give to a HashChecker for the hash of r: its
// integrated Twin when r is the copy of Prowlarr kept by a merge, else r.
func (r Release) HashSource() Release {
	if r.Twin != nil {
		return *r.Twin
	}
	return r
}

// ErrNotIntegrated is a release CheckHash does not read: not of an
// integrated indexer.
var ErrNotIntegrated = errors.New("not a release of an integrated indexer")

// ErrNoHash is a .torrent or a magnet with no info hash.
var ErrNoHash = errors.New("no info hash")

// Integrated implements HashChecker: the releases of Embedded.
func (b *Both) Integrated(r Release) bool {
	hc, ok := b.Embedded.(HashChecker)
	return ok && IsEmbedded(r) && hc.Integrated(r)
}

// CheckHash implements HashChecker: only with Embedded.
func (b *Both) CheckHash(ctx context.Context, r Release) (Hashes, error) {
	if !b.Integrated(r) {
		return Hashes{}, ErrNotIntegrated
	}
	return b.Embedded.(HashChecker).CheckHash(ctx, r)
}

// SolverUser is a HashChecker that knows which of its releases are read
// through the challenge solver, which takes tens of seconds: the caller
// gives those more time.
type SolverUser interface {
	UsesSolver(ctx context.Context, r Release) bool
}

// UsesSolver implements SolverUser: only with Embedded.
func (b *Both) UsesSolver(ctx context.Context, r Release) bool {
	su, ok := b.Embedded.(SolverUser)
	return ok && b.Integrated(r) && su.UsesSolver(ctx, r)
}

// PageKey tells the page of a release: the same for two releases SamePage
// says are one, "" for a release with no page.
func PageKey(r Release) string { return pageKey(r) }

// SamePage reports whether two releases have the same page on the same
// indexer, whatever the source (Prowlarr or integrated): the same release.
func SamePage(a, b Release) bool {
	k := pageKey(a)
	return k != "" && k == pageKey(b)
}

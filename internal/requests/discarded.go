package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A torrent discarded for a request must not come back under another ID
// (message 510, §1): an indexer that does not tell the hash gives a release a
// "guid:" ID, and which torrent it is comes out only with its file in hand.
// The hashes of the file are therefore compared again before anything is
// sent (add), removed (replace) or replaced in the library (PlanChoose with
// MethodUpgrade, message 512). A choice made by hand (PlanChoose, Adopt, a
// revival) does not come through here: the person may take a discarded
// release.

// maxFilesTried is how many files of releases one search, or one replacement
// of a blocked download, fetches at most. The ones that turn out to be a
// torrent already discarded do not count among maxDownloadTries, so that
// three twins at the top do not hide the good release after them; this bounds
// them.
const maxFilesTried = 10

// errDiscardedTorrent is returned by add for a release whose torrent was
// discarded for the request under another ID: nothing is sent, and the ID is
// discarded too.
var errDiscardedTorrent = errors.New("the torrent of the release was already discarded for the request")

// allDiscardedNote is the note of an item whose releases are all torrents
// already discarded, known only once their file was read.
const allDiscardedNote = "le release trovate sono torrent già scartati"

// discardedTorrentNote is the note of a single release that is one.
const discardedTorrentNote = "invio non riuscito: la release è un torrent già scartato"

// sameTorrentReason is the reason of the discard of an alternative that is
// the torrent of a download the request has already.
const sameTorrentReason = "stesso torrent di un download della richiesta"

// knownTorrentError refuses the plan of an automatic replacement whose
// release is a torrent the request discarded, or has already (knownTorrent).
type knownTorrentError struct{ reason string }

func (e *knownTorrentError) Error() string {
	return "the torrent of the release is known to the request: " + e.reason
}

// knownTorrentReason says whether err refuses a release because of the
// torrent it is, with the reason to discard its ID with.
func knownTorrentReason(err error) (string, bool) {
	var k *knownTorrentError
	switch {
	case errors.As(err, &k):
		return k.reason, true
	case errors.Is(err, ErrAdoptLinked):
		return sameTorrentReason, true
	}
	return "", false
}

// knownRelease reports whether a saved release is in ids (the discarded or the
// grabbed ones), by its ID or by its hash: the hash may have been written in
// the row of a release found without one, whose ID stays a "guid:"
// (copyqueue.go).
func knownRelease(ids map[string]bool, f store.FoundRelease) bool {
	return ids[f.ReleaseID] || f.InfoHash != "" && ids[strings.ToLower(f.InfoHash)]
}

// torrentIDs are the identifiers a fetched release is known by: the hashes of
// its file or magnet, else the one the indexer told. Empty when neither has
// one.
func torrentIDs(rel indexer.Release, payload indexer.Payload) []string {
	var ids []string
	if hs, err := payload.Hashes(); err == nil {
		ids = hs.All()
	}
	if len(ids) == 0 && rel.InfoHash != "" {
		ids = []string{rel.InfoHash}
	}
	for i := range ids {
		ids[i] = strings.ToLower(ids[i])
	}
	return ids
}

// discardedReason is the reason a torrent with one of the ids was discarded
// for the request; ok is false when it was not.
func discardedReason(ctx context.Context, st *store.Store, requestID int64, ids []string) (reason string, ok bool, err error) {
	reasons, err := st.DiscardedReasons(ctx, requestID)
	if err != nil {
		return "", false, err
	}
	for _, id := range ids {
		if reason, ok := reasons[id]; ok {
			return reason, true, nil
		}
	}
	return "", false, nil
}

// refuseDiscarded returns errDiscardedTorrent when the torrent of rel (ids)
// was discarded for the request, and discards the ID of rel with the same
// reason: the next search leaves it out by itself.
func (r *run) refuseDiscarded(ctx context.Context, rel indexer.Release, ids []string) error {
	reason, ok, err := discardedReason(ctx, r.Store, r.req.ID, ids)
	if err != nil || !ok {
		return err
	}
	if err := r.Store.Discard(ctx, r.req.ID, rel.ID(), rel.Title, reason); err != nil {
		return err
	}
	if r.excluded == nil {
		r.excluded = map[string]bool{}
	}
	r.excluded[rel.ID()] = true
	r.log().Info("release not sent: its torrent was discarded under another ID", "request", r.req.ID, "release", rel, "reason", reason)
	return fmt.Errorf("%q: %w", rel.Title, errDiscardedTorrent)
}

// knownTorrent is the reason why a torrent with one of the ids is no
// alternative for the request: it was discarded, or a grab of the request is
// that torrent. "" when it is neither.
func (s *Service) knownTorrent(ctx context.Context, requestID int64, ids []string) (string, error) {
	reason, ok, err := discardedReason(ctx, s.Store, requestID, ids)
	if err != nil || ok {
		return reason, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return "", err
	}
	left, err := s.leftMagnets(ctx, requestID)
	if err != nil {
		return "", err
	}
	for _, g := range grabs {
		if g.State == store.GrabReplaced && len(left[g.ID]) > 0 {
			continue // it may be sent again
		}
		for _, id := range append([]string{g.ReleaseID}, g.IDs()...) {
			for _, known := range ids {
				if id != "" && strings.EqualFold(id, known) {
					return sameTorrentReason, nil
				}
			}
		}
	}
	return "", nil
}

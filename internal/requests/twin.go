package requests

import (
	"context"
	"strings"

	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The twins of a blocked download (message 477): the same release from
// another indexer, with no info hash (as Alfa and LagoTorrents arrive),
// is almost always the same torrent. Sent as an alternative it would bring
// back, from scratch, the torrent just removed with its partial files and
// discarded. So it is skipped: by the alternatives of the monitor, and by
// the searches, which leave it out with search.BlockedTwinReason.

// blockedReason starts the reason of the discard of a blocked download.
const blockedReason = "download bloccato: "

// blockedCopies are the downloads of a request that were blocked: the ones
// blocked now and the ones whose release was discarded because blocked.
// A grab with no size (an old one) takes the one of its row in the saved
// search of its item; without one it is not compared (SameCopy).
func blockedCopies(ctx context.Context, st *store.Store, requestID int64) ([]search.Copy, error) {
	grabs, err := st.Grabs(ctx, requestID)
	if err != nil {
		return nil, err
	}
	reasons, err := st.DiscardedReasons(ctx, requestID)
	if err != nil {
		return nil, err
	}
	var out []search.Copy
	for _, g := range grabs {
		if g.State != store.GrabStalled && !strings.HasPrefix(reasons[g.ReleaseID], blockedReason) {
			continue
		}
		size := g.Size
		if size <= 0 {
			found, err := st.Found(ctx, requestID, g.Season, g.Episode)
			if err != nil {
				return nil, err
			}
			for _, f := range found {
				if f.ReleaseID == g.ReleaseID {
					size = f.Size
				}
			}
		}
		out = append(out, search.Copy{Title: g.Title, Size: size})
	}
	return out, nil
}

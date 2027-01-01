package requests

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// EventFinished is written once a request is "completata": its search is
// over and every download is imported.
const EventFinished = "finished"

// EventReopened is written when a request whose search was over is wanted
// again (new season, show back in production).
const EventReopened = "request_reopened"

// SearchConcluded reports whether there is nothing left to search for: a
// movie once a release is sent; a show when its completed_at is set (an
// ended show, or the backlog of the seasons asked for, all sent).
func SearchConcluded(req store.Request, items []store.Item) bool {
	if req.Kind == string(tmdb.KindMovie) {
		for _, it := range items {
			if it.Season == 0 && it.Episode == 0 {
				return it.State == store.StateSent
			}
		}
		return false
	}
	return !req.CompletedAt.IsZero()
}

// NothingToSearch reports whether a search of the whole request (Process)
// would do nothing because every item asked for is already sent: the movie, or
// every season of a show with at least one asked for. A season sent in part,
// or a show only followed, is not.
func NothingToSearch(req store.Request, items []store.Item) bool {
	if req.Kind == string(tmdb.KindMovie) {
		return SearchConcluded(req, items)
	}
	asked := false
	for _, it := range items {
		if it.Episode != 0 {
			continue
		}
		if it.State != store.StateSent {
			return false
		}
		asked = true
	}
	return asked
}

// AllImported reports whether the request has downloads and every one of
// them is imported. Torrents replaced by an alternative do not count.
func AllImported(grabs []store.Grab) bool {
	n := 0
	for _, g := range grabs {
		switch g.State {
		case store.GrabReplaced:
		case store.GrabImported, store.GrabPartial:
			// A partial pack (D42) has given what the library lacked and its
			// torrent is gone: its files are imported.
			n++
		default:
			return false
		}
	}
	return n > 0
}

// MarkFinished writes the EventFinished event when the request is
// "completata" (search concluded, every download imported) and it was not
// said yet. A request that is reopened and finishes again says it again.
// It reports whether it wrote the event.
func MarkFinished(ctx context.Context, st *store.Store, log *slog.Logger, requestID int64) (bool, error) {
	req, err := st.Request(ctx, requestID)
	if err != nil {
		return false, err
	}
	items, err := st.Items(ctx, requestID)
	if err != nil {
		return false, err
	}
	if !SearchConcluded(req, items) {
		return false, nil
	}
	grabs, err := st.Grabs(ctx, requestID)
	if err != nil {
		return false, err
	}
	if !AllImported(grabs) {
		return false, nil
	}
	events, err := st.Events(ctx, requestID)
	if err != nil {
		return false, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == EventFinished {
			return false, nil // already said, and not reopened since
		}
		if events[i].Kind == EventReopened {
			break
		}
	}
	msg := "richiesta completata: ricerca conclusa e tutti i download importati"
	if err := st.AddEvent(ctx, store.Event{RequestID: requestID, Kind: EventFinished, Message: msg}); err != nil {
		return false, fmt.Errorf("save event: %w", err)
	}
	if log != nil {
		log.Info("request finished: search over and every download imported", "request", requestID, "title", req.Title)
	}
	return true, nil
}

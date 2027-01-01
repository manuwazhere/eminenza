package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A followed show with no season asked for, nothing in the library and nothing
// under way is «In attesa» (the badge has a key of its own); what is under way
// or a problem comes first, and an episode in the library keeps «Disponibile».
func TestWaitingBadgeOfAFollowedShow(t *testing.T) {
	t.Parallel()
	show := store.Request{Kind: "tv", Followed: true}
	over := store.Request{Kind: "tv", Followed: true, TMDBStatus: "Ended"}
	plain := store.Request{Kind: "tv"}
	season := []store.Item{{Season: 1, State: store.StateSent}}
	for _, c := range []struct {
		name      string
		req       store.Request
		items     []store.Item
		grabs     []store.Grab
		concluded bool
		imported  bool
		searching bool
		want      BadgeKey
		label     string
	}{
		{"only following", show, nil, nil, false, false, false, BadgeWaiting, "In attesa"},
		{"only following, over on TMDB", over, nil, nil, false, false, false, BadgeWaiting, "In attesa"},
		{"only following, a search runs", show, nil, nil, false, false, true, BadgeSearching, "In ricerca"},
		{"only following, a download", show, nil, []store.Grab{grab(store.GrabDownloading, .3)}, false, false, false, BadgeDownloading, "In download 30%"},
		{"only following, a problem", show, nil, []store.Grab{grab(store.GrabStalled, .3)}, false, false, false, BadgeBlocked, "Bloccato 30%"},
		{"an episode in the library", show, nil, []store.Grab{grab(store.GrabImported, 1)}, true, true, false, BadgeAvailable, "Disponibile"},
		{"a season asked for", show, season, nil, false, false, false, BadgeRequested, "Richiesto"},
		{"not followed, no season", plain, nil, nil, false, false, false, BadgeRequested, "Richiesto"},
	} {
		if b := StatusOf(c.req, c.items, c.grabs, c.concluded, c.imported, nil, c.searching); b.Key != c.want || b.Label != c.label {
			t.Errorf("%s: %+v, want %s %q", c.name, b, c.want, c.label)
		}
	}
	if p := (Badge{Key: BadgeWaiting, Label: "In attesa"}).Pill(); p != "In attesa" {
		t.Errorf("pill = %q", p)
	}
}

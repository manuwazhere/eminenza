package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A request of specials only (no season item) whose special is imported keeps
// the badge it has: «Parzialmente disponibile». It is never concluded (it has
// no season to conclude), and no branch of its own says otherwise.
func TestBadgeOfARequestOfSpecialsOnly(t *testing.T) {
	t.Parallel()
	show := store.Request{Kind: "tv"}
	items := []store.Item{{Season: 0, Episode: 2, State: store.StateSent}}
	imported := []store.Grab{{Season: 0, Episode: 2, State: store.GrabImported}}
	if b := StatusOf(show, items, imported, false, true, nil, false); b.Key != BadgePartial || b.Label != "Parzialmente disponibile" {
		t.Errorf("imported special, not concluded: badge = %+v, want «Parzialmente disponibile»", b)
	}
	// Before the import, the download is what the badge says.
	downloading := []store.Grab{{Season: 0, Episode: 2, State: store.GrabDownloading, Progress: 0.5}}
	if b := StatusOf(show, items, downloading, false, false, nil, false); b.Key != BadgeDownloading {
		t.Errorf("special in download: badge = %+v, want the download", b)
	}
}

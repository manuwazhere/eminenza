package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

func item(state store.State) []store.Item { return []store.Item{{State: state}} }

func grab(state store.GrabState, progress float64) store.Grab {
	return store.Grab{State: state, Progress: progress}
}

// Every status a poster can show, with the label and whether it is a
// problem for the filters.
func TestStatusOf(t *testing.T) {
	t.Parallel()
	refused := []store.Schedule{{LastResult: "refused", State: store.ScheduleActive}}
	cases := []struct {
		name      string
		items     []store.Item
		grabs     []store.Grab
		concluded bool
		imported  bool
		scheds    []store.Schedule
		searching bool
		want      BadgeKey
		label     string
		problem   bool
	}{
		{"just requested", item(store.StateRequested), nil, false, false, nil, false, BadgeRequested, "Richiesto", false},
		{"search running", item(store.StateRequested), nil, false, false, nil, true, BadgeSearching, "In ricerca", false},
		{"chosen, not sent", item(store.StateChosen), nil, false, false, nil, false, BadgeSearching, "In ricerca", false},
		{"nothing found", item(store.StateNotFound), nil, false, false, nil, false, BadgeNotFound, "Non trovato", true},
		{"downloading", item(store.StateSent), []store.Grab{grab(store.GrabDownloading, 0.124)}, false, false, nil, false, BadgeDownloading, "In download 12%", false},
		{"average of two", item(store.StateSent), []store.Grab{grab(store.GrabDownloading, 0.2), grab(store.GrabDownloading, 0.4)}, false, false, nil, false, BadgeDownloading, "In download 30%", false},
		{"reserved counts as downloading", item(store.StateSent), []store.Grab{grab(store.GrabReserved, 0)}, false, false, nil, false, BadgeDownloading, "In download 0%", false},
		{"downloaded, to import", item(store.StateSent), []store.Grab{grab(store.GrabCompleted, 1)}, false, false, nil, false, BadgeDownloaded, "Scaricato", false},
		{"stalled", item(store.StateSent), []store.Grab{grab(store.GrabStalled, 0.3)}, false, false, nil, false, BadgeBlocked, "Bloccato 30%", true},
		{"import failed", item(store.StateSent), []store.Grab{grab(store.GrabImportFailed, 1)}, false, false, nil, false, BadgeImportFail, "Import non riuscito", true},
		{"torrent vanished", item(store.StateSent), []store.Grab{grab(store.GrabMissing, 0.5)}, false, false, nil, false, BadgeMissing, "Torrent scomparso", true},
		{"qBittorrent refuses", item(store.StateChosen), nil, false, false, refused, false, BadgeRefused, "Invio rifiutato", true},
		{"available", item(store.StateSent), []store.Grab{grab(store.GrabImported, 1)}, true, true, nil, false, BadgeAvailable, "Disponibile", false},
		{"partly available", item(store.StatePartial), []store.Grab{grab(store.GrabImported, 1)}, false, true, nil, false, BadgePartial, "Parzialmente disponibile", false},
		{"replaced ones do not count", item(store.StateRequested), []store.Grab{grab(store.GrabReplaced, 0.5)}, false, false, nil, false, BadgeRequested, "Richiesto", false},
		{"a stall beats a download", item(store.StateSent), []store.Grab{grab(store.GrabDownloading, 0.5), grab(store.GrabStalled, 0.1)}, false, false, nil, false, BadgeBlocked, "Bloccato 30%", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := StatusOf(store.Request{}, c.items, c.grabs, c.concluded, c.imported, c.scheds, c.searching)
			if b.Key != c.want || b.Label != c.label || b.Problem != c.problem {
				t.Errorf("got %+v, want %s %q problem=%v", b, c.want, c.label, c.problem)
			}
		})
	}
}

func TestRowGroup(t *testing.T) {
	t.Parallel()
	cases := []struct {
		row  Row
		want Group
	}{
		{Row{Badge: Badge{Problem: true}}, GroupProblem},
		{Row{Concluded: true, Imported: true}, GroupDone},
		{Row{Concluded: true}, GroupRunning},
		{Row{Imported: true}, GroupRunning},
	}
	for i, c := range cases {
		if got := c.row.Group(); got != c.want {
			t.Errorf("case %d: group %s, want %s", i, got, c.want)
		}
	}
}

func TestPillIsOnOneLine(t *testing.T) {
	t.Parallel()
	partial := Badge{Key: BadgePartial, Label: "Parzialmente disponibile"}
	if got := partial.Pill(); got != "Parziale" {
		t.Errorf("Pill = %q", got)
	}
	long := []Badge{{Key: BadgeImportFail, Label: "Import non riuscito"}, {Key: BadgeMissing, Label: "Torrent scomparso"}, {Key: BadgeBlocked, Label: "Bloccato 100%"}}
	for _, b := range long {
		if b.Pill() != b.Label || len([]rune(b.Pill())) > 20 {
			t.Errorf("%s: pill %q", b.Key, b.Pill())
		}
	}
}

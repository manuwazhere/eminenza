package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

func TestSpeedAndETAText(t *testing.T) {
	t.Parallel()
	for in, want := range map[int64]string{0: "", -5: "", 800: "800 B/s", 54_000: "52 KiB/s", 4_200_000: "4,0 MiB/s", 12_345_678: "11,8 MiB/s"} {
		if got := SpeedText(in); got != want {
			t.Errorf("SpeedText(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int64]string{0: "", -1: "", 20: "meno di un minuto", 90: "tra 2 min", 1800: "tra 30 min",
		3600: "tra 1 h", 7500: "tra 2 h 5 min", 86400: "tra 1 giorno", 3 * 86400: "tra 3 giorni"} {
		if got := ETAText(in); got != want {
			t.Errorf("ETAText(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestBarOf(t *testing.T) {
	t.Parallel()
	h1, h2 := "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	g := func(h string, state store.GrabState, p float64) store.Grab {
		return store.Grab{InfoHash: h, State: state, Progress: p}
	}
	lv := Live{OK: true, Torrents: []download.Torrent{{Hash: h1, DLSpeed: 4_200_000, ETA: 720}, {Hash: h2, DLSpeed: 800_000, ETA: 0}}}

	b := BarOf([]store.Grab{g(h1, store.GrabDownloading, .124)}, lv)
	if !b.Show || b.Percent != 12 || b.Speed != "4,0 MiB/s" || b.ETA != "tra 12 min" || b.Text != "12%, 4,0 MiB/s, tra 12 min" {
		t.Errorf("one download = %+v", b)
	}
	// Two: the speeds add up, the time left is the longer one, the percentage is the average.
	b = BarOf([]store.Grab{g(h1, store.GrabDownloading, .2), g(h2, store.GrabDownloading, .4)}, lv)
	if b.Percent != 30 || b.Speed != "4,8 MiB/s" || b.ETA != "tra 12 min" {
		t.Errorf("two downloads = %+v", b)
	}
	// Without a live reading there is the percentage only.
	b = BarOf([]store.Grab{g(h1, store.GrabDownloading, .5)}, Live{})
	if !b.Show || b.Speed != "" || b.ETA != "" || b.Text != "50%" {
		t.Errorf("saved data = %+v", b)
	}
	// Blocked says so and promises no speed.
	b = BarOf([]store.Grab{g(h1, store.GrabStalled, .3)}, lv)
	if !b.Blocked || b.Speed != "" || b.Text != "bloccato al 30%" {
		t.Errorf("blocked = %+v", b)
	}
	// Done, replaced and imported have no bar.
	for _, st := range []store.GrabState{store.GrabCompleted, store.GrabImported, store.GrabReplaced, store.GrabMissing, store.GrabImportFailed} {
		if b := BarOf([]store.Grab{g(h1, st, 1)}, lv); b.Show {
			t.Errorf("state %s has a bar: %+v", st, b)
		}
	}
	if BarOf(nil, lv).Show {
		t.Error("a bar without downloads")
	}
}

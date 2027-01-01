package view

import (
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
)

func TestRetrySummary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.Local)
	const note = "In libreria in 2160p, 109 GiB. MagnetoDue non aveva risposto: cerco una versione più leggera"
	row := func(season, episode int, in time.Duration) store.Schedule {
		return store.Schedule{Kind: store.ScheduleLibrary, Season: season, Episode: episode, NextAt: now.Add(in), LastResult: scheduler.ResultLibraryRetry, LastNote: note}
	}
	d48 := row(1, 9, 0)
	d48.LastResult = scheduler.ResultLibraryChecked
	for _, c := range []struct {
		kind string
		rows []store.Schedule
		want string
	}{
		{"tv", []store.Schedule{d48}, ": "},
		{"movie", []store.Schedule{row(0, 0, 100*time.Minute)}, "Cerco una versione più leggera: " + note + " alle 21:40."},
		{"movie", []store.Schedule{row(0, 0, 0)}, "Cerco una versione più leggera: " + note + " tra poco."},
		{"movie", []store.Schedule{row(0, 0, 25*time.Hour)}, "Cerco una versione più leggera: " + note + " il 28/12 alle 21:00."},
		{"tv", []store.Schedule{row(4, 0, 100*time.Minute)}, "Stagione 4 · cerco una versione più leggera: " + note + " alle 21:40."},
		{"tv", []store.Schedule{row(1, 2, 3*time.Hour), row(1, 1, time.Hour), row(1, 3, 2*time.Hour)}, "S01E01 · cerco una versione più leggera: " + note + " alle 21:00. Lo stesso per altre 2 voci."},
	} {
		got, ok := RetrySummary(store.Request{Kind: c.kind}, c.rows, now)
		if got.Title+": "+got.Text != c.want || ok != (got.Text != "") || got.Waiting != ok {
			t.Errorf("%+v, want %q", got, c.want)
		}
	}
	// The titles follow the words of package requests.
	for title, res := range map[string]string{"Cerco una versione più leggera": "2160p", "Cerco il 2160p": "1080p"} {
		r := row(0, 0, 0)
		r.LastNote = requests.RetryText(store.Grab{Title: "Film.2026.ITA." + res + ".WEB", Size: 9e9, Silent: []string{"MagnetoDue"}})
		if got, _ := RetrySummary(store.Request{Kind: "movie"}, []store.Schedule{r}, now); got.Title != title {
			t.Errorf("%q for %q", got.Title, r.LastNote)
		}
	}
}

func TestLimitNotes(t *testing.T) {
	t.Parallel()
	waits := requests.Silence{Names: []string{"MagnetoDue"}}.Note(time.Time{}, time.Now())
	got := LimitNotes([]store.Item{{Season: 1, Note: waits}, {Season: 1, Episode: 4, Note: waits}, {Season: 2, Note: requests.OverGapNote}, {Season: 3, Note: "altro"}, {Note: waits},
		{Season: 4, Note: requests.OverGapNote}, {Season: 5, Episode: 4, Note: requests.OverGapNote}, {Season: 6, Episode: 2, Note: requests.OverGapNote}},
		[]store.Grab{{Season: 2, State: store.GrabImported}, {Season: 2, State: store.GrabDownloading},
			{Season: 4, State: store.GrabDownloading}, {Season: 4, State: store.GrabImported}, // in the library: it goes
			{Season: 5, Episode: 3, Title: "Serie.S05E03-E05.1080p", State: store.GrabPartial},
			{Season: 6, Episode: 1, Title: "Serie.S06E01-E03.1080p", State: store.GrabHeld}})
	wait := TitleNote{Text: "MagnetoDue non ha risposto: riprovo più tardi. Per prenderla subito: ", Releases: true, Waiting: true}
	named := func(n TitleNote, title string) TitleNote { n.Title = title; return n }
	over := TitleNote{Text: requests.OverGapNote}
	if want := []TitleNote{named(wait, "Stagione 1 · trovata solo sopra il limite"), named(over, "Stagione 2 · presa sopra il limite"), named(wait, "Trovata solo sopra il limite"),
		named(over, "Stagione 6 · presa sopra il limite")}; !slices.Equal(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

// The quality is in «Dettagli» when it is not the automatic one, and by itself
// it waits for nothing.
func TestTitleNotesSayTheQuality(t *testing.T) {
	t.Parallel()
	for q, want := range map[int]string{0: "", 1080: "Qualità: 1080p", 2160: "Qualità: 2160p anche se pesante"} {
		got := TitleNotes(Row{Request: store.Request{Kind: "movie", Quality: q}}, time.Now())
		if len(got) > 1 || (len(got) == 1) != (want != "") || len(got) == 1 && (got[0].Title != want || got[0].Text == "" || got[0].Waiting) {
			t.Errorf("quality %d: %+v", q, got)
		}
	}
}

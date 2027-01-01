package view

import (
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/player/tools"
)

func TestPlayerRows(t *testing.T) {
	both := tools.Report{FFmpeg: tools.Program{Path: "/usr/bin/ffmpeg", Version: "7.1"}, FFprobe: tools.Program{Path: "/usr/bin/ffprobe", Version: "7.1"}}
	missing := tools.Report{Notes: []tools.Note{{Off: true, Text: "ffmpeg non trovato."}}}
	for _, c := range []struct {
		name  string
		s     PlayerStatus
		state string
		rows  int
		notes []string
	}{
		{"off", PlayerStatus{}, "spento nelle Impostazioni", 1, nil},
		{"looking", PlayerStatus{On: true, Searching: true}, "cerco ffmpeg: ricarica fra qualche secondo", 1, nil},
		{"no ffmpeg", PlayerStatus{On: true, Report: missing}, "spento: manca un programma", 3, []string{"ffmpeg non trovato."}},
		{"no folder", PlayerStatus{On: true, Report: both, Problem: "la cartella"}, "spento: la cartella", 3, nil},
		{"on", PlayerStatus{On: true, Works: true, Report: both, Watching: []time.Time{time.Now().Add(-12*time.Minute - time.Second), {}}}, "acceso", 6, nil},
	} {
		rows, notes := PlayerRows(c.s)
		if len(rows) != c.rows || rows[0].Value != c.state || !slices.Equal(notes, c.notes) {
			t.Errorf("%s: %+v, %q", c.name, rows, notes)
		}
		if c.s.Works && (rows[3].Name != "Film aperti" || rows[3].Value != "2, in pausa da 12 minuti, uno sta andando" ||
			rows[1] != (ConfigRow{"ffmpeg", c.s.Report.FFmpeg.Version}) || rows[4] != (ConfigRow{"ffmpeg al lavoro", "nessuno"}) || rows[5] != (ConfigRow{"Pezzi sul disco", "0 B"})) {
			t.Errorf("%s: %+v", c.name, rows)
		}
	}
}

func TestOpenFilms(t *testing.T) {
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for want, paused := range map[string][]time.Time{
		"nessuno":                                   nil,
		"1, sta andando":                            {{}},
		"1, in pausa da meno di un minuto":          {ago(59 * time.Second)},
		"1, in pausa da un minuto":                  {ago(time.Minute)},
		"1, in pausa da 12 minuti":                  {ago(12 * time.Minute)},
		"3, in pausa da 2 minuti, 2 stanno andando": {ago(2 * time.Minute), {}, {}},
	} {
		if got := openFilms(paused, now); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

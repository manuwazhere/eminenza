package library

import (
	"path/filepath"
	"strings"
	"testing"
)

// duckFiles are three files of the DuckTales pack (absolute numbering), a
// subtitle of the joined one and a file of season 2, as in the torrent.
var duckFiles = map[string]int{
	"DuckTales/DVD1/DuckTales 050 - Il ritorno di Paperinik.mp4":                          10,
	"DuckTales/DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4":    20,
	"DuckTales/DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt": 1,
	"DuckTales/DVD1/DuckTales 0510 - Altro.it.srt":                                        1,
	"DuckTales/DVD2/DuckTales 052 - Il re dei cartoni.mp4":                                10,
	"DuckTales/DVD5/DuckTales 066 - Il tempo dei Bassotti.mp4":                            10,
}

func duckRows(dir string) []Mapped {
	p := func(name string) string { return filepath.Join(dir, "DuckTales", filepath.FromSlash(name)) }
	return []Mapped{
		{Path: p("DVD1/DuckTales 050 - Il ritorno di Paperinik.mp4"), Season: 1, Episodes: []int{50}},
		{Path: p("DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4"), Season: 1, Episodes: []int{51, 52}},
		{Path: p("DVD2/DuckTales 052 - Il re dei cartoni.mp4"), Season: 1, Episodes: []int{53}},
		{Path: p("DVD5/DuckTales 066 - Il tempo dei Bassotti.mp4"), Season: 2, Episodes: []int{1}},
	}
}

// The files of a pack in absolute numbering take the episodes of the
// matching (G2-4): 051 is E51-E52 in the usual format, its subtitle follows
// it, and the file of season 2 is not part of the import of season 1.
func TestPlanMapped(t *testing.T) {
	im, root := importer(t)
	dir := filepath.Join(root, "dl")
	files := write(t, dir, duckFiles)
	m := Media{Title: "DuckTales", Year: 1987, TMDBID: 720, Season: 1}
	items, err := im.PlanMapped(m, duckRows(dir), files)
	if err != nil {
		t.Fatal(err)
	}
	show := filepath.Join(im.TVDir, "DuckTales (1987) [tmdbid-720]", "Season 01")
	want := map[string]string{
		"DuckTales 050 - Il ritorno di Paperinik.mp4":                          "DuckTales (1987) - S01E50.mp4",
		"DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4":    "DuckTales (1987) - S01E51-E52.mp4",
		"DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt": "DuckTales (1987) - S01E51-E52.it.srt",
		"DuckTales 052 - Il re dei cartoni.mp4":                                "DuckTales (1987) - S01E53.mp4",
	}
	got := dests(items)
	if len(items) != len(want) {
		t.Errorf("items = %+v", items)
	}
	for src, dest := range want {
		if got[src] != filepath.Join(show, dest) {
			t.Errorf("%s -> %q, want %q", src, got[src], filepath.Join(show, dest))
		}
	}
	for _, it := range items {
		// The path under dir: the name of the temporary directory is random
		// and may hold "066" itself (TestPlanMapped996860669, 21 December).
		if under := strings.TrimPrefix(it.Source, dir); strings.Contains(under, "066") || strings.Contains(under, "0510") {
			t.Errorf("%s in the import of season 1", it.Source)
		}
		if it.Season != 1 || len(it.Episodes) == 0 {
			t.Errorf("item = %+v", it)
		}
	}

	// Season 2 of the same pack takes only its file.
	m.Season = 2
	items, err = im.PlanMapped(m, duckRows(dir), files)
	if err != nil || len(items) != 1 || items[0].Dest != filepath.Join(im.TVDir, "DuckTales (1987) [tmdbid-720]", "Season 02", "DuckTales (1987) - S02E01.mp4") {
		t.Errorf("season 2: items = %+v, %v", items, err)
	}
}

func TestPlanMappedRefusesWhatDoesNotFit(t *testing.T) {
	im, root := importer(t)
	dir := filepath.Join(root, "dl")
	files := write(t, dir, duckFiles)
	m := Media{Title: "DuckTales", Year: 1987, TMDBID: 720, Season: 1}

	// A file of the matching the torrent does not hold (or not downloaded).
	rows := duckRows(dir)
	rows[0].Path = filepath.Join(dir, "DuckTales", "DVD1", "DuckTales 049.mp4")
	if _, err := im.PlanMapped(m, rows, files); err == nil || !strings.Contains(err.Error(), "non è nel torrent o non è scaricato") {
		t.Errorf("missing file: err = %v", err)
	}

	// A row that names a subtitle.
	rows = duckRows(dir)
	rows[0].Path = filepath.Join(dir, "DuckTales", "DVD1", "DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt")
	if _, err := im.PlanMapped(m, rows, files); err == nil || !strings.Contains(err.Error(), "non è un file video") {
		t.Errorf("subtitle row: err = %v", err)
	}

	// An episode in two rows.
	rows = duckRows(dir)
	rows[2].Episodes = []int{52}
	if _, err := im.PlanMapped(m, rows, files); err == nil || !strings.Contains(err.Error(), "episodio 52 in due file") {
		t.Errorf("episode twice: err = %v", err)
	}

	// No row for the season.
	m.Season = 3
	if _, err := im.PlanMapped(m, duckRows(dir), files); err == nil || !strings.Contains(err.Error(), "nessun file della stagione 3") {
		t.Errorf("no row: err = %v", err)
	}

	// Only the episodes TMDB has: 52 is not there, 051 keeps E51.
	m.Season, m.Known = 1, []int{50, 51, 53}
	items, err := im.PlanMapped(m, duckRows(dir), files)
	if err != nil {
		t.Fatal(err)
	}
	if d := dests(items)["DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4"]; !strings.HasSuffix(d, "S01E51.mp4") {
		t.Errorf("051 -> %q, want S01E51", d)
	}
	m.Known = []int{1, 2}
	if _, err := im.PlanMapped(m, duckRows(dir), files); err == nil || !strings.Contains(err.Error(), "nessuna puntata della stagione 1 è su TMDB") {
		t.Errorf("none known: err = %v", err)
	}
}

func TestSubtitleOf(t *testing.T) {
	v := "/d/A 051 - Titolo.mp4"
	for sub, want := range map[string]bool{
		"/d/A 051 - Titolo.srt":    true,
		"/d/A 051 - Titolo.it.srt": true,
		"/d/a 051 - titolo.en.srt": true,
		"/d/A 0510 - Altro.srt":    false,
		"/d/A 051 - Titolone.srt":  false,
		"/e/A 051 - Titolo.srt":    false,
	} {
		if got := subtitleOf(sub, v); got != want {
			t.Errorf("subtitleOf(%q) = %v, want %v", sub, got, want)
		}
	}
	if !subtitleOf("/d/A 051.srt", "/d/A 051.mp4") || subtitleOf("/d/A 0510.srt", "/d/A 051.mp4") {
		t.Error("short names")
	}
}

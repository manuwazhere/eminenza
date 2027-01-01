package view

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func specialsOf(n int, air time.Time) []store.Episode {
	out := make([]store.Episode, n)
	for i := range out {
		out[i] = store.Episode{Season: 0, Episode: i + 1, AirDate: air, Runtime: 20}
	}
	return out
}

// Season 0 is saved with the other seasons, but it is not a row of the table
// of the seasons and it does not change what the other rows say.
func TestSeasonRowsLeaveTheSpecialsOut(t *testing.T) {
	t.Parallel()
	eps := append(specialsOf(5, time.Time{}), episodes(1, 3)...)
	rows := SeasonRows(eps, []store.Item{{Season: 1}}, nil, nil)
	if len(rows) != 1 || rows[0].Number != 1 || rows[0].Total != 3 {
		t.Fatalf("rows = %+v, want season 1 only", rows)
	}
	sp, ok := SeasonRowOf(0, eps, []store.Item{{Season: 1}}, []store.Import{imported(0, "E02", 2)}, nil)
	if !ok || sp.Total != 5 || sp.Library != 1 {
		t.Fatalf("specials = %+v, %v", sp, ok)
	}
	if got := sp.Summary(); got != "Speciali — 5 (1 in libreria)" {
		t.Errorf("summary = %q", got)
	}
	if _, ok := SeasonRowOf(0, episodes(1, 3), nil, nil, nil); ok {
		t.Error("a row for specials nobody knows")
	}
}

// RuntimeText counts the lengths of the seasons: the specials, with their
// own lengths, do not enter «durata episodi».
func TestRuntimeTextIgnoresTheSpecials(t *testing.T) {
	t.Parallel()
	r := store.Request{Kind: "tv"}
	one := func(season, runtime int) []store.Episode {
		return []store.Episode{{Season: season, Episode: 1, Runtime: runtime}}
	}
	eps := append(one(1, 50), one(2, 50)...)
	want := RuntimeText(r, eps, nil)
	got := RuntimeText(r, append(one(0, 12), eps...), nil)
	if got != want || got != "durata episodi 50 min" {
		t.Errorf("with the specials %q, without %q", got, want)
	}
}

func TestSeasonEpisodesStates(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	past, future := now.AddDate(-1, 0, 0), now.AddDate(0, 1, 0)
	eps := []store.Episode{
		{Season: 0, Episode: 1, AirDate: past},
		{Season: 0, Episode: 2, AirDate: past},
		{Season: 0, Episode: 3, AirDate: past},
		{Season: 0, Episode: 4, AirDate: future},
		{Season: 0, Episode: 5}, // no date
		{Season: 1, Episode: 1, AirDate: past},
	}
	imports := []store.Import{imported(0, "E01", 1)}
	grabs := []store.Grab{{Season: 0, Episode: 2, Title: "Show.S00E02.ITA", State: store.GrabDownloading}}
	names := map[int]string{1: "Uno", 2: "Due"}
	lines := SeasonEpisodes(0, eps, names, imports, grabs, now)
	var got []string
	for _, l := range lines {
		got = append(got, l.Code+"|"+l.Name+"|"+l.State)
	}
	want := "S00E01|Uno|in libreria,S00E02|Due|in download,S00E03||da cercare a mano,S00E04||non ancora uscito,S00E05||da cercare a mano"
	if strings.Join(got, ",") != want {
		t.Errorf("lines:\n got %s\nwant %s", strings.Join(got, ","), want)
	}
	if lines[0].Air != past.Format("02/01/2006") || lines[4].Air != "" {
		t.Errorf("dates %q, %q", lines[0].Air, lines[4].Air)
	}
}

// A special in a state of the search (not found, chosen: after a download that
// went wrong) does not change the badge of the request: it is searched by hand,
// and the request is judged by what it asks for.
func TestBadgeIgnoresTheStateOfASpecial(t *testing.T) {
	t.Parallel()
	items := []store.Item{{Season: 1, State: store.StateSent}, {Season: 0, Episode: 5, State: store.StateNotFound}, {Season: 0, Episode: 6, State: store.StateChosen}}
	got := StatusOf(store.Request{Kind: "tv"}, items, nil, false, false, nil, false)
	if got.Key != BadgeRequested {
		t.Errorf("badge = %+v, want «Richiesto» as if the specials were not there", got)
	}
	items = append(items, store.Item{Season: 2, State: store.StateNotFound})
	if got := StatusOf(store.Request{Kind: "tv"}, items, nil, false, false, nil, false); got.Key != BadgeNotFound {
		t.Errorf("badge = %+v, want «Non trovato»: a season not found still counts", got)
	}
}

// In the plan of a delete of a show the specials (season 0) are a group of
// their own, «Speciali (stagione 0)», after the seasons, never «Senza
// stagione»; the plan of a movie, which has no season, keeps its lines.
func TestDeletePlanNamesTheSpecials(t *testing.T) {
	t.Parallel()
	dir := "/tv/Serie (1998)/Season 00"
	plan := requests.DeletePlan{
		Request: store.Request{ID: 72, Kind: "tv", Title: "Serie", Year: 1998},
		Mode:    requests.DeleteAll,
		Library: []requests.LibraryPlan{
			{Season: 0, Path: dir + "/Serie (1998) - S00E05.mkv", Remove: true},
			{Season: 1, Path: "/tv/Serie (1998)/Season 01/Serie (1998) - S01E01.mkv", Remove: true},
		},
		Torrents: []requests.TorrentPlan{{Season: 0, Name: "Serie.S00E05", ContentPath: "/downloads/Serie.S00E05", Remove: true, DeleteFiles: true}},
	}
	var rm Section
	for _, s := range DeletePlanText(plan).Sections {
		if s.Title == "Verrà rimosso:" {
			rm = s
		}
	}
	if len(rm.Groups) != 2 || rm.Groups[0].Summary != "Stagione 1: 1 file dalla libreria" ||
		rm.Groups[1].Summary != "Speciali (stagione 0): 1 file dalla libreria, 1 torrent con i file" {
		t.Fatalf("groups = %+v", rm.Groups)
	}
	for _, g := range rm.Groups {
		if strings.Contains(g.Summary, "Senza stagione") || strings.Contains(strings.ToLower(g.Summary), "film") {
			t.Errorf("group %q", g.Summary)
		}
	}
	movie := requests.DeletePlan{Request: store.Request{ID: 5, Kind: "movie", Title: "Film"}, Mode: requests.DeleteAll,
		Library: []requests.LibraryPlan{{Path: "/movies/Film/Film.mkv", Remove: true}}}
	for _, s := range DeletePlanText(movie).Sections {
		if s.Title == "Verrà rimosso:" && (len(s.Groups) != 0 || !slices.Contains(s.Lines, "dalla libreria: /movies/Film/Film.mkv")) {
			t.Errorf("movie section = %+v", s)
		}
	}
}

// The plan of one special names it and says that the rest stays; what it keeps
// (a torrent another special holds) is told in the group «Speciali (stagione
// 0)», never as a season.
func TestDeletePlanTextOfASpecial(t *testing.T) {
	t.Parallel()
	req := store.Request{ID: 72, Kind: "tv", Title: "Doctor Who", Year: 2005}
	pt := DeletePlanText(requests.DeletePlan{Request: req, Special: 5, Torrents: []requests.TorrentPlan{
		{Season: 0, Title: "Doctor.Who.S00E05E06", Note: "tenuto: serve anche a S00E06"},
	}})
	if !strings.HasPrefix(pt.Heading, "Speciale S00E05 di ") || !strings.HasSuffix(pt.Heading, "(richiesta 72)") {
		t.Errorf("heading = %q", pt.Heading)
	}
	if got := pt.Sections[0].Lines[0]; !strings.HasPrefix(got, "lo speciale S00E05 dal database") {
		t.Errorf("first line = %q", got)
	}
	var kept []string
	for _, sec := range pt.Sections {
		if sec.Title == "Resta:" {
			for _, g := range sec.Groups {
				kept = append(kept, g.Summary)
				kept = append(kept, g.Lines...)
			}
		}
	}
	if want := []string{"Speciali (stagione 0): 1 torrent", "Doctor.Who.S00E05E06: tenuto: serve anche a S00E06"}; !slices.Equal(kept, want) {
		t.Errorf("kept = %q, want %q", kept, want)
	}
}

package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
)

// leftOut is what the search of today says of each release of rels: its
// Italian reason and its code.
func leftOut(t *testing.T, rels []indexer.Release, q indexer.Query, opts search.Options) []search.Unmatched {
	t.Helper()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	r := search.Evaluate(rels, []string{"DuckTales"}, "en", q, p, opts)
	if len(r.Unmatched) != len(rels) {
		t.Fatalf("unmatched = %+v: want every release left out", r.Unmatched)
	}
	return r.Unmatched
}

// Migration 026 adds reason_code and gives the rows saved before the code
// of their sentence: the two cases the pages recognised (a release left out
// only for a namesake, a complete series left out of a search) and, since
// message 431, the others (TestMigration026GivesTheCodeOfTheSentence). The
// code is the one the search gives today for the same sentence (message
// 426, B-a).
func TestMigration026GivesTheCodeOfTheRowsThePagesRecognised(t *testing.T) {
	const gib = 1 << 30
	duck := map[int]int{1: 65, 2: 10, 3: 18, 4: 7}
	all := map[int]bool{1: true, 2: true, 3: true, 4: true}
	free := func(n ...int) map[int]bool {
		f := map[int]bool{}
		for _, s := range n {
			f[s] = true
		}
		return f
	}
	rel := func(title string) indexer.Release {
		return indexer.Release{Title: title, InfoHash: title, Size: 30 * gib}
	}
	var us []search.Unmatched
	recognised := map[string]bool{}
	add := func(want bool, u ...search.Unmatched) {
		for _, x := range u {
			recognised[x.Title] = want
		}
		us = append(us, u...)
	}
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01E05.ITA.1080p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 1, Episode: 5},
		search.Options{Namesakes: []search.Namesake{{Title: "DuckTales", Year: 2017, Episodes: map[int]int{1: 23}}}})...)
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01-S04.ITA.1080p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 1, Episode: 5},
		search.Options{Series: &search.Series{Episodes: duck, Free: all, Asked: all}})...)
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01-S03.ITA.1080p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 4},
		search.Options{Series: &search.Series{Episodes: duck, Free: all, Asked: all}})...)
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01-S04.iTALiAN.720p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 1},
		search.Options{Series: &search.Series{Episodes: duck, Free: free(2, 3, 4), Asked: all}})...)
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01-S04.ITA.2160p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 1},
		search.Options{Series: &search.Series{Episodes: duck, Free: free(1, 3, 4), Asked: all}})...)
	// Not recognised by the pages before: their sentence gives their code
	// too (message 431).
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S01-S06.ITA.1080p.WEB-DL.x264")}, indexer.Query{TV: true, Season: 1},
		search.Options{Series: &search.Series{Episodes: duck, Free: all, Asked: all}})...)
	add(true, leftOut(t, []indexer.Release{rel("DuckTales.S02E03.ITA.1080p.WEB-DL.x264"), rel("DuckTales.S01E01-E06.ITA.1080p.WEB-DL.x264")},
		indexer.Query{TV: true, Season: 1}, search.Options{SeasonEpisodes: 10})...)

	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 25)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'tv', 720, 'DuckTales', 1, 1)`)
	// As a binary at 25 saved them: the sentence and no code.
	for i, u := range us {
		exec(`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, title, found_at) VALUES (1, 1, 0, ?, ?, 'filtered', ?, ?, 1)`,
			u.ID(), i, u.Reason, u.Title)
	}
	// A rejected one and an accepted one with a sentence that looks like
	// a namesake: only a filtered row is a namesake.
	exec(`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, title, found_at) VALUES (1, 1, 0, 'r', 100, 'rejected', 'punteggio -9900 sotto il minimo 1', 'ENG', 1)`)
	exec(`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, title, found_at) VALUES (1, 1, 0, 'a', 101, 'rejected', ?, 'X', 1)`, us[0].Reason)
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if v := userVersion(t, path); v != 39 {
		t.Fatalf("version = %d, want 36", v)
	}
	got, err := st.Found(ctx, 1, 1, 0)
	if err != nil || len(got) != len(us)+2 {
		t.Fatalf("found = %+v, %v", got, err)
	}
	codes := map[search.Code]bool{}
	for i, u := range us {
		want := ""
		if recognised[u.Title] {
			want = string(u.Code)
			codes[u.Code] = true
		}
		if got[i].ReasonCode != want {
			t.Errorf("%q (%s): code %q, want %q (today %q)", u.Title, u.Reason, got[i].ReasonCode, want, u.Code)
		}
	}
	for _, c := range []search.Code{search.CodeNamesake, search.CodePackEpisode, search.CodePackOtherSeason, search.CodePackTaken} {
		if !codes[c] {
			t.Errorf("no row recognised as %q", c)
		}
	}
	for _, f := range got[len(us):] {
		if f.ReasonCode != "" {
			t.Errorf("%s %q: code %q, want none", f.Status, f.Reason, f.ReasonCode)
		}
	}
}

// The code of a release found is saved with it and read back.
func TestFoundKeepsTheReasonCode(t *testing.T) {
	s := open(t)
	r, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 105, Title: "Show"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	id := r.ID
	rels := []FoundRelease{
		{ReleaseID: "a", Status: FoundAccepted, Title: "A"},
		{ReleaseID: "b", Status: FoundRejected, Reason: "punteggio -9900 sotto il minimo 1", ReasonCode: "score_non_ita", Title: "B"},
		{ReleaseID: "c", Status: FoundFiltered, Reason: "contiene S02E03, cercato S01", ReasonCode: "wrong_episode", Title: "C"},
	}
	if err := s.ReplaceFound(ctx, id, 1, 0, rels); err != nil {
		t.Fatal(err)
	}
	got, err := s.Found(ctx, id, 1, 0)
	if err != nil || len(got) != 3 {
		t.Fatalf("found = %+v, %v", got, err)
	}
	for i, f := range got {
		if f.ReasonCode != rels[i].ReasonCode {
			t.Errorf("%s: code %q, want %q", f.ReleaseID, f.ReasonCode, rels[i].ReasonCode)
		}
	}
}

// DiscardedReasons gives why each release was discarded for a request,
// the first reason when it was discarded twice, and nothing of the others.
func TestDiscardedReasons(t *testing.T) {
	s := open(t)
	a, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 105, Title: "Show"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.AddRequest(ctx, Request{Kind: "tv", TMDBID: 106, Title: "Altra"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		req     int64
		id, why string
	}{{a.ID, "x", "download bloccato: fermo"}, {a.ID, "x", "scelta annullata a mano"}, {a.ID, "y", "scelta annullata a mano"}, {b.ID, "z", "altro"}} {
		if err := s.Discard(ctx, d.req, d.id, "T", d.why); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.DiscardedReasons(ctx, a.ID)
	if err != nil || len(got) != 2 || got["x"] != "download bloccato: fermo" || got["y"] != "scelta annullata a mano" {
		t.Errorf("reasons = %v, %v", got, err)
	}
}

package store

import (
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
)

// oldRow is a row as a binary at 25 saved it: the sentence, no code; want
// is the code migration 026 must give it.
type oldRow struct {
	status, reason string
	score          int
	want           string
}

// unsure are the codes whose sentence does not tell them for certain: their
// rows stay without a code (message 431). A score below the minimum
// without non-ITA reads as the one with it.
var unsure = map[string]bool{"score": true}

// newer are the codes born after migration 026: no row saved before it can
// have their sentence, so the migration gives none of them. blocked_twin:
// a copy with no info hash of a blocked download (message 477).
var newer = map[string]bool{"blocked_twin": true, "other_episode_title": true}

// leftOutRows are, for every code of the filters, a release that the search
// of today leaves out with it, saved as a binary at 25 did.
func leftOutRows(t *testing.T) []oldRow {
	t.Helper()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	const gib = 1 << 30
	duck := map[int]int{1: 65, 2: 10, 3: 18, 4: 7}
	series := func(free ...int) *search.Series {
		f := map[int]bool{}
		for _, n := range free {
			f[n] = true
		}
		return &search.Series{Episodes: duck, Free: f, Asked: map[int]bool{1: true, 2: true, 3: true, 4: true}}
	}
	tv1, ep := indexer.Query{TV: true, Season: 1}, indexer.Query{TV: true, Season: 1, Episode: 5}
	movie := indexer.Query{Year: 2003}
	cases := []struct {
		title string
		size  int64
		cats  []int
		q     indexer.Query
		opts  search.Options
	}{
		{"DuckTales.S01E05.ITA.1080p.WEB-DL.x264", gib, []int{3000}, ep, search.Options{}},
		{"DuckTales.S01E05.ITA.1080p.WEB-DL.x264", 0, nil, ep, search.Options{}},
		{"DuckTales.S01E05.ITA.1080p.WEB-DL.x264", 10 << 20, nil, ep, search.Options{}},
		{"Topolino.S01E05.ITA.1080p.WEB-DL.x264", gib, nil, ep, search.Options{}},
		{"DuckTales.S01-S03.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, search.Options{}},
		{"DuckTales.S01-S06.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, search.Options{Series: series(1, 2, 3, 4)}},
		{"DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, ep, search.Options{Series: series(1, 2, 3, 4)}},
		{"DuckTales.S01-S03.ITA.1080p.WEB-DL.x264", 30 * gib, nil, indexer.Query{TV: true, Season: 4}, search.Options{Series: series(1, 2, 3, 4)}},
		{"DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, search.Options{Series: series(2, 3, 4)}},
		{"DuckTales.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, search.Options{Series: series(1, 3, 4)}},
		{"DuckTales.2017.S01-S04.ITA.1080p.WEB-DL.x264", 30 * gib, nil, tv1, search.Options{Series: series(1, 2, 3, 4), FirstYear: 1987, LastYear: 1990}},
		{"DuckTales.ITA.1080p.WEB-DL.x264", gib, nil, tv1, search.Options{}},
		{"DuckTales.2017.S01E05.ITA.1080p.WEB-DL.x264", gib, nil, ep, search.Options{FirstYear: 1987, LastYear: 1990}},
		{"DuckTales.S01E11.ITA.1080p.WEB-DL.x264", gib, nil, tv1, search.Options{KnownEpisodes: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}},
		{"DuckTales.S01E01-E06.ITA.1080p.WEB-DL.x264", 6 * gib, nil, tv1, search.Options{SeasonEpisodes: 10}},
		{"DuckTales.S00.ITA.1080p.WEB-DL.x264", 6 * gib, nil, indexer.Query{TV: true, Season: 0, Episode: 5}, search.Options{}},
		{"DuckTales.E05.ITA.1080p.WEB-DL.x264", gib, nil, indexer.Query{TV: true, Season: 0, Episode: 5}, search.Options{}},
		{"DuckTales.S02E03.ITA.1080p.WEB-DL.x264", gib, nil, ep, search.Options{}},
		{"DuckTales.S02E03.ITA.1080p.WEB-DL.x264", gib, nil, tv1, search.Options{}},
		{"DuckTales.S01E05.ITA.1080p.WEB-DL.x264", gib, nil, ep, search.Options{Namesakes: []search.Namesake{{Title: "DuckTales", Year: 2017, Episodes: map[int]int{1: 23}}}}},
		{"Il.Film.S01-S03.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{}},
		{"Il.Film.E03.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{}},
		{"Il.Film.S01.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{}},
		{"Il.Film.1999.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{}},
		{"Altro.Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{}},
		{"Altro.Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{NoYear: config.NoYearTrue}},
		{"Il.Film.ITA.1080p.WEB-DL.x264", 400 << 20, nil, movie, search.Options{}},
		{"Il.Film.ITA.1080p.WEB-DL.x264", gib, nil, movie, search.Options{NoYear: config.NoYearFalse}},
	}
	var out []oldRow
	for _, c := range cases {
		names := []string{"DuckTales"}
		if !c.q.TV {
			names = []string{"Il Film"}
		}
		rel := indexer.Release{Title: c.title, InfoHash: "h", Size: c.size, Categories: c.cats}
		r := search.Evaluate([]indexer.Release{rel}, names, "en", c.q, p, c.opts)
		if len(r.Unmatched) != 1 || r.Unmatched[0].Code == "" {
			t.Fatalf("%s: unmatched = %+v: want it left out with a code", c.title, r.Unmatched)
		}
		u := r.Unmatched[0]
		out = append(out, oldRow{FoundFiltered, u.Reason, 0, string(u.Code)})
	}
	return out
}

// rejectedRows are, for every code of scoring, a release that the ranking
// of today refuses with it, saved as a binary at 25 did.
func rejectedRows(t *testing.T) []oldRow {
	t.Helper()
	const gib = 1 << 30
	load := func(min int) *scoring.Profile {
		p, err := scoring.Load("", min)
		if err != nil {
			t.Fatal(err)
		}
		p.MinSeeders, p.AllowRemux, p.MaxRemuxGB = 3, true, 50
		return p
	}
	cases := []struct {
		p        *scoring.Profile
		name     string
		size     int64
		seeders  int
		original string
		excluded bool
	}{
		{load(1), "Film.2020.iTALiAN.1080p.WEB-DL.x264", 4 * gib, 9, "en", true},
		{load(1), "Film.2020.1080p.WEB-DL.ENG.x264", 4 * gib, 9, "en", false},
		{load(500), "Film.2020.iTALiAN.1080p.WEB-DL.x264", 4 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.MD.1080p.WEB-DL.x264", 4 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.1080p.WEB-DL.x264", 4 * gib, 2, "en", false},
		{load(1), "Film.2020.iTALiAN.480p.WEB-DL.x264", gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.720p.HDTV.x264", 2 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.DVDRip.x264", 2 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.1080p.CAM.x264", 2 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.1080p.TS.x264", 2 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.DVDSCR.x264", 2 * gib, 9, "en", false},
		{load(1), "Film.2020.iTALiAN.2160p.UHD.BluRay.REMUX.HEVC", 62 * gib, 9, "en", false},
	}
	var out []oldRow
	for _, c := range cases {
		tg := scoring.Target{Original: c.original, Italian: []string{"Film"}}
		if c.excluded {
			tg.Excluded = map[string]bool{"id": true}
		}
		d := c.p.RankTarget([]scoring.Candidate{{ID: "id", Name: c.name, Seeders: c.seeders, Size: c.size}}, tg)[0]
		if d.Accepted() {
			t.Fatalf("%s: accepted, want it refused", c.name)
		}
		want := d.RejectCode()
		if unsure[want] {
			want = ""
		}
		out = append(out, oldRow{FoundRejected, d.RejectNote(), d.Score, want})
	}
	// A quality the default profile never gives from a name alone.
	out = append(out, oldRow{FoundRejected, (scoring.Decision{Reject: scoring.RejectedQuality, Quality: "Remux-1080p"}).RejectNote(), 0, "quality"})
	// A score of non-ITA with another format of +100 in it.
	out = append(out, oldRow{FoundRejected, "punteggio -9900 sotto il minimo 1", -9900, "score_non_ita"})
	// A Remux whose size is not known.
	out = append(out, oldRow{FoundRejected, "Remux di dimensione sconosciuta: impossibile verificare il tetto", 0, "remux_size"})
	return out
}

// Migration 026 gives the rows saved before it the code of their sentence
// wherever the sentence gives one code for certain, with its status
// (message 431): every code of search and scoring but score, whose rows
// stay without one, and so do a sentence of before the scoring of today, a
// sentence with the wrong status and a sentence of no case.
func TestMigration026GivesTheCodeOfTheSentence(t *testing.T) {
	rows := append(leftOutRows(t), rejectedRows(t)...)
	rows = append(rows,
		oldRow{FoundRejected, "punteggio 0 sotto il minimo 1", 0, ""},   // a score of before non-ITA: no format said
		oldRow{FoundRejected, "contiene S02E03, cercato S01E05", 0, ""}, // a sentence of search, not rejected by it
		oldRow{FoundFiltered, "già scartata in precedenza", 0, ""},      // and one of scoring, not left out by it
		oldRow{FoundFiltered, "un motivo di nessun caso", 0, ""},
		oldRow{FoundRejected, "sorgente Quella non ammessa", 0, ""},
		oldRow{FoundAccepted, "", 100, ""},
	)
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 25)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'tv', 720, 'DuckTales', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if _, err := db.Exec(`INSERT INTO found_releases (request_id, season, episode, release_id, position, status, reason, score, title, found_at) VALUES (1, 1, 0, ?, ?, ?, ?, ?, 'T', 1)`,
			"r"+strconv.Itoa(i), i, r.status, r.reason, r.score); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	got, err := st.Found(ctx, 1, 1, 0)
	if err != nil || len(got) != len(rows) {
		t.Fatalf("found = %d rows, %v; want %d", len(got), err, len(rows))
	}
	given := map[string]bool{}
	for i, r := range rows {
		if got[i].ReasonCode != r.want {
			t.Errorf("%s %q (score %d): code %q, want %q", r.status, r.reason, r.score, got[i].ReasonCode, r.want)
		}
		if got[i].Status != r.status || got[i].Reason != r.reason || got[i].Score != r.score {
			t.Errorf("%q: the row changed: %+v", r.reason, got[i])
		}
		given[got[i].ReasonCode] = true
	}
	// Every code of today is given by the migration or declared unsure: a
	// code added to search or scoring without a decision fails here.
	for _, code := range codesOfToday(t) {
		if !given[code] && !unsure[code] && !newer[code] {
			t.Errorf("code %q: no sentence of the migration gives it, and it is not declared unsure or newer", code)
		}
	}
}

// codesOfToday are the codes in the source of search (its Code constants)
// and of scoring (the words RejectCode returns).
func codesOfToday(t *testing.T) []string {
	t.Helper()
	var out []string
	parse := func(file string) *ast.File {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	ast.Inspect(parse(filepath.Join("..", "search", "search.go")), func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Code" {
				for _, v := range vs.Values {
					if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, _ := strconv.Unquote(lit.Value)
						out = append(out, s)
					}
				}
			}
		}
		return true
	})
	n := len(out)
	for _, d := range parse(filepath.Join("..", "scoring", "rank.go")).Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "RejectCode" {
			continue
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if rs, ok := n.(*ast.ReturnStmt); ok {
				for _, v := range rs.Results {
					if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if s, _ := strconv.Unquote(lit.Value); s != "" {
							out = append(out, s)
						}
					}
				}
			}
			return true
		})
	}
	if n != 24 || len(out)-n != 10 {
		t.Fatalf("codes read: %d of search, %d of scoring; want 24 and 10 (a new one: decide it here)", n, len(out)-n)
	}
	return out
}

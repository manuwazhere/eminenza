package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// sized gives a size to test releases that have none, so that they pass the
// size filter.
func sized(rels []indexer.Release) []indexer.Release {
	out := slices.Clone(rels)
	for i := range out {
		if out[i].Size == 0 {
			out[i].Size = 1 << 30
		}
	}
	return out
}

func TestEvaluateAndPrint(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"Il nome della rosa", "The Name of the Rose"}
	rels := []indexer.Release{
		{Title: "The.Name.of.the.Rose.1986.1080p.BluRay.x264-GRP", InfoHash: "a", Seeders: 90, Indexer: "A"},
		{Title: "Il.Nome.Della.Rosa.1986.iTA.ENG.1080p.BluRay.x264-GRP", InfoHash: "b", Seeders: 5, Indexer: "B", Size: 8 << 30},
		{Title: "Il.Nome.Della.Rosa.1986.iTA.2160p.WEB-DL.x265-GRP", InfoHash: "c", Seeders: 1, Indexer: "A"},
		{Title: "Il.Nome.Della.Rosa.1986.MULTi.1080p.BluRay.x264-GRP", InfoHash: "d", Seeders: 3, Indexer: "A"},
		{Title: "Il.Nome.Della.Rosa.S01E01.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "e", Indexer: "A"}, // the series
		{Title: "Rose.Island.2020.ITA.1080p.WEB-DL.x264-GRP", InfoHash: "f", Indexer: "A"},
	}
	r := search.Evaluate(sized(rels), names, "en", indexer.Query{Year: 1986}, p, search.Options{})
	if r.Found != 6 || len(r.Decisions) != 4 || len(r.Unmatched) != 2 {
		t.Fatalf("found %d, decisions %d, search.Unmatched %d", r.Found, len(r.Decisions), len(r.Unmatched))
	}
	if r.Decisions[0].ID != "c" || r.Decisions[1].ID != "b" {
		t.Errorf("ranking = %s, %s", r.Decisions[0].Name, r.Decisions[1].Name)
	}

	var buf bytes.Buffer
	printSearchReport(&buf, r, false, false)
	out := buf.String()
	for _, want := range []string{
		"6 distinte, 4 passano i filtri, 2 accettate, 2 scartate",
		"Accettate, dalla migliore (2):", "Scartate (2):", "8.0 GiB",
		"punteggio -10000 sotto il minimo 1",
		"nessun tag di lingua: vale la lingua originale (en)",
		"Lingua originale: en",
		"2 release ignorate",
		"usa -v o -debug",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestEvaluateEpisode(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	rels := []indexer.Release{
		{Title: "The.Bear.S02E05.iTA-ENG.1080p.WEB-DL.x264-GRP", InfoHash: "a"},
		{Title: "The.Bear.S02E06.iTA-ENG.1080p.WEB-DL.x264-GRP", InfoHash: "b"},
		{Title: "The.Bear.S02.COMPLETE.iTA-ENG.1080p.WEB-DL.x264-GRP", InfoHash: "c"},
		{Title: "The.Bear.S01E05.iTA-ENG.1080p.WEB-DL.x264-GRP", InfoHash: "d"},
	}
	r := search.Evaluate(sized(rels), []string{"The Bear"}, "en", indexer.Query{TV: true, Season: 2, Episode: 5}, p, search.Options{})
	if len(r.Decisions) != 2 || len(r.Unmatched) != 2 {
		t.Errorf("decisions %d, search.Unmatched %d", len(r.Decisions), len(r.Unmatched))
	}
}

// Il Gattopardo: releases named after the English title, found through the
// names built from TMDB, are matched to the show.
func TestEvaluateEnglishTitle(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	names := titles.Names(tmdb.Details{Title: "Il Gattopardo", OriginalTitle: "Il Gattopardo", EnglishTitle: "The Leopard"})
	rels := []indexer.Release{
		{Title: "The.Leopard.S01E01.ITA.ENG.1080p.NF.WEB-DL.DDP5.1.H.264-GRP", InfoHash: "a"},
		{Title: "Il.Gattopardo.S01E01.ITA.1080p.WEB-DL.H264-GRP", InfoHash: "b"},
		{Title: "The.Leopard.S01E01.Episode.1.1080p.NF.WEB-DL.DUAL.DDP5.1.H.264-FLUX.mkv", InfoHash: "d"}, // no language tag
		{Title: "The.Leopard.S01E02.ITA.1080p.WEB-DL.H264-GRP", InfoHash: "c"},
	}
	r := search.Evaluate(sized(rels), names, "it", indexer.Query{TV: true, Season: 1, Episode: 1}, p, search.Options{})
	if len(r.Decisions) != 3 {
		t.Fatalf("decisions = %+v", r.Decisions)
	}
	for _, d := range r.Decisions {
		if !d.Accepted() || d.Score != 100 {
			t.Errorf("%s: accepted %v, score %d", d.Name, d.Accepted(), d.Score)
		}
		if d.ID == "d" && !d.UntaggedRule {
			t.Errorf("%s: want the untagged original language rule", d.Name)
		}
	}
}

// A real Alfa name that used to be dropped because the original title in
// parentheses and the director were read as part of the title.
func TestEvaluateParenthesizedTitle(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	const name = "Il Nome della Rosa (The Name of The Rose) (Annaud, 1986) (French Remaster) (Ita Audio Fixed) (BDRip - 1080p x264 - ITA AC3 2.0 ENG 5.1 AAC VL from DTSMA - SubITA SubLAT SubENG).mkv"
	rels := []indexer.Release{{Title: name, InfoHash: "a", Size: 16535624089, Indexer: "Alfa"}}
	r := search.Evaluate(sized(rels), []string{"Il nome della rosa", "The Name of the Rose"}, "en", indexer.Query{Year: 1986}, p, search.Options{})
	if len(r.Decisions) != 1 {
		t.Fatalf("search.Unmatched: %v", r.Unmatched)
	}
	d := r.Decisions[0]
	if !d.Accepted() || d.Score != 100 || d.Quality != "Bluray-1080p" || d.Info.Year != 1986 || d.Info.HasAudio("fr") {
		t.Errorf("decision = %+v", d)
	}
}

func TestPrintIndexers(t *testing.T) {
	r := search.Report{
		RequestTimeout: 60 * time.Second, SearchTimeout: 180 * time.Second,
		Indexers: []indexer.Status{
			{Indexer: "Tracker A", Planned: 1, Done: 1, Items: 12, Releases: 12, Distinct: 10, Elapsed: 4200 * time.Millisecond,
				Queries: []indexer.QueryStatus{{Params: `t=search q="heat 1995"`, Items: 12, Elapsed: 4200 * time.Millisecond}}},
			{Indexer: "Alfa", Planned: 3, Timeout: 60 * time.Second,
				Queries: []indexer.QueryStatus{{Params: `t=search q="heat 1995"`, Err: &indexer.TimeoutError{Limit: 60 * time.Second}}}},
			{Indexer: "Lento", Planned: 3, Done: 1, Releases: 2, Timeout: 180 * time.Second, SearchTimedOut: true},
			{Indexer: "Rotto", Planned: 3, Done: 2, Releases: 5, Errors: []error{errors.New("caps: torznab error 201: Incorrect parameter")}},
			{Indexer: "Pieno", Planned: 1, Done: 1, Items: 100, Releases: 100,
				Queries: []indexer.QueryStatus{{Params: `t=search q="heat"`, Items: 100}}},
			{Indexer: "LagoTorrents", Planned: 3, Disabled: "Indexer is disabled till 19:00 due to recent failures.",
				Queries: []indexer.QueryStatus{{Params: `t=search q="heat 1995"`, Err: &indexer.DisabledError{Message: "Indexer is disabled till 19:00 due to recent failures."}}}},
		},
	}
	var buf bytes.Buffer
	printIndexers(&buf, r)
	out := buf.String()
	if n := strings.Count(out, "due to recent failures"); n != 1 {
		t.Errorf("the disabled message appears %d times, want once:\n%s", n, out)
	}
	for _, want := range []string{
		"6, in parallelo (timeout 60s per richiesta, massimo 180s per la ricerca)",
		"Tracker A: ok, 1/1 ricerche, 12 release in 4.2s",
		`t=search q="heat 1995" → 12 item in 4.2s`,
		"ricevuti 12 → validi 12 → distinti 10 → passano i filtri 0 → accettati 0",
		"LagoTorrents: disabilitato da Prowlarr per errori recenti, non più interrogato in questa ricerca (0/3 ricerche completate): Indexer is disabled till 19:00 due to recent failures.",
		`t=search q="heat 1995" → indexer disabilitato da Prowlarr (HTTP 429)`,
		"Alfa: timeout dopo 60s (0/3 ricerche completate, 0 release)",
		`t=search q="heat 1995" → errore: no answer within 1m0s`,
		"Lento: interrotto dal tempo massimo della ricerca (180s), 1/3 ricerche completate, 2 release",
		"Rotto: 1 errori (2/3 ricerche completate, 5 release)",
		"errore: caps: torznab error 201: Incorrect parameter",
		"100 item in 0s (forse troncati dal limite dell'indexer)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestEvaluateMinSeeders(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	p.MinSeeders = 1
	rels := []indexer.Release{
		{Title: "Heat.1995.ITA.1080p.BluRay.x264-GRP", InfoHash: "a", Seeders: 0},
		{Title: "Heat.1995.ITA.720p.BluRay.x264-GRP", InfoHash: "b", Seeders: 3},
	}
	r := search.Evaluate(sized(rels), []string{"Heat"}, "en", indexer.Query{Year: 1995}, p, search.Options{})
	if r.Decisions[0].ID != "b" || !r.Decisions[0].Accepted() || r.Decisions[1].Accepted() {
		t.Fatalf("decisions = %+v", r.Decisions)
	}
	if note := decisionNote(r.Decisions[1]); note != "0 seeder, minimo 1" {
		t.Errorf("note = %q", note)
	}
}

// fakeAlfa imitates Alfa behind Prowlarr: an id search, or a search with a
// category, only looks at its own movie section and finds nothing, while a
// generic text search finds the release (as GET /7/api?t=search&q=... does
// on the real one).
func fakeAlfa(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	feed, err := os.ReadFile(filepath.Join("testdata", "alfa_rosa.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var searches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/api/v1/indexer":
			w.Write([]byte(`[{"id": 7, "name": "Alfa", "enable": true, "protocol": "torrent"}]`))
		case r.URL.Path != "/7/api":
			http.NotFound(w, r)
		case q.Get("t") == "caps":
			w.Write([]byte(`<caps><searching><search available="yes" supportedParams="q"/>` +
				`<movie-search available="yes" supportedParams="q,imdbid"/></searching></caps>`))
		default:
			q.Del("apikey")
			mu.Lock()
			searches = append(searches, q.Encode())
			mu.Unlock()
			if q.Get("t") == "search" && !q.Has("cat") && strings.Contains(strings.ToLower(q.Get("q")), "nome della rosa") {
				w.Write(feed)
				return
			}
			w.Write([]byte(`<rss><channel></channel></rss>`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &searches
}

func TestSearchAlfaRelease(t *testing.T) {
	srv, searches := fakeAlfa(t)
	px, err := indexer.NewProwlarr(indexer.ProwlarrOptions{URL: srv.URL, APIKey: "SECRETKEY"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	p.MinSeeders = 1

	// TMDB movie 192.
	d := tmdb.Details{
		Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", EnglishTitle: "The Name of the Rose",
		OriginalLanguage: "en", Year: 1986, IMDbID: "tt0091605",
	}
	q, names := search.Query(d, false, 192, 0, 0, 0)
	rels, statuses, err := px.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	r := search.Evaluate(rels, names, d.OriginalLanguage, q, p, search.Options{})
	r.Indexers = statuses

	// The id search is still sent, and the text searches come in addition.
	want := []string{
		"cat=2000&imdbid=0091605&t=movie",
		"q=il+nome+della+rosa+1986&t=search",
		"q=the+name+of+the+rose+1986&t=search",
		"q=il+nome+della+rosa&t=search",
		"q=the+name+of+the+rose&t=search",
	}
	if strings.Join(*searches, "\n") != strings.Join(want, "\n") {
		t.Errorf("searches:\n%s\nwant:\n%s", strings.Join(*searches, "\n"), strings.Join(want, "\n"))
	}

	// The Alfa listing truncates the name: no year. With the default
	// ALLOW_NO_YEAR=exact it is kept, because the title read is exactly a
	// searched name, it has no episode tags and it is 15 GiB.
	if len(r.Decisions) != 1 || len(r.Unmatched) != 1 {
		t.Fatalf("decisions = %+v, search.Unmatched = %+v", r.Decisions, r.Unmatched)
	}
	got := r.Decisions[0]
	if !got.Accepted() || got.Score != 100 || got.Quality != "Bluray-1080p" || got.Seeders != 15 {
		t.Errorf("decision = %+v (%s)", got, got.RejectReason())
	}
	var buf bytes.Buffer
	printSearchReport(&buf, r, true, true)
	out := buf.String()
	for _, wantLine := range []string{
		`t=movie cat=2000 imdbid=0091605 → 0 item`,
		`t=search q="il nome della rosa 1986" → 2 item`,
		"ricevuti 4 → validi 4 → distinti 2 → passano i filtri 1 → accettati 1",
		"Accettate, dalla migliore (1):",
		"Bluray-1080p  +100   15    15.4 GiB",
		"└ anno mancante, accettata per titolo esatto",
		"è una serie (stagione 1), si cerca un film",
		"doppione (stesso info hash o GUID) di Il Nome della Rosa ... BDRip",
	} {
		if !strings.Contains(out, wantLine) {
			t.Errorf("output lacks %q:\n%s", wantLine, out)
		}
	}

	// With ALLOW_NO_YEAR=false it is left out.
	r = search.Evaluate(rels, names, d.OriginalLanguage, q, p, search.Options{NoYear: config.NoYearFalse})
	if len(r.Decisions) != 0 || r.Unmatched[0].Reason != "anno mancante nel nome (ALLOW_NO_YEAR=false)" {
		t.Errorf("decisions = %+v, search.Unmatched = %+v", r.Decisions, r.Unmatched)
	}
	if strings.Contains(out, "SECRETKEY") {
		t.Error("output leaks the api key")
	}
}

// The same release on two indexers: one row, the copy with more seeders,
// listing both indexers; both count it as accepted.
func TestReportSharedRelease(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	name := "Il.Nome.Della.Rosa.1986.iTA.ENG.1080p.BluRay.x264-GRP"
	rels := indexer.Dedup([]indexer.Release{
		{Title: name, InfoHash: "a", Seeders: 15, Indexer: "Alfa"},
		{Title: name, InfoHash: "a", Seeders: 22, Indexer: "LagoTorrents"},
	})
	r := search.Evaluate(sized(rels), []string{"Il nome della rosa"}, "en", indexer.Query{Year: 1986}, p, search.Options{})
	r.Indexers = []indexer.Status{{Indexer: "Alfa", Items: 1, Releases: 1, Distinct: 1}, {Indexer: "LagoTorrents", Items: 1, Releases: 1, Distinct: 1}}
	var buf bytes.Buffer
	printSearchReport(&buf, r, false, false)
	out := buf.String()
	for _, want := range []string{
		"22    1.0 GiB     LagoTorrents, Alfa",
		"ricevuti 1 → validi 1 → distinti 1 → passano i filtri 1 → accettati 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "accettati 1"); n != 2 {
		t.Errorf("%d indexers count the release as accepted, want 2:\n%s", n, out)
	}
}

func TestReportListsAcceptedAndTruncatesRejected(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	var rels []indexer.Release
	for i := range 12 {
		rels = append(rels,
			indexer.Release{Title: fmt.Sprintf("Heat.1995.ITA.1080p.BluRay.x264-OK%d", i), InfoHash: fmt.Sprintf("ok%d", i), Seeders: 5},
			indexer.Release{Title: fmt.Sprintf("Heat.1995.1080p.BluRay.x264-ENG%d", i), InfoHash: fmt.Sprintf("en%d", i), Seeders: 5})
	}
	r := search.Evaluate(sized(rels), []string{"Heat"}, "en", indexer.Query{Year: 1995}, p, search.Options{})
	var buf bytes.Buffer
	printSearchReport(&buf, r, false, false)
	out := buf.String()
	for i := range 12 {
		if !strings.Contains(out, fmt.Sprintf("x264-OK%d\n", i)) {
			t.Errorf("accepted release %d missing", i)
		}
	}
	if !strings.Contains(out, "Scartate (12):") || !strings.Contains(out, "... altre 2 (usa -v per vederle tutte)") {
		t.Errorf("rejected list not truncated:\n%s", out)
	}
	buf.Reset()
	printSearchReport(&buf, r, true, false)
	if strings.Contains(buf.String(), "altre 2") || !strings.Contains(buf.String(), "x264-ENG11") {
		t.Errorf("-v should list every rejected release")
	}
}

func TestThresholds(t *testing.T) {
	lookup := func(env map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	}
	got := thresholds(config.Config{MinScore: 1, AllowSD: true, MaxRemuxGB: 50, AllowNoYear: config.NoYearExact}, lookup(nil))
	want := "punteggio minimo 1 (default), seeder: nessun minimo (default), SD ammesse: sì, come ultima scelta (default), Remux ammessi: no (default), film senza anno: solo con titolo esatto e da 600 MiB (default)"
	if got != want {
		t.Errorf("thresholds = %q\nwant %q", got, want)
	}
	got = thresholds(config.Config{MinScore: 0, MinSeeders: 2, AllowRemux: true, MaxRemuxGB: 80, AllowNoYear: config.NoYearFalse},
		lookup(map[string]string{"MIN_SCORE": "0", "MIN_SEEDERS": "2", "ALLOW_SD": "false", "ALLOW_REMUX": "true", "MAX_REMUX_GB": "80", "ALLOW_NO_YEAR": "false"}))
	want = "punteggio minimo 0 (da MIN_SCORE), seeder: almeno 2 (da MIN_SEEDERS), SD ammesse: no (da ALLOW_SD), Remux ammessi: sì (da ALLOW_REMUX), fino a 80 GiB (da MAX_REMUX_GB), film senza anno: scartati (da ALLOW_NO_YEAR)"
	if got != want {
		t.Errorf("thresholds = %q\nwant %q", got, want)
	}
}

func TestDecisionNotesQuality(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]string{
		"Heat.1995.ITA.BDRip.x264-GRP":             "risoluzione non ammessa (SD/sconosciuta)",
		"Heat.1995.ITA.1080p.BluRay.REMUX.AVC-GRP": "sorgente Remux non ammessa",
	}
	p.AllowRemux, p.MaxRemuxGB = true, 50
	for size, want := range map[int64]string{0: "Remux di dimensione sconosciuta: impossibile verificare il tetto", 60 << 30: "Remux di 60.0 GiB oltre il tetto di 50 GiB"} {
		d := p.Rank([]scoring.Candidate{{Name: "Heat.1995.ITA.1080p.BluRay.REMUX.AVC-GRP", Size: size}}, "en", nil)[0]
		if got := decisionNote(d); got != want {
			t.Errorf("remux size %d: note %q, want %q", size, got, want)
		}
	}
	p.AllowRemux = false
	for name, want := range tests {
		d := p.Rank([]scoring.Candidate{{Name: name, Seeders: 5}}, "en", nil)[0]
		if got := decisionNote(d); got != want {
			t.Errorf("%s: note %q, want %q", name, got, want)
		}
	}
	p.AllowSD = true
	d := p.Rank([]scoring.Candidate{{Name: "Heat.1995.ITA.BDRip.x264-GRP", Seeders: 5}}, "en", nil)[0]
	if !d.Accepted() || !strings.Contains(decisionNote(d), "SD o risoluzione sconosciuta: ultima scelta") {
		t.Errorf("SD with ALLOW_SD: accepted %v, note %q", d.Accepted(), decisionNote(d))
	}
}

// Real names of a search of Il nome della rosa (1986).
func TestFiltersRealNames(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowSD = true
	const gb = 1 << 30
	rels := []indexer.Release{
		// Episodes of the 2019 miniseries.
		{Title: "Il nome della rosa - 03-04 - 1080p x264 - ITA-ENG AUDIO [BRSHNKV", InfoHash: "e34", Size: 3 * gb, Seeders: 9, Categories: []int{5000, 5040}},
		{Title: "Il nome della rosa - 08 (Finale) - 720p x264 - ITA-ENG AUDIO [BR", InfoHash: "e8", Size: gb, Seeders: 4, Categories: []int{2000}},
		// The novel, as an audiobook or ebook.
		{Title: "Umberto Eco - Il nome della rosa [LIT ITA] TNT Village", InfoHash: "book", Size: 0, Seeders: 3, Categories: []int{7000, 7020}},
		{Title: "Umberto Eco - Il nome della rosa [LIT ITA] TNT Village", InfoHash: "book2", Size: 2 << 20, Seeders: 3},
		// Source and resolution written together.
		{Title: "The Name of the Rose (1986) [BDRip720p.Ita Eng][Nautilus-BT]", InfoHash: "n", Size: 4 * gb, Seeders: 2, Categories: []int{2000, 100002}},
		{Title: "Il Nome Della Rosa (1986) [BDRip720p Ita-Eng] by Pitt@Sk8.mkv", InfoHash: "p", Size: 4 * gb, Seeders: 6},
	}
	r := search.Evaluate(rels, []string{"Il nome della rosa", "The Name of the Rose"}, "en", indexer.Query{Year: 1986}, p, search.Options{})
	reasons := map[string]string{}
	for _, u := range r.Unmatched {
		reasons[u.InfoHash] = u.Reason
	}
	want := map[string]string{
		"e34":   "categoria 5000 (TV), si cerca un film",
		"e8":    "è una puntata di una serie (episodi 8), si cerca un film",
		"book":  "categoria 7000 (libri), si cerca un film",
		"book2": "dimensione 2 MiB, sotto i 50 MiB",
	}
	for id, w := range want {
		if reasons[id] != w {
			t.Errorf("%s: reason %q, want %q", id, reasons[id], w)
		}
	}
	if len(r.Decisions) != 2 {
		t.Fatalf("decisions = %+v", r.Decisions)
	}
	for _, d := range r.Decisions {
		if !d.Accepted() || d.Quality != "Bluray-720p" || d.Score != 100 {
			t.Errorf("%s: accepted %v, quality %s, score %d", d.Name, d.Accepted(), d.Quality, d.Score)
		}
	}

	// Without categories, the episodes are still left out by their numbering.
	r = search.Evaluate([]indexer.Release{{Title: rels[0].Title, InfoHash: "e34", Size: 3 * gb}}, []string{"Il nome della rosa"}, "en", indexer.Query{Year: 1986}, p, search.Options{NoYear: config.NoYearTrue})
	if len(r.Unmatched) != 1 || r.Unmatched[0].Reason != "è una puntata di una serie (episodi 3, 4), si cerca un film" {
		t.Errorf("search.Unmatched = %+v", r.Unmatched)
	}
}

func TestCategoryMismatch(t *testing.T) {
	tests := []struct {
		cats []int
		tv   bool
		want string
	}{
		{nil, false, ""},
		{[]int{100045}, false, ""}, // only tracker-specific: unknown, kept
		{[]int{2040, 100045}, false, ""},
		{[]int{3030}, false, "categoria 3030 (audio), si cerca un film"},
		{[]int{5040}, false, "categoria 5040 (TV), si cerca un film"},
		{[]int{5040}, true, ""},
		{[]int{2000}, true, "categoria 2000 (film), si cerca una serie"},
		{[]int{8000}, false, ""}, // "other": MagnetoDue files everything there
		{[]int{8010, 100001}, true, ""},
		{[]int{7020, 8000}, false, ""},
		{[]int{7020, 100001}, false, "categoria 7020 (libri), si cerca un film"},
	}
	for _, tt := range tests {
		if got := search.CategoryMismatch(tt.cats, tt.tv); got != tt.want {
			t.Errorf("search.CategoryMismatch(%v, %v) = %q, want %q", tt.cats, tt.tv, got, tt.want)
		}
	}
}

// Real names of the same search that the filters used to drop.
func TestFiltersKeepGoodReleases(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowSD = true
	const gb = 1 << 30
	names := []string{"Il nome della rosa", "The Name of the Rose"}
	keep := []indexer.Release{
		// The searched name appears inside a longer name.
		{InfoHash: "loose1", Size: 15 * gb, Categories: []int{2000},
			Title: "Il Nome della Rosa The Name of The Rose Annaud 1986 French Remaster Ita Audio Fixed BDRip 1080p x264 ITA AC3 2.0 ENG 5 1 AAC VL from DTSMA SubITA SubLAT SubENG-mkv"},
		{InfoHash: "loose2", Size: 6 * gb, Categories: []int{2000},
			Title: "Der Name Der Rose 1986 1080p ENG ITA MultiSub x265 BluRay Il Nome Della Rosa The Name Of The-Rose"},
		{InfoHash: "loose3", Size: 4 * gb,
			Title: "The Name of the Rose   Il Nome Della Rosa (1986).720p.H264.italian.english.Ac3.sub.ita.eng-MONCrew"},
		// Category 8000 (other): MagnetoDue.
		{InfoHash: "other1", Size: 15 * gb, Categories: []int{8000},
			Title: "Il Nome della Rosa (The Name of The Rose) (Annaud, 1986) (French Remaster) (Ita Audio Fixed) (BDRip - 1080p x264 - ITA AC3 2.0 ENG 5.1 AAC VL from DTSMA - SubITA SubLAT SubENG).mkv"},
		{InfoHash: "other2", Size: 12 * gb, Categories: []int{8000},
			Title: "Il Nome della Rosa (Annaud,1986) (French Remaster) - (BDRip 1080p - Ita 2.0 Eng Aac 2.0 from DTSHD - SubIta SubEng).mkv"},
		// No year, exact title, 8 GiB: kept with ALLOW_NO_YEAR=exact.
		{InfoHash: "noyear", Size: 8 * gb,
			Title: "The Name of the Rose [BDRip-1080p-Mkv-Ita/Eng/Esp-Ac3-MultiSub]["},
	}
	drop := map[string]indexer.Release{
		"episodi 3, 4": {InfoHash: "ep", Size: 3 * gb, Title: "Il nome della rosa - 03-04 - 1080p x264 - ITA-ENG AUDIO [BRSHNKV"},
		"anno mancante e dimensione 500 MiB sotto i 600 MiB": {InfoHash: "small", Size: 500 << 20,
			Title: "The Name of the Rose [BDRip-720p-Ita/Eng]"},
		`anno mancante e titolo letto "Der Name der Rose" non esatto`: {InfoHash: "looseNoYear", Size: 4 * gb,
			Title: "Der Name der Rose BDRip 1080p ITA ENG Il Nome Della Rosa"},
		"anno 2019, cercato 1986 (±1)": {InfoHash: "year", Size: 4 * gb, Title: "Il.Nome.Della.Rosa.2019.ITA.1080p.WEB-DL.x264-GRP"},
	}
	rels := slices.Clone(keep)
	for _, rel := range drop {
		rels = append(rels, rel)
	}

	r := search.Evaluate(rels, names, "en", indexer.Query{Year: 1986}, p, search.Options{})
	accepted := map[string]bool{}
	for _, d := range r.Decisions {
		if d.Accepted() {
			accepted[d.ID] = true
		} else {
			t.Errorf("%s rejected after the filters: %s", d.Name, d.RejectReason())
		}
	}
	for _, rel := range keep {
		if !accepted[rel.ID()] {
			t.Errorf("%s not accepted", rel.Title)
		}
	}
	reasons := map[string]string{}
	for _, u := range r.Unmatched {
		reasons[u.ID()] = u.Reason
	}
	for want, rel := range drop {
		if !strings.Contains(reasons[rel.ID()], want) {
			t.Errorf("%s: reason %q, want %q", rel.Title, reasons[rel.ID()], want)
		}
	}
	if r.Notes["noyear"] != "anno mancante, accettata per titolo esatto" {
		t.Errorf("no-year note = %q", r.Notes["noyear"])
	}
	if r.Notes["loose2"] != "nome cercato trovato dentro il nome, titolo letto non esatto" || r.Notes["other1"] != "" {
		t.Errorf("notes = %v", r.Notes)
	}

	// ALLOW_NO_YEAR=false drops the no-year release; true keeps it.
	for policy, kept := range map[string]bool{config.NoYearFalse: false, config.NoYearTrue: true} {
		r := search.Evaluate([]indexer.Release{keep[5]}, names, "en", indexer.Query{Year: 1986}, p, search.Options{NoYear: policy})
		if (len(r.Decisions) == 1) != kept {
			t.Errorf("ALLOW_NO_YEAR=%s: decisions %v, search.Unmatched %v", policy, r.Decisions, r.Unmatched)
		}
	}
}

func TestDecisionNoteOverLimit(t *testing.T) {
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	// 131 minutes: a 1080p HEVC release may take 7.1 GiB.
	d := p.RankTarget([]scoring.Candidate{{Name: "Heat.1995.ITA.1080p.BluRay.x265-GRP", Size: 14 << 30}}, scoring.Target{Minutes: 131})[0]
	want := "sopra il limite: 14.0 GiB contro 7.1 GiB (scelta solo se non resta nulla entro il limite)"
	if got := decisionNote(d); got != want {
		t.Errorf("note %q, want %q", got, want)
	}
}

func TestRemuxThresholdWithoutLimit(t *testing.T) {
	cfg := config.Config{AllowRemux: true, MaxRemuxGB: 0, AllowNoYear: config.NoYearExact}
	if got := thresholds(cfg, func(string) (string, bool) { return "", false }); !strings.Contains(got, "Remux ammessi: sì (default), senza tetto") {
		t.Errorf("thresholds = %q", got)
	}
}

package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

func TestRequestMissingID(t *testing.T) {
	t.Setenv("DATA_DIR", migratedDir(t))
	for _, args := range [][]string{{"show", "7"}, {"search", "7"}, {"import", "7"}, {"delete", "-db-only", "7"}} {
		var out, errOut bytes.Buffer
		err := runRequest(args, &out, &errOut)
		if err == nil || err.Error() != "nessuna richiesta con ID 7 (usa request list)" {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestRequestDeleteConfirm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	id := []string{"delete", "-db-only", "1"}
	if r.ID != 1 {
		t.Fatalf("request id = %d", r.ID)
	}

	old := stdin
	t.Cleanup(func() { stdin = old })
	for _, answer := range []string{"\n", "n\n", ""} {
		stdin = strings.NewReader(answer)
		var out bytes.Buffer
		if err := runRequest(id, &out, &out); err != nil {
			t.Fatalf("answer %q: %v", answer, err)
		}
		if !strings.Contains(out.String(), "Procedo? [s/N]") || !strings.Contains(out.String(), "Annullato") {
			t.Errorf("answer %q: output\n%s", answer, out.String())
		}
	}

	stdin = strings.NewReader("s\n")
	var out bytes.Buffer
	if err := runRequest(id, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Richiesta 1 eliminata") {
		t.Errorf("output:\n%s", out.String())
	}
	if err := runRequest([]string{"show", "1"}, &out, &out); err == nil || !strings.Contains(err.Error(), "nessuna richiesta con ID 1") {
		t.Errorf("show after delete: %v", err)
	}
	if err := runRequest([]string{"delete", "-yes", "-db-only", "1"}, &out, &out); err == nil {
		t.Error("deleting twice succeeded")
	}
}

func TestRequestShowDownloadsAndEvents(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	g, _ := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "a", InfoHash: "a", Title: "Rosa.1080p", Method: "torrent"})
	g.State, g.Progress, g.Note = store.GrabStalled, 0.42, "bloccato: fermo da 7 ore"
	st.UpdateGrab(ctx, g)
	st.AddEvent(ctx, store.Event{RequestID: r.ID, GrabID: g.ID, Kind: "stalled", Message: "download bloccato, resta in qBittorrent"})
	st.Close()

	var out bytes.Buffer
	if err := runRequest([]string{"show", "1"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"download: bloccato, 42%", "controllato il", "└ bloccato: fermo da 7 ore", "Eventi:", "download bloccato, resta in qBittorrent"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// fakeChernobylTMDB serves show 87108 with one season: following reads the
// show from TMDB (the seasons it lists are the ones the show has seen).
func fakeChernobylTMDB(t *testing.T) {
	t.Helper()
	tm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tv/87108") {
			w.Write([]byte(`{"id":87108,"name":"Chernobyl","status":"Ended","number_of_seasons":1,"seasons":[{"season_number":1,"air_date":"2019-05-06","episode_count":5}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(tm.Close)
	tmdbBaseURL = tm.URL
	t.Cleanup(func() { tmdbBaseURL = "" })
	t.Setenv("TMDB_READ_TOKEN", "SECRET-TOKEN")
}

func TestRequestFollow(t *testing.T) {
	fakeChernobylTMDB(t)
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runRequest(args, &out, &errOut)
		return out.String(), err
	}
	if out, err := run("quality", "1", "2160p"); err != nil || out != "Richiesta 1: qualità 2160p, dalle prossime ricerche\n" {
		t.Fatalf("quality: %q, %v", out, err)
	}
	if _, err := run("quality", "1", "720p"); err == nil {
		t.Error("quality 720p accepted")
	}
	if _, err := run("quality", "9", "auto"); err == nil || err.Error() != "nessuna richiesta con ID 9 (usa request list)" {
		t.Errorf("quality of no request: %v", err)
	}
	if out, err := run("follow", "1"); err != nil || !strings.Contains(out, "seguita") {
		t.Fatalf("follow: %q, %v", out, err)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "S01 richiesta, seguita") {
		t.Errorf("list: %q, %v", out, err)
	}
	if out, err := run("show", "1"); err != nil || !strings.Contains(out, "Seguita") {
		t.Errorf("show: %q, %v", out, err)
	}
	if out, err := run("unfollow", "1"); err != nil || !strings.Contains(out, "non più seguita") {
		t.Fatalf("unfollow: %q, %v", out, err)
	}
	if out, _ := run("list"); strings.Contains(out, "seguita") {
		t.Errorf("list after unfollow: %q", out)
	}
	if _, err := run("follow", "2"); err == nil || !strings.Contains(err.Error(), "solo le serie") {
		t.Errorf("follow movie err = %v", err)
	}
	if _, err := run("follow", "9"); err == nil || err.Error() != "nessuna richiesta con ID 9 (usa request list)" {
		t.Errorf("follow unknown err = %v", err)
	}
}

func TestRequestShowCompletedAndAutomaticSearch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	st.SetMeta(ctx, r.ID, "Ended", time.Time{}, now)
	m, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	if err := st.SaveSchedule(ctx, store.Schedule{RequestID: m.ID, AnchorAt: now, LastAt: now, NextAt: now.Add(30 * time.Minute), Attempts: 3, Failures: 11,
		LastResult: "refused", LastNote: "invio a qBittorrent non riuscito: down"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSchedule(ctx, store.Schedule{RequestID: r.ID, Season: 1, Episode: 1, AnchorAt: now, NextAt: now, State: store.ScheduleSuspended, LastNote: "ricerca automatica sospesa"}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	run := func(args ...string) string {
		var out, errOut bytes.Buffer
		if err := runRequest(args, &out, &errOut); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, errOut.String())
		}
		return out.String()
	}
	if out := run("list"); strings.Contains(out, "completata") || strings.Contains(out, "ricerca conclusa") {
		t.Errorf("list before the search is over:\n%s", out)
	}
	if out := run("show", "1"); !strings.Contains(out, "Stato su TMDB: Ended") || !strings.Contains(out, "S01E01: sospesa") || !strings.Contains(out, "ricerca automatica sospesa") {
		t.Errorf("show:\n%s", out)
	}

	// The search is over (nothing left to look for): not "completata" yet.
	st, _ = store.Open(filepath.Join(dir, "eminenza.db"))
	st.SetCompleted(ctx, r.ID, now)
	st.Close()
	out := run("list")
	if !strings.Contains(out, "RICERCA") || !strings.Contains(out, "DOWNLOAD") || !strings.Contains(out, "ricerca conclusa") || strings.Contains(out, "completata") {
		t.Errorf("list, search over and no download:\n%s", out)
	}
	if !regexp.MustCompile(`ricerca conclusa +nessun download`).MatchString(out) {
		t.Errorf("list columns:\n%s", out)
	}
	if out := run("show", "1"); !strings.Contains(out, "Ricerca conclusa il") || strings.Contains(out, "Completata") || strings.Contains(out, "Completata il") || !strings.Contains(out, "Download: nessuno") {
		t.Errorf("show, search over and no download:\n%s", out)
	}

	// With a download at 12%: two separate pieces of information.
	st, _ = store.Open(filepath.Join(dir, "eminenza.db"))
	g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: "pack", InfoHash: strings.Repeat("b", 40), Title: "Chernobyl.S01", Method: "magnet"})
	if err != nil {
		t.Fatal(err)
	}
	g.Progress = 0.12
	st.UpdateGrab(ctx, g)
	st.Close()
	if out := run("list"); !regexp.MustCompile(`ricerca conclusa +download 12%`).MatchString(out) || strings.Contains(out, "completata") {
		t.Errorf("list, download at 12%%:\n%s", out)
	}
	if out := run("show", "1"); !strings.Contains(out, "Download: 12%") || strings.Contains(out, "Completata:") {
		t.Errorf("show, download at 12%%:\n%s", out)
	}

	// Imported: now it is "completata".
	st, _ = store.Open(filepath.Join(dir, "eminenza.db"))
	g.State, g.Progress = store.GrabImported, 1
	st.UpdateGrab(ctx, g)
	st.Close()
	if out := run("list"); !regexp.MustCompile(`completata +importato`).MatchString(out) || strings.Contains(out, "ricerca conclusa") {
		t.Errorf("list, imported:\n%s", out)
	}
	if out := run("show", "1"); !strings.Contains(out, "Ricerca conclusa il") || !strings.Contains(out, "Completata: la ricerca è conclusa e tutti i download sono importati") || !strings.Contains(out, "Download: importato") {
		t.Errorf("show, imported:\n%s", out)
	}
	out = run("show", "2")
	for _, want := range []string{"Ricerca automatica:", "Film: attiva, 3 tentativi", "11 errori di fila", "ATTENZIONE: l'invio di questa voce è stato rifiutato 11 volte di fila"} {
		if !strings.Contains(out, want) {
			t.Errorf("show 2 lacks %q:\n%s", want, out)
		}
	}
}

// request show says how long a movie or the episodes of a show are, as the
// size limits will see it; "sconosciuta" only when nothing says, with the
// fallback in use.
func TestRequestShowRuntime(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	eps := func(runtimes ...int) []store.Episode {
		var out []store.Episode
		for i, m := range runtimes {
			out = append(out, store.Episode{Episode: i + 1, AirDate: now, Runtime: m})
		}
		return out
	}
	add := func(kind string, tmdbID, runtime int, seasons ...[]store.Episode) int64 {
		var items []store.Item
		for i := range seasons {
			items = append(items, store.Item{Season: i + 1})
		}
		if kind == "movie" {
			items = []store.Item{{}}
		}
		r, _, err := st.AddRequest(ctx, store.Request{Kind: kind, TMDBID: tmdbID, Title: "Titolo", Runtime: runtime}, items)
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range seasons {
			if err := st.ReplaceSeason(ctx, r.ID, i+1, now, s, now); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID
	}
	cases := map[int64]string{
		// The usual length of each season, from the episodes table.
		add("tv", 1, 0, eps(50, 50, 45), eps(60, 60)): "durata episodi S01 50 min, S02 60 min",
		add("tv", 2, 0, eps(45, 45), eps(45, 0, 45)):  "durata episodi 45 min",
		// No length in the table: the one saved with the request.
		add("tv", 3, 42, eps(0, 0)): "durata episodi 42 min",
		add("tv", 4, 40):            "durata episodi 40 min",
		// Nothing at all: unknown, and the fallback that will be used.
		add("tv", 5, 0, eps(0, 0)): "durata episodi sconosciuta, uso il fallback di 50 minuti",
		add("tv", 6, 0):            "durata episodi sconosciuta, uso il fallback di 50 minuti",
		add("movie", 7, 131):       "durata 131 min",
		add("movie", 8, 0):         "durata sconosciuta, uso il fallback di 120 minuti",
	}
	st.Close()
	for id, want := range cases {
		var out, errOut bytes.Buffer
		if err := runRequest([]string{"show", strconv.FormatInt(id, 10)}, &out, &errOut); err != nil {
			t.Fatalf("show %d: %v", id, err)
		}
		if !strings.Contains(out.String(), ", "+want+"\n") {
			t.Errorf("request %d: want %q in\n%s", id, want, out.String())
		}
	}
}

// A movie is "completata" like a show: its search is over once a release is
// sent, and every download is imported. Before that it shows the state of
// the search.
func TestMovieListAndShowPhases(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	st.Close()

	run := func(args ...string) string {
		var out, errOut bytes.Buffer
		if err := runRequest(args, &out, &errOut); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, errOut.String())
		}
		return out.String()
	}
	update := func(f func(st *store.Store)) {
		st, err := store.Open(filepath.Join(dir, "eminenza.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		f(st)
	}
	listRow := func() string {
		for _, line := range strings.Split(run("list"), "\n") {
			if strings.Contains(line, "Il nome della rosa") {
				return line
			}
		}
		t.Fatal("movie not in the list")
		return ""
	}

	// Still looking, or nothing found: the state of the search, as before.
	if row := listRow(); !regexp.MustCompile(`richiesta +nessun download`).MatchString(row) {
		t.Errorf("requested: %q", row)
	}
	update(func(st *store.Store) { st.SetItem(ctx, m.ID, 0, 0, store.StateNotFound, "nessuna release accettata") })
	if row := listRow(); !regexp.MustCompile(`nessuna release +nessun download`).MatchString(row) || strings.Contains(row, "ricerca conclusa") {
		t.Errorf("not found: %q", row)
	}
	if out := run("show", "1"); strings.Contains(out, "Ricerca conclusa") || strings.Contains(out, "Completata") {
		t.Errorf("show, not found:\n%s", out)
	}

	// Sent, downloading: the search is over, the download is not.
	var g store.Grab
	update(func(st *store.Store) {
		st.SetItem(ctx, m.ID, 0, 0, store.StateSent, "")
		g, _ = st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: "x", InfoHash: strings.Repeat("a", 40), Title: "Il.Nome.Della.Rosa.1986", Method: "magnet"})
		g.Progress = 0.12
		st.UpdateGrab(ctx, g)
	})
	if row := listRow(); !regexp.MustCompile(`ricerca conclusa +download 12%`).MatchString(row) || strings.Contains(row, "completata") {
		t.Errorf("downloading: %q", row)
	}
	if out := run("show", "1"); !strings.Contains(out, "Ricerca conclusa il") || !strings.Contains(out, "release inviata") || strings.Contains(out, "Completata:") || !strings.Contains(out, "Download: 12%") {
		t.Errorf("show, downloading:\n%s", out)
	}

	// Imported: "completata".
	update(func(st *store.Store) {
		g.State, g.Progress = store.GrabImported, 1
		st.UpdateGrab(ctx, g)
	})
	if row := listRow(); !regexp.MustCompile(`completata +importato`).MatchString(row) {
		t.Errorf("imported: %q", row)
	}
	if out := run("show", "1"); !strings.Contains(out, "Completata: la ricerca è conclusa e tutti i download sono importati") || !strings.Contains(out, "Download: importato") {
		t.Errorf("show, imported:\n%s", out)
	}
}

// R20h: `request unfollow` settles the request at once, as «Non seguire più»
// in the web: a show whose backlog is sent is completed, not at the next
// round of the scheduler.
func TestRequestUnfollowClosesAtOnce(t *testing.T) {
	fakeChernobylTMDB(t)
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	air := time.Date(2019, 5, 6, 0, 0, 0, 0, time.UTC)
	if err := st.ReplaceSeason(ctx, r.ID, 1, air, []store.Episode{{RequestID: r.ID, Season: 1, Episode: 1, AirDate: air}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItem(ctx, r.ID, 1, 1, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMeta(ctx, r.ID, "Returning Series", time.Time{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	for _, args := range [][]string{{"follow", "1"}, {"unfollow", "1"}} {
		var out, errOut bytes.Buffer
		if err := runRequest(args, &out, &errOut); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	st, err = store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, _ := st.Request(ctx, r.ID); got.Followed || got.CompletedAt.IsZero() {
		t.Errorf("after unfollow: followed %v, completed at %v; want not followed and completed", got.Followed, got.CompletedAt)
	}
}

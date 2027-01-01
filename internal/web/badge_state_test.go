package web

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// requestsOfEveryKind makes requests in the states the badge has: asked,
// nothing suitable, downloading, queued, checking, downloaded, blocked,
// imported, import failed, vanished, refused, and shows partly imported.
func requestsOfEveryKind(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	n := 0
	mk := func(kind string, items []store.Item) store.Request {
		n++
		r, _, err := e.st.AddRequest(ctx, store.Request{Kind: kind, TMDBID: 1000 + n, Title: "Titolo " + strconv.Itoa(n), Year: 2000}, items)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	grab := func(r store.Request, c string, season int, st store.GrabState, p float64, note string) {
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: "rel-" + c, InfoHash: hash40(c), Title: "x", Method: "magnet", Season: season})
		if err != nil {
			t.Fatal(err)
		}
		g.State, g.Progress, g.Note = st, p, note
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetItem(ctx, r.ID, season, 0, store.StateSent, ""); err != nil {
			t.Fatal(err)
		}
	}
	movie := func() store.Request { return mk("movie", []store.Item{{}}) }
	mk("movie", []store.Item{{}}) // asked
	nf := movie()
	e.st.SetItem(ctx, nf.ID, 0, 0, store.StateNotFound, "")
	grab(movie(), "a", 0, store.GrabDownloading, .42, "")
	grab(movie(), "b", 0, store.GrabDownloading, .1, requests.QueuedNote)
	grab(movie(), "c", 0, store.GrabDownloading, .3, "")
	e.lister.torrents = append(e.lister.torrents, download.Torrent{Hash: hash40("c"), Checking: true, Progress: .3})
	grab(movie(), "d", 0, store.GrabCompleted, 1, "")
	grab(movie(), "e", 0, store.GrabStalled, .3, "")
	grab(movie(), "f", 0, store.GrabImported, 1, "")
	grab(movie(), "1", 0, store.GrabImportFailed, 1, "")
	grab(movie(), "2", 0, store.GrabMissing, .5, "")
	ref := movie()
	if err := e.st.SaveSchedule(ctx, store.Schedule{RequestID: ref.ID, State: store.ScheduleActive, LastResult: "refused"}); err != nil {
		t.Fatal(err)
	}
	// Shows partly imported: nothing happens, downloading, nothing suitable.
	p1 := mk("tv", []store.Item{{Season: 1}, {Season: 2}})
	grab(p1, "3", 1, store.GrabImported, 1, "")
	p2 := mk("tv", []store.Item{{Season: 1}, {Season: 2}})
	grab(p2, "4", 1, store.GrabImported, 1, "")
	grab(p2, "5", 2, store.GrabDownloading, .5, "")
	p3 := mk("tv", []store.Item{{Season: 1}, {Season: 2}})
	grab(p3, "6", 1, store.GrabImported, 1, "")
	e.st.SetItem(ctx, p3.ID, 2, 0, store.StateNotFound, "")
}

var (
	reCard       = regexp.MustCompile(`(?s)<article class="card req">.*?</article>`)
	rePill       = regexp.MustCompile(`<span class="badge b-([a-z_]+)" title="[^"]*">([^<]*)</span>`)
	reBadgeTitle = regexp.MustCompile(`<span class="badge [^"]*" title="([^"]*)">`)
	reCount      = regexp.MustCompile(`richieste\?filtro=([a-z-]+)"[^>]*>[^<]*<span class="count">(\d+)</span>`)
)

// shortOf is the rule of R17 written again on its own: the first part of the
// status, capitalised, without "parziale, "; a show partly imported where
// nothing happens says "Parziale".
func shortOf(status string) string {
	status, _, _ = strings.Cut(status, " · ")
	status = strings.ToLower(status[:1]) + status[1:]                                    // the capital of R18g
	status = regexp.MustCompile(`^(.*bloccata) al \d+%$`).ReplaceAllString(status, "$1") // the percentage of the bar, R18g
	rest, partial := strings.CutPrefix(status, "parziale, ")
	idle := strings.HasPrefix(rest, "in ricerca") || strings.HasPrefix(rest, "nessuna release adatta") || strings.HasPrefix(rest, "ricerca sospesa")
	if partial && idle {
		return "Parziale"
	}
	first, _, _ := strings.Cut(rest, ", ")
	switch {
	case first == "scaricato" || rest == "in importazione":
		first = "in importazione"
	case strings.HasPrefix(first, "nessuna release adatta"):
		first = "nessuna release"
	}
	return strings.ToUpper(first[:1]) + first[1:]
}

// On every card of the library the badge on the poster and its title, the
// whole status, come from the same state: the badge is its short form (R17, 30
// November).
func TestBadgeAndStatusOfACardAreTheSameState(t *testing.T) {
	e := newEnv(t)
	requestsOfEveryKind(t, e)
	cards := reCard.FindAllString(body(e.get("/richieste")), -1)
	if len(cards) < 14 {
		t.Fatalf("%d cards, want 14", len(cards))
	}
	seen := map[string]bool{}
	for _, c := range cards {
		b := rePill.FindStringSubmatch(c)
		s := reBadgeTitle.FindStringSubmatch(c)
		if b == nil || s == nil {
			t.Errorf("a card without badge or status:\n%s", c)
			continue
		}
		if want := shortOf(s[1]); b[2] != want {
			t.Errorf("status %q: badge %q, want %q", s[1], b[2], want)
		}
		// «Parziale» has the colour of «Nessuna release» when the rest has
		// nothing suitable, of «Parzialmente disponibile» otherwise (R17b).
		if b[2] == "Parziale" {
			want := "partial"
			if strings.Contains(s[1], "nessuna release adatta") {
				want = "not_found"
			}
			if b[1] != want {
				t.Errorf("status %q: badge «Parziale» with the colour %s, want %s", s[1], b[1], want)
			}
			seen["Parziale "+b[1]] = true
		}
		seen[b[2]] = true
	}
	for _, want := range []string{"Ricerca sospesa", "Nessuna release", "In download 42%", "In coda 10%", "In controllo", "In importazione", "Bloccata",
		"Disponibile", "Import non riuscito", "Torrent scomparso", "Invio rifiutato", "Parziale", "Parziale partial", "Parziale not_found", "In download 50%"} {
		if !seen[want] {
			t.Errorf("no card with the badge %q", want)
		}
	}
}

// The filters «Tutte / In corso / Completate / Problemi» and their counts are
// those of before R17: on the same data, the groups that view.StatusOf
// gives (a problem, done, in progress).
func TestFiltersCountAsBeforeTheBadgeOfTheStatus(t *testing.T) {
	e := newEnv(t)
	requestsOfEveryKind(t, e)
	ctx := context.Background()
	want := map[string]int{}
	rs, err := e.st.Requests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live := view.Live{OK: true, Torrents: e.lister.torrents}
	for _, r := range rs {
		items, _ := e.st.Items(ctx, r.ID)
		grabs, _ := e.st.Grabs(ctx, r.ID)
		grabs = live.Overlay(grabs)
		scheds, _ := e.st.Schedules(ctx, r.ID)
		concluded, imported := requests.SearchConcluded(r, items), requests.AllImported(grabs)
		b := view.StatusOf(r, items, grabs, concluded, imported, scheds, false)
		want["tutte"]++
		switch {
		case b.Problem:
			want["problemi"]++
		case concluded && imported:
			want["completate"]++
		default:
			want["in-corso"]++
		}
	}
	got := map[string]int{}
	for _, m := range reCount.FindAllStringSubmatch(body(e.get("/richieste")), -1) {
		got[m[1]], _ = strconv.Atoi(m[2])
	}
	for _, k := range []string{"tutte", "in-corso", "completate", "problemi"} {
		if got[k] != want[k] {
			t.Errorf("filter %s: %d, want %d as before", k, got[k], want[k])
		}
	}
	if want["problemi"] == 0 || want["completate"] == 0 || want["in-corso"] == 0 {
		t.Errorf("the data do not reach every group: %v", want)
	}
}

// A card «Parziale» with the colour of «Nessuna release» (a show partly
// imported, the rest with nothing suitable) is among the «Problemi», as
// before R17b; one with the colour of «Parzialmente disponibile» is not.
func TestPartlyWithNothingSuitableIsAProblem(t *testing.T) {
	e := newEnv(t)
	requestsOfEveryKind(t, e)
	titles := func(page string, key string) []string {
		var out []string
		for _, c := range reCard.FindAllString(page, -1) {
			b := rePill.FindStringSubmatch(c)
			if b != nil && b[2] == "Parziale" && b[1] == key {
				out = append(out, regexp.MustCompile(`<span class="name">([^<]*)</span>`).FindStringSubmatch(c)[1])
			}
		}
		return out
	}
	all := body(e.get("/richieste"))
	problems := body(e.get("/richieste?filtro=problemi"))
	notFound, partial := titles(all, "not_found"), titles(all, "partial")
	if len(notFound) == 0 || len(partial) == 0 {
		t.Fatalf("cards «Parziale»: %v with the colour of «Nessuna release», %v of «Parzialmente disponibile»; want some of each", notFound, partial)
	}
	if got := titles(problems, "not_found"); strings.Join(got, ",") != strings.Join(notFound, ",") {
		t.Errorf("among the problems %v, want %v", got, notFound)
	}
	if got := titles(problems, "partial"); len(got) > 0 {
		t.Errorf("«Parziale» without a problem among the problems: %v", got)
	}
}

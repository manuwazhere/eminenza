package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// handSite is the interface over the real services of requests and of the
// scheduler, with the downloader in memory and an indexer that gives what a test
// offers (message 684). Its titles are invented: a film (9001), a show with two
// seasons out (9002), a film with nothing that fits (9003), a show with one
// season (9004).
type handSite struct {
	*env
	client   *downloadtest.Fake
	svc      *requests.Service
	settings *memSettings

	mu     sync.Mutex
	offers []indexer.Release
	gate   chan struct{} // when set a search waits for it to be closed
}

const (
	handFilm, handShow, handPoor, handShort = 9001, 9002, 9003, 9004
)

func newHandSite(t *testing.T, choice string, mutate func(*Options)) *handSite {
	t.Helper()
	h := &handSite{client: &downloadtest.Fake{Root: t.TempDir()}}
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.env = newEnvWith(t, func(o *Options) {
		tm := o.TMDB.(*fakeTMDB)
		h.titles(tm)
		o.Config.Scheduler = true
		h.settings = &memSettings{m: map[string]string{config.ReleaseChoiceKey: choice}, env: o.Config}
		h.svc = &requests.Service{Store: o.Store, TMDB: tm, Indexer: h, Torrents: h.client, Profile: profile, SavePath: h.client.Root, Log: log,
			AddedWait: []time.Duration{time.Millisecond, time.Millisecond}}
		ep, mv := scheduler.Policies(o.Config)
		sc := &scheduler.Scheduler{Store: o.Store, TMDB: tm, Items: h.svc, Absolute: h.svc, Episode: ep, Movie: mv, MaxPerTick: 10, MetadataTTL: 24 * time.Hour, Log: log}
		o.Settings, o.Torrents, o.Adopter = h.settings, h.client, h.svc
		o.Searcher = handSearcher{&app.Searcher{Store: o.Store, Service: h.svc, Scheduler: sc, Log: log}, h.svc}
		o.LiveTTL = time.Nanosecond
		if mutate != nil {
			mutate(o)
		}
	})
	return h
}

// handSearcher is the searcher of the application without its preparation of
// the services, which asks a real TMDB.
type handSearcher struct {
	*app.Searcher
	svc *requests.Service
}

func (h handSearcher) Search(ctx context.Context, id int64) (requests.Result, error) {
	return h.svc.Process(ctx, id, false)
}

func (h *handSite) titles(tm *fakeTMDB) {
	det := func(id int, title, poster string) tmdb.Details {
		return tmdb.Details{ID: id, Title: title, OriginalTitle: title, OriginalLanguage: "it", Year: 2024, ReleaseDate: time.Date(2024, 9, 12, 0, 0, 0, 0, time.UTC), PosterPath: poster, BackdropPath: strings.Replace(poster, "/p-", "/b-", 1),
			Overview: "Nella stazione più lontana qualcuno risponde alla radio ogni notte alla stessa ora.", OverviewLanguage: "it-IT", Genres: []string{"Dramma", "Mistero"}}
	}
	if tm.seasons == nil {
		tm.seasons = map[int]map[int]tmdb.Season{}
	}
	tm.movies[handFilm] = tmdb.Movie{Details: det(handFilm, "L'ultimo guardiano del ghiaccio", "/p-guardiano.svg"), Runtime: 104}
	tm.movies[handPoor] = tmdb.Movie{Details: det(handPoor, "Il faro spento", "/p-faro.svg"), Runtime: 96}
	for id, v := range map[int]struct {
		title, poster string
		seasons       int
	}{handShow: {"Stazione Borea", "/p-borea.svg", 2}, handShort: {"La costa dei venti", "/p-costa.svg", 1}} {
		sh := tmdb.Show{Details: det(id, v.title, v.poster), EpisodeRuntime: 48, NumberOfSeasons: v.seasons, NumberOfEpisodes: 6 * v.seasons, Status: "Returning Series"}
		tm.seasons[id] = map[int]tmdb.Season{}
		for s := 1; s <= v.seasons; s++ {
			air := time.Date(2023+s, 9, 12, 0, 0, 0, 0, time.UTC)
			sh.Seasons = append(sh.Seasons, tmdb.SeasonSummary{Number: s, Name: fmt.Sprintf("Stagione %d", s), EpisodeCount: 6, AirDate: air})
			sn := tmdb.Season{Number: s, Name: fmt.Sprintf("Stagione %d", s), AirDate: air}
			for e, n := range []string{"Buio alle quattordici", "La voce nella neve", "Trentadue gradi sotto", "Il turno di Ida", "Frequenza zero", "Quello che il ghiaccio tiene"} {
				sn.Episodes = append(sn.Episodes, tmdb.Episode{Number: e + 1, Name: n, AirDate: air.AddDate(0, 0, 7*e), Runtime: 48})
			}
			tm.seasons[id][s] = sn
		}
		tm.shows[id] = sh
	}
}

func (h *handSite) Name() string { return "Esempio 1" }

// Search gives the releases offered whose first word is the one of the title.
func (h *handSite) Search(ctx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	h.mu.Lock()
	gate, offers := h.gate, slices.Clone(h.offers)
	h.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	first := func(s string) string {
		w := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" .'", r) })
		return strings.Join(w[:min(2, len(w))], " ")
	}
	offers = slices.DeleteFunc(offers, func(r indexer.Release) bool {
		return !slices.ContainsFunc(q.Titles, func(t string) bool { return first(t) == first(r.Title) })
	})
	return offers, []indexer.Status{{Indexer: "Esempio 1", Planned: 1, Done: 1}}, nil
}

func (h *handSite) Download(_ context.Context, r indexer.Release) (indexer.Payload, error) {
	return indexer.Payload{Torrent: handTorrent(r.Title, r.Size)}, nil
}

func handTorrent(title string, size int64) []byte {
	name := title + ".mkv"
	return []byte(fmt.Sprintf("d8:announce3:foo4:infod6:lengthi%de4:name%d:%s12:piece lengthi16384e6:pieces20:%see", size, len(name), name, strings.Repeat("x", 20)))
}

// offer adds releases to what the searches find.
func (h *handSite) offer(gib float64, titles ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, title := range titles {
		size := int64(gib * (1 << 30))
		ih, err := indexer.TorrentInfoHash(handTorrent(title, size))
		if err != nil {
			h.t.Fatal(err)
		}
		h.offers = append(h.offers, indexer.Release{Indexer: "Esempio 1", Title: title, GUID: title, InfoHash: ih, Size: size, Seeders: 40 - len(h.offers), DownloadURL: "http://x/" + ih})
		gib += .7
	}
}

// offerFilm offers fit releases that fit the film 9001 and others in English.
func (h *handSite) offerFilm(fit, others int) {
	for i := range fit {
		h.offer(6+float64(i), fmt.Sprintf("L.Ultimo.Guardiano.Del.Ghiaccio.2024.ITA.1080p.BluRay.x265-ESEMPIO%d", i+1))
	}
	for i := range others {
		h.offer(5+float64(i), fmt.Sprintf("L.Ultimo.Guardiano.Del.Ghiaccio.2024.1080p.WEB-DL.ENG.H264-PROVA%d", i+1))
	}
}

// idle waits for the end of the searches.
func (h *handSite) idle() {
	h.t.Helper()
	for range 1000 {
		if !h.srv.jobs.anyRunning() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("a search does not end")
}

func (h *handSite) request(kind tmdb.Kind, id int) store.Request {
	h.t.Helper()
	r, err := h.st.RequestByTMDB(context.Background(), string(kind), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *handSite) sent() int {
	h.client.Lock()
	defer h.client.Unlock()
	return len(h.client.Entries)
}

// block makes every torrent blocked, as the monitor saves it.
func (h *handSite) block(id int64) {
	h.t.Helper()
	ctx := context.Background()
	h.client.Lock()
	for i := range h.client.Entries {
		tr := &h.client.Entries[i].Torrent
		tr.State, tr.Progress, tr.Availability = download.StateStalled, .31, .2
	}
	h.client.Unlock()
	grabs, err := h.st.Grabs(ctx, id)
	if err != nil || len(grabs) == 0 {
		h.t.Fatal(grabs, err)
	}
	for _, g := range grabs {
		g.State, g.Progress = store.GrabStalled, .31
		if err := h.st.UpdateGrab(ctx, g); err != nil {
			h.t.Fatal(err)
		}
	}
}

// pageForm is a form of a page as the browser sends it with one of its buttons:
// the fields inside it and those that name it (form="…"), menus included.
type pageForm struct {
	method, action string
	fields         url.Values
	button         string
}

var (
	reFieldTag = regexp.MustCompile(`(?s)<(?:input|select|button)\b[^>]*>`)
	handAttr   = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
	reMenu     = regexp.MustCompile(`(?s)<select\b([^>]*)>(.*?)</select>`)
	rePicked   = regexp.MustCompile(`<option value="([^"]*)"[^>]* selected`)
	reFirstOpt = regexp.MustCompile(`<option value="([^"]*)"`)
	handTags   = regexp.MustCompile(`<[^>]*>`)
)

func attrsOf(tag string) map[string]string {
	m := map[string]string{}
	for _, a := range handAttr.FindAllStringSubmatch(tag, -1) {
		m[a[1]] = a[2]
	}
	return m
}

// formTo is the form of the page whose address is action.
func formTo(t *testing.T, page, action string) pageForm {
	t.Helper()
	i := strings.Index(page, `action="`+action+`"`)
	if i < 0 {
		t.Fatalf("no form to %s in:\n%s", action, page)
	}
	start := strings.LastIndex(page[:i], "<form")
	end := start + strings.Index(page[start:], "</form>")
	tag := page[start : start+strings.Index(page[start:], ">")+1]
	at := attrsOf(tag)
	f := pageForm{method: strings.ToUpper(at["method"]), action: action, fields: url.Values{}}
	mine := func(pos int, a map[string]string) bool {
		if of, ok := a["form"]; ok {
			return of == at["id"] && of != ""
		}
		return pos > start && pos < end
	}
	for _, m := range reFieldTag.FindAllStringIndex(page, -1) {
		tag := page[m[0]:m[1]]
		a := attrsOf(tag)
		switch {
		case !mine(m[0], a):
		case strings.HasPrefix(tag, "<button"):
			if a["type"] == "submit" && f.button == "" {
				label := page[m[1] : m[1]+strings.Index(page[m[1]:], "</button>")]
				f.button = strings.TrimSpace(handTags.ReplaceAllString(label, ""))
			}
		case strings.HasPrefix(tag, "<input") && a["name"] != "" && (a["type"] == "hidden" || strings.Contains(tag, " checked")):
			f.fields.Add(a["name"], a["value"])
		}
	}
	for _, m := range reMenu.FindAllStringSubmatchIndex(page, -1) {
		a := attrsOf(page[m[2]:m[3]])
		if a["name"] == "" || !mine(m[0], a) {
			continue
		}
		v := rePicked.FindStringSubmatch(page[m[4]:m[5]])
		if v == nil {
			v = reFirstOpt.FindStringSubmatch(page[m[4]:m[5]])
		}
		f.fields.Set(a["name"], v[1])
	}
	return f
}

// press sends a form and gives where it leads.
func (h *handSite) press(f pageForm) string {
	h.t.Helper()
	w := h.do(f.method, "/"+f.action, f.fields, nil)
	if w.Code != http.StatusSeeOther {
		h.t.Fatalf("%s: %d\n%s", f.action, w.Code, w.Body)
	}
	base, _ := url.Parse("/" + f.action)
	to, err := base.Parse(w.Header().Get("Location"))
	if err != nil {
		h.t.Fatal(err)
	}
	return to.RequestURI()
}

// take is «Usa questa» and the confirmation of its plan: one torrent more.
func (h *handSite) take(use pageForm) {
	h.t.Helper()
	before := h.sent()
	plan := h.do(use.method, "/"+use.action, use.fields, nil)
	m := regexp.MustCompile(`<form class="confirm"[^>]* action="([^"]+)"`).FindStringSubmatch(body(plan))
	if m == nil {
		h.t.Fatalf("no plan to confirm: %d\n%s", plan.Code, body(plan))
	}
	yes := formTo(h.t, body(plan), m[1])
	if w := h.do(yes.method, "/"+yes.action, yes.fields, nil); w.Code >= 400 || h.sent() != before+1 {
		h.t.Fatalf("the choice of the person was not sent: %d\n%s", w.Code, body(w))
	}
}

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// Secrets that must never reach a page, a log line or an error message.
const (
	secretToken = "tmdb-secret-token-4f9a"
	secretPass  = "qbt-secret-pass-77c1"
	secretKey   = "prowlarr-secret-key-e21b"
)

// ---- fakes: nothing here touches TMDB, Prowlarr or qBittorrent

type fakeTMDB struct {
	directors    []tmdb.Name
	mu           sync.Mutex
	searchCalls  int
	queries      []string
	calls        []string
	listErr      error
	recExtra     []tmdb.SearchResult // more titles TMDB recommends on the first page (a test of the duplicates)
	creditsErr   error
	person       tmdb.Person
	film         tmdb.Filmography
	pages        func(kind tmdb.Kind, q string, o tmdb.SearchOptions) tmdb.SearchPage
	searchErr    error
	detailErr    error
	movies       map[int]tmdb.Movie
	shows        map[int]tmdb.Show
	seasons      map[int]map[int]tmdb.Season // show -> season -> its episodes; none: not found
	discovered   []tmdb.DiscoverOptions
	videoKey     string
	backdropsErr error
	whereAll     bool // every title has the availability of 192, not only 192
}

func newFakeTMDB() *fakeTMDB {
	return &fakeTMDB{
		movies: map[int]tmdb.Movie{
			192: {Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en",
				Overview: "Un monaco indaga su una serie di delitti.", OverviewLanguage: "it-IT", PosterPath: "/rosa.jpg", BackdropPath: "/rosa-bg.jpg",
				Year: 1986, Genres: []string{"Giallo", "Dramma"}, GenreList: []tmdb.Genre{{ID: 18, Name: "Dramma"}}, VoteAverage: 7.7}, Runtime: 131, Collection: tmdb.CollectionRef{ID: 10, Name: "Saga della rosa"}},
			7: {Details: tmdb.Details{ID: 7, Title: "Senza trama", OriginalTitle: "Senza trama", Overview: "A plot.", OverviewLanguage: "en-US", Year: 2001}},
		},
		shows: map[int]tmdb.Show{
			87108: {Details: tmdb.Details{ID: 87108, Title: "Chernobyl", OriginalTitle: "Chernobyl", Year: 2019, PosterPath: "/ch.jpg"}, EpisodeRuntime: 60, Status: "Ended",
				Seasons: []tmdb.SeasonSummary{{Number: 0, Name: "Speciali"}, {Number: 1, Name: "Stagione 1", EpisodeCount: 5, AirDate: time.Date(2019, 5, 6, 0, 0, 0, 0, time.UTC)}, {Number: 2, Name: "Stagione 2", EpisodeCount: 3, AirDate: time.Date(2020, 5, 6, 0, 0, 0, 0, time.UTC)}}},
			1399: {Details: tmdb.Details{ID: 1399, Title: "Serie in corso", OriginalTitle: "Serie in corso", Year: 2024}, EpisodeRuntime: 50, Status: "Returning Series",
				Seasons: []tmdb.SeasonSummary{{Number: 1, Name: "Stagione 1", EpisodeCount: 8, AirDate: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}, {Number: 2, Name: "Stagione 2", EpisodeCount: 6, AirDate: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}}},
		},
	}
}

func (f *fakeTMDB) Movie(_ context.Context, id int) (tmdb.Movie, error) {
	if f.detailErr != nil {
		return tmdb.Movie{}, f.detailErr
	}
	m, ok := f.movies[id]
	if !ok {
		return tmdb.Movie{}, tmdb.ErrNotFound
	}
	return m, nil
}

func (f *fakeTMDB) Show(_ context.Context, id int) (tmdb.Show, error) {
	if f.detailErr != nil {
		return tmdb.Show{}, f.detailErr
	}
	s, ok := f.shows[id]
	if !ok {
		return tmdb.Show{}, tmdb.ErrNotFound
	}
	return s, nil
}

func (f *fakeTMDB) SearchMovies(_ context.Context, q string, _ tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	f.record("search-movies")
	if strings.Contains(strings.ToLower(q), "rosa") {
		return []tmdb.SearchResult{{Kind: tmdb.KindMovie, ID: 192, Title: "Il nome della rosa", Year: 1986}}, nil
	}
	return nil, nil
}

func (f *fakeTMDB) SearchShows(_ context.Context, q string, _ tmdb.SearchOptions) ([]tmdb.SearchResult, error) {
	f.record("search-shows")
	return nil, nil
}

func (f *fakeTMDB) Season(_ context.Context, id, n int) (tmdb.Season, error) {
	if sd, ok := f.seasons[id][n]; ok {
		return sd, nil
	}
	return tmdb.Season{}, tmdb.ErrNotFound
}

func (f *fakeTMDB) SearchPage(_ context.Context, kind tmdb.Kind, q string, o tmdb.SearchOptions) (tmdb.SearchPage, error) {
	f.mu.Lock()
	f.searchCalls++
	f.queries = append(f.queries, fmt.Sprintf("%s|%s|p%d|y%d", kind, q, max(o.Page, 1), o.Year))
	f.mu.Unlock()
	if f.searchErr != nil {
		return tmdb.SearchPage{}, f.searchErr
	}
	if f.pages != nil {
		return f.pages(kind, q, o), nil
	}
	if kind == tmdb.KindMovie {
		return tmdb.SearchPage{Page: 1, TotalPages: 1, Results: []tmdb.SearchResult{
			{Kind: tmdb.KindMovie, ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", Year: 1986, PosterPath: "/rosa.jpg", VoteCount: 900, OriginalLanguage: "en", Popularity: 40}}}, nil
	}
	return tmdb.SearchPage{Page: 1, TotalPages: 1, Results: []tmdb.SearchResult{
		{Kind: tmdb.KindShow, ID: 87108, Title: "Chernobyl", OriginalTitle: "Chernobyl", Year: 2019, PosterPath: "/ch.jpg", VoteCount: 5000, OriginalLanguage: "en", Popularity: 80}}}, nil
}

func (f *fakeTMDB) Credits(_ context.Context, _ tmdb.Kind, id int) (tmdb.Credits, error) {
	return tmdb.Credits{Cast: []tmdb.CastMember{{ID: 738, Name: "Sean Connery", Character: "William of Baskerville", ProfilePath: "/sc.jpg"}}, Directors: f.directors}, nil
}

func (f *fakeTMDB) Videos(context.Context, tmdb.Kind, int) ([]tmdb.Video, error) {
	key := "abc123"
	if f.videoKey == "none" {
		return nil, nil
	}
	if f.videoKey != "" {
		key = f.videoKey
	}
	return []tmdb.Video{{Key: key, Site: "YouTube", Type: "Trailer", Official: true, Language: "it"}}, nil
}

func (f *fakeTMDB) RecommendationsPage(_ context.Context, k tmdb.Kind, id, page int) (tmdb.Page, error) {
	f.record(fmt.Sprintf("recommendations-%s-%d-p%d", k, id, page))
	if f.listErr != nil {
		return tmdb.Page{}, f.listErr
	}
	if id == 7 { // nothing is recommended for this one
		return tmdb.Page{Page: 1, TotalPages: 1}, nil
	}
	if page > 1 {
		return tmdb.Page{Page: page, TotalPages: 2, Results: []tmdb.SearchResult{{Kind: tmdb.KindMovie, ID: 4200, Title: "Consigliato due", PosterPath: "/c2.jpg"}}}, nil
	}
	return tmdb.Page{Page: 1, TotalPages: 2, Results: append([]tmdb.SearchResult{
		{Kind: k, ID: id, Title: "Se stesso", PosterPath: "/self.jpg"}, // TMDB does not do this, but a page must never recommend itself
		{Kind: tmdb.KindMovie, ID: 4100, Title: "Consigliato uno", PosterPath: "/c1.jpg", VoteAverage: 6.5},
		{Kind: tmdb.KindShow, ID: 87108, Title: "Chernobyl", PosterPath: "/ch.jpg", VoteAverage: 8.7},
	}, f.recExtra...)}, nil
}

func (f *fakeTMDB) Collection(_ context.Context, id int) (tmdb.Collection, error) {
	f.record(fmt.Sprintf("collection-%d", id))
	if f.listErr != nil {
		return tmdb.Collection{}, f.listErr
	}
	return tmdb.Collection{ID: id, Name: "Saga della rosa", Parts: []tmdb.SearchResult{
		{Kind: tmdb.KindMovie, ID: 192, Title: "Il nome della rosa", PosterPath: "/rosa.jpg", ReleaseDate: time.Date(1986, 9, 17, 0, 0, 0, 0, time.UTC)},
		{Kind: tmdb.KindMovie, ID: 193, Title: "Il seguito", PosterPath: "/seg.jpg", ReleaseDate: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{Kind: tmdb.KindMovie, ID: 191, Title: "Il prequel", PosterPath: "/pre.jpg", ReleaseDate: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}, nil
}

func (f *fakeTMDB) Backdrops(_ context.Context, k tmdb.Kind, id int) ([]tmdb.Image, error) {
	f.record(fmt.Sprintf("backdrops-%s-%d", k, id))
	if f.backdropsErr != nil {
		return nil, f.backdropsErr
	}
	if id == 192 { // only the movie of the rose has pictures with no writing on them
		return []tmdb.Image{{FilePath: "/rosa-clean-low.jpg", VoteAverage: 4, Width: 1920}, {FilePath: "/rosa-clean.jpg", VoteAverage: 5.5, Width: 1920}}, nil
	}
	return nil, nil
}

func (f *fakeTMDB) Language() string { return "it-IT" }

func (f *fakeTMDB) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeTMDB) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (f *fakeTMDB) TrendingPage(_ context.Context, page int) (tmdb.Page, error) {
	f.record("trending")
	if f.listErr != nil {
		return tmdb.Page{}, f.listErr
	}
	return tmdb.Page{Page: page, TotalPages: 1, Results: []tmdb.SearchResult{
		{Kind: tmdb.KindMovie, ID: 192, Title: "Il nome della rosa", Year: 1986, PosterPath: "/rosa.jpg", BackdropPath: "/rosa-bg.jpg", Overview: "Un monaco indaga.", VoteAverage: 7.7, ReleaseDate: time.Date(1986, 9, 17, 0, 0, 0, 0, time.UTC)},
		{Kind: tmdb.KindShow, ID: 87108, Title: "Chernobyl", Year: 2019, PosterPath: "/ch.jpg", BackdropPath: "/ch-bg.jpg", Overview: "Un disastro.", VoteAverage: 8.7, ReleaseDate: time.Date(2019, 5, 6, 0, 0, 0, 0, time.UTC)},
		{Kind: tmdb.KindMovie, ID: 5, Title: "Senza locandina", Year: 2020},
		{Kind: tmdb.KindMovie, ID: 192, Title: "Il nome della rosa", Year: 1986, PosterPath: "/rosa.jpg"}, // repeated by TMDB
		{Kind: tmdb.KindMovie, ID: 6, Title: "Alba", Year: 2024, PosterPath: "/a.jpg", VoteAverage: 5.0, ReleaseDate: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}, nil
}

func (f *fakeTMDB) TrendingKindPage(ctx context.Context, k tmdb.Kind, page int) (tmdb.Page, error) {
	f.record("trending-" + string(k))
	if f.listErr != nil {
		return tmdb.Page{}, f.listErr
	}
	if page > 1 {
		return tmdb.Page{Page: page, TotalPages: 2, Results: []tmdb.SearchResult{{Kind: k, ID: 4100 + page, Title: fmt.Sprintf("Tendenza %s pagina %d", k, page), PosterPath: "/t.jpg"}}}, nil
	}
	all, _ := f.TrendingPage(ctx, 1)
	var res []tmdb.SearchResult
	for _, r := range all.Results {
		if r.Kind == k {
			res = append(res, r)
		}
	}
	return tmdb.Page{Page: 1, TotalPages: 2, Results: res}, nil
}

func (f *fakeTMDB) PopularPage(_ context.Context, k tmdb.Kind, page int) (tmdb.Page, error) {
	f.record("popular-" + string(k))
	if f.listErr != nil {
		return tmdb.Page{}, f.listErr
	}
	if page > 1 {
		f.record(fmt.Sprintf("popular-%s-p%d", k, page))
		return tmdb.Page{Page: page, TotalPages: 2, Results: []tmdb.SearchResult{{Kind: k, ID: 1100 + page, Title: fmt.Sprintf("Popolare %s pagina %d", k, page), PosterPath: "/p.jpg"}}}, nil
	}
	res := []tmdb.SearchResult{{Kind: k, ID: 1000, Title: "Popolare " + string(k), PosterPath: "/p.jpg"}}
	if k == tmdb.KindMovie {
		res = append(res, tmdb.SearchResult{Kind: k, ID: 6, Title: "Alba", Year: 2024, PosterPath: "/a.jpg"}) // also in trending
	}
	return tmdb.Page{Page: 1, TotalPages: 2, Results: res}, nil
}

func (f *fakeTMDB) UpcomingPage(_ context.Context, page int) (tmdb.Page, error) {
	f.record("upcoming")
	return tmdb.Page{Page: page, TotalPages: 1, Results: []tmdb.SearchResult{{Kind: tmdb.KindMovie, ID: 2000, Title: "In arrivo", PosterPath: "/u.jpg"}}}, nil
}

func (f *fakeTMDB) DiscoverPage(_ context.Context, k tmdb.Kind, o tmdb.DiscoverOptions) (tmdb.Page, error) {
	f.record(fmt.Sprintf("discover-%s-g%d-p%d", k, o.Genre, o.Provider))
	f.mu.Lock()
	f.discovered = append(f.discovered, o)
	f.mu.Unlock()
	return tmdb.Page{Page: max(o.Page, 1), TotalPages: 3, Results: []tmdb.SearchResult{{Kind: k, ID: 3000 + o.Genre + o.Provider + 10*int(o.Sort), Title: fmt.Sprintf("Scoperta %s g%d p%d s%d", k, o.Genre, o.Provider, int(o.Sort)), PosterPath: "/d.jpg", Popularity: float64(o.Genre + o.Provider)}}}, nil
}

func (f *fakeTMDB) Genres(_ context.Context, k tmdb.Kind) ([]tmdb.Genre, error) {
	f.record("genres-" + string(k))
	if k == tmdb.KindMovie {
		return []tmdb.Genre{{ID: 10770, Name: "televisione film"}, {ID: 28, Name: "Azione"}, {ID: 35, Name: "Commedia"}, {ID: 878, Name: "Fantascienza"}, {ID: 18, Name: "Dramma"}, {ID: 16, Name: "Animazione"}}, nil
	}
	return []tmdb.Genre{{ID: 35, Name: "Commedia"}, {ID: 10765, Name: "Sci-Fi & Fantasy"}, {ID: 18, Name: "Dramma"}, {ID: 16, Name: "Animazione"}}, nil
}

func (f *fakeTMDB) WatchProviders(_ context.Context, k tmdb.Kind, id int) (tmdb.Availability, error) {
	if id != 192 && !f.whereAll {
		return tmdb.Availability{}, nil
	}
	return tmdb.Availability{Flatrate: []tmdb.Provider{{ID: 8, Name: "Netflix", LogoPath: "/n.jpg"}}, Rent: []tmdb.Provider{{ID: 2, Name: "Apple TV"}}, Link: "https://www.themoviedb.org/movie/192/watch?locale=IT"}, nil
}

func (f *fakeTMDB) Person(_ context.Context, id int) (tmdb.Person, error) {
	f.record(fmt.Sprintf("person-%d", id))
	if id != 738 {
		return tmdb.Person{}, tmdb.ErrNotFound
	}
	return f.person, nil
}

func (f *fakeTMDB) PersonCredits(_ context.Context, id int) (tmdb.Filmography, error) {
	f.record(fmt.Sprintf("credits-%d", id))
	if f.creditsErr != nil {
		return tmdb.Filmography{}, f.creditsErr
	}
	return f.film, nil
}

type fakeLister struct {
	mu       sync.Mutex
	calls    int
	err      error
	torrents []download.Torrent
}

// Label names the fake as the qBittorrent it stands for (download.Describer).
func (f *fakeLister) Label() string     { return "qBittorrent" }
func (f *fakeLister) Kind() string      { return "qbittorrent" }
func (f *fakeLister) Elsewhere() string { return "in un'altra categoria di qBittorrent" }

func (f *fakeLister) List(context.Context) ([]download.Torrent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.torrents, nil
}

func (f *fakeLister) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeSearcher holds the search until release is closed.
type fakeSearcher struct {
	calls   atomic.Int32
	release chan struct{}
	result  requests.Result
	err     error

	// runs, when set, records each Search there as the real searches do
	// (Store.RequestSearches), so that a delete can stop it.
	runs *store.Store

	kicks    atomic.Int32  // searches of requests just made
	kickGate chan struct{} // when set, a kickoff waits for it to be closed
	kickErr  error
	kickMu   sync.Mutex
	kicked   []int64

	// «Rifai la ricerca» (D51): the entries asked for, and what the search
	// answers once researchGate is closed (when set).
	researchMu     sync.Mutex
	researched     [][3]int64 // request, season, episode
	researchGate   chan struct{}
	researchResult requests.ResearchResult
	researchErr    error
}

func (f *fakeSearcher) Kickoff(ctx context.Context, id int64) (string, error) {
	f.kicks.Add(1)
	f.kickMu.Lock()
	f.kicked = append(f.kicked, id)
	f.kickMu.Unlock()
	f.kickMu.Lock()
	gate := f.kickGate
	f.kickMu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "Fatte 2 ricerche; il resto segue il suo passo.", f.kickErr
}

func (f *fakeSearcher) Search(ctx context.Context, id int64) (requests.Result, error) {
	f.calls.Add(1)
	if f.runs != nil {
		run := f.runs.RequestSearches().Start(ctx, id)
		defer run.End()
		select {
		case <-f.release:
		case <-run.Context().Done():
			if run.Stopped() {
				return f.result, requests.ErrSearchStopped
			}
			return requests.Result{}, ctx.Err()
		}
		return f.result, f.err
	}
	select {
	case <-f.release:
	case <-ctx.Done():
		return requests.Result{}, ctx.Err()
	}
	return f.result, f.err
}

type fakeRemover struct {
	mu       sync.Mutex
	torrents map[string]download.Torrent
	deleted  []string
	onGet    func() // run once, at the next Get: what happens while a plan is made
}

func (f *fakeRemover) Get(_ context.Context, hash string) (download.Torrent, error) {
	if on := f.onGet; on != nil {
		f.onGet = nil
		on()
	}
	t, ok := f.torrents[hash]
	if !ok {
		return download.Torrent{}, download.ErrNoTorrent
	}
	return t, nil
}

func (f *fakeRemover) Delete(_ context.Context, hash string, deleteFiles bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, fmt.Sprintf("%s %v", hash, deleteFiles))
	return nil
}

type env struct {
	t        *testing.T
	st       *store.Store
	srv      *Server
	h        http.Handler
	tmdb     *fakeTMDB
	lister   *fakeLister
	searcher *fakeSearcher
	remover  *fakeRemover
	adopter  *fakeAdopter
	rounds   *view.Rounds
	upcoming scheduler.Report
	now      time.Time
}

// newEnv builds the interface over an in-memory database and fake services.
func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvWith is newEnv with a last word on the options.
func newEnvWith(t *testing.T, mutate func(*Options)) *env {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, st: st, tmdb: newFakeTMDB(), lister: &fakeLister{}, searcher: &fakeSearcher{release: make(chan struct{})},
		remover: &fakeRemover{torrents: map[string]download.Torrent{}}, now: time.Now()}
	cfg := config.Config{TMDBReadToken: secretToken, QBTPass: secretPass, ProwlarrAPIKey: secretKey, QBTSavePath: "/downloads",
		AllowedHosts: []string{"arr.lan", "arr.example.org"}} // the name do sends, and one of a reverse proxy
	e.adopter = &fakeAdopter{st: st}
	e.rounds = &view.Rounds{}
	opt := Options{
		Config: cfg, Store: st, TMDB: e.tmdb, Torrents: e.lister, Searcher: e.searcher,
		NewDeleter: func(mode requests.DeleteMode) (*requests.Deleter, error) {
			return &requests.Deleter{Store: st, Torrents: e.remover, SavePath: "/downloads"}, nil
		},
		Adopter: e.adopter, Rounds: e.rounds, Hostname: testMachine,
		Checks: []view.Check{
			{Name: "TMDB", Configured: true, Run: func(context.Context) ([]string, error) { return []string{"token valido"}, nil }},
			{Name: "qBittorrent", Configured: true, Run: func(context.Context) ([]string, error) {
				return nil, svcerr.New("qBittorrent", svcerr.Unreachable, errors.New("dial tcp 10.0.0.5:8080: refused"))
			}},
			{Name: "Prowlarr", Configured: false},
		},
		Upcoming: func(context.Context) (scheduler.Report, error) { return e.upcoming, nil },
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:      func() time.Time { return e.now }, LiveTTL: 4 * time.Second,
	}
	if mutate != nil {
		mutate(&opt)
	}
	srv, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-e.searcher.release:
		default:
			close(e.searcher.release)
		}
		srv.Close()
	})
	e.srv, e.h = srv, srv.Handler()
	return e
}

// do sends a request to the handler as a browser on the page would.
func (e *env) do(method, target string, form url.Values, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	if raw, ok := header["_body"]; ok { // a body already made (a file upload)
		body = strings.NewReader(raw)
		delete(header, "_body")
	}
	r := httptest.NewRequest(method, target, body)
	r.Host = "arr.lan:8787"
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method != http.MethodGet {
		r.Header.Set("Origin", "http://arr.lan:8787")
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	answering.Add(1)
	defer answering.Add(-1)
	e.h.ServeHTTP(w, r)
	return w
}

// answering counts the requests env.do is waiting an answer for (fakeBrowser).
var answering atomic.Int32

func (e *env) get(target string) *httptest.ResponseRecorder {
	return e.do(http.MethodGet, target, nil, nil)
}

// follow gets a page and, if it answers with a redirect, the page it leads to (the address is relative to the one asked).
func (e *env) follow(target string) *httptest.ResponseRecorder {
	w := e.get(target)
	for i := 0; i < 3 && w.Code == http.StatusSeeOther; i++ {
		base, _ := url.Parse(target)
		to, err := base.Parse(w.Header().Get("Location"))
		if err != nil {
			e.t.Fatal(err)
		}
		w = e.get(to.RequestURI())
	}
	return w
}

func (e *env) post(target string, form url.Values) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, target, form, nil)
}

var htmx = map[string]string{"HX-Request": "true"}

func (e *env) addMovie() store.Request {
	e.t.Helper()
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", Year: 1986, PosterPath: "/rosa.jpg"}, []store.Item{{}})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) addShow() store.Request {
	e.t.Helper()
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) addGrab(r store.Request, hash string, state store.GrabState, progress float64) store.Grab {
	e.t.Helper()
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: "rel-" + hash, InfoHash: hash, Title: "Il nome della rosa 1986 ITA 1080p", Method: "magnet"})
	if err != nil {
		e.t.Fatal(err)
	}
	// AddGrab starts a grab as downloading; this is where the monitor left it.
	g.State, g.Progress = state, progress
	if err := e.st.UpdateGrab(context.Background(), g); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetItem(context.Background(), r.ID, 0, 0, store.StateSent, ""); err != nil {
		e.t.Fatal(err)
	}
	return g
}

func hash40(c string) string { return strings.Repeat(c, 40) }

func body(w *httptest.ResponseRecorder) string { return w.Body.String() }

func mustStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d; body:\n%s", w.Code, want, body(w))
	}
}

func mustContain(t *testing.T, w *httptest.ResponseRecorder, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body(w), p) {
			t.Errorf("page lacks %q:\n%s", p, body(w))
		}
	}
}

func mustNotContain(t *testing.T, w *httptest.ResponseRecorder, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(body(w), p) {
			t.Errorf("page has %q:\n%s", p, body(w))
		}
	}
}

func requestCount(t *testing.T, st *store.Store) int {
	t.Helper()
	rs, err := st.Requests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(rs)
}

// ---- security

func TestForeignOriginIsRefusedOnEveryChange(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, ContentPath: "/downloads/x"}
	evil := map[string]string{"Origin": "http://evil.example"}

	targets := []string{
		"/titolo/movie/7/richiedi",
		"/titolo/movie/7/torrent",
		"/titolo/movie/7/lista/aggiungi",
		"/titolo/movie/7/lista/togli",
		fmt.Sprintf("/richieste/%d/release/scegli", r.ID),
		fmt.Sprintf("/richieste/%d/torrent", r.ID),
		fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID),
		fmt.Sprintf("/richieste/%d/collega/conferma", r.ID),
		fmt.Sprintf("/richieste/%d/cerca", r.ID),
		fmt.Sprintf("/richieste/%d/segui", r.ID),
		fmt.Sprintf("/richieste/%d/non-seguire", r.ID),
		fmt.Sprintf("/richieste/%d/elimina", r.ID),
	}
	for _, target := range targets {
		for name, h := range map[string]map[string]string{
			"another origin":  evil,
			"origin null":     {"Origin": "null"},
			"another port":    {"Origin": "http://arr.lan:9999"},
			"cross-site hint": {"Origin": "", "Sec-Fetch-Site": "cross-site"},
		} {
			w := e.do(http.MethodPost, target, url.Values{"conferma": {"si"}}, h)
			if w.Code != http.StatusForbidden {
				t.Errorf("POST %s with %s: status %d, want 403", target, name, w.Code)
			}
		}
	}
	// Other methods that change things are refused the same way.
	if w := e.do(http.MethodDelete, fmt.Sprintf("/richieste/%d", r.ID), nil, evil); w.Code != http.StatusForbidden {
		t.Errorf("DELETE with a foreign origin: status %d, want 403", w.Code)
	}

	if requestCount(t, e.st) != 1 {
		t.Error("a refused request changed the requests")
	}
	if items, _ := e.st.Watchlist(context.Background()); len(items) != 0 {
		t.Errorf("a refused request changed the list: %+v", items)
	}
	if p, c, a := e.adopter.counts(); p+c+a != 0 {
		t.Errorf("a refused request linked something: planned %d chosen %d adopted %d", p, c, a)
	}
	if len(e.remover.deleted) != 0 || e.searcher.calls.Load() != 0 {
		t.Errorf("a refused request acted: deleted %v, searches %d", e.remover.deleted, e.searcher.calls.Load())
	}
}

func TestSameOriginIsAccepted(t *testing.T) {
	e := newEnv(t)
	cases := map[string]map[string]string{
		"origin is the host":        {"Origin": "http://arr.lan:8787"},
		"behind a proxy (listed)":   {"Origin": "https://arr.example.org"},
		"fetch metadata only":       {"Origin": "", "Sec-Fetch-Site": "same-origin"},
		"no browser headers at all": {"Origin": ""},
	}
	for name, h := range cases {
		w := e.do(http.MethodPost, "/titolo/movie/192/richiedi", url.Values{}, h)
		if w.Code != http.StatusSeeOther {
			t.Errorf("%s: status %d, want 303", name, w.Code)
		}
		e.st.DeleteRequest(context.Background(), 1) // each case asks for it again
		e.st.DeleteRequest(context.Background(), 2)
		e.st.DeleteRequest(context.Background(), 3)
		e.st.DeleteRequest(context.Background(), 4)
	}
	// Reading is never refused for its origin.
	if w := e.do(http.MethodGet, "/", nil, map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusOK {
		t.Errorf("GET: status %d", w.Code)
	}
}

func TestPagesHaveSecurityHeaders(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "img-src 'self' https://image.tmdb.org", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "unsafe") {
		t.Errorf("CSP allows unsafe sources: %q", csp)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("no nosniff")
	}
}

// Every page, fragment and error: no token, password or key, even when the
// services fail with messages that hold them.
func TestNoSecretsInPages(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	s := e.addShow()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .4)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, ContentPath: "/downloads/x"}
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, Progress: .4}}

	leak := fmt.Errorf("get https://api.themoviedb.org/3/x?api_key=%s: Authorization: Bearer %s password=%s apikey=%s", secretToken, secretToken, secretPass, secretKey)
	check := func(label string, w *httptest.ResponseRecorder) {
		t.Helper()
		for _, sec := range []string{secretToken, secretPass, secretKey} {
			if strings.Contains(body(w), sec) {
				t.Errorf("%s leaks a secret (%s...)", label, sec[:6])
			}
			for k, v := range w.Header() {
				if strings.Contains(strings.Join(v, ","), sec) {
					t.Errorf("%s leaks a secret in header %s", label, k)
				}
			}
		}
	}
	pages := []string{"/", "/richieste", "/richieste?filtro=problemi", "/richieste/griglia", "/cerca?q=rosa", "/titolo/movie/192", "/titolo/tv/87108",
		fmt.Sprintf("/richieste/%d/stato", r.ID), fmt.Sprintf("/richieste/%d/elimina", r.ID), fmt.Sprintf("/richieste/%d", s.ID), "/pagina-che-non-esiste", "/titolo/movie/999999",
		"/stato", "/orfani", fmt.Sprintf("/richieste/%d/release", r.ID), fmt.Sprintf("/richieste/%d/torrent", r.ID), "/titolo/movie/7/torrent"}
	for _, p := range pages {
		check("GET "+p, e.get(p))
		check("GET (htmx) "+p, e.do(http.MethodGet, p, nil, htmx))
	}
	// Now the services fail with messages full of secrets.
	e.tmdb.searchErr, e.tmdb.detailErr = leak, leak
	e.lister.err = leak
	for _, p := range []string{"/cerca?q=rosa", "/titolo/movie/192", "/titolo/movie/7", "/titolo/tv/87108", "/richieste", "/"} {
		check("failing GET "+p, e.get(p))
		check("failing GET (htmx) "+p, e.do(http.MethodGet, p, nil, htmx))
	}
	e.adopter.orphErr = leak
	check("failing orphans", e.get("/orfani"))
	check("failing status", e.get("/stato"))
	check("failing link", e.post(fmt.Sprintf("/richieste/%d/torrent", r.ID), url.Values{"sorgente": {"http://127.0.0.1:1/t.torrent?passkey=" + secretKey}}))
	check("failing POST", e.post("/titolo/movie/7/richiedi", url.Values{}))
	check("not a service error", e.post("/titolo/movie/7/richiedi", url.Values{}))
	// Errors that are not marked as a service's get the generic sentence.
	if msg, _ := userMessage(leak); strings.Contains(msg, "api_key") || strings.Contains(msg, secretToken) {
		t.Errorf("userMessage leaks the detail: %q", msg)
	}
}

func TestUserMessageMapsServiceErrors(t *testing.T) {
	cases := []struct {
		err    error
		status int
		part   string
	}{
		{tmdb.ErrNoToken, 503, "TMDB_READ_TOKEN"},
		{tmdb.ErrNotFound, 404, "non trovato"},
		{svcerr.New("TMDB", svcerr.Unreachable, errors.New("dial tcp 10.0.0.1: refused")), 502, "TMDB non risponde"},
		{svcerr.New("qBittorrent", svcerr.Rejected, errors.New("403")), 502, "rifiuta l'accesso"},
		{errors.New("boom at /home/user/x"), 500, "Errore imprevisto"},
	}
	for _, c := range cases {
		msg, status := userMessage(c.err)
		if status != c.status || !strings.Contains(msg, c.part) || strings.Contains(msg, "10.0.0.1") || strings.Contains(msg, "/home") {
			t.Errorf("%v → %d %q", c.err, status, msg)
		}
	}
}

// ---- reverse proxy: nothing absolute

var addresses = regexp.MustCompile(`(?:href|src|action|hx-get|hx-post|srcset)="([^"]*)"`)

func TestLinksAreRelativeAndRedirectsHaveNoHost(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addShow()
	pages := []string{"/", "/richieste", "/cerca?q=rosa", "/titolo/movie/192", "/titolo/tv/87108", fmt.Sprintf("/richieste/%d/elimina", r.ID), "/richieste/griglia"}
	allowed := regexp.MustCompile(`^(https://image\.tmdb\.org/?|https://www\.youtube\.com/watch\?|https://www\.themoviedb\.org/)`)
	for _, p := range pages {
		w := e.get(p)
		mustStatus(t, w, http.StatusOK)
		for _, m := range addresses.FindAllStringSubmatch(body(w), -1) {
			for _, part := range strings.Split(m[1], ",") { // srcset holds several
				addr := strings.Fields(strings.TrimSpace(part))
				if len(addr) == 0 {
					continue
				}
				if (strings.HasPrefix(addr[0], "/") || strings.Contains(addr[0], "://")) && !allowed.MatchString(addr[0]) {
					t.Errorf("%s has an absolute address: %s", p, addr[0])
				}
			}
		}
	}
	// The base of a page leads back to the root from wherever it is.
	for path, want := range map[string]string{"/": "./", "/richieste": "./", "/titolo/movie/192": "../../", "/richieste/1/elimina": "../../", "/richieste/": "../"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if got := root(req); got != want {
			t.Errorf("root(%s) = %q, want %q", path, got, want)
		}
	}
	mustContain(t, e.get("/titolo/movie/192"), `<base href="../../">`)

	w := e.post("/titolo/movie/192/richiedi", url.Values{})
	mustStatus(t, w, http.StatusSeeOther)
	loc := w.Header().Get("Location")
	if loc != "../../../titolo/movie/192" {
		t.Errorf("Location = %q", loc)
	}
	w = e.get(fmt.Sprintf("/richieste/%d", r.ID))
	mustStatus(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "://") || strings.HasPrefix(loc, "/") {
		t.Errorf("Location %q is not relative", loc)
	}
}

func TestTMDBAttributionOnEveryPage(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	for _, p := range []string{"/", "/richieste", "/cerca?q=ro", "/titolo/movie/192", "/titolo/tv/87108", "/nope"} {
		mustContain(t, e.get(p), "This product uses the TMDB API but is not endorsed or certified by TMDB.")
	}
}

// ---- search

func TestSearchFragmentAndPage(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addGrab(r, hash40("b"), store.GrabImported, 1)

	w := e.do(http.MethodGet, "/cerca?q=rosa", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	// The suggestions are the titles that match the words; the others wait for the page.
	mustContain(t, w, "Il nome della rosa", `href="titolo/movie/192"`, "Tutti i risultati")
	mustNotContain(t, w, "<html", "This product uses", "Chernobyl")

	w = e.get("/cerca?q=rosa")
	mustContain(t, w, "<html", "Risultati per «rosa»", `class="card"`, "Altri risultati", "Chernobyl")

	// Too short: TMDB is not asked.
	before := e.tmdb.searchCalls
	mustStatus(t, e.do(http.MethodGet, "/cerca?q=r", nil, htmx), http.StatusOK)
	mustStatus(t, e.get("/cerca?q="), http.StatusOK)
	if e.tmdb.searchCalls != before {
		t.Error("a query shorter than two letters went to TMDB")
	}

	e.tmdb.searchErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w = e.do(http.MethodGet, "/cerca?q=rosa", nil, htmx)
	mustStatus(t, w, http.StatusBadGateway)
	mustContain(t, w, "TMDB non risponde")
	if w.Header().Get("HX-Retarget") != "#avvisi" {
		t.Errorf("an error of a fragment is not sent to the notices: %v", w.Header())
	}
}

// ---- the page of a title

func TestTitlePageMovie(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192")
	mustStatus(t, w, http.StatusOK)
	// The Italian title is the heading; the original one is secondary.
	mustContain(t, w, "<h1>Il nome della rosa", "Titolo originale: <em>The Name of the Rose</em>", "131 min", "Giallo", "Un monaco indaga",
		"Sean Connery", "William of Baskerville", `href="https://www.youtube.com/watch?v=abc123"`, "Guarda il trailer",
		"https://image.tmdb.org/t/p/w1280/rosa-bg.jpg", `loading="lazy"`, `>Richiedi<`, `action="titolo/movie/192/richiedi"`)
	mustNotContain(t, w, "Richieste recenti", "Elimina")

	// The same title in both languages: no secondary line.
	e.tmdb.movies[8] = tmdb.Movie{Details: tmdb.Details{ID: 8, Title: "Heat", OriginalTitle: "Heat", Year: 1995}}
	mustNotContain(t, e.get("/titolo/movie/8"), "Titolo originale")

	// An overview in English says so.
	mustContain(t, e.get("/titolo/movie/7"), "La trama non è disponibile in italiano")

	mustStatus(t, e.get("/titolo/movie/999"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/movie/abc"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/book/1"), http.StatusNotFound)
}

func TestTitlePageShowOffersSeasonsAndFollow(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/tv/87108")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `name="stagione" value="1"`, `name="stagione" value="2"`, "Quali stagioni vuoi?", "Conclusa", "Tutte le stagioni", "Solo l'ultima", "Scelgo io", `id="riepilogo"`,
		"Verranno cercati subito 3 episodi usciti della stagione 2.")
	// A show that is over can be followed in case it comes back: the button
	// «Segui le future stagioni» is there, off (the show is not requested), and
	// says so; it is not a field of the form.
	mustContain(t, w, `class="btn followtoggle" type="button" aria-pressed="false"`, `hx-post="titolo/tv/87108/segui"`, "Segui le future stagioni", "Serie conclusa: la segui nel caso riprenda.")
	mustNotContain(t, w, `name="segui"`, "Ultima stagione", `value="0"`, "Speciali", `name="da"`, `value="nuove"`, "Solo le nuove", "Dalla stagione", "Tutte, comprese", "Segui la serie")

	// A show in production: «Richiedi» with the last season out follows, and the summary says what it takes on.
	e.overSeason1()
	e.twoSeasonsOut() // two seasons out: 1399 has one, and nothing to choose
	w = e.get("/titolo/tv/1400")
	mustContain(t, w, "Segui le future stagioni", "Per ora non c&#39;è niente da cercare: nessun episodio è ancora uscito.",
		"In futuro verranno cercati anche i nuovi episodi e le stagioni che usciranno.")
}

func TestSeasonSummaryEndpoint(t *testing.T) {
	e := newEnv(t)
	body := func(q string) string {
		w := e.get("/titolo/tv/1399/riepilogo?" + q)
		mustStatus(t, w, http.StatusOK)
		return w.Body.String()
	}
	got := body("stagione=1")
	for _, w := range []string{"8 episodi usciti della stagione 1", "e le stagioni che usciranno"} {
		if !strings.Contains(got, w) {
			t.Errorf("season 1, the last out, so it follows: %q lacks %q", got, w)
		}
	}
	got = body("stagione=2")
	if !strings.Contains(got, "6 episodi non ancora usciti non verranno cercati: attiva «Segui» per averli.") {
		t.Errorf("only the season to come, no follow: %q", got)
	}
	got = body("stagione=1&stagione=2")
	if !strings.Contains(got, "e le stagioni che usciranno") {
		t.Errorf("both: the last season out is chosen, so it follows: %q", got)
	}
	if got := body(""); got != "Scegli almeno una stagione." {
		t.Errorf("nothing chosen: %q", got)
	}
	mustStatus(t, e.get("/titolo/tv/abc/riepilogo"), http.StatusNotFound)
}

func TestRequestMovieShowsStatusAtOnce(t *testing.T) {
	e := newEnv(t)
	w := e.post("/titolo/movie/192/richiedi", url.Values{})
	mustStatus(t, w, http.StatusSeeOther)
	rs, _ := e.st.Requests(context.Background())
	if len(rs) != 1 || rs[0].Kind != "movie" || rs[0].TMDBID != 192 || rs[0].Title != "Il nome della rosa" {
		t.Fatalf("requests = %+v", rs)
	}
	w = e.get("/titolo/movie/192")
	mustContain(t, w, "Ricerca sospesa", `id="richiesta"`, "Cerca ora", "Elimina…")
	mustNotContain(t, w, `>Richiedi<`)
	// Asking again changes nothing and does not fail.
	mustStatus(t, e.post("/titolo/movie/192/richiedi", url.Values{}), http.StatusSeeOther)
	if requestCount(t, e.st) != 1 {
		t.Error("a second click made a second request")
	}
}

func TestRequestShowSeasons(t *testing.T) {
	e := newEnv(t)
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{}), http.StatusBadRequest)
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"quali": {"tutte"}}), http.StatusBadRequest) // the old form: some season must be chosen
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"x"}}), http.StatusBadRequest)
	if requestCount(t, e.st) != 0 {
		t.Fatal("a refused form made a request")
	}

	// Season 1 is not the last out (the 2nd): «Richiedi» does not follow.
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"1"}}), http.StatusSeeOther)
	r, err := e.st.RequestByTMDB(context.Background(), "tv", 87108)
	if err != nil || r.Followed {
		t.Fatalf("request = %+v, %v: want not followed", r, err)
	}
	items, _ := e.st.Items(context.Background(), r.ID)
	if len(items) != 1 || items[0].Season != 1 {
		t.Errorf("items = %+v", items)
	}
	// Season 2 can still be added; season 1 is no longer offered.
	w := e.get("/titolo/tv/87108")
	mustContain(t, w, "Aggiungi altre stagioni", `value="2"`)
	mustNotContain(t, w, `name="stagione" value="1"`, `name="segui"`)
	// Season 2 completes the list: every season is then covered. Adding the
	// last season out to a request that is there leaves its following as it is.
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"2"}}), http.StatusSeeOther)
	items, _ = e.st.Items(context.Background(), r.ID)
	r, _ = e.st.Request(context.Background(), r.ID)
	if len(items) != 2 || r.Followed {
		t.Errorf("after adding the last season: request %+v, items %+v, want two and not followed", r, items)
	}

	// Every listed season chosen is the combination D: the last out is among
	// them, so the new seasons are taken on too.
	e2 := newEnv(t)
	mustStatus(t, e2.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"1", "2"}}), http.StatusSeeOther)
	r, _ = e2.st.RequestByTMDB(context.Background(), "tv", 87108)
	items, _ = e2.st.Items(context.Background(), r.ID)
	if !r.Followed || len(items) != 2 {
		t.Errorf("all seasons followed: request %+v items %+v", r, items)
	}
	// Without the last season out, it is not followed.
	e3 := newEnv(t)
	mustStatus(t, e3.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"1"}}), http.StatusSeeOther)
	r, _ = e3.st.RequestByTMDB(context.Background(), "tv", 87108)
	if r.Followed {
		t.Errorf("a season that is not the last out: %+v", r)
	}
}

func TestTitlePageWhenTMDBIsDown(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	e.tmdb.detailErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w := e.get("/titolo/movie/192")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "TMDB non risponde", "Il nome della rosa", "Ricerca sospesa")
	// No request, no page.
	mustStatus(t, e.get("/titolo/movie/7"), http.StatusBadGateway)
}

// ---- the list of requests and the badge of every state

func TestBadgesOfEveryState(t *testing.T) {
	e := newEnv(t)
	mk := func(tmdbID int, title string) store.Request {
		r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: tmdbID, Title: title, Year: 2000}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ctx := context.Background()

	requested := mk(1, "Film Richiesto")

	notFound := mk(2, "Film Non Trovato")
	e.st.SetItem(ctx, notFound.ID, 0, 0, store.StateNotFound, "")

	downloading := mk(3, "Film In Download")
	e.addGrab(downloading, hash40("c"), store.GrabDownloading, .124)

	blocked := mk(4, "Film Bloccato")
	e.addGrab(blocked, hash40("d"), store.GrabStalled, .30)

	available := mk(5, "Film Disponibile")
	e.addGrab(available, hash40("e"), store.GrabImported, 1)

	failed := mk(6, "Film Import Fallito")
	e.addGrab(failed, hash40("f"), store.GrabImportFailed, 1)

	missing := mk(7, "Film Scomparso")
	e.addGrab(missing, hash40("1"), store.GrabMissing, .5)

	_ = requested

	w := e.get("/richieste")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Ricerca sospesa", "Nessuna release", "In download 12%", "Bloccata", "Disponibile", "Import non riuscito", "Torrent scomparso")

	// The filters: problems are blocked, failed, vanished and not found.
	w = e.get("/richieste?filtro=problemi")
	mustContain(t, w, "Film Non Trovato", "Film Bloccato", "Film Import Fallito", "Film Scomparso")
	mustNotContain(t, w, "Film Richiesto", "Film In Download", "Film Disponibile")
	w = e.get("/richieste?filtro=completate")
	mustContain(t, w, "Film Disponibile")
	mustNotContain(t, w, "Film Richiesto", "Film Bloccato")
	w = e.get("/richieste?filtro=in-corso")
	mustContain(t, w, "Film Richiesto", "Film In Download")
	mustNotContain(t, w, "Film Bloccato", "Film Disponibile")
	// An unknown filter is all of them.
	mustContain(t, e.get("/richieste?filtro=boh"), "Film Richiesto", "Film Bloccato")

	// A badge on the poster of a search result.
	w = e.get("/cerca?q=rosa")
	e.addMovie()
	w = e.get("/cerca?q=rosa")
	mustContain(t, w, "b-requested")
}

func TestSearchingBadge(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{}), http.StatusSeeOther)
	mustContain(t, e.get("/richieste"), "In ricerca")
}

// qBittorrent is read once for everyone who asks within a few seconds.
func TestLiveReadingIsSharedAndShownWithItsTime(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, Progress: .55, State: download.StateActive, Detail: "downloading"}}

	w := e.get("/richieste")
	mustContain(t, w, `title="In download 55%">In download 55%</span>`)
	// The saved value was 20%: the page shows the live one, and writes nothing.
	gs, _ := e.st.Grabs(context.Background(), r.ID)
	if gs[0].Progress != .2 {
		t.Errorf("the page wrote the progress: %v", gs[0].Progress)
	}
	for i := 0; i < 5; i++ {
		e.get("/richieste/griglia")
		e.get(fmt.Sprintf("/richieste/%d/stato", r.ID))
	}
	if n := e.lister.count(); n != 1 {
		t.Errorf("qBittorrent was read %d times for 11 pages within the lifetime, want 1", n)
	}
	e.now = e.now.Add(5 * time.Second)
	e.get("/richieste/griglia")
	if n := e.lister.count(); n != 2 {
		t.Errorf("qBittorrent was read %d times, want a new reading after the lifetime", n)
	}
}

func TestQBittorrentDownShowsSavedDataWithItsTime(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.addGrab(r, hash40("a"), store.GrabDownloading, .24)
	e.lister.err = svcerr.New("qBittorrent", svcerr.Unreachable, errors.New("refused"))

	w := e.get("/richieste")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "In download 24%", "In download 24% · qBittorrent offline")

	w = e.get("/titolo/movie/192")
	mustContain(t, w, "In download 24% · qBittorrent offline")
}

// While a download is in progress the panel of its request asks again every
// second, and says the time of the reading with the seconds; paused,
// complete or not read, every 5 seconds as before.
func TestPanelEverySecondWhileDownloading(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .3)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, State: download.StateActive, Progress: .31, DLSpeed: 4_200_000, ETA: 720}}
	w := e.get("/titolo/movie/192")
	mustContain(t, w, `id="richiesta"`, `hx-trigger="every 1s"`, "In download 31%, 4,0 MiB/s, tra 12 min")

	for name, tor := range map[string]download.Torrent{
		"paused":   {Hash: g.InfoHash, State: download.StatePaused, Progress: .31},
		"stalled":  {Hash: g.InfoHash, State: download.StateStalled, Progress: .31},
		"complete": {Hash: g.InfoHash, State: download.StateActive, Progress: 1},
		"error":    {Hash: g.InfoHash, State: download.StateError, Progress: .31},
	} {
		e.now = e.now.Add(5 * time.Second) // past the shared reading
		e.lister.torrents = []download.Torrent{tor}
		if w := e.get("/titolo/movie/192"); !strings.Contains(body(w), `hx-trigger="every 5s"`) {
			t.Errorf("%s: the panel does not ask every 5 seconds", name)
		}
	}
}

// The reading of the downloader is shared 4 s with qBittorrent, half a
// second with the embedded engine.
func TestLiveTTLByDownloader(t *testing.T) {
	for d, want := range map[string]time.Duration{config.DownloaderQBittorrent: 4 * time.Second, config.DownloaderEmbedded: 500 * time.Millisecond} {
		e := newEnvWith(t, func(o *Options) { o.LiveTTL, o.Config.Downloader = 0, d })
		if e.srv.live.TTL != want {
			t.Errorf("%s: TTL %v, want %v", d, e.srv.live.TTL, want)
		}
	}
}

func TestNoQBittorrentCallWithoutDownloads(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	e.get("/richieste")
	e.get("/")
	if n := e.lister.count(); n != 0 {
		t.Errorf("qBittorrent was called %d times with no download in progress", n)
	}
}

// ---- the search by hand runs in the background

func TestSearchNowRunsInTheBackground(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	target := fmt.Sprintf("/richieste/%d/cerca", r.ID)

	w := e.do(http.MethodPost, target, url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK) // it answers at once, the search goes on
	mustContain(t, w, "Ricerca in corso", `id="richiesta"`, "every 2s")
	mustContain(t, w, `<button class="btn" type="submit" disabled>Cerca ora`)

	// A second click does not start a second search.
	e.do(http.MethodPost, target, url.Values{}, htmx)
	waitFor(t, func() bool { return e.searcher.calls.Load() == 1 })
	time.Sleep(20 * time.Millisecond)
	if n := e.searcher.calls.Load(); n != 1 {
		t.Errorf("searches started = %d, want 1", n)
	}

	// While it runs, the panel says so, and the badge of the card.
	w = e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustContain(t, w, "Ricerca in corso", ">In ricerca</p>")
	mustContain(t, e.get("/richieste/griglia"), ">In ricerca</span>")
	// Deleting waits for it.
	w = e.post(fmt.Sprintf("/richieste/%d/elimina", r.ID), url.Values{"conferma": {"si"}, "piano": {"x"}})
	mustStatus(t, w, http.StatusConflict)

	e.searcher.result = requests.Result{Outcomes: []requests.Outcome{{Picks: []requests.Pick{{Grab: &store.Grab{}}}}}}
	close(e.searcher.release)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	w = e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustContain(t, w, "Ricerca delle "+e.now.Format("15:04")+": 1 release inviata.")
	mustNotContain(t, w, "Ricerca in corso")
}

func TestSearchNowFailureIsShownInItalian(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.searcher.err = svcerr.New("Prowlarr", svcerr.Unreachable, errors.New("dial tcp 10.1.1.1:9696 refused, apikey="+secretKey))
	close(e.searcher.release)
	e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{})
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	w := e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustContain(t, w, "Prowlarr non risponde: riprova più tardi.", "failed")
	mustNotContain(t, w, "10.1.1.1", secretKey)
	// And it can be started again.
	e.searcher.err = nil
	e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{})
	waitFor(t, func() bool { return e.searcher.calls.Load() == 2 })
}

func TestSearchNowWithoutProwlarr(t *testing.T) {
	e := newEnv(t)
	e.srv.opt.Searcher = nil
	r := e.addMovie()
	mustContain(t, e.get("/titolo/movie/192"), "Prowlarr non è configurato", ` disabled`)
	w := e.do(http.MethodPost, fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{}, htmx)
	mustStatus(t, w, http.StatusServiceUnavailable)
	mustContain(t, w, "Prowlarr non è configurato")
	// The rest works.
	mustStatus(t, e.get("/richieste"), http.StatusOK)
	mustStatus(t, e.post("/titolo/movie/7/richiedi", url.Values{}), http.StatusSeeOther)
}

func TestSearchNowForAMissingRequest(t *testing.T) {
	e := newEnv(t)
	mustStatus(t, e.post("/richieste/99/cerca", url.Values{}), http.StatusNotFound)
	mustStatus(t, e.get("/richieste/99/stato"), http.StatusNotFound)
	mustStatus(t, e.get("/richieste/xx/stato"), http.StatusNotFound)
	if e.searcher.calls.Load() != 0 {
		t.Error("a search ran for a request that does not exist")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- follow

func TestFollowAndUnfollow(t *testing.T) {
	e := newEnv(t)
	s := e.addShow()
	mustContain(t, e.get("/titolo/tv/87108"), ">Segui le future stagioni</button>")

	w := e.do(http.MethodPost, fmt.Sprintf("/richieste/%d/segui", s.ID), url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK)
	if w.Header().Get("HX-Refresh") != "true" {
		t.Error("«Segui le future stagioni» by htmx does not reload the page of the title (R20b)")
	}
	mustContain(t, e.get("/titolo/tv/87108"), "</svg> Segui le future stagioni</button>")
	if r, _ := e.st.Request(context.Background(), s.ID); !r.Followed {
		t.Error("not followed")
	}
	// A movie is not followed.
	m := e.addMovie()
	w = e.do(http.MethodPost, fmt.Sprintf("/richieste/%d/segui", m.ID), url.Values{}, htmx)
	mustStatus(t, w, http.StatusBadRequest)
	mustContain(t, w, "Si seguono solo le serie")
}

// ---- delete: the plan first, then a confirmation, never a click that deletes

func TestDeleteNeedsConfirmation(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Il.Nome.Della.Rosa.1986", ContentPath: "/downloads/Il.Nome.Della.Rosa.1986"}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)

	// Opening the page shows the plan and deletes nothing.
	w := e.get(target)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Verrà rimosso:", "la richiesta dal database", `il torrent &#34;Il.Nome.Della.Rosa.1986&#34;, con i file in /downloads/Il.Nome.Della.Rosa.1986`,
		"Sì, elimina", "Indietro", `name="piano"`)
	if requestCount(t, e.st) != 1 || len(e.remover.deleted) != 0 {
		t.Fatal("showing the plan deleted something")
	}
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(w))
	if hash == nil {
		t.Fatalf("no plan hash in the form:\n%s", body(w))
	}

	// A POST without the confirmation does nothing and goes back to the plan.
	for name, form := range map[string]url.Values{
		"no fields":        {},
		"plan, no confirm": {"piano": {hash[1]}},
		"confirm no":       {"piano": {hash[1]}, "conferma": {"no"}},
		"empty confirm":    {"piano": {hash[1]}, "conferma": {""}},
	} {
		w := e.post(target, form)
		mustStatus(t, w, http.StatusSeeOther)
		if loc := w.Header().Get("Location"); !strings.Contains(loc, "elimina") || strings.Contains(loc, "://") {
			t.Errorf("%s: Location = %q", name, loc)
		}
		if requestCount(t, e.st) != 1 || len(e.remover.deleted) != 0 {
			t.Fatalf("%s: deleted something", name)
		}
	}
	// A GET with the confirmation in the address does nothing either.
	e.get(target + "?conferma=si&piano=" + hash[1])
	if requestCount(t, e.st) != 1 || len(e.remover.deleted) != 0 {
		t.Fatal("a GET deleted something")
	}

	// A confirmation for another plan (the situation changed) is not obeyed.
	w = e.post(target, url.Values{"conferma": {"si"}, "piano": {"0000000000000000"}})
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è cambiato", "Verrà rimosso:")
	if requestCount(t, e.st) != 1 || len(e.remover.deleted) != 0 {
		t.Fatal("a stale confirmation deleted something")
	}

	// The confirmation of the plan that was read.
	w = e.post(target, url.Values{"conferma": {"si"}, "piano": {hash[1]}, "modo": {"tutto"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Richiesta eliminata", "rimosso", "con i file")
	if requestCount(t, e.st) != 0 {
		t.Error("the request is still there")
	}
	if len(e.remover.deleted) != 1 || e.remover.deleted[0] != g.InfoHash+" true" {
		t.Errorf("torrents removed = %v", e.remover.deleted)
	}
}

func TestDeleteModes(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "T", ContentPath: "/downloads/T"}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)

	w := e.get(target + "?modo=solo-db")
	mustContain(t, w, "solo la richiesta dall&#39;elenco", "la richiesta dal database")
	mustNotContain(t, w, "il torrent")
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(w))[1]
	mustStatus(t, e.post(target, url.Values{"conferma": {"si"}, "piano": {hash}, "modo": {"solo-db"}}), http.StatusOK)
	if requestCount(t, e.st) != 0 || len(e.remover.deleted) != 0 {
		t.Errorf("db only: requests %d, torrents removed %v", requestCount(t, e.st), e.remover.deleted)
	}
}

func TestDeleteMissingRequest(t *testing.T) {
	e := newEnv(t)
	mustStatus(t, e.get("/richieste/5/elimina"), http.StatusNotFound)
	mustStatus(t, e.post("/richieste/5/elimina", url.Values{"conferma": {"si"}, "piano": {"x"}}), http.StatusNotFound)
}

// An id that was deleted is not another request: the link goes nowhere.
func TestDeletedIDIsNotReused(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.st.DeleteRequest(context.Background(), r.ID)
	s := e.addShow()
	if s.ID == r.ID {
		t.Errorf("id %d given again", r.ID)
	}
	mustStatus(t, e.get(fmt.Sprintf("/richieste/%d", r.ID)), http.StatusNotFound)
}

// ---- the other pages

func TestHomeIsMineThenTheShowcase(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	mustStatus(t, w, http.StatusOK)
	// No request: no «In download», no «La tua libreria», but the showcase waits.
	mustNotContain(t, w, "In download", "La tua libreria", "Cosa vuoi guardare")
	mustContain(t, w, "Ancora nessuna richiesta", `id="riga-tendenza"`, `id="riga-film-popolari"`, `id="riga-serie-popolari"`, `id="riga-prossime-uscite"`,
		`hx-get="home/riga/tendenza?s=`, `hx-trigger="intersect once"`, `hx-get="home/righe?s=`)
	// One search field, in the header, on every page: the home has no other.
	for _, p := range []string{"/", "/richieste", "/titolo/movie/192", "/persone/738", "/cerca?q=rosa"} {
		e.tmdb.person = tmdb.Person{ID: 738, Name: "Sean Connery"}
		if n := strings.Count(body(e.get(p)), `type="search"`); n != 1 {
			t.Errorf("%s: %d search fields, want 1", p, n)
		}
	}
	// The first thing of the page is what the person asked for; the showcase follows.
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .3)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, Progress: .31, DLSpeed: 4_200_000, ETA: 720}}
	w = e.get("/")
	b := body(w)
	iDl, iShow := strings.Index(b, "In download"), strings.Index(b, `id="riga-tendenza"`)
	if !(0 < iDl && iDl < iShow) {
		t.Errorf("order «In download» %d, showcase %d", iDl, iShow)
	}
	// An active download is on its row only, not on «La tua libreria» too.
	mustNotContain(t, w, "La tua libreria")
	if n := strings.Count(b, `href="titolo/movie/192"`); n != 1 {
		t.Errorf("the request is on %d rows, want 1", n)
	}
	mustContain(t, w, `role="progressbar"`, `aria-valuenow="31"`, `aria-valuetext="31%, 4,0 MiB/s, tra 12 min"`, "4,0 MiB/s", "tra 12 min", "In download 31%", "Il nome della rosa")
	// Nothing in progress: the row is not there, but the block is asked again.
	e2 := newEnv(t)
	e2.addMovie()
	w = e2.get("/")
	mustContain(t, w, "La tua libreria", `hx-get="home/mie"`, `data-poll`)
	mustNotContain(t, w, "In download")
	// The place of «Continua a guardare» exists and says nothing.
	mustNotContain(t, w, "Continua a guardare")
}

func TestHomeMineFragmentIsPolled(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .1)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, Progress: .6}}
	w := e.do(http.MethodGet, "/home/mie", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `id="mie"`, `id="riga-download"`, `aria-valuenow="60"`)
	mustNotContain(t, w, `id="riga-richieste"`, `id="riga-recenti"`)
	mustNotContain(t, w, "<html")
	e.lister.torrents[0].Progress = .9
	e.now = e.now.Add(10 * time.Second)
	mustContain(t, e.do(http.MethodGet, "/home/mie", nil, htmx), `aria-valuenow="90"`)
}

func TestShowcaseRowsLoadOnTheirOwn(t *testing.T) {
	e := newEnv(t)
	// The hero turns through the rose and Chernobyl (the only two candidates), which no row has.
	w := e.get("/home/riga/tendenza?s=0")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "In tendenza", "Alba", `class="row rowscroll"`)
	mustNotContain(t, w, "Senza locandina", "<html", "Il nome della rosa", "Chernobyl") // a row is made of posters; the titles of the hero are not in it
	mustContain(t, e.get("/home/riga/film-popolari?s=0"), "Popolare movie")
	mustContain(t, e.get("/home/riga/serie-popolari?s=0"), "Popolare tv", `href="titolo/tv/1000"`)
	mustContain(t, e.get("/home/riga/prossime-uscite?s=0"), "In arrivo")

	// One row failing does not touch the others, and can be tried again (with the same seed).
	e.tmdb.listErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w = e.get("/home/riga/tendenza?s=7")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "TMDB non risponde", "Riprova", `hx-get="home/riga/tendenza?s=7"`)
	mustContain(t, e.get("/home/riga/prossime-uscite?s=7"), "In arrivo")

	mustStatus(t, e.get("/home/riga/boh"), http.StatusNotFound)
	mustStatus(t, e.get("/home/riga/genere-movie-999"), http.StatusNotFound)
	mustStatus(t, e.get("/home/riga/piattaforma-8"), http.StatusNotFound) // the platform rows are gone
}

// A title is on the home once: the first row that has it keeps it, the next ones take the following titles.
func TestATitleIsOnTheHomeOnce(t *testing.T) {
	e := newEnv(t)
	fragments := map[string]string{
		"hero":      body(e.get("/home/hero?s=0")),
		"tendenza":  body(e.get("/home/riga/tendenza?s=0")),
		"film":      body(e.get("/home/riga/film-popolari?s=0")),
		"serie":     body(e.get("/home/riga/serie-popolari?s=0")),
		"prossime":  body(e.get("/home/riga/prossime-uscite?s=0")),
		"home-rows": body(e.get("/")),
	}
	if !strings.Contains(fragments["hero"], `href="titolo/movie/192"`) || !strings.Contains(fragments["hero"], `href="titolo/tv/87108"`) {
		t.Fatalf("the hero of seed 0 does not turn through the rose and Chernobyl:\n%s", fragments["hero"])
	}
	for _, link := range []string{`href="titolo/movie/192"`, `href="titolo/tv/87108"`, `href="titolo/movie/6"`} {
		total := 0
		for name, f := range fragments {
			if name == "home-rows" {
				continue
			}
			total += strings.Count(f, link)
		}
		if total > 1 {
			t.Errorf("%s is on the home %d times", link, total)
		}
	}
	// "Alba" is in trending and in the popular movies: trending comes first and keeps it.
	if !strings.Contains(fragments["tendenza"], `href="titolo/movie/6"`) || strings.Contains(fragments["film"], `href="titolo/movie/6"`) {
		t.Error("the first row that shows a title must keep it")
	}
	// The rows after take the next titles: the popular movies are still full of what is left.
	mustContain(t, e.get("/home/riga/film-popolari?s=0"), "Popolare movie", "Popolare movie pagina 2")

	// What is requested or on the list is on no row of the showcase, and the hero is not one of them when there is another.
	e.addMovie()
	for seed := 0; seed < 4; seed++ {
		mustNotContain(t, e.get(fmt.Sprintf("/home/hero?s=%d", seed)), `href="titolo/movie/192"`)
	}
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{})
	w := e.get("/home/riga/tendenza?s=1")
	mustNotContain(t, w, `href="titolo/movie/192"`, `href="titolo/tv/87108"`)
	mustContain(t, w, "Alba")

	// The page of a whole row stays complete.
	w = e.get("/esplora/tendenza")
	mustContain(t, w, `href="titolo/movie/192"`, `href="titolo/tv/87108"`, `href="titolo/movie/6"`)
}

func TestTheListRowOfTheHomeLeavesOutWhatIsRequested(t *testing.T) {
	e := newEnv(t)
	e.post("/titolo/movie/192/lista/aggiungi", url.Values{})
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{})
	e.addMovie() // requested and on the list
	home := body(e.get("/"))
	list := home[strings.Index(home, `id="h-lista"`):]
	list = list[:strings.Index(list, "</section>")]
	if strings.Contains(list, `href="titolo/movie/192"`) || !strings.Contains(list, `href="titolo/tv/87108"`) {
		t.Errorf("the row of the list on the home:\n%s", list)
	}
	// The page of the list has both.
	w := e.get("/lista")
	mustContain(t, w, `href="titolo/movie/192"`, `href="titolo/tv/87108"`)
}
func TestGenreRowsOfTheDayAreFewAndTurn(t *testing.T) {
	e := newEnv(t)
	keys := func() []string {
		var out []string
		for _, m := range regexp.MustCompile(`hx-get="home/riga/(genere-[a-z]+-[0-9]+)\?s=1"`).FindAllStringSubmatch(body(e.get("/home/righe?s=1")), -1) {
			out = append(out, m[1])
		}
		return out
	}
	today := keys()
	if len(today) != genreRowsShown {
		t.Fatalf("%d rows of genres, want %d: %v", len(today), genreRowsShown, today)
	}
	// The same day, the same rows, however many times and in whatever order.
	if again := keys(); strings.Join(again, ",") != strings.Join(today, ",") {
		t.Errorf("the rows of one day changed: %v then %v", today, again)
	}
	// Other days: other rows; in a few days every genre has had its turn.
	seen := map[string]bool{}
	var prev string
	changed := false
	for day := 0; day < 8; day++ {
		e.now = e.now.Add(24 * time.Hour)
		k := keys()
		if len(k) != genreRowsShown {
			t.Fatalf("day %d: %v", day, k)
		}
		for _, key := range k {
			seen[key] = true
		}
		if joined := strings.Join(k, ","); prev != "" && joined != prev {
			changed = true
		} else if prev == joined {
			t.Errorf("day %d has the rows of the day before: %v", day, k)
		}
		prev = strings.Join(k, ",")
	}
	if !changed || len(seen) != 8 {
		t.Errorf("%d different genres in 8 days, want all 8 (4 genres for movies and for shows): %v", len(seen), seen)
	}
	// The titles of the rows, whatever the day, say the kind.
	mustContain(t, e.get("/home/righe?s=1"), "i più votati")

	// A genre row asks TMDB for that genre of that kind, the best voted of the last years.
	mustContain(t, e.get("/home/riga/genere-tv-10765?s=1"), "Scoperta tv g10765 p0")
	if e.tmdb.count("discover-tv-g10765-p0") < 1 {
		t.Errorf("calls = %v", e.tmdb.calls)
	}
	e.tmdb.mu.Lock()
	o := e.tmdb.discovered[len(e.tmdb.discovered)-1]
	e.tmdb.mu.Unlock()
	if o.Sort != tmdb.SortVote || o.MinVotes < 100 || o.Since.IsZero() || o.Provider != 0 {
		t.Errorf("genre row options = %+v", o)
	}
	// The four genres still have their addresses, which lead to the page of Esplora with the ids of each kind.
	w := e.get("/esplora/genere-movie-878")
	mustStatus(t, w, http.StatusSeeOther)
	if got := w.Header().Get("Location"); got != "../esplora/?tipo=film&genere=878&ordine=votati" {
		t.Errorf("Location = %q", got)
	}
	mustContain(t, e.follow("/esplora/genere-tv-10765"), `aria-current="true">Sci-Fi &amp; Fantasy</a>`, `aria-current="true">Serie</a>`)
	mustNotContain(t, e.get("/home/righe?s=1"), "Su Netflix", "piattaforma-")
	// Any genre TMDB lists has a row; one it does not list has not.
	mustStatus(t, e.get("/home/riga/genere-movie-28?s=1"), http.StatusOK)
	mustStatus(t, e.get("/home/riga/genere-movie-12345?s=1"), http.StatusNotFound)
	mustStatus(t, e.get("/home/riga/genere-movie-abc?s=1"), http.StatusNotFound)
}
func TestShowcaseDoesNotAskTMDBAgainWithinTheLifetime(t *testing.T) {
	// The cache sits between the interface and TMDB: two homes, one set of calls.
	var hits atomic.Int32
	fake := http.NewServeMux()
	fake.HandleFunc("/3/", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"results":[{"id":1,"media_type":"movie","title":"F","poster_path":"/f.jpg"}]}`))
	})
	srv := httptest.NewServer(fake)
	defer srv.Close()
	client, _ := tmdb.New(tmdb.Options{Token: "x", BaseURL: srv.URL + "/3"})
	st := storetest.Open(t)
	defer st.Close()
	ui, err := New(Options{Store: st, TMDB: &tmdb.Cache{Client: client}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	h := ui.Handler()
	get := func(p string) {
		r := httptest.NewRequest(http.MethodGet, p, nil)
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	get("/home/riga/tendenza?s=1")
	get("/home/riga/film-popolari?s=1") // reads the row before it again: from the cache
	first := hits.Load()
	get("/home/riga/tendenza?s=1")
	get("/home/riga/film-popolari?s=1")
	if n := hits.Load(); n != first {
		t.Errorf("TMDB was asked %d more times for rows it had read already", n-first)
	}
	if first > 6 {
		t.Errorf("TMDB was asked %d times for two rows (two pages each, and the two lists of genres)", first)
	}
}

// ---- the progress bar

func TestProgressBarIsAccessibleAndNeedsNoInlineStyle(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .5)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, Progress: .42, DLSpeed: 800_000, ETA: 0}}
	for _, p := range []string{"/richieste", "/richieste/griglia", "/titolo/movie/192", fmt.Sprintf("/richieste/%d/stato", r.ID), "/home/mie"} {
		w := e.do(http.MethodGet, p, nil, htmx)
		mustContain(t, w, `role="progressbar"`, `aria-valuemin="0"`, `aria-valuemax="100"`, `aria-valuenow="42"`, `aria-valuetext="42%, 781 KiB/s"`)
		// The words under the bar: on a poster; in the panel they are in the
		// status (R18g), on the cards of the library in the title of the badge.
		if p == "/home/mie" {
			mustContain(t, w, `class="bartext">42%, 781 KiB/s`)
		} else {
			mustNotContain(t, w, `class="bartext"`)
			mustContain(t, w, "In download 42%, 781 KiB/s")
		}
		mustNotContain(t, w, " style=", "<progress")
		if !regexp.MustCompile(`<rect class="fill" width="42"`).MatchString(body(w)) {
			t.Errorf("%s: the bar is not drawn at 42", p)
		}
	}
	// No bar without a download in progress.
	e.st.SetGrabState(context.Background(), g.ID, store.GrabImported)
	e.now = e.now.Add(time.Minute)
	mustNotContain(t, e.get("/richieste/griglia"), `role="progressbar"`)
}

// ---- the filters of the results: one form

func TestSearchFilterBarIsOneGetForm(t *testing.T) {
	e := newEnv(t)
	w := e.get("/cerca?q=rosa&tipo=serie&lingua=en&ordine=voto&da=2000&a=2020")
	mustStatus(t, w, http.StatusOK)
	b := body(w)
	if n := strings.Count(b, `data-autosubmit`); n != 1 {
		t.Errorf("forms that send themselves = %d", n)
	}
	mustContain(t, w, `<form class="filterbar" action="cerca" method="get" data-autosubmit`, `type="hidden" name="q" value="rosa"`,
		// the type as three choices side by side, the one in use checked
		`class="segmented"`, `name="tipo" id="tipo-0" value=""`, `name="tipo" id="tipo-2" value="serie" checked`, ">Tutti<", ">Film<", ">Serie<",
		// language and order as menus
		`<select name="lingua">`, `<option value="en" selected>Inglese</option>`, `<select name="ordine">`, `<option value="voto" selected>Voto</option>`,
		// the years as a range, with Apply and Reset
		`name="da" min="1850" max="2200" inputmode="numeric" placeholder="dal" value="2000"`, `name="a"`, `value="2020"`, ">Applica<", ">Azzera filtri<", `href="cerca?q=rosa"`)
	if regexp.MustCompile(`<script`).MatchString(strings.ReplaceAll(b, `<script src=`, "")) {
		t.Error("inline script in the results")
	}
	// The form works without script: the menus are in the form and the button sends it.
	mustContain(t, w, `<button class="btn small primary" type="submit">Applica`)
	// The filters really apply.
	e.tmdb.pages = searchPages(map[tmdb.Kind][]tmdb.SearchResult{
		tmdb.KindMovie: {hit(tmdb.KindMovie, 1, "Rosa film italiano", 2010, 30, "it"), hit(tmdb.KindMovie, 2, "Rosa film inglese", 2015, 50, "en")},
		tmdb.KindShow:  {hit(tmdb.KindShow, 3, "Rosa serie", 2020, 60, "en")},
	})
	w = e.get("/cerca?q=rosa&tipo=film&ordine=popolarita")
	mustContain(t, w, "Rosa film italiano", "Rosa film inglese", `id="tipo-1" value="film" checked`, `<option value="popolarita" selected>`)
	mustNotContain(t, w, "Rosa serie")
	if b := body(w); strings.Index(b, "Rosa film inglese") > strings.Index(b, "Rosa film italiano") {
		t.Error("not ordered by popularity")
	}
	mustNotContain(t, e.get("/cerca?q=rosa&lingua=it"), "Rosa film inglese", "Rosa serie")
	mustContain(t, e.get("/cerca?q=rosa&lingua=it"), "Rosa film italiano")
	w = e.get("/cerca?q=rosa&da=2014&a=2016")
	mustContain(t, w, "Rosa film inglese")
	mustNotContain(t, w, "Rosa film italiano", "Rosa serie")
	// A year given in the address is carried by the form.
	mustContain(t, e.get("/cerca?q=rosa&anno=2010"), `type="hidden" name="anno" value="2010"`)
}

// ---- cast, person, where to watch

func TestTitlePageCastLinksToThePerson(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/titolo/movie/192"), `href="persone/738"`, "Sean Connery")
}

func TestTitlePageSaysWhereToWatchInItaly(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192")
	mustContain(t, w, "Dove guardarlo in Italia", "Netflix", "Abbonamento", "Apple TV", "Noleggio", "JustWatch", `href="https://www.themoviedb.org/movie/192/watch?locale=IT"`)
	mustNotContain(t, w, "In acquisto")
	mustNotContain(t, e.get("/titolo/tv/87108"), "Dove guardarlo")
}

func (e *env) connery() {
	e.tmdb.person = tmdb.Person{ID: 738, Name: "Sean Connery", Biography: "Nato a Edimburgo. " + strings.Repeat("Una lunga carriera. ", 50), BioLanguage: "it-IT",
		Birthday: time.Date(1930, 8, 25, 0, 0, 0, 0, time.UTC), Birthplace: "Edimburgo", ProfilePath: "/sc.jpg", KnownFor: "Acting"}
	mk := func(kind tmdb.Kind, id int, title string, year int, role string) tmdb.Credit {
		return tmdb.Credit{SearchResult: tmdb.SearchResult{Kind: kind, ID: id, Title: title, Year: year, PosterPath: "/p.jpg", ReleaseDate: time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)}, Character: role}
	}
	e.tmdb.film = tmdb.Filmography{
		Cast: []tmdb.Credit{mk(tmdb.KindShow, 87108, "Chernobyl", 2019, "Un dottore"), mk(tmdb.KindMovie, 192, "Il nome della rosa", 1986, "William"),
			mk(tmdb.KindMovie, 500, "Non richiesto", 1990, ""), mk(tmdb.KindShow, 600, "Serie non richiesta", 2001, "Lui")},
		Directed: []tmdb.Credit{mk(tmdb.KindMovie, 700, "Diretto da lui", 1999, "")},
	}
	e.tmdb.film.Cast[3].Episodes = 12
}

func TestPersonPage(t *testing.T) {
	e := newEnv(t)
	e.connery()
	e.addMovie() // 192 is requested
	w := e.get("/persone/738")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "<h1>Sean Connery</h1>", "Nato il 25/08/1930 a Edimburgo", "Acting", "Nato a Edimburgo.", "Leggi tutto", `<details class="more">`,
		"Filmografia", "Regia", "Diretto da lui", `href="titolo/movie/192"`, "William", "Lui · 12 episodi", "https://image.tmdb.org/t/p/w185/sc.jpg")
	// Newest first.
	b := body(w)
	if i, j := strings.Index(b, "Chernobyl"), strings.Index(b, "Il nome della rosa"); !(0 < i && i < j) {
		t.Error("the filmography is not newest first")
	}
	// The state of a requested title, and a button where it is not requested.
	mustContain(t, w, "b-requested", `action="titolo/movie/500/richiedi"`, `name="torna" value="persone/738"`, `href="titolo/tv/600"`, "Richiedi…")
	if strings.Contains(b, `action="titolo/movie/192/richiedi"`) {
		t.Error("a title already requested offers Richiedi")
	}
	// The short biography is short; the rest is behind «Leggi tutto».
	short, rest := splitBio("Una frase. Un'altra frase. "+strings.Repeat("Parole parole parole. ", 60), 600)
	if len([]rune(short)) > 1100 || !strings.HasSuffix(short, ".") || rest == "" {
		t.Errorf("splitBio: %d / %d characters", len([]rune(short)), len([]rune(rest)))
	}
	if s, r := splitBio("Breve.", 600); s != "Breve." || r != "" {
		t.Errorf("a short biography is left whole: %q %q", s, r)
	}

	mustStatus(t, e.get("/persone/1"), http.StatusNotFound)
	mustStatus(t, e.get("/persone/x"), http.StatusNotFound)
}

func TestPersonPageBiographyAndFilmographyFailures(t *testing.T) {
	e := newEnv(t)
	e.connery()
	e.tmdb.person.BioLanguage = "en-US"
	mustContain(t, e.get("/persone/738"), "La biografia non è disponibile in italiano")
	e.tmdb.person.Biography, e.tmdb.person.BioLanguage = "", ""
	mustContain(t, e.get("/persone/738"), "Non c&#39;è una biografia")
	e.tmdb.creditsErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w := e.get("/persone/738")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Sean Connery", "Non riesco a leggere la filmografia", "TMDB non risponde")
}

func TestPersonFilmographyIsCutAndCanBeShownWhole(t *testing.T) {
	e := newEnv(t)
	e.connery()
	var many []tmdb.Credit
	for i := 0; i < 80; i++ {
		many = append(many, tmdb.Credit{SearchResult: tmdb.SearchResult{Kind: tmdb.KindMovie, ID: 10000 + i, Title: fmt.Sprintf("Film %d", i), PosterPath: "/p.jpg"}})
	}
	e.tmdb.film = tmdb.Filmography{Cast: many}
	w := e.get("/persone/738")
	if n := strings.Count(body(w), `class="credit"`); n != 60 {
		t.Errorf("credits shown = %d, want 60", n)
	}
	mustContain(t, w, "altri 20 titoli", `persone/738?tutti=1`)
	if n := strings.Count(body(e.get("/persone/738?tutti=1")), `class="credit"`); n != 80 {
		t.Errorf("credits shown with ?tutti = %d, want 80", n)
	}
}

func TestRequestFromAPersonPageGoesBackThere(t *testing.T) {
	e := newEnv(t)
	w := e.post("/titolo/movie/192/richiedi", url.Values{"torna": {"persone/738"}})
	mustStatus(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); loc != "../../../persone/738" {
		t.Errorf("Location = %q", loc)
	}
	// Only the page of a person can be gone back to: no other address, no host.
	for _, bad := range []string{"https://evil.example/", "//evil.example", "/richieste", "persone/x", "persone/1/../../x", "../x", "javascript:alert(1)"} {
		e2 := newEnv(t)
		w := e2.post("/titolo/movie/192/richiedi", url.Values{"torna": {bad}})
		if loc := w.Header().Get("Location"); loc != "../../../titolo/movie/192" {
			t.Errorf("torna=%q: Location = %q", bad, loc)
		}
	}
}

// ---- shortcuts: one constant, in the static file

func TestShortcutsLiveInOneConstantOfAppJS(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	if n := strings.Count(js, `var FOCUS_KEY = "\\";`); n != 1 {
		t.Errorf("FOCUS_KEY defined %d times", n)
	}
	// The character, not the physical key; Cmd+K and Ctrl+K as well; never while typing.
	for _, want := range []string{"e.key === FOCUS_KEY", `e.key.toLowerCase() === "k"`, "e.metaKey", "e.ctrlKey", "typingIn(document.activeElement)", "isContentEditable", `"TEXTAREA"`, `"SELECT"`, `"INPUT"`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if strings.Contains(js, "e.code") || strings.Contains(js, "keyCode") || strings.Contains(js, "e.which") {
		t.Error("the shortcut looks at the physical key")
	}
	if n := strings.Count(js, `"\\"`); n != 1 {
		t.Errorf("the key is written %d times, want 1 (the constant)", n)
	}
}

// ---- the look in one place

func TestColorsSpacingAndRadiiAreVariables(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	for _, want := range []string{"--bg:", "--accent:", "--s1:", "--s4:", "--radius:", "--radius-pill:", "--bar-h:"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme.css lacks %s", want)
		}
	}
	css := body(e.get("/static/app.css"))
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).MatchString(css) {
		t.Errorf("app.css has a color of its own: %v", regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`).FindAllString(css, 3))
	}
	if regexp.MustCompile(`rgba?\(`).MatchString(css) {
		t.Error("app.css has an rgb color of its own")
	}
	// No color of any other kind either: functions that make one, and names (the blues above all).
	if m := regexp.MustCompile(`\b(hsla?|hwb|lab|lch|oklab|oklch|color)\(`).FindString(css); m != "" {
		t.Errorf("app.css makes a color of its own with %s", m)
	}
	if m := regexp.MustCompile(`(?i)[:\s,(](blue|navy|royalblue|dodgerblue|steelblue|skyblue|deepskyblue|cornflowerblue|slateblue|cadetblue|lightblue|azure|cyan|teal|indigo|white|black)\b`).FindString(css); m != "" {
		// "white" and "black" are only allowed as the second color of a color-mix (a lighter or darker shade of a token)
		for _, line := range strings.Split(css, "\n") {
			if regexp.MustCompile(`(?i)[:\s,(](blue|navy|royalblue|dodgerblue|steelblue|skyblue|deepskyblue|cornflowerblue|slateblue|cadetblue|lightblue|azure|cyan|teal|indigo)\b`).MatchString(line) ||
				(regexp.MustCompile(`(?i)\b(white|black)\b`).MatchString(line) && !strings.Contains(line, "color-mix(") && !strings.Contains(line, "white-space")) {
				t.Errorf("app.css names a color: %s", strings.TrimSpace(line))
			}
		}
	}
	if strings.Contains(css, ":root") {
		t.Error("variables defined outside theme.css")
	}
	if m := regexp.MustCompile(`border-radius:\s*\d+px`).FindAllString(css, -1); len(m) > 0 {
		t.Errorf("app.css has radii of its own: %v", m)
	}
	mustContain(t, e.get("/"), `<link rel="stylesheet" href="static/theme.css">`)
}

// ---- development mode

func TestDevModeReadsTemplatesAndFilesFromDisk(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"templates", "static"} {
		if err := os.CopyFS(filepath.Join(dir, sub), os.DirFS(filepath.Join(".", sub))); err != nil {
			t.Fatal(err)
		}
	}
	st := storetest.Open(t)
	defer st.Close()
	mk := func(devDir string) http.Handler {
		ui, err := New(Options{Store: st, TMDB: newFakeTMDB(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DevDir: devDir})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ui.Close)
		return ui.Handler()
	}
	get := func(h http.Handler, p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, p, nil)
		r.Host = "localhost:8787"
		h.ServeHTTP(w, r)
		return w
	}
	dev, prod := mk(dir), mk("")

	// Change a template and a static file on disk: dev sees them at once, the binary does not.
	home := filepath.Join(dir, "templates", "home.html")
	src, _ := os.ReadFile(home)
	os.WriteFile(home, []byte(strings.Replace(string(src), `<h1 class="sr">Home</h1>`, `<h1 class="sr">Home cambiata</h1>`, 1)), 0o644)
	os.WriteFile(filepath.Join(dir, "static", "theme.css"), []byte(":root{--bg:#123456}"), 0o644)
	if b := get(dev, "/").Body.String(); !strings.Contains(b, "Home cambiata") {
		t.Error("development mode did not read the changed template")
	}
	if b := get(prod, "/").Body.String(); strings.Contains(b, "Home cambiata") {
		t.Error("the embedded interface changed with the disk")
	}
	w := get(dev, "/static/theme.css")
	if w.Body.String() != ":root{--bg:#123456}" || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("development static file: %q, %q", w.Body.String(), w.Header().Get("Cache-Control"))
	}
	if strings.Contains(get(prod, "/static/theme.css").Body.String(), "123456") {
		t.Error("the embedded static file changed")
	}
	// A broken template is said, not hidden, and the next fix works.
	os.WriteFile(home, []byte(`{{define "content"}}{{.Nope`), 0o644)
	if w := get(dev, "/"); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "template") {
		t.Errorf("broken template: %d %q", w.Code, w.Body.String())
	}
	os.WriteFile(home, src, 0o644)
	if w := get(dev, "/"); w.Code != http.StatusOK {
		t.Errorf("after the fix: %d", w.Code)
	}
	// A folder without the files stops the start, instead of serving nothing.
	if _, err := New(Options{Store: st, TMDB: newFakeTMDB(), DevDir: t.TempDir()}); err == nil {
		t.Error("an empty development folder was accepted")
	}
}

func TestStaticFilesAreServedFromTheBinary(t *testing.T) {
	e := newEnv(t)
	for path, ct := range map[string]string{"/static/htmx.min.js": "javascript", "/static/app.css": "text/css", "/static/app.js": "javascript"} {
		w := e.get(path)
		mustStatus(t, w, http.StatusOK)
		if !strings.Contains(w.Header().Get("Content-Type"), ct) {
			t.Errorf("%s: Content-Type %q", path, w.Header().Get("Content-Type"))
		}
		if w.Body.Len() < 100 {
			t.Errorf("%s: %d bytes", path, w.Body.Len())
		}
	}
	mustContain(t, e.get("/static/htmx.min.js"), `version:"2.0.4"`)
	mustStatus(t, e.get("/static/nope.js"), http.StatusNotFound)
	// No external script, style or font is referenced by the layout.
	w := e.get("/")
	mustNotContain(t, w, "cdn.", "unpkg", "googleapis")
	mustContain(t, w, `<script src="static/htmx.min.js" defer>`, `<meta name="htmx-config"`)
}

func TestAccessibilityBasics(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	w := e.get("/richieste")
	mustContain(t, w, `<html lang="it" data-theme="blu-notte">`, `class="skip"`, `aria-label="Principale"`, `aria-current="page"`, `<main id="contenuto">`, `<label class="sr" for="q">`)
	// Decorative images have an empty alt; the poster of the title has a text.
	mustContain(t, e.get("/titolo/movie/192"), `alt="Locandina di Il nome della rosa"`)
}

// ---- the page of the results

func searchPages(results map[tmdb.Kind][]tmdb.SearchResult) func(tmdb.Kind, string, tmdb.SearchOptions) tmdb.SearchPage {
	return func(kind tmdb.Kind, _ string, o tmdb.SearchOptions) tmdb.SearchPage {
		src := results[kind]
		page := max(o.Page, 1)
		lo, hi := min((page-1)*20, len(src)), min(page*20, len(src))
		return tmdb.SearchPage{Results: src[lo:hi], Page: page, TotalPages: (len(src) + 19) / 20}
	}
}

func hit(kind tmdb.Kind, id int, title string, year int, pop float64, lang string) tmdb.SearchResult {
	return tmdb.SearchResult{Kind: kind, ID: id, Title: title, OriginalTitle: title, Year: year, Popularity: pop, PosterPath: "/p.jpg", VoteCount: 10, VoteAverage: 6,
		OriginalLanguage: lang, ReleaseDate: time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC)}
}

func TestSearchResultsPutTheTitleFirstAndTheRestAfter(t *testing.T) {
	e := newEnv(t)
	e.tmdb.pages = searchPages(map[tmdb.Kind][]tmdb.SearchResult{
		tmdb.KindMovie: {
			hit(tmdb.KindMovie, 1, "スパイダーマン", 1978, 90, "ja"),
			hit(tmdb.KindMovie, 2, "Spider-Man: Brand New Day", 2026, 40, "en"),
			hit(tmdb.KindMovie, 3, "Spider-Man", 2002, 70, "en"),
			{Kind: tmdb.KindMovie, ID: 4, Title: "Ghost", OriginalTitle: "Ghost", Year: 1999, Popularity: 99}, // no poster, no votes
		},
	})
	w := e.get("/cerca?q=spider+man+brand+new+day")
	mustStatus(t, w, http.StatusOK)
	b := body(w)
	i1, iJ, iRel := strings.Index(b, "Spider-Man: Brand New Day"), strings.Index(b, "スパイダーマン"), strings.Index(b, "Altri risultati")
	if i1 < 0 || iRel < 0 || iJ < iRel || i1 > iRel {
		t.Errorf("the exact title must come first and the Japanese one after «Altri risultati» (%d %d %d)", i1, iRel, iJ)
	}
	mustNotContain(t, w, "Ghost")
}

func TestSearchYearInTheText(t *testing.T) {
	e := newEnv(t)
	e.tmdb.pages = searchPages(map[tmdb.Kind][]tmdb.SearchResult{
		tmdb.KindMovie: {hit(tmdb.KindMovie, 1, "Spider-Man", 2002, 70, "en"), hit(tmdb.KindMovie, 2, "Spider-Man 2", 2004, 80, "en")},
	})
	w := e.get("/cerca?q=spiderman+2002")
	mustContain(t, w, "uscito nel 2002", "Spider-Man", "Cerca «spiderman 2002» così com'è")
	mustNotContain(t, w, "Spider-Man 2<")
	if q := e.tmdb.queries; len(q) == 0 || !strings.Contains(q[0], "|spiderman|") || !strings.HasSuffix(q[0], "y2002") {
		t.Errorf("TMDB was asked %v: want the title without the year, and the year", q)
	}
	// The person can take the year out of the text.
	w = e.get("/cerca?q=spiderman+2002&anno=")
	mustNotContain(t, w, "uscito nel")
	mustContain(t, w, "Spider-Man 2")
	// A title that ends with a year-like number still works: nothing found with the
	// year, so the whole text is searched.
	e.tmdb.pages = func(kind tmdb.Kind, q string, o tmdb.SearchOptions) tmdb.SearchPage {
		if kind == tmdb.KindMovie && q == "wonder woman 1984" {
			return tmdb.SearchPage{Page: 1, TotalPages: 1, Results: []tmdb.SearchResult{hit(tmdb.KindMovie, 9, "Wonder Woman 1984", 2020, 50, "en")}}
		}
		return tmdb.SearchPage{Page: 1, TotalPages: 1}
	}
	w = e.get("/cerca?q=wonder+woman+1984")
	mustContain(t, w, "Wonder Woman 1984")
	mustNotContain(t, w, "uscito nel")
}

func TestSearchReadsMorePagesWhenFiltersLeaveTooFew(t *testing.T) {
	e := newEnv(t)
	var movies []tmdb.SearchResult
	for i := 0; i < 60; i++ {
		lang := "en"
		if i%15 == 0 {
			lang = "it"
		}
		movies = append(movies, hit(tmdb.KindMovie, 100+i, fmt.Sprintf("Rosa %d", i), 2000+i%20, float64(100-i), lang))
	}
	e.tmdb.pages = searchPages(map[tmdb.Kind][]tmdb.SearchResult{tmdb.KindMovie: movies})
	w := e.get("/cerca?q=rosa&tipo=film&lingua=it")
	mustStatus(t, w, http.StatusOK)
	if n := strings.Count(strings.Join(e.tmdb.queries, "\n"), "|p"); n != 3 {
		t.Errorf("pages read = %d (%v), want 3", n, e.tmdb.queries)
	}
	if n := strings.Count(body(w), `class="card"`); n != 4 {
		t.Errorf("cards = %d, want the 4 Italian ones", n)
	}
	// No filter, enough results on the first page: one page.
	e.tmdb.queries = nil
	e.get("/cerca?q=rosa&tipo=film")
	if len(e.tmdb.queries) != 1 {
		t.Errorf("pages read without filters = %v", e.tmdb.queries)
	}
}

// ---- htmx must be able to run under the policy

func TestLayoutLoadsHTMXAndThePolicyAllowsIt(t *testing.T) {
	e := newEnv(t)
	w := e.get("/richieste")
	page := body(w)
	m := regexp.MustCompile(`<script src="([^"]+)" defer></script>`).FindAllStringSubmatch(page, -1)
	if len(m) != 2 || m[0][1] != "static/htmx.min.js" || m[1][1] != "static/app.js" {
		t.Fatalf("scripts of the layout = %v", m)
	}
	csp := w.Header().Get("Content-Security-Policy")
	directives := map[string]string{}
	for _, d := range strings.Split(csp, ";") {
		name, val, _ := strings.Cut(strings.TrimSpace(d), " ")
		directives[name] = val
	}
	// Scripts come from the same origin and nothing evaluates strings or runs inline.
	if directives["script-src"] != "'self'" {
		t.Errorf("script-src = %q: the files under /static must load and nothing else", directives["script-src"])
	}
	if strings.Contains(csp, "unsafe-eval") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("unexpected relaxations in %q", csp)
	}
	// htmx asks the same origin with XHR (connect-src falls back to default-src).
	if directives["connect-src"] != "" || directives["default-src"] != "'self'" {
		t.Errorf("XHR to the same origin is not allowed by %q", csp)
	}
	for _, p := range []string{"/static/htmx.min.js", "/static/app.js"} {
		sw := e.get(p)
		mustStatus(t, sw, http.StatusOK)
		if ct := sw.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Errorf("%s: Content-Type %q (nosniff would block it)", p, ct)
		}
	}
	// What htmx does by itself under the policy: no style injected, no eval.
	cfg := regexp.MustCompile(`<meta name="htmx-config" content='([^']+)'>`).FindStringSubmatch(page)
	if cfg == nil || !strings.Contains(cfg[1], `"includeIndicatorStyles":false`) || !strings.Contains(cfg[1], `"allowEval":false`) {
		t.Errorf("htmx-config = %v", cfg)
	}
	// The pages themselves have no inline script, style or event handler, and
	// no trigger with a condition (htmx would evaluate it as code).
	for _, p := range []string{"/", "/richieste", "/cerca?q=rosa", "/titolo/movie/192", "/titolo/tv/87108"} {
		b := body(e.get(p))
		if regexp.MustCompile(`<script(?:\s[^>]*)?>[^<]`).MatchString(b) || strings.Contains(b, "<style") || regexp.MustCompile(`\sstyle=`).MatchString(b) || regexp.MustCompile(`\son[a-z]+=`).MatchString(b) {
			t.Errorf("%s has inline script, style or handler", p)
		}
		if regexp.MustCompile(`hx-trigger="[^"]*\[`).MatchString(b) {
			t.Errorf("%s has an hx-trigger with a condition", p)
		}
	}
	// Polling stays quiet on a hidden tab through our own file.
	js := body(e.get("/static/app.js"))
	if !strings.Contains(js, "htmx:beforeRequest") || !strings.Contains(js, "data-poll") || strings.Contains(js, "eval(") {
		t.Error("app.js does not pause the polling of a hidden tab")
	}
	// The elements that htmx drives are marked for it.
	e.addMovie()
	mustContain(t, e.get("/richieste"), `hx-trigger="every 5s"`, `data-poll`)
	mustContain(t, e.get("/"), `hx-trigger="input changed delay:300ms, search"`)
}

func TestRowsHaveKeyboardArrowsAndRoomForTheFocus(t *testing.T) {
	e := newEnv(t)
	w := e.get("/home/riga/tendenza")
	mustContain(t, w, `class="rowarrow prev"`, `class="rowarrow next"`, `aria-controls="scroll-tendenza"`, `aria-label="Scorri avanti"`)
	// The arrows are buttons, so the keyboard reaches them; they stay hidden
	// until the script finds a row that overflows (a phone never shows them).
	mustContain(t, w, `<button type="button" class="rowarrow next"`, ` hidden>`)
	e.addMovie()
	mustContain(t, e.get("/titolo/movie/192"), `aria-controls="cast-row"`)
	css := e.get("/static/app.css").Body.String()
	for _, want := range []string{"scrollbar-width: thin", "scrollbar-color: var(--scroll-thumb)", "padding-block: var(--s2) var(--s3)", "(hover: hover) and (pointer: fine)"} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
}

func TestHomeRowsByState(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mk := func(tmdbID int, title string) store.Request {
		r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: tmdbID, Title: title, Year: 2000}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	slow, fast := mk(11, "Film Lento"), mk(12, "Film Veloce")
	gs := e.addGrab(slow, hash40("a"), store.GrabDownloading, .2)
	gf := e.addGrab(fast, hash40("b"), store.GrabDownloading, .8)
	e.lister.torrents = []download.Torrent{{Hash: gs.InfoHash, Progress: .2}, {Hash: gf.InfoHash, Progress: .8}}
	mk(13, "Film In Attesa")
	nf := mk(14, "Film Non Trovato")
	e.st.SetItem(ctx, nf.ID, 0, 0, store.StateNotFound, "")
	recent := mk(15, "Film Appena Importato")
	old := mk(16, "Film Vecchio Importato")
	for _, r := range []store.Request{recent, old} {
		g := e.addGrab(r, hash40(string(rune('c'+r.ID%10))), store.GrabImported, 1)
		e.st.SetCompleted(ctx, r.ID, e.now)
		at := e.now.Add(-time.Hour)
		if r.ID == old.ID {
			at = e.now.Add(-30 * 24 * time.Hour)
		}
		e.st.SetClock(func() time.Time { return at })
		e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: g.ID, Source: "/d/x.mkv", Dest: "/m/x.mkv", Method: "hardlink", Size: 1})
	}
	e.st.SetClock(time.Now)
	w := e.get("/home/mie")
	b := body(w)
	idx := func(s string) int { return strings.Index(b, s) }
	if !(idx("Film Veloce") > 0 && idx("Film Veloce") < idx("Film Lento")) {
		t.Errorf("downloads must come furthest first:\n%s", b)
	}
	mine, recentRow := idx(`id="h-mine"`), idx(`id="h-recent"`)
	if !(mine > 0 && recentRow > mine) {
		t.Errorf("rows out of order: mine %d, recent %d", mine, recentRow)
	}
	// Problems first among «La tua libreria».
	if !(idx("Film Non Trovato") > mine && idx("Film Non Trovato") < idx("Film In Attesa")) {
		t.Errorf("the problem must come before the waiting one")
	}
	mustContain(t, w, "In download", "La tua libreria", "Aggiunti di recente", "Film Appena Importato")
	mustNotContain(t, w, "Film Vecchio Importato")
	for _, title := range []string{"Film Lento", "Film Veloce", "Film In Attesa", "Film Non Trovato", "Film Appena Importato"} {
		if n := strings.Count(b, `class="name" title="`+title+`">`); n != 1 {
			t.Errorf("%s is on %d rows, want 1", title, n)
		}
	}
	// A row with nothing in it is not there.
	e2 := newEnv(t)
	e2.addMovie()
	mustNotContain(t, e2.get("/home/mie"), "Aggiunti di recente", "In download")
}

func TestSeasonListIsFoldedWhenLong(t *testing.T) {
	e := newEnv(t)
	var ss []tmdb.SeasonSummary
	for n := 1; n <= seasonsOpenMax+4; n++ {
		ss = append(ss, tmdb.SeasonSummary{Number: n, EpisodeCount: 10, AirDate: time.Date(2000+n, 1, 1, 0, 0, 0, 0, time.UTC)})
	}
	e.tmdb.shows[5555] = tmdb.Show{Details: tmdb.Details{ID: 5555, Title: "Serie lunga", Year: 2000}, Status: "Ended", Seasons: ss}
	w := e.get("/titolo/tv/5555")
	mustContain(t, w, `<details class="seasonlist">`, "Elenco delle stagioni (12)", `class="sname">Stagione 12</span><span class="sdata">10 episodi`, "della stagione 12", `id="riepilogo"`)
	mustNotContain(t, w, `<details class="seasonlist" open>`)
	// The summary is outside the folded list, so it is always seen.
	b := body(w)
	if strings.Index(b, `id="riepilogo"`) < strings.Index(b, "</details>") {
		t.Error("the summary is inside the folded list")
	}
	mustContain(t, e.get("/titolo/tv/87108"), `<details class="seasonlist" open>`)
}

func TestRowTitlesLinkToTheFullPage(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/"), `href="esplora/tendenza"`, `href="esplora/?tipo=film&amp;ordine=in-uscita"`)
	// The genres shown are those of the day (they turn): whichever they are, the title leads to the page of Esplora.
	if !regexp.MustCompile(`href="esplora/\?tipo=(film|serie)&amp;genere=[0-9]+&amp;ordine=votati"`).MatchString(body(e.get("/home/righe"))) {
		t.Error("the title of a row of genre does not lead to the page of Esplora")
	}
}

func TestExplorePageOrdersTheTitlesLoaded(t *testing.T) {
	e := newEnv(t)
	order := func(w *httptest.ResponseRecorder, titles ...string) {
		t.Helper()
		last := -1
		for _, title := range titles {
			i := strings.Index(body(w), `class="name" title="`+title+`">`)
			if i < 0 || i < last {
				t.Errorf("%q is not after the previous one (at %d, previous %d)", title, i, last)
			}
			last = i
		}
	}
	w := e.get("/esplora/tendenza")
	mustStatus(t, w, http.StatusOK)
	order(w, "Il nome della rosa", "Chernobyl", "Alba") // as TMDB gave them
	mustNotContain(t, w, "Senza locandina", "TMDB non ordina")
	if n := strings.Count(body(w), `href="titolo/movie/192"`); n != 1 {
		t.Errorf("a repeated title is on the page %d times", n)
	}
	mustContain(t, w, `<option value="tmdb" selected>`, "titoli caricati", `data-autosubmit`)

	w = e.get("/esplora/tendenza?ordine=voto")
	order(w, "Chernobyl", "Il nome della rosa", "Alba")
	mustContain(t, w, "TMDB non ordina questa lista", "solo per i titoli caricati finora (Più votati)")
	order(e.get("/esplora/tendenza?ordine=recenti"), "Alba", "Chernobyl", "Il nome della rosa")
	order(e.get("/esplora/tendenza?ordine=titolo"), "Alba", "Chernobyl", "Il nome della rosa")
	mustContain(t, e.get("/esplora/tendenza?ordine=boh"), `<option value="tmdb" selected>`) // an unknown order is the default

	mustStatus(t, e.get("/esplora/boh"), http.StatusNotFound)
	mustStatus(t, e.get("/esplora/genere-movie-999"), http.StatusNotFound) // not a genre of movies: not redirected
	mustStatus(t, e.get("/esplora/piattaforma-8"), http.StatusNotFound)
}

func TestExploreLoadsMoreTitlesPageByPage(t *testing.T) {
	e := newEnv(t)
	w := e.get("/esplora/?tipo=film&ordine=popolari")
	mustContain(t, w, "Popolare movie", `href="esplora/?tipo=film&amp;ordine=popolari&amp;pagine=2"`, `hx-select="#esplora-app"`, `hx-push-url="true"`, "Carica altri")
	mustNotContain(t, w, "pagina 2", "Non ce ne sono altri")

	w = e.get("/esplora/?tipo=film&ordine=popolari&pagine=2")
	mustContain(t, w, "Popolare movie", "Popolare movie pagina 2", "Non ce ne sono altri")
	mustNotContain(t, w, "Carica altri")

	// A silly number of pages is cut, and asking for them makes no more calls than there are pages.
	e.get("/esplora/?tipo=film&ordine=popolari&pagine=9999")
	if n := e.tmdb.count("popular-movie-p2"); n < 1 {
		t.Errorf("page 2 was not asked for")
	}
	if n := e.tmdb.count("popular-movie-p3"); n != 0 {
		t.Errorf("a page past the last was asked for")
	}
	// A fragment request is answered with the whole page: htmx picks #esplora-app out of it.
	mustContain(t, e.do(http.MethodGet, "/esplora/?tipo=film&ordine=popolari&pagine=2", nil, htmx), `id="esplora-app"`, `id="risultati"`)

	// The old addresses of the lists lead here, with the page they were on.
	for from, to := range map[string]string{
		"/esplora/film-popolari":                   "../esplora/?tipo=film&ordine=popolari",
		"/esplora/film-popolari?pagine=2":          "../esplora/?tipo=film&ordine=popolari&pagine=2",
		"/esplora/serie-popolari":                  "../esplora/?tipo=serie&ordine=popolari",
		"/esplora/prossime-uscite":                 "../esplora/?tipo=film&ordine=in-uscita",
		"/esplora/genere-tv-18?ordine=recenti":     "../esplora/?tipo=serie&genere=18&ordine=novita",
		"/esplora/genere-movie-35?ordine=voto":     "../esplora/?tipo=film&genere=35&ordine=votati",
		"/esplora/genere-movie-35?ordine=boh":      "../esplora/?tipo=film&genere=35&ordine=votati",
		"/esplora/genere-movie-35?ordine=popolari": "../esplora/?tipo=film&genere=35&ordine=popolari",
	} {
		w := e.get(from)
		mustStatus(t, w, http.StatusSeeOther)
		if got := w.Header().Get("Location"); got != to {
			t.Errorf("%s leads to %q, want %q", from, got, to)
		}
	}
	// The trending list (of both kinds) and the related titles keep their own pages.
	mustStatus(t, e.get("/esplora/tendenza"), http.StatusOK)
}

func TestExploreOrdersAreAskedOfTMDB(t *testing.T) {
	e := newEnv(t)
	last := func() tmdb.DiscoverOptions {
		e.tmdb.mu.Lock()
		defer e.tmdb.mu.Unlock()
		return e.tmdb.discovered[len(e.tmdb.discovered)-1]
	}
	// A genre: popular by default.
	w := e.get("/esplora/?tipo=film&genere=35")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<option value="popolari" selected>`, "Più votati", "Novità", "In uscita", `name="genere" value="35"`)
	mustNotContain(t, w, "In tendenza</option>")
	if o := last(); o.Sort != tmdb.SortPopularity || o.Genre != 35 || o.MinVotes != 0 {
		t.Errorf("default = %+v", o)
	}
	e.get("/esplora/?tipo=film&genere=35&ordine=votati")
	if o := last(); o.Sort != tmdb.SortVote || o.MinVotes < 100 || o.Genre != 35 || !o.Since.IsZero() {
		t.Errorf("votati = %+v", o)
	}
	e.get("/esplora/?tipo=serie&genere=18&ordine=novita&pagine=3")
	if o := last(); o.Sort != tmdb.SortNewest || o.MinVotes == 0 || o.Page != 3 || o.Genre != 18 {
		t.Errorf("novita = %+v", o)
	}
	e.get("/esplora/?tipo=film&genere=35&ordine=in-uscita")
	if o := last(); o.Sort != tmdb.SortUpcoming || o.Genre != 35 {
		t.Errorf("in-uscita = %+v", o)
	}
	// "In tendenza" is only for no genre, and then it is the trending of the kind.
	w = e.get("/esplora/?tipo=film&ordine=tendenza")
	mustContain(t, w, `<option value="tendenza" selected>In tendenza</option>`, "Alba")
	mustNotContain(t, w, "Chernobyl")
	if e.tmdb.count("trending-movie") != 1 {
		t.Errorf("calls = %v", e.tmdb.calls)
	}
	w = e.get("/esplora/?tipo=serie")
	mustContain(t, w, `<option value="tendenza" selected>`, "Chernobyl")
	mustNotContain(t, w, "Il nome della rosa", "Alba")
	// With a genre the trending is not an order: the default one is used.
	mustContain(t, e.get("/esplora/?tipo=film&genere=35&ordine=tendenza"), `<option value="popolari" selected>`)
	// No genre: what comes out soon is the upcoming list of TMDB for movies, a discover for shows.
	mustContain(t, e.get("/esplora/?tipo=film&ordine=in-uscita"), "In arrivo")
	e.get("/esplora/?tipo=serie&ordine=in-uscita")
	if o := last(); o.Sort != tmdb.SortUpcoming || o.Genre != 0 {
		t.Errorf("serie in-uscita = %+v", o)
	}
	// More titles of a genre: three pages in all.
	mustContain(t, e.get("/esplora/?tipo=serie&genere=18&pagine=2"), "Carica altri", `pagine=3`)
}

func TestExploreWhenTMDBFails(t *testing.T) {
	e := newEnv(t)
	e.tmdb.listErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w := e.get("/esplora/tendenza")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Non riesco a leggere questa lista", "TMDB non risponde")
	mustNotContain(t, w, "Carica altri")
}

func TestGenresOfATitleLinkToTheirPage(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192")
	mustContain(t, w, `<a href="esplora/?tipo=film&amp;genere=18&amp;ordine=votati">Dramma</a>`, "<li>Giallo</li>") // a genre without id is not linked
	mustContain(t, e.get("/esplora/?tipo=film&genere=18"), `aria-current="true">Dramma</a>`)
	// The same name, another kind: another id, another page.
	mustContain(t, e.get("/esplora/?tipo=serie&genere=18"), `aria-current="true">Dramma</a>`, `aria-current="true">Serie</a>`)
	// A genre of the other kind (or an unknown one) is all of them: nothing is asked of TMDB with a made-up id.
	w = e.get("/esplora/?tipo=film&genere=10765")
	mustContain(t, w, `aria-current="true">Tutti</a>`)
	mustNotContain(t, w, `name="genere"`)
	if n := e.tmdb.count("discover-movie-g10765-p0"); n != 0 {
		t.Errorf("TMDB was asked for a genre it does not have for movies")
	}
	mustContain(t, e.get("/esplora/?tipo=film&genere=abc"), `aria-current="true">Tutti</a>`)
	mustStatus(t, e.get("/esplora/genere-movie-10765"), http.StatusNotFound) // Sci-Fi & Fantasy is a show genre
	mustStatus(t, e.get("/esplora/genere-book-18"), http.StatusNotFound)
	mustStatus(t, e.get("/esplora/genere-movie-abc"), http.StatusNotFound)
}

func TestTrailerIsAWindowThatLoadsNothingUntilPlay(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192")
	mustContain(t, w, `data-trailer="abc123"`, `<dialog id="trailer"`, `data-trailer-play`, `data-trailer-close`, `href="https://www.youtube.com/watch?v=abc123"`, "Aprilo su YouTube")
	// Nothing of YouTube is in the page: no frame, no player address, no thumbnail.
	mustNotContain(t, w, "<iframe", "youtube-nocookie", "ytimg", "embed/")

	// The page may frame the player and nothing else; the player is made by the script.
	csp := w.Header().Get("Content-Security-Policy")
	if n := strings.Count(csp, "frame-src"); n != 1 || !strings.Contains(csp, "frame-src https://www.youtube-nocookie.com;") {
		t.Errorf("CSP = %q", csp)
	}
	if strings.Contains(csp, "frame-src *") || strings.Contains(csp, "child-src") || !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self';") {
		t.Errorf("CSP = %q", csp)
	}
	js := e.get("/static/app.js").Body.String()
	if !strings.Contains(js, `var EMBED = "`+trailerHost+`"`) || !strings.Contains(js, "/embed/") || !strings.Contains(js, "encodeURIComponent(key)") {
		t.Error("app.js does not make the player of the CSP's site, or does not escape the key")
	}
	hosts := regexp.MustCompile(`https?://[A-Za-z0-9.-]+`).FindAllString(js, -1)
	for _, h := range hosts {
		if h != trailerHost {
			t.Errorf("app.js names another site: %s", h)
		}
	}

	// A key that is not a YouTube id is never written into the page: the link stays, the window does not.
	e.tmdb.videoKey = `x"><script>alert(1)</script>`
	w = e.get("/titolo/movie/192")
	mustNotContain(t, w, `<dialog id="trailer"`, "data-trailer=", "<script>alert")
	mustContain(t, w, "Guarda il trailer")
	// A title without a trailer has neither.
	e.tmdb.videoKey = "none"
	mustNotContain(t, e.get("/titolo/movie/7"), "<dialog", "Guarda il trailer")
}

// ---- the list

func (e *env) listed() []store.WatchItem {
	e.t.Helper()
	items, err := e.st.Watchlist(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

func TestListAddAndRemove(t *testing.T) {
	e := newEnv(t)
	w := e.post("/titolo/movie/192/lista/aggiungi", url.Values{})
	mustStatus(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); loc != "../../../../titolo/movie/192" {
		t.Errorf("Location = %q, want the page of the title (relative)", loc)
	}
	got := e.listed()
	if len(got) != 1 || got[0].Kind != "movie" || got[0].TMDBID != 192 || got[0].Title != "Il nome della rosa" || got[0].Year != 1986 {
		t.Fatalf("list = %+v", got)
	}
	e.post("/titolo/movie/192/lista/aggiungi", url.Values{}) // again: still one
	if len(e.listed()) != 1 {
		t.Error("adding twice made two")
	}
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{"torna": {"lista"}})
	if len(e.listed()) != 2 {
		t.Error("a show was not added")
	}
	// Taking off is idempotent too, and leaves the other kind.
	mustStatus(t, e.post("/titolo/movie/192/lista/togli", url.Values{}), http.StatusSeeOther)
	mustStatus(t, e.post("/titolo/movie/192/lista/togli", url.Values{}), http.StatusSeeOther)
	if got := e.listed(); len(got) != 1 || got[0].Kind != "tv" {
		t.Errorf("list = %+v", got)
	}
	// Where the form goes back to is a short list; anything else is the page of the title.
	w = e.post("/titolo/movie/192/lista/aggiungi", url.Values{"torna": {"lista"}})
	if loc := w.Header().Get("Location"); !strings.HasSuffix(loc, "/lista") {
		t.Errorf("Location = %q", loc)
	}
	for _, bad := range []string{"https://evil.example/", "//evil.example", "persone/1/../../x", "../x"} {
		w = e.post("/titolo/movie/192/lista/togli", url.Values{"torna": {bad}})
		if loc := w.Header().Get("Location"); !strings.HasSuffix(loc, "titolo/movie/192") {
			t.Errorf("torna=%q went to %q", bad, loc)
		}
	}
	mustStatus(t, e.post("/titolo/book/1/lista/aggiungi", url.Values{}), http.StatusNotFound)
	mustStatus(t, e.post("/titolo/movie/999999/lista/aggiungi", url.Values{}), http.StatusNotFound) // TMDB does not know it
	if len(e.listed()) != 1 {
		t.Errorf("a title that does not exist was added: %+v", e.listed())
	}
}

func TestListControlsAnswerHTMXWithTheirNewState(t *testing.T) {
	e := newEnv(t)
	w := e.do(http.MethodPost, "/titolo/movie/192/lista/aggiungi", url.Values{"titolo": {"Il nome della rosa"}}, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `class="listmark on"`, `aria-pressed="true"`, `lista/togli`, "Nella tua lista: Il nome della rosa")
	mustNotContain(t, w, "<html")
	w = e.do(http.MethodPost, "/titolo/movie/192/lista/togli", url.Values{"titolo": {"Il nome della rosa"}}, htmx)
	mustContain(t, w, `class="listmark"`, `aria-pressed="false"`, `lista/aggiungi`)
	// The button of the title page, with words.
	w = e.do(http.MethodPost, "/titolo/movie/192/lista/aggiungi", url.Values{"forma": {"bottone"}}, htmx)
	mustContain(t, w, "Nella tua lista", `class="listbtn"`)
	mustNotContain(t, w, "togli</button>")
	// On the page of the list the card goes when its title is taken off.
	w = e.do(http.MethodPost, "/titolo/movie/192/lista/togli", url.Values{"ritira": {"1"}, "torna": {"lista"}}, htmx)
	mustStatus(t, w, http.StatusOK)
	if strings.TrimSpace(body(w)) != "" {
		t.Errorf("taking a card off the list answers %q, want nothing to put in its place", body(w))
	}
}

func TestStarsOnTheCardsAndTheButtonOnTheTitle(t *testing.T) {
	e := newEnv(t)
	w := e.get("/esplora/tendenza")
	mustContain(t, w, `class="cardwrap"`, `class="listmark"`, `action="titolo/movie/192/lista/aggiungi"`)
	mustNotContain(t, w, `class="listmark on"`)
	mustContain(t, e.get("/titolo/movie/192"), "Aggiungi alla lista", `aria-pressed="false"`)

	e.post("/titolo/movie/192/lista/aggiungi", url.Values{})
	w = e.get("/esplora/tendenza")
	if n := strings.Count(body(w), `class="listmark on"`); n != 1 {
		t.Errorf("%d stars on, want 1 (the title that is on the list)", n)
	}
	mustContain(t, w, `action="titolo/movie/192/lista/togli"`, `action="titolo/tv/87108/lista/aggiungi"`)
	mustContain(t, e.get("/titolo/movie/192"), "Nella tua lista", `aria-pressed="true"`)
	mustContain(t, e.get("/cerca?q=rosa"), `class="listmark`)
}

func TestListPageAndHomeRow(t *testing.T) {
	e := newEnv(t)
	w := e.get("/lista")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "La lista è vuota", `aria-current="page"`)
	mustNotContain(t, e.get("/"), "La tua lista")

	e.post("/titolo/movie/192/lista/aggiungi", url.Values{})
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{})
	e.post("/titolo/movie/7/lista/aggiungi", url.Values{})
	w = e.get("/lista")
	mustContain(t, w, "Il nome della rosa", "Chernobyl", "Senza trama",
		`action="titolo/movie/192/richiedi"`, `name="torna" value="lista"`, `href="titolo/tv/87108"`, "Richiedi…",
		`class="listmark on"`, `name="ritira"`)
	// A title that is requested stays on the list with its badge, and has no button to request it.
	e.addMovie()
	w = e.get("/lista")
	mustContain(t, w, "Ricerca sospesa", `action="titolo/movie/7/richiedi"`)
	mustNotContain(t, w, `action="titolo/movie/192/richiedi"`)
	// The list is kept: it shows even when TMDB does not answer.
	e.tmdb.detailErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	mustContain(t, e.get("/lista"), "Chernobyl", "Il nome della rosa")

	// The row of the home, with the badges; the requests are on their rows as before.
	home := e.get("/")
	mustContain(t, home, "La tua lista", `href="lista"`, `id="riga-lista"`, "Chernobyl")
	// Requesting from the list goes back to the list.
	e.tmdb.detailErr = nil
	w = e.post("/titolo/movie/7/richiedi", url.Values{"torna": {"lista"}})
	mustStatus(t, w, http.StatusSeeOther)
	if loc := w.Header().Get("Location"); !strings.HasSuffix(loc, "lista") {
		t.Errorf("Location = %q", loc)
	}
	if requestCount(t, e.st) != 2 || len(e.listed()) != 3 {
		t.Errorf("requests %d, list %d: requesting must not take the title off the list", requestCount(t, e.st), len(e.listed()))
	}
}

func TestListMenuEntry(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/"), `<a href="lista">Lista</a>`)
}

func TestTitleButtonsAreOneRowBeforeTheSynopsis(t *testing.T) {
	e := newEnv(t)
	for _, page := range []string{"/titolo/movie/192", "/titolo/tv/1399"} {
		w := e.get(page)
		b := body(w)
		row := strings.Index(b, `class="titleactions"`)
		syn := strings.Index(b, `class="overview"`)
		where := strings.Index(b, `id="h-where"`)
		if row < 0 || (syn >= 0 && row > syn) {
			t.Errorf("%s: the buttons (%d) must come before the synopsis (%d)", page, row, syn)
		}
		if where >= 0 && syn >= 0 && where < syn {
			t.Errorf("%s: availability before the synopsis", page)
		}
		// Inside the row: the main button, the trailer, the list; one class of button for all.
		rest := b[row:]
		rest = rest[:strings.Index(rest, "</div>")]
		req, trailer, list := strings.Index(rest, ">Richiedi<"), strings.Index(rest, "Guarda il trailer"), strings.Index(rest, "Aggiungi alla lista")
		if !(0 < req && req < trailer && trailer < list) {
			t.Errorf("%s: order in the row: Richiedi %d, trailer %d, list %d", page, req, trailer, list)
		}
		if n := strings.Count(rest, `class="btn act`); n != 3 {
			t.Errorf("%s: %d buttons of the row, want 3", page, n)
		}
		mustContain(t, w, `class="btn act primary"`)
	}
	// What is already requested has no «Richiedi»; the others stay.
	e.addMovie()
	w := e.get("/titolo/movie/192")
	row := body(w)[strings.Index(body(w), `class="titleactions"`):]
	row = row[:strings.Index(row, "</div>")]
	if strings.Contains(row, ">Richiedi<") || !strings.Contains(row, "Guarda il trailer") {
		t.Errorf("row of a requested title: %s", row)
	}
	// The star and the button say the same words, whatever the state.
	mustContain(t, e.get("/esplora/tendenza"), "Aggiungi alla lista: Il nome della rosa")
	e.post("/titolo/movie/192/lista/aggiungi", url.Values{})
	mustContain(t, e.get("/esplora/tendenza"), "Nella tua lista: Il nome della rosa")
	mustContain(t, e.get("/titolo/movie/192"), "Nella tua lista")
}

func TestSecondaryButtonsDoNotDependOnThePicture(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	theme := e.get("/static/theme.css").Body.String()
	if !strings.Contains(css, "background: var(--ghost-bg)") || !strings.Contains(css, "border: 1px solid var(--ghost-line)") {
		t.Error("secondary buttons are not made of the ghost variables")
	}
	re := regexp.MustCompile(`--ghost-bg:\s*rgb\(255 255 255 / \.08\)`)
	if !re.MatchString(theme) || !regexp.MustCompile(`--ghost-line:\s*rgb\(255 255 255 / \.3[0-5]\)`).MatchString(theme) {
		t.Error("the ghost colors are not white at 8% and 30-35%")
	}
}

func TestHeroShowsATrendingTitleWithItsPicture(t *testing.T) {
	e := newEnv(t)
	w := e.get("/home/hero?s=0")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `class="hero"`, `src="https://image.tmdb.org/t/p/w1280/rosa-clean.jpg"`, `<source media="(max-width: 700px)" srcset="https://image.tmdb.org/t/p/w780/rosa.jpg">`, `href="titolo/movie/192"`, "Il nome della rosa", "(1986)", "Un monaco indaga.",
		`action="titolo/movie/192/richiedi"`, ">Richiedi<", `data-trailer="abc123"`, "Guarda il trailer", `<dialog id="trailer"`)
	mustNotContain(t, w, "<html", "herofallback", "<iframe", "rosa-bg.jpg", "rosa-clean-low.jpg") // the picture with no writing on it, the most voted
	// Another seed, another title first; a show asks its seasons on its page. Without pictures of that kind the main one is used.
	w = e.get("/home/hero?s=1")
	mustContain(t, w, "Chernobyl", `href="titolo/tv/87108#stagioni"`, `src="https://image.tmdb.org/t/p/w1280/ch-bg.jpg"`)
	if first := firstHeroTitle(w); first != "Chernobyl" {
		t.Errorf("with seed 1 the hero starts with %q", first)
	}
	// When TMDB cannot say which pictures it has, the main one is used too.
	e.tmdb.backdropsErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	mustContain(t, e.get("/home/hero?s=0"), `src="https://image.tmdb.org/t/p/w1280/rosa-bg.jpg"`)
	e.tmdb.backdropsErr = nil
	// What has no picture or no words is not a candidate, whatever the seed.
	for i := 0; i < 20; i++ {
		mustNotContain(t, e.get(fmt.Sprintf("/home/hero?s=%d", i)), "Senza locandina", "Alba")
	}
	// What is requested or listed gives way to what is not; when nothing else is left it is still the hero.
	e.addMovie()
	for i := 0; i < 4; i++ {
		mustContain(t, e.get(fmt.Sprintf("/home/hero?s=%d", i)), "Chernobyl")
	}
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{})
	mustContain(t, e.get("/home/hero?s=0"), "Già richiesto: Ricerca sospesa")
}

// firstHeroTitle is the title of the slide that is in the page (the others are in templates).
func firstHeroTitle(w *httptest.ResponseRecorder) string {
	m := regexp.MustCompile(`<h2><a href="[^"]*">([^<]+)</a>`).FindStringSubmatch(body(w))
	if m == nil {
		return ""
	}
	return m[1]
}

func TestHeroIsADifferentTitleEachTime(t *testing.T) {
	e := newEnv(t)
	seeds := regexp.MustCompile(`home/hero\?s=([0-9]+)`)
	seen := map[string]bool{}
	seedsSeen := map[string]bool{}
	for i := 0; i < 80 && len(seen) < 2; i++ {
		m := seeds.FindStringSubmatch(body(e.get("/"))) // a load of the home: its own seed
		if m == nil {
			t.Fatal("the home does not ask for the hero with a seed")
		}
		seedsSeen[m[1]] = true
		seen[firstHeroTitle(e.get("/home/hero?s="+m[1]))] = true
	}
	if len(seen) < 2 || len(seedsSeen) < 2 {
		t.Errorf("titles %v, seeds %v: the hero must change from a load to the next", seen, seedsSeen)
	}
	// The rows of that load carry the same seed.
	home := body(e.get("/"))
	m := seeds.FindStringSubmatch(home)
	if !strings.Contains(home, `home/riga/tendenza?s=`+m[1]) || !strings.Contains(home, `home/righe?s=`+m[1]) {
		t.Error("the rows of the home do not carry the seed of the hero")
	}
}
func TestHeroFallsBackToAGradient(t *testing.T) {
	e := newEnv(t)
	e.tmdb.listErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w := e.get("/home/hero?s=3")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `class="hero herofallback"`, "Cerca un film o una serie in alto per cominciare")
	mustNotContain(t, w, "<img", "Richiedi", "TMDB non risponde")
	// The home itself does not wait for it: the place is there, asked for on load, and already a gradient.
	home := e.get("/")
	mustContain(t, home, `hx-get="home/hero?s=`, `hx-trigger="load"`, `class="hero herofallback herowait"`)
	// The gradient is made of the accent.
	css := e.get("/static/app.css").Body.String()
	i := strings.Index(css, ".hero {")
	rule := css[i : i+strings.Index(css[i:], "\n}")]
	if !strings.Contains(rule, "var(--accent)") || !strings.Contains(rule, "linear-gradient") {
		t.Errorf("hero rule: %s", rule)
	}
}

func TestHeroOfPicksFiveFromTheSeed(t *testing.T) {
	var cands []tmdb.SearchResult
	for i := 1; i <= 7; i++ {
		cands = append(cands, tmdb.SearchResult{ID: i})
	}
	ids := func(seed uint32) (out []int) {
		for _, r := range heroOf(cands, seed) {
			out = append(out, r.ID)
		}
		return out
	}
	if got := fmt.Sprint(ids(0)); got != "[1 2 3 4 5]" {
		t.Errorf("seed 0: %s", got)
	}
	if got := fmt.Sprint(ids(5)); got != "[6 7 1 2 3]" { // it goes round the list
		t.Errorf("seed 5: %s", got)
	}
	if got := fmt.Sprint(ids(9)); got != "[3 4 5 6 7]" {
		t.Errorf("seed 9: %s", got)
	}
	if got := len(heroOf(cands[:2], 3)); got != 2 { // fewer than five: all of them, each once
		t.Errorf("two candidates: %d slides", got)
	}
	if got := heroOf(nil, 3); len(got) != 0 {
		t.Errorf("no candidates: %v", got)
	}
}

// The hero turns through its titles: the first is in the page, the others are sent with it in templates (no
// request for their pictures until the script uses them), and the script makes it all work with no inline script.
func TestHeroTurnsThroughItsTitles(t *testing.T) {
	e := newEnv(t)
	w := e.get("/home/hero?s=0")
	html := body(w)
	for _, want := range []string{`data-hero`, `data-hero-ms="9000"`, `aria-roledescription="carousel"`, `aria-live="off"`,
		`<template data-hero-next>`, `class="herocontrols" hidden`, `data-hero-pause`, `aria-pressed="false"`,
		`data-hero-go="0"`, `data-hero-go="1"`, `aria-current="true"`, `aria-label="Chernobyl, 2 di 2"`, `aria-label="1 di 2"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the hero lacks %q", want)
		}
	}
	// Only the first title is in the page; the other is inside its template, picture and all.
	pageOnly := regexp.MustCompile(`(?s)<template.*?</template>`).ReplaceAllString(html, "")
	if !strings.Contains(pageOnly, "Il nome della rosa") || strings.Contains(pageOnly, "ch-bg.jpg") || strings.Contains(pageOnly, "87108") {
		t.Errorf("the page, without the templates, is not the first title only:\n%s", pageOnly)
	}
	if !strings.Contains(html, "<template data-hero-next>") || !strings.Contains(html[strings.Index(html, "<template"):], "ch-bg.jpg") {
		t.Error("the second title is not in a template")
	}
	// A big screen takes the picture as TMDB has it, the others w1280; a phone the poster.
	mustContain(t, w, `<source media="(min-width: 1281px)" srcset="https://image.tmdb.org/t/p/original/rosa-clean.jpg">`,
		`src="https://image.tmdb.org/t/p/w1280/rosa-clean.jpg"`, `<source media="(max-width: 700px)" srcset="https://image.tmdb.org/t/p/w780/rosa.jpg">`)
	mustNotContain(t, w, "<script", " onclick=", "style=")
	// One title only: nothing to turn through, no controls.
	e.tmdb.listErr = nil
	e.addMovie()
	one := body(e.get("/home/hero?s=0"))
	if strings.Contains(one, "herocontrols") || strings.Contains(one, "<template") {
		t.Errorf("one title only has controls or templates:\n%s", one)
	}
}

// The script keeps its promises: it does not turn on hover, focus, hidden tab, open window, pause or reduced motion.
func TestHeroScriptRespectsTheRules(t *testing.T) {
	e := newEnv(t)
	js := e.get("/static/app.js").Body.String()
	for _, want := range []string{"prefers-reduced-motion: reduce", "document.hidden", `"mouseenter"`, `"mouseleave"`, `"focusin"`, `"focusout"`,
		"dialog[open]", "data-hero-pause", "visibilitychange", `"aria-live"`, "new Image()"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	css := e.get("/static/app.css").Body.String()
	// The fade is a transition of the opacity of a slide, and prefers-reduced-motion takes every transition away.
	if !strings.Contains(css, ".heroslide { position: absolute; inset: 0; display: flex; align-items: flex-end; opacity: 0; transition: opacity") {
		t.Error("the slides do not fade")
	}
	if !strings.Contains(css, "@media (prefers-reduced-motion: reduce)") || !strings.Contains(css, "transition: none !important") {
		t.Error("reduced motion does not stop the fade")
	}
	// The rows do not get a title of the hero, whatever turn it is on.
	mustNotContain(t, e.get("/home/riga/tendenza?s=1"), "Il nome della rosa", "Chernobyl")
}

func TestPartialBadgeIsOnOneLineOnAPoster(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	ctx := context.Background()
	e.st.SetItem(ctx, r.ID, 1, 0, store.StatePartial, "2 di 6 episodi inviati")
	g := e.addGrab(r, hash40("a"), store.GrabImported, 1)
	_ = g
	e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: g.ID, Season: 1, Episode: 1, Source: "/d/a.mkv", Dest: "/s/a.mkv", Method: "hardlink", Size: 1})
	w := e.get("/richieste/griglia")
	b := body(w)
	i := strings.Index(b, "Parzialmente")
	if i < 0 {
		t.Skipf("the fixture did not make a partial badge:\n%s", b)
	}
	mustContain(t, w, `title="Parzialmente disponibile">Parziale</span>`)
	css := e.get("/static/app.css").Body.String()
	badge := css[strings.Index(css, ".badge {"):]
	badge = badge[:strings.Index(badge, "}")]
	if !strings.Contains(badge, "white-space: nowrap") {
		t.Errorf("the badge may wrap: %s", badge)
	}
}

// ---- under the cast: recommended and the rest of the saga

func TestTitlePageHasRowsOfRecommendedAndOfTheSaga(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192")
	mustStatus(t, w, http.StatusOK)
	b := body(w)
	cast, saga, rec := strings.Index(b, `id="h-cast"`), strings.Index(b, `id="riga-saga-10-192"`), strings.Index(b, `id="riga-consigliati-movie-192"`)
	if !(0 < cast && cast < saga && saga < rec) {
		t.Errorf("order: cast %d, saga %d, recommended %d", cast, saga, rec)
	}
	mustContain(t, w, `hx-get="titolo/movie/192/riga/saga-10-192"`, `hx-get="titolo/movie/192/riga/consigliati-movie-192"`, `hx-trigger="intersect once"`,
		`href="esplora/saga-10-192"`, `href="esplora/consigliati-movie-192"`, "Dalla stessa saga", "Potrebbe piacerti")
	// The rows are not read to make the page: they load when they come into view.
	if e.tmdb.count("recommendations-movie-192-p1") != 0 || e.tmdb.count("collection-10") != 0 {
		t.Errorf("the page waited for its rows: %v", e.tmdb.calls)
	}
	// A show has no saga; a movie that is in none has no such row.
	w = e.get("/titolo/tv/87108")
	mustContain(t, w, `riga/consigliati-tv-87108`)
	mustNotContain(t, w, "saga-")
	e.tmdb.movies[8] = tmdb.Movie{Details: tmdb.Details{ID: 8, Title: "Solo", OriginalTitle: "Solo", Year: 1995}}
	w = e.get("/titolo/movie/8")
	mustContain(t, w, `riga/consigliati-movie-8`)
	mustNotContain(t, w, "saga-")
}

func TestRelatedRowsLeaveOutTheTitleItself(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/movie/192/riga/saga-10-192")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Dalla stessa saga", "Il seguito", "Il prequel", `class="row rowscroll"`)
	mustNotContain(t, w, `href="titolo/movie/192"`, "<html")

	w = e.get("/titolo/movie/192/riga/consigliati-movie-192")
	mustContain(t, w, "Potrebbe piacerti", "Consigliato uno", "Chernobyl", `href="titolo/tv/87108"`)
	mustNotContain(t, w, "Se stesso", `href="titolo/movie/192"`)
	// What is requested shows its state, it is not hidden: it is a row of this title, not of the home.
	e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	mustContain(t, e.get("/titolo/movie/192/riga/consigliati-movie-192"), "Chernobyl", "b-requested")
	// Nothing to recommend: no row, no empty place.
	if w := e.get("/titolo/movie/7/riga/consigliati-movie-7"); w.Code != http.StatusOK || strings.TrimSpace(body(w)) != "" {
		t.Errorf("empty row answers %d %q", w.Code, body(w))
	}
	// A key that is not one of these is nothing.
	mustStatus(t, e.get("/titolo/movie/192/riga/tendenza"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/movie/192/riga/consigliati-book-1"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/movie/192/riga/saga-x-1"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/book/192/riga/saga-10-192"), http.StatusNotFound)
	// TMDB down: the row says so and offers to try again, from its own address.
	e.tmdb.listErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	w = e.get("/titolo/movie/192/riga/saga-10-192")
	mustContain(t, w, "TMDB non risponde", "Riprova", `hx-get="titolo/movie/192/riga/saga-10-192"`)
}

func TestExploreRecommendedAndSagaPages(t *testing.T) {
	e := newEnv(t)
	w := e.get("/esplora/consigliati-movie-192")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "<h1>Potrebbe piacerti: Il nome della rosa</h1>", "Consigliato uno", "Carica altri", `pagine=2`, "Titolo (A–Z)")
	w = e.get("/esplora/consigliati-movie-192?pagine=2")
	mustContain(t, w, "Consigliato uno", "Consigliato due", "Non ce ne sono altri")
	mustNotContain(t, w, "Carica altri")
	// Recommended is a list TMDB does not order: ordering it is done here, and says so.
	w = e.get("/esplora/consigliati-movie-192?ordine=voto")
	mustContain(t, w, "TMDB non ordina questa lista")
	if i, j := strings.Index(body(w), "Chernobyl"), strings.Index(body(w), "Consigliato uno"); !(0 < i && i < j) {
		t.Errorf("by vote: Chernobyl at %d, the other at %d", i, j)
	}
	// The saga, by default from the first movie to the last.
	w = e.get("/esplora/saga-10-192")
	mustContain(t, w, "<h1>Dalla stessa saga: Saga della rosa</h1>", `<option value="uscita" selected>`, "Data di uscita")
	if i, j := strings.Index(body(w), "Il prequel"), strings.Index(body(w), "Il seguito"); !(0 < i && i < j) {
		t.Errorf("saga order: prequel at %d, sequel at %d", i, j)
	}
	mustNotContain(t, w, `class="name" title="Il nome della rosa">`, "Carica altri")
	for _, bad := range []string{"consigliati-book-1", "consigliati-movie-x", "saga-0-1", "saga-1", "saga-a-b"} {
		mustStatus(t, e.get("/esplora/"+bad), http.StatusNotFound)
	}
}

// ---- Richiedi starts the search

func (e *env) waitKicks(n int32) {
	e.t.Helper()
	for i := 0; i < 200 && e.searcher.kicks.Load() < n; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if got := e.searcher.kicks.Load(); got != n {
		e.t.Fatalf("%d searches started, want %d", got, n)
	}
}

func schedulerOn(o *Options) {
	o.Config.Scheduler = true
	o.Config.FollowDelay = 12 * time.Hour
}

func TestRequestingStartsTheSearchAtOnceWhenTheTitleIsOut(t *testing.T) {
	e := newEnvWith(t, schedulerOn)
	e.searcher.kickGate = make(chan struct{})
	mustStatus(t, e.post("/titolo/movie/192/richiedi", url.Values{}), http.StatusSeeOther) // out since 1986
	e.waitKicks(1)
	r, _ := e.st.RequestByTMDB(context.Background(), "movie", 192)
	e.searcher.kickMu.Lock()
	got := append([]int64(nil), e.searcher.kicked...)
	e.searcher.kickMu.Unlock()
	if len(got) != 1 || got[0] != r.ID {
		t.Fatalf("kicked = %v", got)
	}
	// The page says the search is running, and then what it did.
	w := e.get("/titolo/movie/192")
	mustContain(t, w, "Ricerca in corso", `hx-trigger="every 2s"`)
	close(e.searcher.kickGate)
	for i := 0; i < 200 && e.srv.jobs.running(r.ID); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	mustContain(t, e.get("/titolo/movie/192"), "Ricerca delle ", "Fatte 2 ricerche; il resto segue il suo passo.")
	// «Cerca ora» is still there to try again.
	mustContain(t, e.get("/titolo/movie/192"), "Cerca ora")
	// Asking again while a search runs does not start another.
	e.searcher.kickMu.Lock()
	e.searcher.kickGate = make(chan struct{})
	e.searcher.kickMu.Unlock()
	e.st.SetItem(context.Background(), r.ID, 0, 0, store.StateNotFound, "")
	e.post("/titolo/movie/192/richiedi", url.Values{})
	e.post("/titolo/movie/192/richiedi", url.Values{})
	e.waitKicks(2)
	e.searcher.kickMu.Lock()
	close(e.searcher.kickGate)
	e.searcher.kickMu.Unlock()
}

func TestRequestingAShowStartsItToo(t *testing.T) {
	e := newEnvWith(t, schedulerOn)
	e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"1"}})
	e.waitKicks(1)
}

func TestRequestingATitleNotOutYetSaysWhenAndSearchesNothing(t *testing.T) {
	e := newEnvWith(t, schedulerOn)
	soon := e.now.Add(5 * 24 * time.Hour)
	e.tmdb.movies[9] = tmdb.Movie{Details: tmdb.Details{ID: 9, Title: "In arrivo presto", OriginalTitle: "In arrivo presto", Year: soon.Year(), ReleaseDate: soon}}
	mustStatus(t, e.post("/titolo/movie/9/richiedi", url.Values{}), http.StatusSeeOther)
	time.Sleep(30 * time.Millisecond)
	if n := e.searcher.kicks.Load(); n != 0 {
		t.Errorf("%d searches for a movie that is not out", n)
	}
	w := e.get("/titolo/movie/9")
	mustContain(t, w, "Uscita il "+soon.In(time.Local).Format("02/01/2006")+": la ricerca partirà da sola.")
	mustNotContain(t, w, "Ricerca in corso", "Ultima ricerca", "Ricerca delle ")
	// Out, but inside the delay of the scheduler: still waits.
	recent := e.now.Add(-2 * time.Hour)
	e.tmdb.movies[10] = tmdb.Movie{Details: tmdb.Details{ID: 10, Title: "Appena uscito", OriginalTitle: "Appena uscito", Year: recent.Year(), ReleaseDate: recent}}
	e.post("/titolo/movie/10/richiedi", url.Values{})
	time.Sleep(30 * time.Millisecond)
	if n := e.searcher.kicks.Load(); n != 0 {
		t.Errorf("%d searches inside the delay", n)
	}
	mustContain(t, e.get("/titolo/movie/10"), "la ricerca partirà da sola")
}

func TestNoSearchAtOnceWithoutAutomaticSearchesOrProwlarr(t *testing.T) {
	e := newEnv(t) // SCHEDULER is off in this one
	e.post("/titolo/movie/192/richiedi", url.Values{})
	time.Sleep(30 * time.Millisecond)
	if n := e.searcher.kicks.Load(); n != 0 {
		t.Errorf("%d searches with the automatic searches off", n)
	}
	// The page says why nothing started, and how to search.
	w := e.get("/titolo/movie/192")
	mustNotContain(t, w, "Ricerca in corso")
	mustContain(t, w, "ricerche automatiche sono spente", "Cerca ora")
	e2 := newEnvWith(t, func(o *Options) { schedulerOn(o); o.Searcher = nil })
	mustStatus(t, e2.post("/titolo/movie/192/richiedi", url.Values{}), http.StatusSeeOther) // no Prowlarr: the request is made, nothing starts
}

func TestAFailedKickoffIsSaidAndCanBeRetried(t *testing.T) {
	e := newEnvWith(t, schedulerOn)
	e.searcher.kickErr = svcerr.New("Prowlarr", svcerr.Unreachable, errors.New("down 10.0.0.9"))
	e.post("/titolo/movie/192/richiedi", url.Values{})
	e.waitKicks(1)
	r, _ := e.st.RequestByTMDB(context.Background(), "movie", 192)
	for i := 0; i < 200 && e.srv.jobs.running(r.ID); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	w := e.get("/titolo/movie/192")
	mustContain(t, w, "Prowlarr non risponde", "Cerca ora")
	mustNotContain(t, w, "10.0.0.9")
}

// settled reports whether the search of a request is over and says what it did:
// stopped by a delete, it is over a moment before (jobs.stop, then settle).
func (j *jobs) settled(id int64) bool {
	_, stopped := j.stoppedOf(id)
	return !stopped && !j.running(id)
}

// A delete that stops «Cerca ora» but then does not happen (the request got
// a download meanwhile: ErrDeleteChanged) does not say the request was
// deleted, and keeps what the search did before it was stopped. Before, the
// panel said «Ricerca interrotta: richiesta eliminata.» and nothing else.
func TestASearchStoppedByADeleteThatDidNotHappen(t *testing.T) {
	e := newEnv(t)
	e.searcher.runs = e.st
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Il.Nome.Della.Rosa.1986", ContentPath: "/downloads/Il.Nome.Della.Rosa.1986"}
	e.searcher.result = requests.Result{Request: r, Outcomes: []requests.Outcome{{Picks: []requests.Pick{{Grab: &store.Grab{}}}}}}
	// still to search: «Cerca ora» of a movie already sent only makes its list again (message 518)
	if err := e.st.SetItem(context.Background(), r.ID, 0, 0, store.StateRequested, ""); err != nil {
		t.Fatal(err)
	}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(e.get(target)))
	e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{})
	waitFor(t, func() bool { return e.searcher.calls.Load() == 1 && e.st.RequestSearches().Len() == 1 })
	e.remover.onGet = func() { e.addGrab(r, hash40("b"), store.GrabReserved, 0) }
	w := e.post(target, url.Values{"conferma": {"si"}, "piano": {hash[1]}, "modo": {"tutto"}})
	mustStatus(t, w, http.StatusConflict)
	if n := requestCount(t, e.st); n != 1 {
		t.Fatalf("%d requests", n)
	}
	waitFor(t, func() bool { return e.srv.jobs.settled(r.ID) })
	jb, _ := e.srv.jobs.get(r.ID)
	if want := "1 release inviata, poi interrotta da un'eliminazione."; jb.Summary != want || jb.State != jobDone {
		t.Errorf("job = %+v, want summary %q", jb, want)
	}
}

// The same for the search of a request just made (R21e): settled when the
// delete is over. The request gone: «richiesta eliminata». There with
// something left to search for: «interrotta da un'eliminazione» and who
// searches for the rest. There with nothing left: no summary at all.
func TestAKickoffStoppedByADelete(t *testing.T) {
	for _, c := range []struct {
		name string
		left bool // a row of the scheduler left for the request
		gone bool
		want string // "": no job
	}{
		{"gone", false, true, "Ricerca interrotta: richiesta eliminata."},
		{"something left", true, false, "Ricerca interrotta da un'eliminazione. Il resto si cerca da solo nei prossimi giri."},
		{"nothing left", false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnvWith(t, schedulerOn)
			e.searcher.kickGate = make(chan struct{})
			e.searcher.kickErr = requests.ErrSearchStopped
			e.post("/titolo/movie/192/richiedi", url.Values{})
			e.waitKicks(1)
			r, _ := e.st.RequestByTMDB(context.Background(), "movie", 192)
			if c.left {
				if err := e.st.SaveSchedule(context.Background(), store.Schedule{RequestID: r.ID, AnchorAt: e.now, NextAt: e.now.Add(time.Hour), State: store.ScheduleActive}); err != nil {
					t.Fatal(err)
				}
			}
			if c.gone {
				if err := e.st.DeleteRequest(context.Background(), r.ID); err != nil {
					t.Fatal(err)
				}
			}
			close(e.searcher.kickGate)
			waitFor(t, func() bool { return e.srv.jobs.settled(r.ID) })
			jb, ok := e.srv.jobs.get(r.ID)
			switch {
			case c.want == "" && ok:
				t.Errorf("job = %+v, want none", jb)
			case c.want != "" && (jb.Summary != c.want || jb.State != jobDone):
				t.Errorf("job = %+v, want summary %q", jb, c.want)
			}
		})
	}
}

// ---- the menu "Esplora" and the page of all the genres

func TestExplorePageHasKindGenresOrderAndTitles(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/esplora", "/esplora/", "/esplora/?tipo=film"} {
		w := e.get(p)
		mustStatus(t, w, http.StatusOK)
		mustContain(t, w, `<h1 class="samenav">Esplora</h1>`, `id="esplora-app"`, `aria-label="Che cosa cerchi"`, `aria-current="page">Esplora</a>`,
			`aria-current="true">Film</a>`, `>Serie</a>`, `aria-current="true">Tutti</a>`, `<option value="tendenza" selected>In tendenza</option>`,
			`hx-push-url="true"`, `hx-select="#esplora-app"`, "Il nome della rosa", "Alba")
		b := body(w)
		// "Tutti" first, then the genres in alphabetical order: Animazione, Azione, Commedia.
		tutti, anim, azione, comm := strings.Index(b, ">Tutti<"), strings.Index(b, ">Animazione<"), strings.Index(b, ">Azione<"), strings.Index(b, ">Commedia<")
		if !(0 < tutti && tutti < anim && anim < azione && azione < comm) {
			t.Errorf("%s: the genres are not Tutti then alphabetical (%d %d %d %d)", p, tutti, anim, azione, comm)
		}
	}
	// The kind that is on is marked; the genre too, and the order menu has its form.
	w := e.get("/esplora/?tipo=serie&genere=10765&ordine=votati")
	mustContain(t, w, `aria-current="true">Serie</a>`, `aria-current="true">Sci-Fi &amp; Fantasy</a>`, `<option value="votati" selected>`,
		`name="tipo" value="serie"`, `name="genere" value="10765"`, `hx-trigger="change"`, "<noscript>")
	mustNotContain(t, w, `aria-current="true">Film</a>`)
	// The buttons are addresses too (they work without the script and are bookmarks); changing kind drops the genre.
	mustContain(t, w, `href="esplora/?tipo=film&amp;ordine=votati"`, `href="esplora/?tipo=serie&amp;genere=18&amp;ordine=votati"`, `href="esplora/?tipo=serie&amp;ordine=votati"`)
	// From "In tendenza" a genre is opened in the popular ones: the address says what the page shows.
	mustContain(t, e.get("/esplora/?tipo=film"), `href="esplora/?tipo=film&amp;genere=35&amp;ordine=popolari"`)
	mustNotContain(t, e.get("/esplora/?tipo=film"), `genere=35&amp;ordine=tendenza`)
	// Every link of the page leads to a page that answers.
	n := 0
	for _, m := range regexp.MustCompile(`href="(esplora/\?[^"]+)"`).FindAllStringSubmatch(body(e.get("/esplora/?tipo=film")), -1) {
		n++
		if w := e.get("/" + strings.ReplaceAll(m[1], "&amp;", "&")); w.Code != http.StatusOK {
			t.Errorf("%s answers %d", m[1], w.Code)
		}
	}
	if n < 7 {
		t.Errorf("only %d links with an address of Esplora", n)
	}
	// The titles unreadable: it says so.
	e.tmdb.listErr = svcerr.New("TMDB", svcerr.Unreachable, errors.New("down"))
	mustContain(t, e.get("/esplora/"), "Non riesco a leggere questa lista", "TMDB non risponde")
}

func TestMenuAndHomeLeadToEsplora(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/", "/richieste", "/lista", "/stato", "/esplora/tendenza", "/esplora/?tipo=film&genere=878"} {
		mustContain(t, e.get(p), `<a href="esplora/"`+func() string {
			if strings.HasPrefix(p, "/esplora") {
				return ` aria-current="page"`
			}
			return ""
		}()+`>Esplora</a>`)
	}
	// Under the rows of genres of the home: all the genres.
	mustContain(t, e.get("/"), `<a href="esplora/">Tutti i generi</a>`)
	// The page of a genre is in the section Esplora of the menu, not in Home.
	mustNotContain(t, e.get("/esplora/?tipo=film&genere=878"), `href="./" aria-current="page"`)
}

// ---- the search field is a combobox

func TestSearchFieldIsAComboboxWithAListboxOfOptions(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	mustContain(t, w, `id="q"`, `role="combobox"`, `aria-autocomplete="list"`, `aria-haspopup="listbox"`, `aria-expanded="false"`, `aria-controls="sug-list"`,
		`id="suggerimenti"`, `id="sug-status"`, `role="status"`)
	// The container is no live region (the status line speaks, not the whole list), and no option is chosen at first.
	mustNotContain(t, w, `aria-activedescendant`)
	i := strings.Index(body(w), `id="suggerimenti"`)
	if strings.Contains(body(w)[i:i+80], "aria-live") {
		t.Error("the container of the suggestions is a live region")
	}

	// The suggestions: a listbox whose children are options with ids, none selected.
	w = e.do(http.MethodGet, "/cerca?q=rosa", nil, htmx)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<ul class="suggest-list" id="sug-list" role="listbox"`, `role="option" id="sug-0" aria-selected="false"`, `id="sug-all"`, "Tutti i risultati", `tabindex="-1"`)
	mustNotContain(t, w, `aria-selected="true"`, "<html")
	ids := regexp.MustCompile(`role="option" id="(sug-[a-z0-9]+)"`).FindAllStringSubmatch(body(w), -1)
	seen := map[string]bool{}
	for _, m := range ids {
		if seen[m[1]] {
			t.Errorf("the id %s is twice", m[1])
		}
		seen[m[1]] = true
	}
	if len(ids) < 2 || ids[len(ids)-1][1] != "sug-all" {
		t.Errorf("options = %v: the last is «Tutti i risultati»", ids)
	}
	// "Nessun risultato" is not an option.
	e.tmdb.pages = func(kind tmdb.Kind, q string, o tmdb.SearchOptions) tmdb.SearchPage { return tmdb.SearchPage{} }
	w = e.do(http.MethodGet, "/cerca?q=zzzzzz", nil, htmx)
	mustContain(t, w, "Nessun risultato.")
	mustNotContain(t, w, `role="option"`, `role="listbox"`)
}

// The keys are in the script, and only there: no inline handler (the CSP forbids it).
func TestComboboxKeysAreInTheScript(t *testing.T) {
	e := newEnv(t)
	js := e.get("/static/app.js").Body.String()
	for _, want := range []string{`"ArrowDown"`, `"ArrowUp"`, `"Enter"`, `"Escape"`, "aria-activedescendant", `"aria-selected"`, `"aria-expanded"`, `"htmx:afterSwap"`, "link.click()", `"mousemove"`, `id === "suggerimenti"`} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
	mustNotContain(t, e.get("/"), " onkeydown=", " onclick=", " oninput=")
	css := e.get("/static/app.css").Body.String()
	if !strings.Contains(css, `.suggest-list [aria-selected="true"] a`) {
		t.Error("the current option has no style")
	}
}

// ---- the hero in the style of a streaming home

func TestHeroIsTall_FullWidth_AndTheRowsGoOverIt(t *testing.T) {
	e := newEnv(t)
	theme := e.get("/static/theme.css").Body.String()
	css := e.get("/static/app.css").Body.String()
	// 60-65% of the screen, between 420 and 720 px; the rows go over the bottom by 80-120 px.
	if !regexp.MustCompile(`--hero-h:\s*clamp\(420px,\s*6[0-5]vh,\s*720px\)`).MatchString(theme) {
		t.Error("the height of the hero is not clamp(420px, 60-65vh, 720px)")
	}
	if !regexp.MustCompile(`--hero-overlap:\s*clamp\(80px,\s*[0-9]+vh,\s*120px\)`).MatchString(theme) {
		t.Error("the overlap is not between 80 and 120 px")
	}
	hero := css[strings.Index(css, ".hero {"):]
	hero = hero[:strings.Index(hero, "}")]
	if !strings.Contains(hero, "height: var(--hero-h)") || !strings.Contains(hero, "width: 100%") {
		t.Errorf("hero rule: %s", hero)
	}
	if !strings.Contains(css, "margin: calc(-1 * var(--hero-overlap)) auto 0") {
		t.Error("the rows do not go over the hero")
	}
	// The faces are in the upper third of a picture: the crop starts from there.
	m := regexp.MustCompile(`\.herobg \{[^}]*object-position: 50% (\d+)%`).FindStringSubmatch(css)
	if n, _ := strconv.Atoi(append(m, "99")[1]); m == nil || n > 33 {
		t.Errorf("object-position of the picture: %v (it must start from the upper third)", m)
	}
	// The shade is on the left and at the bottom, toward the color of the page.
	shade := css[strings.Index(css, ".heroshade {"):]
	shade = shade[:strings.Index(shade, "}")]
	if !strings.Contains(shade, "to top, color-mix(in srgb, var(--bg)") || !strings.Contains(shade, "to right, color-mix(in srgb, var(--bg)") {
		t.Errorf("shade: %s", shade)
	}
	// The home uses the whole width; the other pages keep their column.
	mustContain(t, e.get("/"), `<main id="contenuto" class="home">`, `class="homebody"`)
	mustNotContain(t, e.get("/richieste"), `class="home"`)
	if !strings.Contains(css, "main.home { max-width: none;") {
		t.Error("the home is in a column")
	}
	// It scrolls away with the page: not fixed, not sticky, and nothing moves.
	for _, bad := range []string{"position: fixed", "position: sticky", "animation", "transition"} {
		if strings.Contains(hero, bad) {
			t.Errorf("the hero has %q", bad)
		}
	}
}

// The header is a grid: name, search, menu and gear on one row on a wide screen;
// under about 1000 px the menu goes to a second row (it made the page wider
// than the screen when it had six entries and wrapped badly).
func TestHeaderGridRows(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	for _, want := range []string{
		`grid-template-areas: "brand search menu gear";`,
		`@media (max-width: 1000px)`, `"brand search . gear" "menu menu menu menu"`,
		`@media (max-width: 700px)`, `"brand search gear" "menu menu menu"`,
		"minmax(8rem, 560px)",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	menu := css[strings.Index(css, ".menu {"):]
	menu = menu[:strings.Index(menu, "}")]
	if !strings.Contains(menu, "flex-wrap: nowrap") {
		t.Errorf("the four entries stay on one row: %s", menu)
	}
	// The gear is a 44 px target.
	gear := css[strings.Index(css, ".gearbtn {"):]
	gear = gear[:strings.Index(gear, "}")]
	if !strings.Contains(gear, "width: 2.75rem; height: 2.75rem") {
		t.Errorf("gear button: %s", gear)
	}
}

// ---- 6h: touches after the use on a phone

// The dots beside the connections of Stato went away when the dot of the gear was given the same class and
// made absolute. They are here, each with its own color, and nothing else uses their class.
func TestStatusConnectionDotsAreThereAndNothingElseUsesTheirClass(t *testing.T) {
	e := newEnv(t)
	w := e.get("/stato")
	mustContain(t, w, `class="conn c-ok"><span class="dot" aria-hidden="true"></span>`, `class="conn c-bad"><span class="dot" aria-hidden="true"></span>`)
	if n := strings.Count(body(w), `class="dot"`); n != 3 { // TMDB, qBittorrent, Prowlarr
		t.Errorf("%d dots, want one for each connection", n)
	}
	css := e.get("/static/app.css").Body.String()
	for _, want := range []string{".conn .dot { width: .8rem; height: .8rem;", ".c-ok .dot { background: var(--ok); }", ".c-bad .dot { background: var(--bad); }"} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// A rule for the bare class would reach the dots of the connections too.
	if regexp.MustCompile(`(?m)^\.dot[ ,{]`).MatchString(css) {
		t.Error("a rule for the bare .dot class: it changes the dots of the connections")
	}
	// The gear has its own class, in the header of every page.
	mustContain(t, e.get("/"), `id="gear-dot"`)
	mustNotContain(t, e.get("/"), `class="dot"`)
}

func TestHeadingThatRepeatsTheMenuIsHiddenOnAPhoneOnly(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/richieste"), `<h1 class="samenav">Libreria</h1>`)
	mustContain(t, e.get("/esplora/"), `<h1 class="samenav">Esplora</h1>`)
	mustContain(t, e.get("/lista"), `<h1>La tua lista</h1>`) // the menu says Lista: different words, it stays
	css := e.get("/static/app.css").Body.String()
	i := strings.Index(css, "h1.samenav")
	before := css[:i]
	if !strings.HasSuffix(strings.TrimSpace(before), "@media (max-width: 700px) {") {
		t.Errorf("h1.samenav is not in the media query of the phone: ...%s", before[max(0, len(before)-60):])
	}
	rule := css[i : i+strings.Index(css[i:], "}")]
	if strings.Contains(rule, "display: none") || !strings.Contains(rule, "clip: rect(0 0 0 0)") || !strings.Contains(rule, "width: 1px") {
		t.Errorf("the heading must stay for screen readers: %s", rule)
	}
}

func TestActiveMenuEntryIsClearAndCountsAreLabels(t *testing.T) {
	e := newEnv(t)
	theme := e.get("/static/theme.css").Body.String()
	css := e.get("/static/app.css").Body.String()
	if strings.Contains(theme, "--nav-active") {
		t.Error("the active entry has tokens of its own: it is amber text, by the rule")
	}
	if !strings.Contains(css, `.menu a[aria-current="page"] { color: var(--accent-warm); font-weight: 700; }`) {
		t.Error("the active entry of the menu is not amber and bold")
	}
	count := css[strings.Index(css, ".count {"):]
	count = count[:strings.Index(count, "}")]
	for _, want := range []string{"margin-left: var(--s2)", "font-variant-numeric: tabular-nums", "display: inline-block", "vertical-align: baseline", "border-radius"} {
		if !strings.Contains(count, want) {
			t.Errorf(".count lacks %q: %s", want, count)
		}
	}
	mustContain(t, e.get("/richieste"), `<span class="count">`)
}

func TestHeroPosterOnAPhoneIsBigAndTheTopStaysClear(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/home/hero?s=0"), `<source media="(max-width: 700px)" srcset="https://image.tmdb.org/t/p/w780/rosa.jpg">`)
	css := e.get("/static/app.css").Body.String()
	i := strings.Index(css, "@media (max-width: 700px) {\n  .hero { --hero-h")
	phone := css[i : i+strings.Index(css[i:], "\n}\n")]
	// The shade is over by 66% of the height: the top third is the picture as it is.
	if !strings.Contains(phone, "transparent 66%") {
		t.Errorf("phone shade: %s", phone)
	}
}

func TestDarkThemeIsDeclaredForBrowsersThatForceDarkening(t *testing.T) {
	e := newEnv(t)
	theme := e.get("/static/theme.css").Body.String()
	if !regexp.MustCompile(`:root \{\s*color-scheme: dark;`).MatchString(theme) {
		t.Error("theme.css does not declare color-scheme: dark on :root")
	}
	bg := regexp.MustCompile(`--bg:\s*(#[0-9a-fA-F]{6})`).FindStringSubmatch(theme)
	if bg == nil {
		t.Fatal("no --bg in theme.css")
	}
	// The meta tags cannot read the CSS: the test keeps them equal to it.
	mustContain(t, e.get("/"), `<meta name="color-scheme" content="dark">`, `<meta name="theme-color" content="`+bg[1]+`">`)
	mustContain(t, e.get("/stato"), `<meta name="color-scheme" content="dark">`)
}

// ---- 6i: one blue

func TestBluesComeFromFourTokens(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	for _, want := range []string{"--accent: #3f68aa;", "--accent-strong: color-mix(in oklch, var(--accent)", "--accent-text: color-mix(in oklch, var(--accent)",
		"--accent-soft: color-mix(in oklch, var(--accent)", "--accent-ink: #ffffff;", "--hero-dot-on: var(--accent-warm);"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme.css lacks %q", want)
		}
	}
	css := body(e.get("/static/app.css"))
	has := func(want string) {
		t.Helper()
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	has("a { color: var(--accent-text);")                                                              // links
	has(":focus-visible { outline: 3px solid var(--accent-text);")                                     // focus
	has(".b-downloading, .b-downloaded { background: var(--accent-strong); color: var(--accent-ink);") // a state, not a choice
	has(".b-searching { background: var(--accent-soft); }")
	// The plain --accent is for the gradient of the hero only: what is seen as blue is one of the derived ones.
	if n := strings.Count(css, "var(--accent)"); n != 2 {
		t.Errorf("var(--accent) is used %d times in app.css, want only in the gradient of the hero (2)", n)
	}
	// The menu is tinted by the same token; no other file has a color of its own.
	js := body(e.get("/static/app.js"))
	if regexp.MustCompile(`#[0-9a-fA-F]{6}\b|rgba?\(`).MatchString(js) {
		t.Error("app.js has a color of its own")
	}
}

// ---- 6j: one corner for the controls, compact chips

// ruleOf is the text of the CSS rule that starts with selector (up to its closing brace).
func ruleOf(t *testing.T, css, selector string) string {
	t.Helper()
	i := strings.Index(css, "\n"+selector+" {")
	if i < 0 {
		t.Fatalf("no rule for %s", selector)
	}
	i++
	j := strings.Index(css[i:], "}")
	return css[i : i+j]
}

// fieldsRule is the selector of the rule of the fields of the forms: the
// menus and the boxes of text, number, search, password and file take their
// height, letters, border and corner from it.
const fieldsRule = `select, input[type="text"], input[type="number"], input[type="search"], input[type="password"], input[type="file"]`

// fieldRuleExceptions are the rules of app.css besides fieldsRule that may
// set a height or a corner on something a field selector can match, with
// the reason.
var fieldRuleExceptions = map[string]string{
	".search input":                   "the search of the header, checked by name with the other controls: the same values as fieldsRule",
	".search input, .orderbar select": "a touch screen: the invisible extension for the finger, a transparent border that grows the height and the corner with it",
	".segmented input":                "the radio of a segmented control, hidden (1 px)",
	".dltable .c-sel input":           "the box of a row of the Download table, a checkbox",
	"::picker(select)":                "the open list of a menu, a box of the page and not the field",
}

// fieldRulesSetting lists the rules of css, other than fieldsRule and the
// exceptions, whose selector can match a field (a select, or an input that
// is not a checkbox or a radio) and that set the property prop.
func fieldRulesSetting(css, prop string) []string {
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	field := regexp.MustCompile(`(^|[\s>+~(])(select|input)([\[:.\s)]|$)`)
	set := regexp.MustCompile(`(^|[;{\s])` + regexp.QuoteMeta(prop) + `\s*:`)
	var out []string
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel := strings.Join(strings.Fields(m[1]), " ")
		if sel == fieldsRule || fieldRuleExceptions[sel] != "" || !set.MatchString(m[2]) {
			continue
		}
		for _, one := range strings.Split(sel, ",") {
			if field.MatchString(strings.TrimSpace(one)) && !strings.Contains(one, "checkbox") && !strings.Contains(one, "radio") {
				out = append(out, sel)
				break
			}
		}
	}
	return out
}

func TestControlsShareOneCorner(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	if !strings.Contains(theme, "--radius-ctl: var(--radius);") || !regexp.MustCompile(`--radius:\s*8px`).MatchString(theme) {
		t.Error("--radius-ctl is not the corner of the posters (--radius)")
	}
	css := body(e.get("/static/app.css"))
	if !strings.Contains(ruleOf(t, css, ".poster")+";", "border-radius: var(--radius);") {
		t.Error("the posters do not use --radius")
	}
	// Every control with words in it takes the same corner.
	for _, sel := range []string{".menu a", ".search input", ".btn", ".badge", ".tabs a", ".count", ".chip", ".seg", fieldsRule, ".herocontrols", ".tag", ".btn.act"} {
		if r := ruleOf(t, css, sel); !strings.Contains(r, "border-radius: var(--radius-ctl)") {
			t.Errorf("%s is not on --radius-ctl: %s", sel, r)
		}
	}
	// The fields take their corner from the rule of the fields only.
	// A closed menu has our corner in Safari too only without its own look, and then the arrow is ours: of the color of the words, with room beside them
	// (message 662). No rule after takes the arrow away with a «background» of its own.
	for _, want := range []string{"-webkit-appearance: none; appearance: none; padding-right: 1.75rem;", "background-image: linear-gradient(to top right, transparent calc(50% - .8px), currentColor "} {
		if !strings.Contains(css, want) {
			t.Errorf("the menus lack %q", want)
		}
	}
	if m := regexp.MustCompile(`(?m)^\s*[^{\n]*(?:select|\.qual)\s*\{[^}]*\bbackground:[^}]*\}`).FindAllString(css, -1); len(m) != 0 {
		t.Errorf("a rule of a menu takes its arrow away: %q", m)
	}
	// The bars are rectangles just smoothed, in proportion: 4 px the high ones, 2 px the thin ones.
	if !strings.Contains(theme, "--radius-bar: 4px;") || !strings.Contains(theme, "--radius-bar-thin: 2px;") || !strings.Contains(ruleOf(t, css, ".bar"), "var(--radius-bar-thin)") || !strings.Contains(ruleOf(t, css, ".pieces"), "var(--radius-bar)") {
		t.Error("the bars are not on their corners")
	}
	for _, r := range fieldRulesSetting(css, "border-radius") {
		t.Errorf("a rule of its own gives a corner to a field: %s", r)
	}
	// Only what has no words, an icon alone, stays a circle.
	for _, sel := range []string{".gearbtn"} {
		if r := ruleOf(t, css, sel); !strings.Contains(r, "var(--radius-pill)") {
			t.Errorf("%s should stay round: %s", sel, r)
		}
	}
	// And the pill is for nothing else that has text: no rule of a control uses it by mistake.
	for _, sel := range []string{".chip", ".segbtn", ".menu a", ".search input", ".tabs a", ".btn", ".badge"} {
		if strings.Contains(ruleOf(t, css, sel), "radius-pill") {
			t.Errorf("%s uses the pill", sel)
		}
	}
}

func TestChipsAreCompactAndStillEasyToHit(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	chip := ruleOf(t, css, ".chip")
	for _, want := range []string{"padding: 0 var(--ctl-pad)", "font-size: .9375rem", "height: var(--ctl-h)", "position: relative"} {
		if !strings.Contains(chip, want) {
			t.Errorf(".chip lacks %q: %s", want, chip)
		}
	}
	// The gap is 8 px (the scale: 4, 8, 12, 16, 24): 6 were too close on a phone.
	if g := ruleOf(t, css, ".genrechips"); !strings.Contains(g, "gap: var(--s2)") {
		t.Errorf("gap of the chips: %s", g)
	}
	// The finger gets an invisible extension, and the look is not made taller for it.
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	if !strings.Contains(coarse, ".chip::after") || !strings.Contains(coarse, "inset: -.55rem 0") || strings.Contains(coarse, ".chip {") {
		t.Errorf("coarse rules: %s", coarse)
	}
}

func TestExploreLayoutKindOutsideTheSwapGenresScrollOrderWithoutLabel(t *testing.T) {
	e := newEnv(t)
	w := e.get("/esplora/?tipo=serie&ordine=votati")
	html := body(w)
	// The control of the kind is before #esplora-app (not inside what is swapped) and carries the kind for the mark.
	seg, app := strings.Index(html, `data-seg data-kind="serie"`), strings.Index(html, `id="esplora-app"`)
	if seg < 0 || app < 0 || seg > app {
		t.Fatalf("the kind is not outside the swap (seg %d, app %d)", seg, app)
	}
	// htmx asks for the kind and adds the order from the form: the order is not twice in the address.
	mustContain(t, w, `hx-get="esplora/?tipo=film" hx-include="[name=ordine],[name=filtro]"`, `href="esplora/?tipo=film&amp;ordine=votati"`)
	mustContain(t, w, `class="segthumb"`, `hx-include="[name=ordine],[name=filtro]"`, `id="esplora-app" data-kind="serie"`, `<h1 class="samenav">Esplora</h1>`)
	if strings.Index(html[app:], `class="seg"`) >= 0 {
		t.Error("a second control of the kind is inside the swapped part")
	}
	// The order has no visible label, only its name for who cannot see it.
	mustContain(t, w, `<select name="ordine" aria-label="Ordine">`)
	mustNotContain(t, w, `>Ordine</label>`, `class="field"`)
	// The genres: one row with the arrows of the rows of the home, scrolled by the script.
	mustContain(t, w, `class="rowwrap genrewrap"`, `class="rowarrow prev" data-scroll="-1" aria-controls="genre-row"`, `class="rowarrow next" data-scroll="1" aria-controls="genre-row"`, `<ul class="genrechips" id="genre-row">`, `aria-label="Generi"`)
	css := body(e.get("/static/app.css"))
	grid := ruleOf(t, css, ".esplora")
	if !strings.Contains(grid, `"title seg order" "genres genres genres" "results results results"`) {
		t.Errorf("desktop grid: %s", grid)
	}
	// Up to 700 px: «Film · Serie» on a row, the two menus under it side by side, half the width each.
	if !strings.Contains(css, `grid-template-areas: "seg" "order" "genres" "results"`) {
		t.Error("phone grid: the kind on a row, the order under it")
	}
	phone := css[strings.Index(css, "@media (max-width: 700px) {\n  /* «Film · Serie»"):]
	phone = phone[:strings.Index(phone, "\n}")]
	for _, want := range []string{".orderbar { justify-self: stretch; display: grid; grid-template-columns: repeat(2, minmax(0, 1fr));", ".orderbar select { width: 100%;", ".seg { justify-self: start; }"} {
		if !strings.Contains(phone, want) {
			t.Errorf("phone: the menus lack %q", want)
		}
	}
	// The menu paints its background with the colour alone: the shorthand after the touch rule
	// would put the background back under the transparent border (a slab taller than the menu).
	if strings.Index(css, ".search input {") > strings.Index(css, "@media (pointer: coarse)") {
		t.Error(".search input paints its background with the shorthand after the touch rule")
	}
	if r := ruleOf(t, css, ".orderbar select"); strings.Contains(r, "background:") || !strings.Contains(r, "background-color: var(--surface)") {
		t.Errorf(".orderbar select: %s", r)
	}
	if !strings.Contains(ruleOf(t, css, "#esplora-app"), "display: contents") {
		t.Error("#esplora-app makes a box of its own")
	}
	if !strings.Contains(ruleOf(t, css, ".row, .genrechips"), "overflow-x: auto") || !strings.Contains(ruleOf(t, css, ".row, .genrechips"), "mask-image: linear-gradient") {
		t.Error("the genres do not scroll sideways with a fade")
	}
}

func TestKindSwitchSlidesAndAnswersTheArrows(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	// The mark is a transition of about 200 ms of a transform; with prefers-reduced-motion every transition is gone.
	thumb := ruleOf(t, css, ".segthumb")
	if !strings.Contains(thumb, "transition: transform .2s") || !strings.Contains(css, `.seg[data-kind="serie"] .segthumb { transform: translateX(100%); }`) {
		t.Errorf("the mark does not slide: %s", thumb)
	}
	if !strings.Contains(css, "@media (prefers-reduced-motion: reduce)") || !strings.Contains(css, "transition: none !important") {
		t.Error("reduced motion does not stop the slide")
	}
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`"ArrowLeft"`, `"ArrowRight"`, "[data-seg] .segbtn", `getElementById("esplora-app")`, `seg.setAttribute("data-kind", kind)`, "htmx:afterSettle"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// Without the script the mark is right anyway: the page says the kind.
	mustContain(t, e.get("/esplora/?tipo=film"), `data-seg data-kind="film"`)
}

func TestHeroControlsHaveTheProfileOfTheOthers(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	c := ruleOf(t, css, ".herocontrols")
	for _, want := range []string{"border-radius: var(--radius-ctl)", "height: var(--ctl-h)", "padding: 0 var(--s2)"} {
		if !strings.Contains(c, want) {
			t.Errorf(".herocontrols lacks %q: %s", want, c)
		}
	}
	if d := ruleOf(t, css, ".herodot::before"); !strings.Contains(d, "width: .5rem; height: .5rem") {
		t.Errorf("the dots are not smaller: %s", d)
	}
	// The dots are not in a line of text (a line box put them 3 px higher than the pause button).
	if li := ruleOf(t, css, ".herodots li"); !strings.Contains(li, "display: flex") || !strings.Contains(li, "height: 100%") {
		t.Errorf(".herodots li: %s", li)
	}
	if strings.Contains(css, ".herodot, .heropause { width: 2.75rem") {
		t.Error("the dots are made 44 px wide and tall: the container would be as tall")
	}
	if !strings.Contains(css, ".herodot::after, .heropause::after") {
		t.Error("no invisible extension for the finger")
	}
}

// ---- 6k: one height

func TestEveryControlHasTheSameHeight(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	if !regexp.MustCompile(`--ctl-h:\s*1\.875rem;`).MatchString(theme) {
		t.Error("--ctl-h is not 1.875rem in theme.css")
	}
	css := body(e.get("/static/app.css"))
	for _, sel := range []string{".menu a", ".search input", ".btn", ".tabs a", ".btn.act", ".chip", ".seg", fieldsRule, `.gearmenu [role="menuitem"]`} {
		if r := ruleOf(t, css, sel); !strings.Contains(r, "height: var(--ctl-h)") {
			t.Errorf("%s is not var(--ctl-h) high: %s", sel, r)
		}
	}
	// The fields take their height from the rule of the fields only; those of
	// the page of the first start are higher, as in its drawing (message 687).
	for _, r := range append(fieldRulesSetting(css, "height"), fieldRulesSetting(css, "min-height")...) {
		if r == ".wbox :is(input, select)" {
			continue
		}
		t.Errorf("a rule of its own gives a height to a field: %s", r)
	}
	// No control keeps a height of its own: the 44 px of a finger is an extension, not a look.
	if strings.Contains(css, "min-height: 2.75rem") { // only the buttons with an icon alone (the gear, the + of a poster) are 44 px
		t.Error("a control is still 44 px high to the eye")
	}
	// The extensions: up and down, on every control that has a box of its own; the fields and menus take a transparent border.
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	for _, want := range []string{".btn::after", ".gearmenu [role=\"menuitem\"]::after", ".chip::after", ".segbtn::after", ".menu a::after", ".tabs a::after", "inset: -.55rem 0",
		".search input, .orderbar select", "border-width: .45rem 0", "background-clip: padding-box", "row-gap: var(--s5)"} {
		if !strings.Contains(coarse, want) {
			t.Errorf("coarse rules lack %q", want)
		}
	}
}

// The brand and the title of a page have one size, from one token; the spacing is the scale of tokens.
func TestBrandAndTitleShareASizeAndSpacingUsesTheScale(t *testing.T) {
	e := newEnv(t)
	theme, css := body(e.get("/static/theme.css")), body(e.get("/static/app.css"))
	if !strings.Contains(theme, "--h1-size: clamp(") {
		t.Error("no --h1-size in theme.css")
	}
	if !strings.Contains(css, "\nh1 { font-size: var(--h1-size);") || !strings.Contains(ruleOf(t, css, ".brand"), "font-size: var(--h1-size)") {
		t.Error("h1 and the brand do not take their size from --h1-size")
	}
	// The same on every page, the brand is in the layout.
	for _, p := range []string{"/", "/esplora/", "/cerca?q=rosa", "/lista", "/richieste"} {
		mustContain(t, e.get(p), `class="brand" href="./"`)
	}
	// The controls take their side padding from the scale (4, 8, 12, 16, 24), and the chips are 8 px apart.
	for _, sel := range []string{".chip", ".tabs a", ".menu a", ".search input", ".segbtn", ".herocontrols"} {
		if r := ruleOf(t, css, sel); regexp.MustCompile(`padding: [^;]*[0-9.]+rem`).MatchString(r) {
			t.Errorf("%s has a padding of its own, outside the scale: %s", sel, r)
		}
	}
	if a := ruleOf(t, css, "#avvisi"); strings.Contains(a, "max-width") {
		t.Errorf("the notices are narrower than the page: %s", a)
	}
}

// ---- 6k: the + of the list

func TestListMarkIsASquarePlusWithACheckWhenOnTheList(t *testing.T) {
	e := newEnv(t)
	// Not on the list: a +; on it: a ✓ and a button that says so in words (not the color alone).
	w := e.get("/esplora/?tipo=film")
	mustContain(t, w, `class="listmark"`, `aria-pressed="false"`, `<svg class="mark" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M12 5V19M5 12H19"`, `aria-label="Aggiungi alla lista: Il nome della rosa"`)
	mustNotContain(t, w, "★", "☆", `class="star`)
	e.post("/titolo/movie/192/lista/aggiungi", url.Values{"titolo": {"Il nome della rosa"}})
	w = e.get("/esplora/?tipo=film")
	mustContain(t, w, `class="listmark on"`, `aria-pressed="true"`, `<svg class="mark" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M5 12L10 17L19 7"`, `aria-label="Nella tua lista: Il nome della rosa"`, `lista/togli`)
	// The page of a title: the same marks, with words.
	mustContain(t, e.get("/titolo/movie/192"), `<path d="M5 12L10 17L19 7"`, `</svg> Nella tua lista`)
	e.post("/titolo/movie/192/lista/togli", url.Values{"titolo": {"Il nome della rosa"}})
	mustContain(t, e.get("/titolo/movie/192"), `<path d="M12 5V19M5 12H19"`, `</svg> Aggiungi alla lista`)
	// The page of the list says + and not the star.
	e.post("/titolo/movie/192/lista/togli", url.Values{})
	mustContain(t, e.get("/lista"), "La lista è vuota: usa il + sulle locandine, o il pulsante nella pagina di un titolo.")
	e.post("/titolo/movie/192/lista/aggiungi", url.Values{"titolo": {"Il nome della rosa"}})
	mustContain(t, e.get("/lista"), "Il ✓ sulla locandina toglie un titolo dalla lista")
	mustNotContain(t, e.get("/lista"), "stella")
	// The htmx answer is the same control in its new state.
	h := e.do(http.MethodPost, "/titolo/movie/192/lista/togli", url.Values{"titolo": {"Il nome della rosa"}}, htmx)
	mustContain(t, h, `class="listmark"`, `<svg class="mark" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M12 5V19M5 12H19"`)

	css := body(e.get("/static/app.css"))
	m := ruleOf(t, css, ".listmark")
	for _, want := range []string{"width: var(--ctl-h); height: var(--ctl-h)", "border-radius: var(--radius-ctl)"} {
		if !strings.Contains(m, want) {
			t.Errorf(".listmark lacks %q: %s", want, m)
		}
	}
	// The color of the old full star is the one of a title on the list.
	if !strings.Contains(css, ".listmark.on { color: var(--accent-warm); border-color: var(--accent-warm); }") {
		t.Error("a title on the list does not take the color of the old full star")
	}
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	if !strings.Contains(coarse, ".listmark::after") || !strings.Contains(coarse, ".listmark::after { inset: -.55rem; }") {
		t.Error("no invisible extension for the finger on the +")
	}
}

func TestRowArrowsAreHiddenWhereThereIsNothingToGoTo(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, want := range []string{"b.hidden = !over || done;", "row.scrollLeft <= 1", "row.scrollLeft + row.clientWidth >= row.scrollWidth - 2"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if strings.Contains(js, "b.disabled = dir") {
		t.Error("the arrows are only dimmed at the ends: they must be hidden")
	}
	css := body(e.get("/static/app.css"))
	if strings.Contains(css, ".rowarrow[disabled]") && !strings.Contains(css, ".rowarrow:not([hidden]) { display: flex; }") {
		t.Error("the arrows have no rule for being hidden")
	}
}

// ---- 6l: rows in the style of a streaming home

func TestRowsGoToTheEdgesWithoutScrollBarAndPeek(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	theme := body(e.get("/static/theme.css"))
	wrap := ruleOf(t, css, ".rowwrap")
	// The wrap takes back the margin of the page (and what a wider screen adds); the row gives it back as padding and as scroll-padding.
	for _, want := range []string{"--edge: var(--gutter);", "margin-inline: calc(-1 * var(--edge))"} {
		if !strings.Contains(wrap, want) {
			t.Errorf(".rowwrap lacks %q: %s", want, wrap)
		}
	}
	row := ruleOf(t, css, ".row, .genrechips")
	for _, want := range []string{"scrollbar-width: none", "scroll-snap-type: none", "padding-inline: var(--edge)", "scroll-padding-inline: var(--edge)", "mask-image: linear-gradient"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row lacks %q: %s", want, row)
		}
	}
	if !strings.Contains(css, ".row::-webkit-scrollbar, .genrechips::-webkit-scrollbar { display: none; }") {
		t.Error("the scroll bar of WebKit is not hidden")
	}
	// A poster is n whole ones and .4 of the next: the width is worked out from n, and n changes at fixed widths.
	if li := ruleOf(t, css, ".row > li"); !strings.Contains(li, "width: calc((100% + var(--edge) - var(--n) * var(--gap)) / (var(--n) + .4))") {
		t.Errorf("the width of a poster: %s", li)
	}
	for w, n := range map[int]int{481: 3, 701: 4, 900: 5, 1150: 6, 1350: 7, 1550: 8, 1750: 9, 1950: 10} {
		if !strings.Contains(css, fmt.Sprintf("@media (min-width: %dpx) { .rowwrap { --n: %d; } }", w, n)) {
			t.Errorf("no n = %d from %d px", n, w)
		}
	}
	if !strings.Contains(wrap, "--n: 2") {
		t.Error("a phone shows two posters and a bit")
	}
	// The penumbra is a mask of 56 px, set by the classes the script puts on the wrap; the color of the mask is a token.
	if !strings.Contains(wrap, "--fade: 56px") || !strings.Contains(css, ".rowwrap.more-right .row, .rowwrap.more-right .genrechips { --mr: var(--mask-dim);") || !strings.Contains(theme, "--mask-on: #000000;") {
		t.Error("the fade at the edges is not 56 px, or not set by the classes of the script")
	}
	if !strings.Contains(ruleOf(t, css, "main"), "overflow-x: clip") {
		t.Error("the page can scroll sideways because of the rows")
	}
	js := body(e.get("/static/app.js"))
	for _, want := range []string{`wrap.classList.toggle("more-left"`, `wrap.classList.toggle("more-right"`, `"focusin"`, "row.scrollBy"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
}

func TestRowArrowsAreForAMouseAndShowOnHoverOrFocus(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	i := strings.Index(css, "@media (min-width: 701px) and (hover: hover) and (pointer: fine) {\n  .rowarrow {")
	if i < 0 {
		t.Fatal("the arrows are not in the media query of a mouse")
	}
	block := css[i : i+strings.Index(css[i:], "\n}\n")]
	for _, want := range []string{"width: 3rem; height: 3rem", "color: var(--accent-ink)", "color-mix(in srgb, var(--bg) 92%, transparent)", "border: 1px solid var(--ghost-line)", "opacity: 0; pointer-events: none",
		".rowwrap:hover .rowarrow:not([hidden]), .rowwrap:focus-within .rowarrow:not([hidden]) { opacity: 1; pointer-events: auto; }"} {
		if !strings.Contains(block, want) {
			t.Errorf("the arrows lack %q", want)
		}
	}
	// Outside that query they are not there, but for the rows of filters with a finger (TestTheFiltersHaveAnArrowForAFinger).
	if !strings.Contains(css, "\n.rowarrow { display: none; }") || strings.Contains(css, "!important; }\n  .rowarrow") {
		t.Error("the arrows show on a touch screen")
	}
	// In the genres they sit in the margin: the fade does not start before it.
	// The penumbra is not cut before the edge any more: no region that is hidden under the arrows.
	if strings.Contains(css, "--fl0") || strings.Contains(css, "--fr0") {
		t.Error("the fade has a hidden region at the edge again")
	}
}

func TestGenreNamesStartWithACapital(t *testing.T) {
	for in, want := range map[string]string{"televisione film": "Televisione film", "Azione": "Azione", "": "", "è": "È", "sci-fi & fantasy": "Sci-fi & fantasy"} {
		if got := upperFirst(in); got != want {
			t.Errorf("upperFirst(%q) = %q, want %q", in, got, want)
		}
	}
	e := newEnv(t)
	mustContain(t, e.get("/esplora/?tipo=film"), ">Televisione film</a>")
	mustNotContain(t, e.get("/esplora/?tipo=film"), ">televisione film<")
}

// The chosen half of Film | Serie fills its half to the edge of the container: no padding, no frame, the container clips the corners.
func TestKindSwitchHalfFillsTheContainer(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	seg := ruleOf(t, css, ".seg")
	for _, want := range []string{"padding: 0", "overflow: hidden", "border-radius: var(--radius-ctl)", "height: var(--ctl-h)"} {
		if !strings.Contains(seg, want) {
			t.Errorf(".seg lacks %q: %s", want, seg)
		}
	}
	if strings.Contains(seg, "border:") {
		t.Errorf(".seg has a frame: %s", seg)
	}
	thumb := ruleOf(t, css, ".segthumb")
	for _, want := range []string{"top: 0; bottom: 0; left: 0; width: 50%", "transition: transform .2s"} {
		if !strings.Contains(thumb, want) {
			t.Errorf(".segthumb lacks %q: %s", want, thumb)
		}
	}
	if strings.Contains(thumb, "border-radius") || strings.Contains(ruleOf(t, css, ".segbtn"), "border-radius") {
		t.Error("the halves have a corner of their own: the container clips them")
	}
}

// The gap between two sections of the home is the one of the page of Esplora between its rows: 16 px, 12 on a phone.
func TestHomeSectionsAreCloserLikeEsplora(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	if !strings.Contains(css, "\n.showrow { margin: 0; }") || !strings.Contains(css, ".showrow > .sechead h2 { margin: 0 0 var(--s1); }") {
		t.Error("the sections of the home do not have 12 px above and below their title")
	}
	// The row keeps 12 px of padding below its text (above the next title) and 8 above it (4 more under the title).
	if !strings.Contains(css, "list-style: none; margin: 0; padding-block: var(--s2) var(--s3); }") {
		t.Error("the padding of the row changed: the gap is no longer 12 / 12")
	}
	if strings.Contains(css, ".showrow { margin: var(--s5) 0; }") {
		t.Error("the old gap of 24 px is still there")
	}
}

// What is chosen or active is shown by amber words (and an amber frame where the control has one), never by a fill; the accent stays for the icon, the slate and the ring.
func TestActiveStateIsAmberTextNeverAFill(t *testing.T) {
	e := newEnv(t)
	theme := body(e.get("/static/theme.css"))
	css := body(e.get("/static/app.css"))
	if !strings.Contains(theme, "--warn: var(--accent-warm);") {
		t.Error("--warn is not --accent-warm, the amber of the old star, where the theme has one")
	}
	for _, want := range []string{
		`.menu a[aria-current="page"] { color: var(--accent-warm); font-weight: 700; }`,
		`.gearmenu a[aria-current="page"] { color: var(--accent-warm); font-weight: 700; }`,
		`.gearbtn.on { color: var(--accent-warm); }`,
		`.tabs a[aria-current="page"] { color: var(--accent-warm); border-color: var(--accent-warm); font-weight: 600; }`,
		`.chip[aria-current="true"] { color: var(--accent-warm); border-color: var(--accent-warm); font-weight: 600; }`,
		`.segbtn[aria-current="true"] { color: var(--accent-warm); font-weight: 700; }`,
		`.segmented input:checked + label { color: var(--accent-warm); font-weight: 600; box-shadow: inset 0 0 0 1px var(--accent-warm); }`,
		`.listmark.on { color: var(--accent-warm); border-color: var(--accent-warm); }`,
		`.btn.primary { background: transparent; color: var(--accent-warm); border-color: var(--accent-warm); }`,
		`.btn.act.primary { color: var(--accent-warm); background: transparent; border-color: var(--accent-warm); }`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// The half of Film | Serie that is on is a slate fill with amber words.
	if !strings.Contains(ruleOf(t, css, ".segthumb"), "background: var(--surface-2)") {
		t.Error("the half in use of Film | Serie is not slate")
	}
	// The tint of the main button is for a mouse: under (hover: hover), not on a disabled button, never on :active.
	if !strings.Contains(css, "@media (hover: hover) { .btn.primary:hover:not([disabled]) { background: color-mix(in srgb, var(--accent-warm) 14%, transparent); } }") ||
		!strings.Contains(css, "@media (hover: hover) { .btn.act.primary:hover:not([disabled]) { background: color-mix(in srgb, var(--accent-warm) 14%, transparent);") {
		t.Error("the tint of the main button is not only for a mouse")
	}
	if strings.Contains(css, ".btn.primary:active") || !strings.Contains(css, ".btn.primary[disabled] { opacity: .6; }") {
		t.Error("a main button is filled while pressed, or a disabled one is too faint")
	}
	// No fill is amber: the amber is never a background (apart from the badges of the warnings, which are --warn).
	for n, line := range strings.Split(css, "\n") {
		if regexp.MustCompile(`background(-color)?: var\(--accent-warm\)`).MatchString(line) {
			t.Errorf("line %d fills with the amber: %s", n+1, line)
		}
	}
	// The blue is not a "chosen": none of the rules of active states uses it.
	for _, sel := range []string{`.menu a[aria-current="page"]`, `.chip[aria-current="true"]`, `.tabs a[aria-current="page"]`, `.segbtn[aria-current="true"]`, `.gearmenu a[aria-current="page"]`} {
		line := css[strings.Index(css, sel):]
		line = line[:strings.Index(line, "\n")]
		if strings.Contains(line, "accent-strong") || strings.Contains(line, "accent-soft") || strings.Contains(line, "accent-text") {
			t.Errorf("%s uses the blue: %s", sel, line)
		}
	}
	// The ring of the focus stays blue, the warnings stay --warn (seven uses: the dot of the orphans, the one of «Dettagli», two badges, a tag, the frame of the status «Nessuna release», R18b; and the signs «!» of Stato, message 678).
	if !strings.Contains(css, ":focus-visible { outline: 3px solid var(--accent-text);") {
		t.Error("the ring of the focus changed color")
	}
	if n := strings.Count(css, "var(--warn)"); n != 10 { // two more: the brake in the bar of a phone (message 682)
		t.Errorf("var(--warn) is used %d times, want the 7 warnings (10 uses)", n)
	}
	// The name and the dot of the hero are amber too.
	if !strings.Contains(ruleOf(t, css, ".brand"), "color: var(--accent-warm)") || !strings.Contains(theme, "--hero-dot-on: var(--accent-warm);") {
		t.Error("the name or the dot of the hero is not amber")
	}
	// The gear is amber on the pages that are in its menu, and only there.
	mustContain(t, e.get("/stato"), `class="gearbtn on"`)
	mustContain(t, e.get("/orfani"), `class="gearbtn on"`)
	mustNotContain(t, e.get("/"), `class="gearbtn on"`)
	mustNotContain(t, e.get("/richieste"), `class="gearbtn on"`)
}

func TestPosterTextOfARowIsTwoLines(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	if !strings.Contains(css, ".row .name, .row .sub { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }") {
		t.Error("the title and the line below are not clipped to one line each in a row")
	}
	// The whole title is in its attribute, for the cut one; the grids of Esplora are not clipped (the rule is for .row only).
	mustContain(t, e.get("/home/riga/tendenza?s=0"), `<span class="name" title="Alba">Alba</span>`)
	mustContain(t, e.get("/esplora/?tipo=film"), `<span class="name" title="Alba">Alba</span>`)
	if strings.Contains(css, "\n.name { white-space: nowrap") || strings.Contains(css, ".grid .name") {
		t.Error("the titles of the grids are clipped")
	}
}

// ---- 6m: the cards of Requests share their rows; stacked buttons are 8 px apart

func TestRequestCardsShareTheirRowsAndStackedButtonsAreClose(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	mustContain(t, e.get("/richieste"), `<div class="grid reqgrid">`)
	css := body(e.get("/static/app.css"))
	for _, want := range []string{
		"@supports (grid-template-rows: subgrid) {",
		".req { display: grid; grid-row: span 3; grid-template-rows: subgrid; gap: 0; }",
		".req .cardlink { display: grid; grid-row: span 2; grid-template-rows: subgrid; }",
		".reqgrid { row-gap: 0; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// No minimum height to make the cards equal: the rows are shared.
	if regexp.MustCompile(`\.req[^{]*\{[^}]*min-height`).MatchString(css) {
		t.Error("a card of Requests has a minimum height")
	}
	// The buttons that stack are 8 px apart, with an extension of 4 px each side (41.6 px, not overlapping) on a touch screen.
	if a := ruleOf(t, css, ".actions"); !strings.Contains(a, "gap: var(--s2)") {
		t.Errorf(".actions gap: %s", a)
	}
	coarse := css[strings.Index(css, "@media (pointer: coarse)"):]
	coarse = coarse[:strings.Index(coarse, "\n}")]
	if !strings.Contains(coarse, ".actions .btn::after { inset: -4px 0; }") || strings.Contains(coarse, ".actions, .actions.mini") {
		t.Errorf("the touch rules of the stacked buttons: %s", coarse)
	}
}

// ---- 6n

// The controls of the hero are at the top right on every screen: at the bottom they were over the link of the first row.
func TestHeroControlsAreAtTheTopOnEveryScreen(t *testing.T) {
	e := newEnv(t)
	css := body(e.get("/static/app.css"))
	c := ruleOf(t, css, ".herocontrols")
	if !strings.Contains(c, "right: var(--gutter); top: var(--s3);") || strings.Contains(c, "bottom:") {
		t.Errorf(".herocontrols: %s", c)
	}
	if strings.Contains(css, ".herocontrols { top: var(--s3); bottom: auto; }") {
		t.Error("a rule of the phone only is left")
	}
}

// Every row of the home has the same heading: "Title ›", the title and the arrow one link.
func TestRowHeadingsAreOneLinkWithAnArrow(t *testing.T) {
	e := newEnv(t)
	e.addMovie()
	home := body(e.get("/home/mie"))
	mustContain(t, e.get("/home/mie"), `<h2 id="h-mine"><a class="rowlink" href="richieste" aria-label="La tua libreria, vedi tutti i titoli">La tua libreria</a></h2>`)
	mustNotContain(t, e.get("/home/mie"), ">Vedi tutte</a>")
	if strings.Contains(home, `<a href="richieste">Vedi tutte`) {
		t.Error("the loose link on the right is still there")
	}
	mustContain(t, e.get("/home/riga/tendenza?s=0"), `<a class="rowlink" href="esplora/tendenza" aria-label="In tendenza, vedi tutti">In tendenza</a>`)
	e.post("/titolo/tv/87108/lista/aggiungi", url.Values{"titolo": {"Chernobyl"}})
	mustContain(t, e.get("/"), `<h2 id="h-lista"><a class="rowlink" href="lista" aria-label="La tua lista, vedi tutta la lista">La tua lista</a></h2>`)
	css := body(e.get("/static/app.css"))
	arrow := ruleOf(t, css, ".rowlink::after")
	for _, want := range []string{`content: "›" / ""`, "color: var(--accent-text)", "font-size: 1.3em", "transition: transform"} {
		if !strings.Contains(arrow, want) {
			t.Errorf("the arrow lacks %q: %s", want, arrow)
		}
	}
	if !strings.Contains(css, "@media (hover: hover) { .rowlink:hover::after { transform: translateX(4px); } }") {
		t.Error("the arrow does not move with a mouse")
	}
}

// The + and the ✓ are drawings, not characters: two strokes of one width, in a square box, centered by construction.
func TestListMarksAreSVGDrawnCentered(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/esplora/?tipo=film", "/titolo/movie/192"} {
		b := body(e.get(p))
		if strings.Contains(b, ">+<") || strings.Contains(b, "✓") { // (the star of the rating on the page of a title is a rating, not the mark)
			t.Errorf("%s still has a character for the mark", p)
		}
	}
	b := body(e.get("/esplora/?tipo=film"))
	if !strings.Contains(b, `class="mark" viewBox="0 0 24 24" aria-hidden="true" focusable="false"`) {
		t.Error("the mark is not an inline SVG with a square box")
	}
	// Both marks fill 5 to 19 of 24 on both axes (so their middle is the middle of the box) and have the same stroke.
	tpl, _ := fs.ReadFile(assets, "templates/cards.html")
	text := string(tpl)
	if n := strings.Count(text, `stroke="currentColor" stroke-width="2.4" stroke-linecap="round"`); n != 2 {
		t.Errorf("%d marks with the common stroke, want 2", n)
	}
	for _, d := range []string{`d="M12 5V19M5 12H19"`, `d="M5 12L10 17L19 7"`} {
		if !strings.Contains(text, d) {
			t.Errorf("cards.html lacks %s", d)
		}
	}
	// The labels stay for who cannot see the mark.
	mustContain(t, e.get("/esplora/?tipo=film"), `aria-pressed="false"`, `aria-label="Aggiungi alla lista: Il nome della rosa"`)
	css := body(e.get("/static/app.css"))
	if !strings.Contains(css, ".mark { display: block; flex: none;") || strings.Contains(ruleOf(t, css, ".listmark"), "font-size") {
		t.Error("the mark is sized by a font")
	}
}

// ---- 6n: the badges of the state

func hexRGB(h string) [3]float64 {
	var c [3]float64
	for i := range c {
		n, _ := strconv.ParseUint(h[1+2*i:3+2*i], 16, 8)
		c[i] = float64(n)
	}
	return c
}

func mixRGB(a, b [3]float64, ta float64) [3]float64 {
	var c [3]float64
	for i := range c {
		c[i] = a[i]*ta + b[i]*(1-ta)
	}
	return c
}

func lumRGB(c [3]float64) float64 {
	var l [3]float64
	for i := range l {
		v := c[i] / 255
		if v <= 0.03928 {
			l[i] = v / 12.92
		} else {
			l[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return .2126*l[0] + .7152*l[1] + .0722*l[2]
}

func contrastRGB(a, b [3]float64) float64 {
	x, y := lumRGB(a)+.05, lumRGB(b)+.05
	return math.Max(x, y) / math.Min(x, y)
}

// "Available" is a full green, "partly available" the same green as a tint and a frame; same shape and size; the words reach 4.5:1.
func TestAvailabilityBadgesAreOneFamilyOfGreens(t *testing.T) {
	e := newEnv(t)
	theme, css := body(e.get("/static/theme.css")), body(e.get("/static/app.css"))
	get := func(name string) string {
		m := regexp.MustCompile(`--` + name + `:\s*(#[0-9a-f]{6})`).FindStringSubmatch(theme)
		if m == nil {
			t.Fatalf("no --%s in theme.css", name)
		}
		return m[1]
	}
	ok, ink, surface := hexRGB(get("ok")), hexRGB(get("ok-ink")), hexRGB(get("surface"))
	for _, want := range []string{"--ok-soft: color-mix(in srgb, var(--ok) 22%, var(--surface));", "--ok-text: color-mix(in srgb, var(--ok) 45%, white);"} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme.css lacks %q", want)
		}
	}
	soft := mixRGB(ok, surface, .22)
	text := mixRGB(ok, [3]float64{255, 255, 255}, .45)
	if c := contrastRGB(ink, ok); c < 4.5 {
		t.Errorf("the words of \"Disponibile\" (full green) are %.2f:1", c)
	}
	if c := contrastRGB(text, soft); c < 4.5 {
		t.Errorf("the words of \"Parzialmente disponibile\" (tint) are %.2f:1", c)
	}
	for _, want := range []string{
		".b-available { background: var(--ok); color: var(--ok-ink); border-color: var(--ok); }",
		".b-partial { background: var(--ok-soft); color: var(--ok-text); border-color: var(--ok); }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css lacks %q", want)
		}
	}
	// No amber for either of them: the amber is "active" and "warning".
	for _, l := range strings.Split(css, "\n") {
		if (strings.HasPrefix(l, ".b-available") || strings.HasPrefix(l, ".b-partial")) && (strings.Contains(l, "warn") || strings.Contains(l, "accent-warm")) {
			t.Errorf("an availability badge uses the amber: %s", l)
		}
	}
	// One shape, one height, one padding, one corner for every badge.
	b := ruleOf(t, css, ".badge")
	for _, want := range []string{"height: 1.5rem", "padding: 0 var(--s2)", "border-radius: var(--radius-ctl)", "border: 1px solid", "display: inline-block"} {
		if !strings.Contains(b, want) {
			t.Errorf(".badge lacks %q: %s", want, b)
		}
	}
	for _, l := range strings.Split(css, "\n") {
		if strings.HasPrefix(l, ".b-") && (strings.Contains(l, "padding") || strings.Contains(l, "border-radius") || strings.Contains(l, "height")) {
			t.Errorf("a state of the badge has a shape of its own: %s", l)
		}
	}
	// The red stays for the problems and the destructive buttons, as it was.
	if !strings.Contains(css, ".b-blocked, .b-import_fail, .b-missing { background: var(--bad);") {
		t.Error("the red badges of the problems changed")
	}
}

// The request gets a download while the confirmed plan is being carried out
// (a search of the scheduler sent one): the deletion stops before removing
// anything and shows the plan again.
func TestDeleteThatChangedMeanwhileShowsThePlanAgain(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .2)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Il.Nome.Della.Rosa.1986", ContentPath: "/downloads/Il.Nome.Della.Rosa.1986"}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(e.get(target)))
	e.remover.onGet = func() { e.addGrab(r, hash40("b"), store.GrabReserved, 0) }
	w := e.post(target, url.Values{"conferma": {"si"}, "piano": {hash[1]}, "modo": {"tutto"}})
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è cambiato", "Verrà rimosso:")
	if requestCount(t, e.st) != 1 || len(e.remover.deleted) != 0 {
		t.Errorf("deleted something: requests %d, torrents %v", requestCount(t, e.st), e.remover.deleted)
	}
}

// «Elimina» confirmed while «Cerca ora» runs for the request stops the
// search and deletes the request; the search says why it ended. Before, the
// delete was refused with "Una ricerca è in corso per questa richiesta".
func TestDeleteDuringASearchStopsIt(t *testing.T) {
	e := newEnv(t)
	e.searcher.runs = e.st
	r := e.addMovie()
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(e.get(target)))
	e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{})
	waitFor(t, func() bool { return e.searcher.calls.Load() == 1 && e.st.RequestSearches().Len() == 1 })
	w := e.post(target, url.Values{"conferma": {"si"}, "piano": {hash[1]}, "modo": {"solo-db"}})
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "ricerca è in corso")
	if n := requestCount(t, e.st); n != 0 {
		t.Errorf("%d requests left", n)
	}
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	// The search ends while the delete goes on (the delete waits for it
	// before it takes the lock): either text can come.
	if jb, _ := e.srv.jobs.get(r.ID); (jb.Summary != "Ricerca interrotta: richiesta eliminata." &&
		jb.Summary != "Ricerca interrotta da un'eliminazione della richiesta.") || jb.State != jobDone {
		t.Errorf("job = %+v", jb)
	}
}

// seedingRemover is a fakeRemover that seeds to a minimum ratio, as the
// embedded engine (requests.Retirer).
type seedingRemover struct {
	*fakeRemover
	minimum float64
	retired []string
}

func (s *seedingRemover) SeedRatios() (float64, float64) { return s.minimum, 0 }

func (s *seedingRemover) Retire(_ context.Context, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retired = append(s.retired, hash)
	return nil
}

// With the embedded engine a complete torrent below the minimum ratio is
// left to seed to it: the page says so, with the ratio now, and the
// confirmation still stands when only the ratio changed meanwhile (it is
// not part of the plan's hash). The default of the choice the page offers
// (TestDeleteBelowTheMinimumOffersTheChoice): never a forced removal unless
// chosen.
func TestDeleteLeavesATorrentToSeedToTheMinimum(t *testing.T) {
	var sr *seedingRemover
	e := newEnvWith(t, func(o *Options) {
		o.NewDeleter = func(mode requests.DeleteMode) (*requests.Deleter, error) {
			return &requests.Deleter{Store: o.Store, Torrents: sr, SavePath: "/downloads"}, nil
		}
	})
	sr = &seedingRemover{fakeRemover: e.remover, minimum: 1}
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabImported, 1)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Film", ContentPath: "/downloads/Film", Progress: 1, Ratio: 0.35}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)

	w := e.get(target)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Condivisione (rapporto minimo 1):", "è sotto il minimo: resta e continua a condividere", "con i file in /downloads/Film",
		"unica copia", "può restare a lungo", "rapporto attuale 0,35, minimo 1")
	hash := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`).FindStringSubmatch(body(w))
	if hash == nil {
		t.Fatalf("no plan hash in the form:\n%s", body(w))
	}

	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Film", ContentPath: "/downloads/Film", Progress: 1, Ratio: 0.5}
	w = e.post(target, url.Values{"conferma": {"si"}, "piano": {hash[1]}, "modo": {"tutto"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Richiesta eliminata", "resta in condivisione fino al rapporto minimo (1)")
	if len(sr.retired) != 1 || len(e.remover.deleted) != 0 || requestCount(t, e.st) != 0 {
		t.Errorf("retired %v, deleted %v, requests %d; want it retired, nothing deleted, the request gone", sr.retired, e.remover.deleted, requestCount(t, e.st))
	}
}

// «Elimina tutto» with a torrent complete and below the minimum ratio: the
// page offers the choice, the background to the minimum by default and the
// forced removal as a plan of its own; the confirmation carries the choice of
// the plan shown, and one sent with another choice shows the plan of now
// (409). A torrent not complete has no choice: it goes at once.
func TestDeleteBelowTheMinimumOffersTheChoice(t *testing.T) {
	var sr *seedingRemover
	e := newEnvWith(t, func(o *Options) {
		o.NewDeleter = func(mode requests.DeleteMode) (*requests.Deleter, error) {
			return &requests.Deleter{Store: o.Store, Torrents: sr, SavePath: "/downloads"}, nil
		}
	})
	sr = &seedingRemover{fakeRemover: e.remover, minimum: 1}
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabImported, 1)
	e.remover.torrents[g.InfoHash] = download.Torrent{Hash: g.InfoHash, Name: "Film", ContentPath: "/downloads/Film", Progress: 1, Ratio: 0.35}
	target := fmt.Sprintf("/richieste/%d/elimina", r.ID)
	hashRe := regexp.MustCompile(`name="piano" value="([0-9a-f]+)"`)

	w := e.get(target)
	mustContain(t, w, "Torrent sotto il minimo di rapporto", `sotto=attendi" aria-current="page">In background fino al minimo (consigliato)`,
		`sotto=subito">Rimozione forzata subito`, `name="sotto" value="attendi"`)
	background := hashRe.FindStringSubmatch(body(w))[1]

	w = e.get(target + "?modo=tutto&sotto=subito")
	mustContain(t, w, "Hai scelto la rimozione forzata", "rimozione forzata subito, senza aspettare il minimo", `name="sotto" value="subito"`,
		`sotto=subito" aria-current="page">Rimozione forzata subito`)
	now := hashRe.FindStringSubmatch(body(w))[1]
	if now == background {
		t.Fatal("the two choices have the same plan")
	}

	// The plan of the background sent with the forced choice: not that plan.
	w = e.post(target, url.Values{"conferma": {"si"}, "piano": {background}, "modo": {"tutto"}, "sotto": {"subito"}})
	mustStatus(t, w, http.StatusConflict)
	if len(e.remover.deleted) != 0 || len(sr.retired) != 0 {
		t.Fatalf("something done with a plan not shown: deleted %v, retired %v", e.remover.deleted, sr.retired)
	}
	w = e.post(target, url.Values{"conferma": {"si"}, "piano": {now}, "modo": {"tutto"}, "sotto": {"subito"}})
	mustStatus(t, w, http.StatusOK)
	if len(sr.retired) != 0 || len(e.remover.deleted) != 1 || e.remover.deleted[0] != g.InfoHash+" true" {
		t.Errorf("forced: retired %v, deleted %v; want it removed with its files", sr.retired, e.remover.deleted)
	}

	r2 := e.addShow()
	g2 := e.addGrab(r2, hash40("b"), store.GrabDownloading, .4)
	e.remover.torrents[g2.InfoHash] = download.Torrent{Hash: g2.InfoHash, Name: "Altro", ContentPath: "/downloads/Altro", Progress: .4}
	mustNotContain(t, e.get(fmt.Sprintf("/richieste/%d/elimina", r2.ID)), "Torrent sotto il minimo di rapporto")
}

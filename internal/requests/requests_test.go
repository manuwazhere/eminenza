package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

const gib = 1 << 30

func gibs(n float64) int64 { return int64(n * gib) }

var today = time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)

func day(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

// fakeTMDB serves one movie and one show.
type fakeTMDB struct {
	movie   tmdb.Movie
	show    tmdb.Show
	seasons map[int]tmdb.Season
	calls   []string
	err     error // every call fails with it
}

func (f *fakeTMDB) Movie(_ context.Context, id int) (tmdb.Movie, error) {
	if f.err != nil {
		return tmdb.Movie{}, f.err
	}
	f.calls = append(f.calls, fmt.Sprint("movie ", id))
	if id != f.movie.ID {
		return tmdb.Movie{}, tmdb.ErrNotFound
	}
	return f.movie, nil
}

func (f *fakeTMDB) Show(_ context.Context, id int) (tmdb.Show, error) {
	if f.err != nil {
		return tmdb.Show{}, f.err
	}
	f.calls = append(f.calls, fmt.Sprint("show ", id))
	if id != f.show.ID {
		return tmdb.Show{}, tmdb.ErrNotFound
	}
	return f.show, nil
}

func (f *fakeTMDB) Season(_ context.Context, id, n int) (tmdb.Season, error) {
	if f.err != nil {
		return tmdb.Season{}, f.err
	}
	s, ok := f.seasons[n]
	if id != f.show.ID || !ok {
		return tmdb.Season{}, tmdb.ErrNotFound
	}
	return s, nil
}

// fakeIndexer answers each search with search(q) and serves a .torrent
// whose info hash is the release's.
type fakeIndexer struct {
	mu        sync.Mutex
	search    func(q indexer.Query) []indexer.Release
	queries   []indexer.Query
	failTitle map[string]bool            // Download fails for these titles
	magnet    map[string]bool            // Download gives a magnet link for these titles
	statuses  []indexer.Status           // how the indexers answered; one healthy indexer when nil
	err       error                      // Search fails altogether
	payloads  map[string]indexer.Payload // Download gives these for these titles
}

func (f *fakeIndexer) Name() string { return "fake" }

func (f *fakeIndexer) Search(_ context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	if f.err != nil {
		return nil, nil, f.err
	}
	if f.statuses != nil {
		return f.search(q), f.statuses, nil
	}
	return f.search(q), []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}}, nil
}

func torrentOf(title string) []byte {
	return []byte(fmt.Sprintf("d4:infod4:name%d:%se8:announce3:fooe", len(title), title))
}

func (f *fakeIndexer) Download(_ context.Context, r indexer.Release) (indexer.Payload, error) {
	if f.failTitle[r.Title] {
		return indexer.Payload{}, errors.New("download failed")
	}
	if p, ok := f.payloads[r.Title]; ok {
		return p, nil
	}
	if f.magnet[r.Title] {
		return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}, nil
	}
	return indexer.Payload{Torrent: torrentOf(r.Title)}, nil
}

// rel builds a release; its info hash is the one of its .torrent.
func rel(title string, size int64, seeders int) indexer.Release {
	h, err := indexer.TorrentInfoHash(torrentOf(title))
	if err != nil {
		panic(err)
	}
	return indexer.Release{Indexer: "fake", Title: title, GUID: title, InfoHash: h, Size: size, Seeders: seeders, DownloadURL: "http://x/" + h}
}

type fakeTorrents struct {
	added    []download.AddOptions
	existing []download.Torrent
	addErr   error
	addCalls int          // calls of Add, refused ones too
	listErr  error        // List fails with it
	onAdd    func() error // when set, decides the result of Add (after addErr)
	savePath string       // reported for every torrent sent
	hidden   int          // reads after a send that do not find the torrent yet
	gets     int
}

func (f *fakeTorrents) Add(_ context.Context, o download.AddOptions) error {
	f.addCalls++
	if f.addErr != nil {
		return f.addErr
	}
	if f.onAdd != nil {
		if err := f.onAdd(); err != nil {
			return err
		}
	}
	f.added = append(f.added, o)
	return nil
}

func (f *fakeTorrents) List(context.Context) ([]download.Torrent, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.existing, nil
}

func (f *fakeTorrents) Get(_ context.Context, hash string) (download.Torrent, error) {
	f.gets++
	if f.gets <= f.hidden || len(f.added)+len(f.existing) == 0 {
		return download.Torrent{}, download.ErrNoTorrent
	}
	return download.Torrent{Hash: hash, Name: "sent", SavePath: f.savePath, ContentPath: f.savePath + "/sent"}, nil
}

func (f *fakeTorrents) Files(context.Context, string) ([]download.File, error) {
	return nil, download.ErrNoTorrent
}

func (f *fakeTorrents) Delete(context.Context, string, bool) error {
	return errors.New("the request flow never deletes")
}

type env struct {
	svc  *Service
	tmdb *fakeTMDB
	ix   *fakeIndexer
	qbt  *fakeTorrents
	st   *store.Store
	path string // the database file
}

func newEnv(t *testing.T) *env {
	t.Helper()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	st := storetest.OpenAt(t, path)
	t.Cleanup(func() { st.Close() })
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		tmdb: &fakeTMDB{
			movie: tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", OriginalLanguage: "en", Year: 1986, IMDbID: "tt0091605"}, Runtime: 131},
			show: tmdb.Show{Details: tmdb.Details{ID: 7, Title: "Serie Finta", OriginalTitle: "Fake Show", OriginalLanguage: "en", Year: 2025},
				EpisodeRuntime: 50, NumberOfSeasons: 2, Seasons: []tmdb.SeasonSummary{{Number: 0}, {Number: 1}, {Number: 2}}},
			seasons: map[int]tmdb.Season{},
		},
		ix:   &fakeIndexer{search: func(indexer.Query) []indexer.Release { return nil }},
		qbt:  &fakeTorrents{},
		st:   st,
		path: path,
	}
	e.svc = &Service{Store: st, TMDB: e.tmdb, Indexer: e.ix, Torrents: e.qbt, Profile: profile, Now: func() time.Time { return today },
		AddedWait: []time.Duration{time.Millisecond, time.Millisecond}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return e
}

// season builds a season with n episodes aired weekly from start.
func season(number, n int, start string) tmdb.Season {
	s := tmdb.Season{Number: number}
	for i := 1; i <= n; i++ {
		s.Episodes = append(s.Episodes, tmdb.Episode{Number: i, AirDate: day(start).AddDate(0, 0, 7*(i-1)), Runtime: 50})
	}
	return s
}

func (e *env) movieRequest(t *testing.T) store.Request {
	t.Helper()
	r, created, err := e.svc.Create(context.Background(), tmdb.KindMovie, 192, nil)
	if err != nil || !created {
		t.Fatalf("Create movie: %v, %v", created, err)
	}
	return r
}

func (e *env) showRequest(t *testing.T, seasons ...int) store.Request {
	t.Helper()
	r, _, err := e.svc.Create(context.Background(), tmdb.KindShow, 7, seasons)
	if err != nil {
		t.Fatalf("Create show: %v", err)
	}
	return r
}

func (e *env) item(t *testing.T, id int64, season, episode int) store.Item {
	t.Helper()
	items, err := e.st.Items(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it
		}
	}
	t.Fatalf("no item %d/%d in %+v", season, episode, items)
	return store.Item{}
}

func TestCreateMovie(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.movieRequest(t)
	if r.Title != "Il nome della rosa" || r.Runtime != 131 || r.OriginalLanguage != "en" || r.Year != 1986 {
		t.Errorf("request = %+v", r)
	}
	if it := e.item(t, r.ID, 0, 0); it.State != store.StateRequested {
		t.Errorf("state = %s", it.State)
	}
	if _, _, err := e.svc.Create(context.Background(), tmdb.KindMovie, 192, []int{1}); err == nil {
		t.Error("seasons for a movie: want an error")
	}
	if _, _, err := e.svc.Create(context.Background(), tmdb.KindMovie, 999, nil); !errors.Is(err, tmdb.ErrNotFound) {
		t.Errorf("unknown movie err = %v", err)
	}
}

func TestCreateShow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.showRequest(t, 2, 1, 2)
	items, _ := e.st.Items(context.Background(), r.ID)
	if len(items) != 2 || items[0].Season != 1 || items[1].Season != 2 || r.Runtime != 50 {
		t.Errorf("items = %+v, request = %+v", items, r)
	}
	for name, seasons := range map[string][]int{"none": nil, "specials": {0}, "missing": {3}, "negative": {-1}} {
		if _, _, err := e.svc.Create(context.Background(), tmdb.KindShow, 7, seasons); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	// A show whose details list no seasons is checked against the season count.
	e.tmdb.show.Seasons = nil
	if _, _, err := e.svc.Create(context.Background(), tmdb.KindShow, 7, []int{3}); err == nil {
		t.Error("season 3 of 2: want an error")
	}
	if _, _, err := e.svc.Create(context.Background(), tmdb.KindShow, 7, []int{2}); err != nil {
		t.Errorf("season 2 of 2: %v", err)
	}
	if _, _, err := e.svc.Create(context.Background(), "music", 1, nil); err == nil {
		t.Error("invalid kind: want an error")
	}
}

// Film 192, 131 minutes: the 15.4 GiB x264 and the 6.0 GiB x265 are both
// within their limit and the x265 wins; a 14 GiB x265 is over its limit.
func TestMovieChoosesAndSends(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	x264 := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(15.4), 90)
	x265 := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-GRP", gibs(6), 5)
	big := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x265-BIG", gibs(14), 500)
	eng := rel("The.Name.of.the.Rose.1986.1080p.BluRay.x264-ENG", gibs(10), 900)
	other := rel("Rose.Island.2020.ITA.1080p.WEB-DL.x264-GRP", gibs(3), 9)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{x264, big, eng, x265, other} }
	req := e.movieRequest(t)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StateSent || len(res.Outcomes[0].Picks) != 1 {
		t.Fatalf("outcomes = %+v", res.Outcomes)
	}
	pick := res.Outcomes[0].Picks[0]
	if pick.Release.Title != x265.Title || pick.Grab == nil || pick.Grab.Method != "torrent" || pick.Grab.InfoHash != x265.InfoHash {
		t.Errorf("pick = %+v", pick)
	}
	if len(e.qbt.added) != 1 || len(e.qbt.added[0].Files) != 1 || string(e.qbt.added[0].Files[0].Data) != string(torrentOf(x265.Title)) ||
		!strings.HasSuffix(e.qbt.added[0].Files[0].Name, ".torrent") || strings.ContainsAny(e.qbt.added[0].Files[0].Name, "/ ") {
		t.Errorf("added = %+v", e.qbt.added)
	}
	if it := e.item(t, req.ID, 0, 0); it.State != store.StateSent {
		t.Errorf("state = %s", it.State)
	}
	if q := e.ix.queries[0]; q.TV || q.Year != 1986 || q.TMDBID != 192 || q.IMDbID != "tt0091605" {
		t.Errorf("query = %+v", q)
	}

	// The search is kept: ranked releases with notes, then the ones filtered out.
	found, _ := e.st.Found(context.Background(), req.ID, 0, 0)
	if len(found) != 5 {
		t.Fatalf("found %d releases", len(found))
	}
	if found[0].Title != x265.Title || found[0].Status != store.FoundAccepted || found[0].Codec != "HEVC" || found[0].OverLimit {
		t.Errorf("first = %+v", found[0])
	}
	var bigRow, otherRow, engRow store.FoundRelease
	for _, f := range found {
		switch f.Title {
		case big.Title:
			bigRow = f
		case other.Title:
			otherRow = f
		case eng.Title:
			engRow = f
		}
	}
	if bigRow.Status != store.FoundAccepted || !bigRow.OverLimit || !strings.Contains(bigRow.Note, "sopra il limite") {
		t.Errorf("over the limit = %+v", bigRow)
	}
	if otherRow.Status != store.FoundFiltered || otherRow.Reason == "" {
		t.Errorf("another title = %+v", otherRow)
	}
	if engRow.Status != store.FoundRejected || engRow.Reason != "punteggio -10000 sotto il minimo 1" {
		t.Errorf("English only = %+v", engRow)
	}

	// Running it again does nothing: the movie is sent.
	res, err = e.svc.Process(context.Background(), req.ID, false)
	if err != nil || len(res.Outcomes) != 0 || len(e.qbt.added) != 1 {
		t.Errorf("second run: %+v, %v, %d adds", res.Outcomes, err, len(e.qbt.added))
	}
}

func TestMovieDryRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcomes[0].State != store.StateChosen || len(res.Outcomes[0].Picks) != 1 || res.Outcomes[0].Picks[0].Grab != nil {
		t.Errorf("outcome = %+v", res.Outcomes[0])
	}
	if len(e.qbt.added) != 0 {
		t.Error("a dry run must not add torrents")
	}
	if it := e.item(t, req.ID, 0, 0); it.State != store.StateRequested {
		t.Errorf("a dry run must not change the state, got %s", it.State)
	}
	if found, _ := e.st.Found(context.Background(), req.ID, 0, 0); len(found) != 1 {
		t.Errorf("a dry run still saves the releases found: %d", len(found))
	}
	if grabs, _ := e.st.Grabs(context.Background(), req.ID); len(grabs) != 0 {
		t.Errorf("grabs = %+v", grabs)
	}
}

func TestMovieNothingAccepted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel("The.Name.of.the.Rose.1986.1080p.BluRay.x264-ENG", gibs(10), 900)}
	}
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Outcomes[0]
	if o.State != store.StateNotFound || len(o.Picks) != 0 || !strings.Contains(o.Note, "nessuna release accettata (1 trovate, 1 dopo i filtri, 0 accettate)") {
		t.Errorf("outcome = %+v", o)
	}
	if it := e.item(t, req.ID, 0, 0); it.State != store.StateNotFound || it.Note != o.Note {
		t.Errorf("item = %+v", it)
	}
	if len(e.qbt.added) != 0 {
		t.Error("nothing should have been added")
	}
}

func TestMovieFetchFailureTriesTheNext(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := rel("Il.Nome.Della.Rosa.1986.ITA.2160p.WEB-DL.x265-AAA", gibs(10), 9)
	b := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-BBB", gibs(6), 9)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{a, b} }
	e.ix.failTitle = map[string]bool{a.Title: true}
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Outcomes[0].Picks[0].Release.Title; got != b.Title || res.Outcomes[0].State != store.StateSent {
		t.Errorf("sent %q (%s), want the second best", got, res.Outcomes[0].State)
	}
}

func TestMovieEveryFetchFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var rels []indexer.Release
	e.ix.failTitle = map[string]bool{}
	for i := 0; i < 5; i++ {
		r := rel(fmt.Sprintf("Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-G%d", i), gibs(6), 9-i)
		rels = append(rels, r)
		e.ix.failTitle[r.Title] = true
	}
	e.ix.search = func(indexer.Query) []indexer.Release { return rels }
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil || res.Outcomes[0].State != store.StateNotFound || len(e.qbt.added) != 0 {
		t.Errorf("outcome = %+v, %v", res.Outcomes[0], err)
	}
}

func TestMovieQBittorrentErrorKeepsItChosen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
	e.qbt.addErr = errors.New("qbittorrent down")
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err == nil || !strings.Contains(err.Error(), "qbittorrent down") {
		t.Fatalf("err = %v", err)
	}
	if it := e.item(t, req.ID, 0, 0); it.State != store.StateChosen || !strings.Contains(it.Note, "invio non riuscito") {
		t.Errorf("item = %+v", it)
	}
	if grabs, _ := e.st.Grabs(context.Background(), req.ID); len(grabs) != 0 {
		t.Errorf("a failed send must leave no grab: %+v", grabs)
	}
	if len(res.Outcomes) != 1 || len(res.Outcomes[0].Picks) != 1 || res.Outcomes[0].Picks[0].Grab != nil {
		t.Errorf("outcomes = %+v", res.Outcomes)
	}

	// Once qBittorrent is back the next run sends it.
	e.qbt.addErr = nil
	if res, err = e.svc.Process(context.Background(), req.ID, false); err != nil || res.Outcomes[0].State != store.StateSent {
		t.Errorf("retry: %+v, %v", res.Outcomes, err)
	}
}

func TestMovieAlreadyInQBittorrent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
	e.qbt.existing = []download.Torrent{{Hash: strings.ToUpper(r.InfoHash)}}
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 0 || res.Outcomes[0].Picks[0].Grab.Method != "existing" || res.Outcomes[0].State != store.StateSent {
		t.Errorf("added %d, outcome %+v", len(e.qbt.added), res.Outcomes[0])
	}
}

func TestMovieMagnet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)
	r.InfoHash = "0123456789abcdef0123456789abcdef01234567"
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
	e.ix.magnet = map[string]bool{r.Title: true}
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	g := res.Outcomes[0].Picks[0].Grab
	if g.Method != "magnet" || g.InfoHash != r.InfoHash {
		t.Errorf("grab = %+v", g)
	}
	if len(e.qbt.added) != 1 || len(e.qbt.added[0].Files) != 0 || len(e.qbt.added[0].URLs) != 1 || !strings.HasPrefix(e.qbt.added[0].URLs[0], "magnet:?xt=urn:btih:"+r.InfoHash) {
		t.Errorf("added = %+v", e.qbt.added)
	}
}

// A release discarded before (a stalled download, in the next milestone) is
// never proposed again, even when it is the best.
func TestMovieDiscardedIsNeverChosen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	best := rel("Il.Nome.Della.Rosa.1986.ITA.2160p.WEB-DL.x265-AAA", gibs(10), 99)
	next := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-BBB", gibs(6), 1)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{best, next} }
	req := e.movieRequest(t)
	if err := e.st.Discard(context.Background(), req.ID, best.ID(), best.Title, "bloccato"); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Outcomes[0].Picks[0].Release.Title; got != next.Title {
		t.Errorf("sent %q, want the one not discarded", got)
	}
	found, _ := e.st.Found(context.Background(), req.ID, 0, 0)
	for _, f := range found {
		if f.Title == best.Title && (f.Status != store.FoundRejected || f.Reason != "già scartata in precedenza") {
			t.Errorf("discarded release = %+v", f)
		}
	}
}

func TestMovieUnknownRuntimeUsesFallback(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.movie.Runtime = 0 // fallback 120 minutes: 12 Mbit/s give 10.1 GiB for H.264
	small := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-AAA", gibs(9), 1)
	big := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-BBB", gibs(11), 99)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{big, small} }
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	pick := res.Outcomes[0].Picks[0]
	if pick.Release.Title != small.Title || pick.Decision.OverLimit || pick.Decision.Limit < 10 || pick.Decision.Limit > 10.1 {
		t.Errorf("picked %q, limit %.1f GiB, want the 9 GiB one against 10.1 GiB", pick.Release.Title, pick.Decision.Limit)
	}
}

// After every send the app logs the save path qBittorrent reports and warns
// when it is not QBT_SAVE_PATH (e.g. /srv/media/downloads, which does not
// exist in the qBittorrent container, where the disk is /downloads).
func TestSendLogsSavePath(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, qbtSavePath string
		hidden            int
		info, warn        string
	}{
		{"same", "/downloads", 0, "save_path=/downloads", ""},
		{"same after waiting", "/downloads/", 2, "save_path=/downloads", ""},
		{"different", "/srv/media/downloads", 0, "save_path=/downloads", "the downloader saves the torrent outside its folder of the downloads"},
		{"not listed", "/downloads", 10, "", "cannot read the save path"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			var logs bytes.Buffer
			e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
			e.svc.SavePath = c.qbtSavePath
			e.qbt.savePath, e.qbt.hidden = "/downloads", c.hidden
			r := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-GRP", gibs(8), 9)
			e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
			req := e.movieRequest(t)
			res, err := e.svc.Process(context.Background(), req.ID, false)
			if err != nil || res.Outcomes[0].State != store.StateSent {
				t.Fatalf("Process = %+v, %v", res.Outcomes, err)
			}
			out := logs.String()
			if c.info != "" && !strings.Contains(out, `msg="torrent save path"`) || !strings.Contains(out, c.info) {
				t.Errorf("no save path line with %q:\n%s", c.info, out)
			}
			hasWarn := strings.Contains(out, "level=WARN")
			if c.warn == "" && hasWarn || c.warn != "" && !strings.Contains(out, c.warn) {
				t.Errorf("want warning %q:\n%s", c.warn, out)
			}
		})
	}
}

func TestCreateFollow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	r, _, err := e.svc.Create(ctx, tmdb.KindShow, 7, []int{1}, Follow())
	if err != nil || !r.Followed {
		t.Fatalf("Create with Follow: %+v, %v", r, err)
	}
	// Seasons chosen stay as they are; following does not add any.
	if items, _ := e.st.Items(ctx, r.ID); len(items) != 1 {
		t.Errorf("items = %+v", items)
	}
	if r, err = e.svc.SetFollowed(ctx, r.ID, false); err != nil || r.Followed {
		t.Fatalf("unfollow: %+v, %v", r, err)
	}
	if got, _ := e.st.Request(ctx, r.ID); got.Followed {
		t.Error("unfollow not saved")
	}
	if r, err = e.svc.SetFollowed(ctx, r.ID, true); err != nil || !r.Followed {
		t.Fatalf("follow: %+v, %v", r, err)
	}
	if items, _ := e.st.Items(ctx, r.ID); len(items) != 1 {
		t.Errorf("items after follow = %+v", items)
	}

}

func TestFollowMovieRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.svc.Create(ctx, tmdb.KindMovie, 192, nil, Follow()); !errors.Is(err, ErrNotShow) {
		t.Errorf("Create movie with Follow err = %v", err)
	}
	m := e.movieRequest(t)
	if _, err := e.svc.SetFollowed(ctx, m.ID, true); !errors.Is(err, ErrNotShow) {
		t.Errorf("SetFollowed movie err = %v", err)
	}
	if _, err := e.svc.SetFollowed(ctx, 99, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetFollowed unknown err = %v", err)
	}
}

// An indexer that stays disabled by Prowlarr is warned about once an hour at
// most; the other searches say it at debug level. Each indexer on its own.
func TestDisabledIndexerWarnedOncePerHour(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logs bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clock := today
	e.svc.Now = func() time.Time { return clock }
	e.ix.statuses = []indexer.Status{
		{Indexer: "fake", Planned: 1, Done: 1},
		{Indexer: "tracker-a", Planned: 1, Disabled: "disabled till 18:00"},
		{Indexer: "tracker-b", Planned: 1, Disabled: "disabled till 18:00"},
	}
	m := e.movieRequest(t)
	count := func(level, indexer string) int {
		n := 0
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "level="+level) && strings.Contains(line, `msg="indexer disabled by prowlarr"`) && strings.Contains(line, "indexer="+indexer) {
				n++
			}
		}
		return n
	}
	search := func() {
		t.Helper()
		if _, err := e.svc.ProcessItem(context.Background(), m.ID, 0, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		search()
		clock = clock.Add(10 * time.Minute)
	}
	for _, ix := range []string{"tracker-a", "tracker-b"} {
		if w, d := count("WARN", ix), count("DEBUG", ix); w != 1 || d != 2 {
			t.Errorf("%s after 30 minutes: %d warnings, %d debug lines; want 1 and 2", ix, w, d)
		}
	}
	// An hour after the first warning: again, once.
	clock = today.Add(time.Hour)
	search()
	search()
	if w, d := count("WARN", "tracker-a"), count("DEBUG", "tracker-a"); w != 2 || d != 3 {
		t.Errorf("tracker-a after an hour: %d warnings, %d debug lines; want 2 and 3", w, d)
	}
	// The reason stays in every line, and a healthy indexer is never named.
	if !strings.Contains(logs.String(), "reason=\"disabled till 18:00\"") || count("WARN", "fake") != 0 {
		t.Errorf("logs:\n%s", logs.String())
	}
}

// A movie of animation (TMDB genre 16) has its limit halved by the default
// profile (message 466): 131 minutes of 1080p H.264 give 8.7 GiB instead of
// 17.5, so the x264 of 10 GiB with more seeders goes over it and the one of
// 8 GiB is sent; the note says why the limit is lower.
func TestMovieOfAnimationHasTheReducedLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.movie.GenreList = []tmdb.Genre{{ID: tmdb.GenreAnimation, Name: "Animazione"}}
	small := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-AAA", gibs(5), 1)
	big := rel("Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-BBB", gibs(10), 99)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{big, small} }
	req := e.movieRequest(t)
	res, err := e.svc.Process(context.Background(), req.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if pick := res.Outcomes[0].Picks[0]; pick.Release.Title != small.Title || !pick.Decision.AnimationLimit {
		t.Errorf("picked %q (animation %v), want the 5 GiB one", pick.Release.Title, pick.Decision.AnimationLimit)
	}
	found, _ := e.st.Found(context.Background(), req.ID, 0, 0)
	for _, f := range found {
		if f.Title == big.Title && (!f.OverLimit || f.Note != "sopra il limite: 10.0 GiB contro 5.5 GiB (animazione)") {
			t.Errorf("over the limit = %+v", f)
		}
	}
}

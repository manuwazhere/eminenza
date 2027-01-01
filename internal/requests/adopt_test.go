package requests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// adoptEnv is a movie request (ID movie) and a show request (ID show, seasons
// 1 and 2, season 1 with 10 episodes saved), a client in
// memory and a service without a library.
type adoptEnv struct {
	st    *store.Store
	qbt   *fakeClient
	svc   *Service
	movie store.Request
	show  store.Request
	now   time.Time
}

func newAdoptEnv(t *testing.T) *adoptEnv {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	f := newFakeClient()
	e := &adoptEnv{st: st, qbt: f, now: time.Now()}
	e.svc = &Service{Store: st, Torrents: f, StallAfter: 6 * time.Hour, SavePath: savePath, AddedWait: []time.Duration{},
		Now: func() time.Time { return e.now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	var err error
	e.movie, _, err = st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	e.show, _, err = st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2025}, []store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	for i := 1; i <= 10; i++ {
		eps = append(eps, store.Episode{Season: 1, Episode: i})
	}
	if err := st.ReplaceSeason(ctx, e.show.ID, 1, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	return e
}

// ours puts a torrent of our category in qBittorrent and returns its hash.
func (e *adoptEnv) ours(name string, progress float64) string {
	h, err := indexer.TorrentInfoHash(torrentOf(name))
	if err != nil {
		panic(err)
	}
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: name, State: download.StateActive, Progress: progress, Size: 4 << 30,
		SavePath: savePath, ContentPath: savePath + "/" + name}))
	return h
}

func (e *adoptEnv) adopt(t *testing.T, ar AdoptRequest) (AdoptResult, error) {
	t.Helper()
	plan, err := e.svc.PlanAdopt(context.Background(), ar)
	if err != nil {
		return AdoptResult{}, err
	}
	return e.svc.Adopt(context.Background(), plan)
}

func (e *adoptEnv) mustAdopt(t *testing.T, ar AdoptRequest) AdoptResult {
	t.Helper()
	res, err := e.adopt(t, ar)
	if err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	return res
}

func (e *adoptEnv) item(t *testing.T, req store.Request, season, episode int) store.Item {
	t.Helper()
	items, err := e.st.Items(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == season && it.Episode == episode {
			return it
		}
	}
	return store.Item{}
}

func (e *adoptEnv) events(t *testing.T, req store.Request) string {
	t.Helper()
	ev, err := e.st.Events(context.Background(), req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, x := range ev {
		kinds = append(kinds, x.Kind)
	}
	return strings.Join(kinds, ",")
}

func (e *adoptEnv) untouched(t *testing.T) {
	t.Helper()
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("qBittorrent changed: deletes %v, added %v", e.qbt.deletes, e.qbt.added)
	}
}

const (
	movieName = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP"
	showPack  = "Serie.Finta.S01.1080p.WEB-DL.ITA.x264-GRP"
	showEp3   = "Serie.Finta.S01E03.1080p.WEB-DL.ITA.x264-GRP"
)

func TestAdoptMovieAlreadyInQBittorrent(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours(movieName, 0.3)
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: strings.ToUpper(hash)})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.InQBT || plan.Complete || plan.Title != movieName || plan.Quality != "Bluray-1080p" || plan.InfoHash != hash {
		t.Errorf("plan = %+v", plan)
	}
	// Planning changes nothing.
	if gs, _ := e.st.Grabs(context.Background(), e.movie.ID); len(gs) != 0 {
		t.Fatalf("grabs after the plan: %+v", gs)
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	g := res.Grab
	if g.Method != MethodAdopted || g.ReleaseID != "adopted:"+hash || g.InfoHash != hash || g.State != store.GrabDownloading || g.Title != movieName {
		t.Errorf("grab = %+v", g)
	}
	if it := e.item(t, e.movie, 0, 0); it.State != store.StateSent {
		t.Errorf("movie item = %+v, want sent", it)
	}
	if got := e.events(t, e.movie); got != "adopted" {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
	if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 1 {
		t.Errorf("the monitor does not follow the adopted grab: %+v", gs)
	}
}

// Only torrents of our category are ever linked, and nothing is changed in
// qBittorrent for the others.
func TestAdoptRefusesOtherCategoryMissingAndBadHash(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	other := strings.Repeat("c", 40)
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Theirs(download.Torrent{Hash: other, Name: "x", Progress: 1}))
	for name, hash := range map[string]string{"other category": other, "missing": strings.Repeat("d", 40), "all": "all", "short": "abc"} {
		_, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash})
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	e.untouched(t)
	if gs, _ := e.st.Grabs(context.Background(), e.movie.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v", gs)
	}
	if _, err := e.adopt(t, AdoptRequest{RequestID: 99, Hash: other}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown request: err = %v", err)
	}
	if _, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID}); err == nil {
		t.Error("neither hash nor source: want an error")
	}
	// A payload whose torrent is already in another category is not added.
	pl := indexer.Payload{Torrent: torrentOf("x")}
	h, _ := pl.InfoHash()
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Theirs(download.Torrent{Hash: h}))
	if _, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Payload: &pl}); err == nil {
		t.Error("payload in another category: want an error")
	}
	e.untouched(t)
}

func TestAdoptSendsPayload(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	pl := indexer.Payload{Torrent: torrentOf(movieName)}
	hash, _ := pl.InfoHash()
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	if plan.InQBT || plan.Name != movieName || plan.Title != movieName || len(e.qbt.added) != 0 {
		t.Errorf("plan = %+v, added %v", plan, e.qbt.added)
	}
	if !slices.ContainsFunc(plan.Warnings, func(w string) bool { return strings.Contains(w, "elenco dei file") }) {
		t.Errorf("warnings = %v, want the one about the unknown file list", plan.Warnings)
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.qbt.added, []string{hash}) || !e.qbt.Entries[0].Ours {
		t.Errorf("added = %v, torrents = %+v", e.qbt.added, e.qbt.Entries)
	}
	if res.Grab.InfoHash != hash || res.Grab.Method != MethodAdopted || e.item(t, e.movie, 0, 0).State != store.StateSent {
		t.Errorf("grab = %+v", res.Grab)
	}

	// A magnet link works the same way, and its name comes from dn.
	magnet := indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("e", 40) + "&dn=Altro.Film.2000"}
	plan, err = e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.show.ID, Payload: &magnet, Target: &AdoptTarget{Season: 2}})
	if err != nil || plan.Name != "Altro.Film.2000" {
		t.Fatalf("magnet plan = %+v, %v", plan, err)
	}
}

func TestAdoptTwice(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours(movieName, 0.3)
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash})

	if _, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash}); !errors.Is(err, ErrAdoptLinked) {
		t.Errorf("same request again: err = %v, want ErrAdoptLinked", err)
	}
	other, _, _ := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 5, Title: "Altro"}, []store.Item{{}})
	if _, err := e.adopt(t, AdoptRequest{RequestID: other.ID, Hash: hash}); !errors.Is(err, ErrAdoptShared) {
		t.Errorf("another request: err = %v, want ErrAdoptShared", err)
	}
	// A torrent the search sent is linked as well.
	sent := e.ours("Altro.Film.2000.1080p.ITA", 0.1)
	e.st.AddGrab(context.Background(), store.Grab{RequestID: other.ID, ReleaseID: sent, InfoHash: sent, Title: "Altro", Method: "torrent"})
	if _, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: sent}); !errors.Is(err, ErrAdoptShared) {
		t.Errorf("torrent sent by the search: err = %v, want ErrAdoptShared", err)
	}
	// The unique key is the last defence against two plans made together.
	third, _, _ := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 6, Title: "Terzo"}, []store.Item{{}})
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: third.ID, Hash: e.ours("Terzo.Film.2001", 0.1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(context.Background(), plan); err == nil {
		t.Error("the same plan twice: want an error")
	}
	if gs, _ := e.st.Grabs(context.Background(), e.movie.ID); len(gs) != 1 {
		t.Errorf("grabs of the movie = %+v", gs)
	}
}

func TestAdoptTargets(t *testing.T) {
	t.Parallel()
	adopt := func(t *testing.T, name string, tg *AdoptTarget) (*adoptEnv, AdoptResult) {
		e := newAdoptEnv(t)
		return e, e.mustAdopt(t, AdoptRequest{RequestID: e.show.ID, Hash: e.ours(name, 0.2), Target: tg})
	}

	t.Run("season pack read from the name", func(t *testing.T) {
		e, res := adopt(t, showPack, nil)
		if res.Grab.Season != 1 || res.Grab.Episode != 0 || res.Grab.Title != showPack {
			t.Errorf("grab = %+v", res.Grab)
		}
		if it := e.item(t, e.show, 1, 0); it.State != store.StateSent {
			t.Errorf("season item = %+v, want sent", it)
		}
		if it := e.item(t, e.show, 2, 0); it.State == store.StateSent {
			t.Errorf("season 2 = %+v, must not change", it)
		}
	})
	t.Run("one episode makes the season partial", func(t *testing.T) {
		e, res := adopt(t, showEp3, nil)
		if res.Grab.Season != 1 || res.Grab.Episode != 3 || res.Grab.Title != showEp3 {
			t.Errorf("grab = %+v", res.Grab)
		}
		if it := e.item(t, e.show, 1, 3); it.State != store.StateSent {
			t.Errorf("episode item = %+v", it)
		}
		if it := e.item(t, e.show, 1, 0); it.State != store.StatePartial || it.Note != "1 di 10 episodi inviati" {
			t.Errorf("season item = %+v, want partial 1 of 10", it)
		}
	})
	t.Run("several episodes in the name", func(t *testing.T) {
		e, res := adopt(t, "Serie.Finta.S01E01E02.1080p.WEB-DL.ITA-GRP", nil)
		if res.Grab.Episode != 1 || !slices.Equal(release.Parse(res.Grab.Title).Episodes, []int{1, 2}) {
			t.Errorf("grab = %+v", res.Grab)
		}
		for _, n := range []int{1, 2} {
			if it := e.item(t, e.show, 1, n); it.State != store.StateSent {
				t.Errorf("episode %d = %+v", n, it)
			}
		}
		if it := e.item(t, e.show, 1, 0); it.Note != "2 di 10 episodi inviati" {
			t.Errorf("season item = %+v", it)
		}
	})
	t.Run("episodes by hand when the name does not say", func(t *testing.T) {
		e, res := adopt(t, "Serie Finta - Stagione Uno Completa", &AdoptTarget{Season: 1, Episodes: []int{3, 1, 2, 2}})
		if res.Grab.Episode != 1 || res.Grab.Title != "Serie Finta S01E01E02E03 - Serie Finta - Stagione Uno Completa" {
			t.Errorf("grab = %+v", res.Grab)
		}
		if got := release.Parse(res.Grab.Title); got.Season != 1 || !slices.Equal(got.Episodes, []int{1, 2, 3}) {
			t.Errorf("the title reads as %+v, the import reads the episodes from it", got)
		}
		if it := e.item(t, e.show, 1, 0); it.Note != "3 di 10 episodi inviati" {
			t.Errorf("season item = %+v", it)
		}
	})
	t.Run("pack by hand over an episode name", func(t *testing.T) {
		_, res := adopt(t, showEp3, &AdoptTarget{Season: 1})
		if res.Grab.Episode != 0 || release.Parse(res.Grab.Title).Season != 1 || len(release.Parse(res.Grab.Title).Episodes) != 0 {
			t.Errorf("grab = %+v", res.Grab)
		}
	})
	t.Run("all ten episodes complete the season", func(t *testing.T) {
		e := newAdoptEnv(t)
		e.mustAdopt(t, AdoptRequest{RequestID: e.show.ID, Hash: e.ours("Serie.Finta.S01E01-E05.1080p.ITA", 0.1), Target: &AdoptTarget{Season: 1, Episodes: []int{1, 2, 3, 4, 5}}})
		e.mustAdopt(t, AdoptRequest{RequestID: e.show.ID, Hash: e.ours("Serie.Finta.S01E06-E10.1080p.ITA", 0.1), Target: &AdoptTarget{Season: 1, Episodes: []int{6, 7, 8, 9, 10}}})
		if it := e.item(t, e.show, 1, 0); it.State != store.StateSent || it.Note != "tutti gli episodi inviati" {
			t.Errorf("season item = %+v, want sent", it)
		}
	})
}

func TestAdoptRefusesWrongTargets(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours("Serie Finta - Puntata Unica", 0.2)
	for name, c := range map[string]struct {
		req  store.Request
		name string
		tg   *AdoptTarget
		want error
	}{
		"no season in the name":         {e.show, "Serie Finta - 03 - Titolo", nil, ErrAdoptTarget},
		"movie with a season":           {e.movie, "x", &AdoptTarget{Season: 1}, ErrAdoptBadTarget},
		"season not in the request":     {e.show, "x", &AdoptTarget{Season: 3}, ErrAdoptBadTarget},
		"episode not on TMDB":           {e.show, "x", &AdoptTarget{Season: 1, Episodes: []int{11}}, ErrAdoptBadTarget},
		"episode zero":                  {e.show, "x", &AdoptTarget{Season: 1, Episodes: []int{0}}, ErrAdoptBadTarget},
		"show without season, no given": {e.show, "Serie.Finta.1080p", nil, ErrAdoptTarget},
	} {
		t.Run(name, func(t *testing.T) {
			h := hash
			if c.name != "x" {
				h = e.ours(c.name, 0.1)
			}
			_, err := e.adopt(t, AdoptRequest{RequestID: c.req.ID, Hash: h, Target: c.tg})
			if !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
		})
	}
	if gs, _ := e.st.Grabs(context.Background(), e.show.ID); len(gs) != 0 {
		t.Errorf("grabs = %+v", gs)
	}
}

func TestAdoptWarnsWhenTheNameDisagrees(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.show.ID, Hash: e.ours(showEp3, 0.1), Target: &AdoptTarget{Season: 1, Episodes: []int{4}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Warnings, func(w string) bool { return strings.Contains(w, "indica S01E03") && strings.Contains(w, "S01E04") }) {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	if got := release.Parse(plan.Title); !slices.Equal(got.Episodes, []int{4}) {
		t.Errorf("title %q reads as %+v", plan.Title, got)
	}
}

// An item with a torrent is not given a second one, unless replacing is
// asked for (an imported one too, D36: by a swap import).
func TestAdoptCoveredItem(t *testing.T) {
	setup := func(t *testing.T) (*adoptEnv, store.Grab) {
		e := newAdoptEnv(t)
		old := e.ours(movieName, 0.4)
		g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
		if err != nil {
			t.Fatal(err)
		}
		e.st.SetItem(context.Background(), e.movie.ID, 0, 0, store.StateSent, "")
		return e, g
	}
	newHash := func(e *adoptEnv) string { return e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2) }

	t.Run("refused by default", func(t *testing.T) {
		e, _ := setup(t)
		_, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newHash(e)})
		if !errors.Is(err, ErrAdoptCovered) || !strings.Contains(err.Error(), "-replace") {
			t.Errorf("err = %v", err)
		}
		e.untouched(t)
	})
	t.Run("replace removes the old torrent", func(t *testing.T) {
		e, old := setup(t)
		res := e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newHash(e), Replace: true})
		// The files of the old torrent are inside QBT_SAVE_PATH: they go with it.
		if want := old.InfoHash + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
			t.Errorf("deletes = %v, want %s", e.qbt.deletes, want)
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].ID != res.Grab.ID || gs[1].Method != MethodAdopted {
			t.Errorf("grabs = %+v", gs)
		}
		if d, _ := e.st.Discarded(context.Background(), e.movie.ID); !d[old.ReleaseID] {
			t.Errorf("discarded = %v, want the old release", d)
		}
		if got := e.events(t, e.movie); got != "replaced,adopted" {
			t.Errorf("events = %s", got)
		}
		if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 1 || gs[0].ID != res.Grab.ID {
			t.Errorf("active grabs = %+v", gs)
		}
	})
	t.Run("replace with the files kept outside QBT_SAVE_PATH", func(t *testing.T) {
		e, old := setup(t)
		e.svc.SavePath = "/altro/posto"
		e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newHash(e), Replace: true})
		if want := old.InfoHash + " false"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
			t.Errorf("deletes = %v, want the torrent only, %s", e.qbt.deletes, want)
		}
	})
	// The new torrent may use the files of the old one: the same release
	// from another tracker (another hash) that qBittorrent puts in the same
	// folder. Removing the old one with its files would delete them under
	// the new one. Before, they went.
	for _, c := range []struct {
		name, newPath string
		files         string
	}{
		{"the same files", savePath + "/" + movieName, "false"},
		{"the new inside the old", savePath + "/" + movieName + "/rosa.mkv", "false"},
		{"the old inside the new", savePath, "false"},
		{"other files", savePath + "/Altro", "true"},
	} {
		t.Run("replace keeps the files the new torrent uses: "+c.name, func(t *testing.T) {
			e, old := setup(t)
			h := hash('9')
			e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: movieName, State: download.StateActive,
				Progress: 0.4, SavePath: savePath, ContentPath: c.newPath}))
			res := e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: h, Replace: true})
			if want := old.InfoHash + " " + c.files; !slices.Equal(e.qbt.deletes, []string{want}) {
				t.Errorf("deletes = %v, want %s", e.qbt.deletes, want)
			}
			kept := c.files == "false"
			oldPath := savePath + "/" + movieName
			// The outcome says it, as it says a torrent not removed: where
			// the files stay and why.
			wantKept := []KeptFiles(nil)
			if kept {
				wantKept = []KeptFiles{{Hash: old.InfoHash, Path: oldPath, Shared: c.newPath != ""}}
			}
			if !slices.Equal(res.FilesKept, wantKept) {
				t.Errorf("files kept = %+v, want %+v", res.FilesKept, wantKept)
			}
			gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
			if len(gs) != 2 || strings.Contains(gs[0].Note, "file conservati in "+oldPath) != kept {
				t.Errorf("grabs = %+v, want the note to say where the files were kept: %v", gs, kept)
			} else if why := map[bool]string{true: keptUnknown, false: keptShared}[c.newPath == ""]; kept && !strings.Contains(gs[0].Note, why) {
				t.Errorf("note = %q, want the reason %q", gs[0].Note, why)
			}
			want := "replaced,adopted"
			if kept {
				want += "," + EventFilesKept
			}
			if got := e.events(t, e.movie); got != want {
				t.Errorf("events = %s, want %s", got, want)
			}
		})
	}
	// A magnet with no metadata yet: its path is not known, and the files
	// of the old one might be its own. The old one is not removed: it
	// stays, with the mark of the replacement, until the new one has its
	// folder (D38; replace_wait_test.go). Before 26 November it went at
	// once without its files, left on the disk with no torrent (the
	// folder ESTA); before that, they went with it.
	t.Run("replace keeps the old torrent until the new one has its path", func(t *testing.T) {
		e, old := setup(t)
		h := hash('9')
		e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: movieName, State: download.StateActive,
			Progress: 0.4, SavePath: savePath}))
		res := e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: h, Replace: true})
		if len(e.qbt.deletes) != 0 {
			t.Errorf("deletes = %v, want none", e.qbt.deletes)
		}
		if res.FilesKept != nil || !slices.Equal(res.Waiting, []string{old.InfoHash}) {
			t.Errorf("files kept = %+v, waiting = %v, want none and the old one", res.FilesKept, res.Waiting)
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if len(gs) != 2 || !gs[0].RemovePending || !strings.Contains(gs[0].Note, waitingNote) {
			t.Errorf("grabs = %+v, want the old one marked, with the note %q", gs, waitingNote)
		}
		if got := e.events(t, e.movie); got != "replaced,adopted" {
			t.Errorf("events = %s, want replaced,adopted", got)
		}
	})
	// D36 (category L): an imported grab is replaced too. Before, this was
	// ErrAdoptImported. Nothing of it goes at the adoption: its torrent seeds
	// on and its library files stay until the new grab is imported.
	t.Run("an imported one is replaced by a swap, its torrent kept", func(t *testing.T) {
		e, old := setup(t)
		e.svc.Library = &library.Importer{MoviesDir: "/lib/movies"} // an imported grab is replaced only with a library set
		old.State = store.GrabImported
		e.st.UpdateGrab(context.Background(), old)
		for _, d := range []string{"/lib/movies/Rosa/Rosa.mkv", "/lib/movies/Rosa/Rosa.it.srt"} {
			if err := e.st.AddImport(context.Background(), store.Import{RequestID: e.movie.ID, GrabID: old.ID, Source: "/downloads/x", Dest: d, Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}
		plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: newHash(e), Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Replaces) != 1 || !plan.Replaces[0].Imported ||
			!slices.Equal(plan.Replaces[0].LibraryFiles, []string{"/lib/movies/Rosa/Rosa.it.srt", "/lib/movies/Rosa/Rosa.mkv"}) {
			t.Fatalf("replaces = %+v, want the imported grab with its two library files, sorted", plan.Replaces)
		}
		res, err := e.svc.Adopt(context.Background(), plan)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.qbt.deletes) != 0 {
			t.Errorf("deletes = %v, the old torrent must keep seeding", e.qbt.deletes)
		}
		if !slices.Equal(res.WaitingImport, []string{old.InfoHash}) || res.Removed != nil || res.Retired != nil || res.NotRemoved != nil {
			t.Errorf("result = %+v, want only WaitingImport", res)
		}
		var still bool
		for _, tr := range e.qbt.Entries {
			still = still || tr.Hash == old.InfoHash
		}
		if !still {
			t.Errorf("the old torrent is gone from the downloader")
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if len(gs) != 2 || gs[0].State != store.GrabReplaced || !gs[0].RemovePending || gs[1].ID != res.Grab.ID {
			t.Errorf("grabs = %+v, want the old one replaced with its mark, and the new one", gs)
		}
		if d, _ := e.st.Discarded(context.Background(), e.movie.ID); !d[old.ReleaseID] {
			t.Errorf("discarded = %v, want the old release", d)
		}
		if got := e.events(t, e.movie); got != "replaced,adopted" {
			t.Errorf("events = %s", got)
		}
		if ims, _ := e.st.Imports(context.Background(), e.movie.ID); len(ims) != 2 {
			t.Errorf("imports = %+v, the old rows stay until the swap", ims)
		}
	})
	t.Run("a torrent of another request stays", func(t *testing.T) {
		e, old := setup(t)
		other, _, _ := e.st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 5, Title: "Altro"}, []store.Item{{}})
		e.st.AddGrab(context.Background(), store.Grab{RequestID: other.ID, ReleaseID: old.InfoHash, InfoHash: old.InfoHash, Title: "Altro", Method: "torrent"})
		e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: newHash(e), Replace: true})
		if len(e.qbt.deletes) != 0 {
			t.Errorf("deletes = %v, the shared torrent must stay", e.qbt.deletes)
		}
	})
	t.Run("a vanished torrent is replaced without deleting anything", func(t *testing.T) {
		e, old := setup(t)
		e.qbt.Entries = nil
		h := newHash(e)
		old.State = store.GrabMissing
		e.st.UpdateGrab(context.Background(), old)
		e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: h, Replace: true})
		if len(e.qbt.deletes) != 0 {
			t.Errorf("deletes = %v", e.qbt.deletes)
		}
		if gs, _ := e.st.Grabs(context.Background(), e.movie.ID); gs[0].State != store.GrabReplaced {
			t.Errorf("grabs = %+v", gs)
		}
	})
	// The new grab is recorded before anything is removed: when the
	// transaction fails (a search of the server sent a release for the item
	// meanwhile), the old torrent and its grab are untouched, and the
	// torrent just sent is taken back.
	t.Run("a failed transaction removes nothing", func(t *testing.T) {
		e, old := setup(t)
		e.qbt.addPath = savePath
		pl := indexer.Payload{Torrent: torrentOf("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO")}
		sent, _ := pl.InfoHash()
		plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl, Replace: true})
		if err != nil || len(plan.Replaces) != 1 {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
		e.qbt.beforeAdd = func() {
			e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: "guid:y", InfoHash: hash('f'), Title: "Arrivato.Prima",
				Method: "torrent", State: store.GrabDownloading})
		}
		if _, err := e.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptCovered) {
			t.Fatalf("err = %v, want ErrAdoptCovered", err)
		}
		if want := []string{sent + " false"}; !slices.Equal(e.qbt.deletes, want) {
			t.Errorf("deletes = %v, want only the torrent just sent taken back, without files (%v)", e.qbt.deletes, want)
		}
		if !slices.ContainsFunc(e.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == old.InfoHash }) {
			t.Error("the old torrent was removed")
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if len(gs) != 2 || gs[0].ID != old.ID || gs[0].State != store.GrabDownloading {
			t.Errorf("grabs = %+v, want the old one untouched", gs)
		}
		if d, _ := e.st.Discarded(context.Background(), e.movie.ID); len(d) != 0 {
			t.Errorf("discarded = %v", d)
		}
	})
	// The torrent just sent may be in the folder of another one still
	// active: the same release from another tracker, which qBittorrent puts
	// where the old one is. Taking it back never deletes files: they may be
	// the other's. Before, they went with it.
	t.Run("a failed transaction keeps the files of the torrent still active", func(t *testing.T) {
		e, old := setup(t)
		oldPath := savePath + "/" + movieName
		e.qbt.addPath = oldPath
		pl := indexer.Payload{Torrent: torrentOf("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO")}
		sent, _ := pl.InfoHash()
		plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl, Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		e.qbt.beforeAdd = func() {
			e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: "guid:y", InfoHash: hash('f'), Title: "Arrivato.Prima",
				Method: "torrent", State: store.GrabDownloading})
		}
		if _, err := e.svc.Adopt(context.Background(), plan); err == nil {
			t.Fatal("the adoption did not fail")
		}
		if want := []string{sent + " false"}; !slices.Equal(e.qbt.deletes, want) {
			t.Errorf("deletes = %v, want %v: the files under %s are the old torrent's too", e.qbt.deletes, want, oldPath)
		}
		if !slices.ContainsFunc(e.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == old.InfoHash && x.ContentPath == oldPath }) {
			t.Error("the old torrent was removed")
		}
	})
	// A removal that fails after the transaction (tried twice) leaves the
	// new grab in charge: the old one is replaced, its note and the outcome
	// say that its torrent is still in qBittorrent, to remove by hand.
	t.Run("a failed removal leaves the new grab and says so", func(t *testing.T) {
		wait := removeRetryWait
		removeRetryWait = time.Millisecond
		t.Cleanup(func() { removeRetryWait = wait })
		e, old := setup(t)
		h := newHash(e)
		e.qbt.DeleteErr = errClient
		res, err := e.adopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: h, Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		if e.qbt.DeleteTries != 2 {
			t.Errorf("removal tried %d times, want 2", e.qbt.DeleteTries)
		}
		if len(res.Removed) != 0 || !slices.Equal(res.NotRemoved, []string{old.InfoHash}) {
			t.Errorf("removed %v, not removed %v", res.Removed, res.NotRemoved)
		}
		gs, _ := e.st.Grabs(context.Background(), e.movie.ID)
		if len(gs) != 2 || gs[0].State != store.GrabReplaced || !strings.Contains(gs[0].Note, "NON tolto (") ||
			gs[1].ID != res.Grab.ID || !gs[1].State.Active() {
			t.Errorf("grabs = %+v", gs)
		}
		if !slices.ContainsFunc(e.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == old.InfoHash }) {
			t.Error("the old torrent is gone")
		}
		if got := e.events(t, e.movie); got != "replaced,adopted,"+EventRemoveFailed {
			t.Errorf("events = %s", got)
		}
	})
}

func TestAdoptCoversEpisodesPacksAndMultiEpisodes(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	two := e.ours("Serie.Finta.S01E02E03.1080p.ITA", 0.1)
	e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 1, Episode: 2, ReleaseID: two, InfoHash: two, Title: "Serie.Finta.S01E02E03.1080p.ITA", Method: "torrent"})

	for name, c := range map[string]struct {
		tg      AdoptTarget
		covered bool
	}{
		"second episode of the release": {AdoptTarget{Season: 1, Episodes: []int{3}}, true},
		"first episode":                 {AdoptTarget{Season: 1, Episodes: []int{2}}, true},
		"another episode":               {AdoptTarget{Season: 1, Episodes: []int{4}}, false},
		"the pack of the season":        {AdoptTarget{Season: 1}, true},
		"another season":                {AdoptTarget{Season: 2}, false},
		"overlapping episodes":          {AdoptTarget{Season: 1, Episodes: []int{3, 4}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			tg := c.tg
			_, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: e.ours("Qualcosa "+name, 0.1), Target: &tg})
			if got := errors.Is(err, ErrAdoptCovered); got != c.covered || (!c.covered && err != nil) {
				t.Errorf("err = %v, covered = %v", err, c.covered)
			}
		})
	}
	// A season pack covers every episode of its season.
	e2 := newAdoptEnv(t)
	e2.mustAdopt(t, AdoptRequest{RequestID: e2.show.ID, Hash: e2.ours(showPack, 0.1)})
	_, err := e2.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e2.show.ID, Hash: e2.ours(showEp3, 0.1)})
	if !errors.Is(err, ErrAdoptCovered) {
		t.Errorf("episode over a pack: err = %v", err)
	}
}

// A torrent that is already complete is imported at once, after the plan
// shows where the files will go.
func TestAdoptCompleteImportsAtOnce(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	root := t.TempDir()
	n, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Library = &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n}
	save := filepath.Join(root, "downloads")
	e.svc.SavePath = save

	hash := e.ours(movieName, 1)
	e.qbt.Entries[0].SavePath = save
	files := map[string]int{movieName + "/" + movieName + ".mkv": 100, movieName + "/ita.srt": 1}
	var qf []download.File
	for name, size := range files {
		p := filepath.Join(save, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644)
		qf = append(qf, download.File{Name: name, Size: int64(size), Progress: 1, Wanted: true})
	}
	e.qbt.files = map[string][]download.File{hash: qf}

	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "movies", "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	if !plan.Complete || !slices.Contains(plan.Imports, dest) || len(plan.Warnings) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("the plan imported something")
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Imported || res.Grab.State != store.GrabImported {
		t.Errorf("result = %+v", res)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}
	if got := e.events(t, e.movie); got != "adopted,completed,imported,finished" {
		t.Errorf("events = %s", got)
	}
	if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 0 {
		t.Errorf("imported grab still followed: %+v", gs)
	}
}

func TestAdoptCompleteSeasonPackImport(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	root := t.TempDir()
	n, _ := library.ParseNaming("", "")
	e.svc.Library = &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n}
	save := filepath.Join(root, "downloads")
	e.svc.SavePath = save
	hash := e.ours(showPack, 1)
	e.qbt.Entries[0].SavePath = save
	var qf []download.File
	for i := 1; i <= 3; i++ {
		name := fmt.Sprintf("%s/Serie.Finta.S01E%02d.1080p.mkv", showPack, i)
		p := filepath.Join(save, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
		qf = append(qf, download.File{Name: name, Size: 1, Progress: 1, Wanted: true})
	}
	e.qbt.files = map[string][]download.File{hash: qf}
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.show.ID, Hash: hash})
	if err != nil || len(plan.Imports) != 3 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil || !res.Imported {
		t.Fatalf("result = %+v, %v", res, err)
	}
	imports, _ := e.st.Imports(context.Background(), e.show.ID)
	if len(imports) != 3 || !strings.Contains(imports[2].Dest, "Season 01") {
		t.Errorf("imports = %+v", imports)
	}
}

func TestAdoptMovieWithSeveralVideos(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	root := t.TempDir()
	n, _ := library.ParseNaming("", "")
	e.svc.Library = &library.Importer{MoviesDir: filepath.Join(root, "movies"), Naming: n}
	save := filepath.Join(root, "downloads")
	e.svc.SavePath = save
	hash := e.ours("Film.CD", 1)
	e.qbt.Entries[0].SavePath = save
	e.qbt.files = map[string][]download.File{hash: {
		{Name: "Film.CD/Film.CD1.avi", Size: 700 << 20, Progress: 1, Wanted: true},
		{Name: "Film.CD/Film.CD2.avi", Size: 750 << 20, Progress: 1, Wanted: true},
		{Name: "Film.CD/Sample/sample.avi", Size: 5 << 20, Progress: 1, Wanted: true},
	}}
	for _, f := range e.qbt.files[hash] {
		p := filepath.Join(save, filepath.FromSlash(f.Name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
	w := plan.Warnings[0]
	for _, want := range []string{"2 video", "Film.CD/Film.CD1.avi (700 MiB)", "Film.CD/Film.CD2.avi (750 MiB)", "il più grande (Film.CD/Film.CD2.avi)", "CD1/CD2", "non sono supportati"} {
		if !strings.Contains(w, want) {
			t.Errorf("warning %q lacks %q", w, want)
		}
	}
	if strings.Contains(w, "sample") {
		t.Errorf("the sample is listed: %q", w)
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil || !res.Imported {
		t.Fatalf("result = %+v, %v", res, err)
	}
	imports, _ := e.st.Imports(context.Background(), e.movie.ID)
	if len(imports) != 1 || !strings.HasSuffix(imports[0].Source, "Film.CD2.avi") {
		t.Errorf("imports = %+v, want the largest only", imports)
	}
}

func TestAdoptWithoutLibraryStaysCompleted(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours(movieName, 1)
	e.qbt.files = map[string][]download.File{hash: {{Name: movieName + ".mkv", Size: 1, Progress: 1, Wanted: true}}}
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	if err != nil || len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "MOVIES_DIR e TV_DIR") {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := e.svc.Adopt(context.Background(), plan)
	if err != nil || res.Imported || res.Grab.State != store.GrabCompleted {
		t.Errorf("result = %+v, %v", res, err)
	}
}

func TestAdoptImportFailureIsReportedNotHidden(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	root := t.TempDir()
	n, _ := library.ParseNaming("", "")
	e.svc.Library = &library.Importer{TVDir: filepath.Join(root, "series"), Naming: n}
	hash := e.ours("Serie.Finta.S01E01E02.1080p.ITA", 1)
	e.qbt.files = map[string][]download.File{hash: {
		{Name: "a/Serie.Finta.S01E01.mkv", Size: 1, Progress: 1, Wanted: true},
		{Name: "b/Serie.Finta.S01E01.1080p.mkv", Size: 1, Progress: 1, Wanted: true},
	}}
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.show.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "l'import fallirebbe") || !strings.Contains(plan.Warnings[0], "episodio 1 in due file") {
		t.Errorf("warnings = %v", plan.Warnings)
	}
}

// A blocked torrent that was adopted stays where it is: no alternative is
// looked for, nothing is removed or sent, and it is not searched again.
func TestAdoptedStalledIsNeverReplaced(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	hash := e.ours(movieName, 0.3)
	e.qbt.Entries[0].State, e.qbt.Entries[0].Availability = download.StateStalled, 0.4
	g := e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash}).Grab
	// A saved search with an accepted alternative, which would replace a normal grab.
	alt := rel("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-GRP", 4*gib, 10)
	e.st.ReplaceFound(ctx, e.movie.ID, 0, 0, []store.FoundRelease{{ReleaseID: alt.ID(), Status: store.FoundAccepted, Title: alt.Title, InfoHash: alt.InfoHash, DownloadURL: alt.DownloadURL, Size: alt.Size, Score: 100}})
	e.svc.Indexer = &fakeIndexer{}

	e.now = e.now.Add(7 * time.Hour)
	rep, err := e.svc.Check(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Checks[0]
	if c.Grab.State != store.GrabStalled || !strings.Contains(c.Grab.Note, "adottato a mano: non viene mai sostituito") {
		t.Errorf("check = %+v", c.Grab)
	}
	e.untouched(t)
	if _, err := e.svc.RefreshBlocked(ctx, e.movie.ID, g.ID); !errors.Is(err, ErrNotBlocked) {
		t.Errorf("RefreshBlocked: err = %v, want ErrNotBlocked", err)
	}
	// It moves again like any other.
	e.qbt.Entries[0].Progress = 0.5
	e.now = e.now.Add(time.Minute)
	rep, _ = e.svc.Check(ctx, false)
	if rep.Checks[0].Grab.State != store.GrabDownloading {
		t.Errorf("state = %s, want downloading", rep.Checks[0].Grab.State)
	}
}

// Deleting a request removes the adopted torrent like any other of our
// category, and leaves the ones of other categories alone.
func TestDeleteRequestWithAdoptedTorrent(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours(movieName, 0.3)
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	d := &Deleter{Store: e.st, Torrents: e.svc.Torrents, SavePath: savePath, Log: e.svc.Log}
	plan, err := d.Plan(context.Background(), e.movie.ID, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	tp := planFor(t, plan, hash)
	if !tp.Remove || !tp.DeleteFiles || !tp.Adopted {
		t.Errorf("torrent plan = %+v", tp)
	}
	if _, err := d.Execute(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if want := hash + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}

	// If the torrent was moved to another category in the meantime it is left alone.
	e2 := newAdoptEnv(t)
	h2 := e2.ours(movieName, 0.3)
	e2.mustAdopt(t, AdoptRequest{RequestID: e2.movie.ID, Hash: h2})
	e2.qbt.Entries[0].Ours = false
	d2 := &Deleter{Store: e2.st, Torrents: e2.svc.Torrents, SavePath: savePath, Log: e2.svc.Log}
	plan, _ = d2.Plan(context.Background(), e2.movie.ID, DeleteAll)
	if _, err := d2.Execute(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if len(e2.qbt.deletes) != 0 {
		t.Errorf("deletes = %v, the torrent in another category must stay", e2.qbt.deletes)
	}
}

func TestAdoptPlanChangedBeforeConfirming(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	hash := e.ours(movieName, 0.3)
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	// While the plan waits for the answer, the item gets another torrent.
	other := e.ours("Altro", 0.1)
	e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: other, InfoHash: other, Title: "Altro", Method: "torrent"})
	if _, err := e.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptCovered) {
		t.Errorf("err = %v, want ErrAdoptCovered", err)
	}
}

// Two confirmations of the same plan at the same time (a double click): the
// second must not take back, files and all, the torrent the first has just
// linked. The adoptions of a request are serialised, and the second finds
// the torrent there: the plan changed, nothing is done.
func TestAdoptTwiceAtOnceKeepsTheTorrent(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(movieName)}
	h, _ := pl.InfoHash()
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	// Each send waits (a little) for the other one to arrive: without a
	// lock both are sent before either is recorded.
	var arrived sync.WaitGroup
	arrived.Add(2)
	e.qbt.beforeAdd = func() {
		arrived.Done()
		done := make(chan struct{})
		go func() { arrived.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.svc.Adopt(context.Background(), plan)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Errorf("errors = %v, want exactly one adoption", errs)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v: the linked torrent was taken back", e.qbt.deletes)
	}
	if !slices.ContainsFunc(e.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == h }) {
		t.Error("the torrent is no longer in qBittorrent")
	}
	if gs, _ := e.st.Grabs(context.Background(), e.movie.ID); len(gs) != 1 || gs[0].InfoHash != h {
		t.Errorf("grabs = %+v", gs)
	}
}

// When the adoption cannot be recorded, the torrent it has just sent is taken
// back only if no grab uses its hash, and never with its files: they may be
// another torrent's.
func TestAdoptRollback(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		addPath  string
		sameHash bool // what turned up meanwhile is a grab of the same torrent
		want     []string
	}{
		{"same torrent sent meanwhile", savePath, true, nil},
		{"files inside QBT_SAVE_PATH", savePath, false, []string{"false"}},
		{"files outside QBT_SAVE_PATH", "/altrove", false, []string{"false"}},
		{"no metadata yet", "", false, []string{"false"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdoptEnv(t)
			e.qbt.addPath = c.addPath
			pl := indexer.Payload{Torrent: torrentOf(movieName)}
			h, _ := pl.InfoHash()
			plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
			if err != nil {
				t.Fatal(err)
			}
			// While the torrent is being sent, a search of the server
			// sends a release for the same item.
			other := hash('f')
			if c.sameHash {
				other = h
			}
			e.qbt.beforeAdd = func() {
				if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: "guid:x", InfoHash: other,
					Title: "Arrivato.Prima", Method: "torrent", State: store.GrabDownloading}); err != nil {
					t.Error(err)
				}
			}
			if _, err := e.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptCovered) {
				t.Fatalf("err = %v, want ErrAdoptCovered", err)
			}
			var want []string
			for _, files := range c.want {
				want = append(want, h+" "+files)
			}
			if !slices.Equal(e.qbt.deletes, want) {
				t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
			}
		})
	}
}

// Taking back the torrent of a failed adoption asks qBittorrent outside any
// transaction: meanwhile the database answers the rest of the app. Before,
// the transaction held its one connection through two or three calls to
// qBittorrent (10 s each when it is slow), and every page, the monitor and
// the pace of the searches waited.
func TestAdoptRollbackLeavesTheDatabaseFree(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	e.qbt.addPath = savePath
	pl := indexer.Payload{Torrent: torrentOf(movieName)}
	h, _ := pl.InfoHash()
	plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &pl})
	if err != nil {
		t.Fatal(err)
	}
	e.qbt.beforeAdd = func() { // a search sends another release meanwhile: the adoption fails
		if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.movie.ID, ReleaseID: "guid:x", InfoHash: hash('f'),
			Title: "Arrivato.Prima", Method: "torrent", State: store.GrabDownloading}); err != nil {
			t.Error(err)
		}
	}
	var mu sync.Mutex
	var stuck []string
	e.qbt.during = func(op string) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := e.st.Request(ctx, e.movie.ID); err != nil {
			mu.Lock()
			stuck = append(stuck, op)
			mu.Unlock()
		}
	}
	if _, err := e.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want ErrAdoptCovered", err)
	}
	if !slices.Equal(e.qbt.deletes, []string{h + " false"}) {
		t.Errorf("deletes = %v, want the torrent just sent taken back, without files", e.qbt.deletes)
	}
	if len(stuck) > 0 {
		t.Errorf("the database did not answer while qBittorrent was asked: %v", stuck)
	}
}

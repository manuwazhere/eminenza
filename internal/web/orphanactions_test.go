package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/store"
)

// orphanEnv is the web over the real engine and the real service of the
// requests, with one orphan: a torrent of the requests no request has.
func orphanEnv(t *testing.T) (*env, *embedded.Engine, *store.Store, string, string) {
	t.Helper()
	cfg := engineConfig(t)
	eng, st := openEngine(t, cfg)
	hash := seedFile(t, eng, cfg.DownloadDir, "film.mkv", 1<<20)
	if err := eng.Adopt(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	svc, _, err := app.NewBareServiceWith(cfg, st, nil, eng, log)
	if err != nil {
		t.Fatal(err)
	}
	dls, _ := app.NewDownloads(eng, st, log)
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Store, o.Adopter, o.Downloads = st, svc, dls
	})
	return e, eng, st, hash, filepath.Join(cfg.DownloadDir, "film.mkv")
}

var (
	orphanRemoveHref = regexp.MustCompile(`href="(orfani/[0-9a-f]+/rimuovi)"`)
	confirmForm      = regexp.MustCompile(`(?s)<form class="confirm" method="post" action="([^"]+)" id="rimuovi">(.*?)</form>`)
	hiddenInput      = regexp.MustCompile(`<input type="hidden" name="([a-z]+)" value="([^"]*)">`)
)

// fields are the hidden fields of a form of the page, as the browser sends
// them.
func fields(markup string) url.Values {
	v := url.Values{}
	for _, m := range hiddenInput.FindAllStringSubmatch(markup, -1) {
		v.Set(m[1], m[2])
	}
	return v
}

// «Rimuovi» from the page of the orphans: complete and below the minimum,
// with its files, the plan leaves it to seed by default and offers to
// remove it now; that choice, then its confirmation as the page sends it:
// the torrent goes with its file.
func TestOrphanRemoveWithItsFiles(t *testing.T) {
	e, eng, _, hash, film := orphanEnv(t)
	list := body(e.get("/orfani"))
	m := orphanRemoveHref.FindStringSubmatch(list)
	if m == nil || !strings.Contains(m[1], hash) {
		t.Fatalf("buttons of the orphan:\n%s", list)
	}
	// «Rendi manuale» is gone: an orphan is removed or linked, not hidden.
	if strings.Contains(list, "Rendi manuale") || strings.Contains(list, "/manuale") {
		t.Errorf("«Rendi manuale» is still in the page:\n%s", list)
	}
	plan := e.get("/" + m[1] + "?file=si")
	mustStatus(t, plan, http.StatusOK)
	mustContain(t, plan, "resta a seminare fino al minimo", `name="sotto" value="subito"`)
	plan = e.get("/" + m[1] + "?file=si&sotto=subito")
	mustContain(t, plan, "tolto subito, come scelto", "con i file: ")
	c := confirmForm.FindStringSubmatch(body(plan))
	if c == nil {
		t.Fatalf("no confirmation form:\n%s", body(plan))
	}
	w := e.post("/"+c[1], fields(c[2]))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "tolto con i file")
	if _, err := os.Stat(film); !os.IsNotExist(err) {
		t.Errorf("the file: %v, want it gone", err)
	}
	if ts, _ := eng.ListAll(context.Background()); len(ts) != 0 {
		t.Errorf("torrents = %+v, want none", ts)
	}
}

// Linked to a request between the plan and the confirmation: nothing is
// done, 409.
func TestOrphanRemoveLinkedMeanwhile(t *testing.T) {
	e, eng, st, hash, film := orphanEnv(t)
	plan := e.get("/orfani/" + hash + "/rimuovi?file=si&sotto=subito")
	c := confirmForm.FindStringSubmatch(body(plan))
	if c == nil {
		t.Fatalf("no confirmation form:\n%s", body(plan))
	}
	ctx := context.Background()
	req, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 5, Title: "Film"}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddGrab(ctx, store.Grab{RequestID: req.ID, ReleaseID: "adopted:" + hash, InfoHash: hash, Title: "Film", Method: "adopted"}); err != nil {
		t.Fatal(err)
	}
	w := e.post("/"+c[1], fields(c[2]))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "non è più orfano")
	if _, err := os.Stat(film); err != nil {
		t.Errorf("the file went: %v", err)
	}
	if ts, _ := eng.ListAll(ctx); len(ts) != 1 {
		t.Errorf("torrents = %+v, want it there", ts)
	}
}

// checkingEngine is the engine with a torrent shown being checked, paused
// (after a stop that was not clean): whether it is complete is not known.
type checkingEngine struct {
	*embedded.Engine
	hash string
	on   bool
}

func (c *checkingEngine) mark(t download.Torrent) download.Torrent {
	if c.on && t.Hash == c.hash {
		t.Checking, t.State, t.Detail, t.Progress = true, download.StatePaused, "paused", .37
	}
	return t
}

func (c *checkingEngine) Get(ctx context.Context, hash string) (download.Torrent, error) {
	t, err := c.Engine.Get(ctx, hash)
	return c.mark(t), err
}

func (c *checkingEngine) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := c.Engine.List(ctx)
	for i := range ts {
		ts[i] = c.mark(ts[i])
	}
	return ts, err
}

func (c *checkingEngine) ListAll(ctx context.Context) ([]download.Torrent, error) {
	ts, err := c.Engine.ListAll(ctx)
	for i := range ts {
		ts[i] = c.mark(ts[i])
	}
	return ts, err
}

// An orphan being checked (paused, after a stop that was not clean): the
// plan says so and decides nothing, the confirmation as the page sends it
// is refused with 409, the torrent and its file stay; at the end of the
// check the plan is the usual one.
func TestOrphanRemoveWhileChecked(t *testing.T) {
	cfg := engineConfig(t)
	eng, st := openEngine(t, cfg)
	hash := seedFile(t, eng, cfg.DownloadDir, "film.mkv", 1<<20)
	if err := eng.Adopt(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
	ce := &checkingEngine{Engine: eng, hash: hash, on: true}
	log := slog.New(slog.DiscardHandler)
	svc, _, err := app.NewBareServiceWith(cfg, st, nil, ce, log)
	if err != nil {
		t.Fatal(err)
	}
	dls, _ := app.NewDownloads(eng, st, log)
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Store, o.Adopter, o.Downloads = st, svc, dls
	})
	film := filepath.Join(cfg.DownloadDir, "film.mkv")
	m := orphanRemoveHref.FindStringSubmatch(body(e.get("/orfani")))
	if m == nil {
		t.Fatal("no «Rimuovi»")
	}
	plan := e.get("/" + m[1] + "?file=si")
	mustStatus(t, plan, http.StatusOK)
	mustContain(t, plan, "in controllo (37,0%): non si sa ancora se è completo")
	if strings.Contains(body(plan), `value="subito"`) || strings.Contains(body(plan), "con i file: ") {
		t.Errorf("a choice or files decided while checked:\n%s", body(plan))
	}
	c := confirmForm.FindStringSubmatch(body(plan))
	if c == nil {
		t.Fatalf("no confirmation form:\n%s", body(plan))
	}
	w := e.post("/"+c[1], fields(c[2]))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è in controllo", "niente è stato tolto")
	if _, err := os.Stat(film); err != nil {
		t.Errorf("the file went: %v", err)
	}
	if ts, _ := eng.ListAll(context.Background()); len(ts) != 1 {
		t.Errorf("torrents = %+v, want it there", ts)
	}
	ce.on = false
	mustContain(t, e.get("/"+m[1]+"?file=si"), "resta a seminare fino al minimo")
}

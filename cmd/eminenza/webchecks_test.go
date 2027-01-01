package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The Status page with the embedded engine down says the text of its case,
// exactly, and never the address of the bind nor the raw error: "not
// reachable, it tries again" when the bind is not there, "not started, restart
// the service" when it cannot start.
func TestStatusPageTextsOfTheEngineDown(t *testing.T) {
	for _, c := range []struct {
		name, bind, want string
	}{
		{"the bind is not there", "nessuna-interfaccia0", "Motore torrent non raggiungibile: riprova da solo ogni pochi secondi"},
		{"the engine did not start", "::1", "Motore torrent non avviato: serve un riavvio del servizio"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Config{
				Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
				TorrentBind: c.bind, TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
			}
			st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			dl, closeDL, err := app.OpenDownloader(cfg, st)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeDL() })
			for _, ch := range webChecks(cfg, nil, dl, nil, nil) {
				if ch.Name != "Motore torrent" {
					continue
				}
				_, err := ch.Run(context.Background())
				if err == nil {
					t.Fatal("the check of the engine down gave no error")
				}
				msg, ok := svcerr.Message(err)
				if !ok || msg != c.want {
					t.Errorf("text = %q (service error %t), want %q", msg, ok, c.want)
				}
				if strings.Contains(msg, c.bind) || strings.Contains(msg, "bind") || strings.Contains(msg, "not available") {
					t.Errorf("the text shows the address or the raw error: %q", msg)
				}
				return
			}
			t.Fatal("no check named Motore torrent")
		})
	}
}

// The round of the monitor (userError) says the same two texts as the Status
// page, for the error of the engine's own calls as the monitor wraps it, and
// never the bind's address nor the raw error.
func TestUserErrorOfTheEngineDown(t *testing.T) {
	for _, c := range []struct {
		name, bind, want string
	}{
		{"the bind is not there", "nessuna-interfaccia0", app.EngineNotListeningText},
		{"the engine did not start", "::1", app.EngineNotStartedText},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Config{
				Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
				TorrentBind: c.bind, TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
			}
			st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			dl, closeDL, err := app.OpenDownloader(cfg, st)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeDL() })
			_, listErr := dl.List(context.Background())
			_, statusErr := app.ReadDownloaderStatus(context.Background(), dl)
			for name, err := range map[string]error{
				"monitor round": fmt.Errorf("list torrents: %w", listErr),
				"status":        statusErr,
			} {
				if got := userError(err); got != c.want {
					t.Errorf("%s: userError = %q, want %q", name, got, c.want)
				}
			}
			if got := userError(fmt.Errorf("list torrents: %w", listErr)); strings.Contains(got, c.bind) || strings.Contains(got, "bind") {
				t.Errorf("the text carries the bind or the raw error: %q", got)
			}
		})
	}
}

// runCheck runs the check named name of the Status page.
func runCheck(t *testing.T, cfg config.Config, dl download.Downloader, name string) string {
	t.Helper()
	for _, ch := range webChecks(cfg, nil, dl, nil, nil) {
		if ch.Name == name {
			facts, err := ch.Run(context.Background())
			if err != nil {
				t.Fatalf("check %s: %v", name, err)
			}
			return strings.Join(facts, " · ")
		}
	}
	t.Fatalf("no check named %s", name)
	return ""
}

// The line of the embedded engine on the Status page counts the torrents
// in the engine.
func TestStatusPageEngineTorrents(t *testing.T) {
	cfg := config.Config{
		Downloader: config.DownloaderEmbedded, DownloadDir: t.TempDir(), TorrentStateDir: filepath.Join(t.TempDir(), "state"),
		TorrentBind: "127.0.0.1", TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dl, closeDL, err := app.OpenDownloader(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	if got, want := runCheck(t, cfg, dl, "Motore torrent"), "motore integrato · 0 torrent"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

// The line of the engine with the brake on says why; the disk for a
// reason not known.
func TestEngineFacts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		st   app.DownloaderStatus
		want string
	}{
		{app.DownloaderStatus{Torrents: 1}, "motore integrato · 1 torrent"},
		{app.DownloaderStatus{Torrents: 3, Braked: true, BrakeReason: "disk", BrakeTightens: 2},
			"motore integrato · 3 torrent · download frenati: il disco non tiene il passo della rete · freno scattato 2 volte dall'avvio"},
		{app.DownloaderStatus{Torrents: 3, Braked: true, BrakeReason: "memory", BrakeTightens: 1},
			"motore integrato · 3 torrent · download frenati: la memoria è vicina al tetto · freno scattato 1 volta dall'avvio"},
		{app.DownloaderStatus{Torrents: 3, Braked: true, BrakeReason: "checks", BrakeTightens: 1},
			"motore integrato · 3 torrent · download frenati: i controlli dei pezzi sono indietro · freno scattato 1 volta dall'avvio"},
		{app.DownloaderStatus{Torrents: 3, Braked: true, BrakeTightens: 1},
			"motore integrato · 3 torrent · download frenati: il disco non tiene il passo della rete · freno scattato 1 volta dall'avvio"},
	} {
		if got := strings.Join(engineFacts(c.st), " · "); got != c.want {
			t.Errorf("%+v: %q, want %q", c.st, got, c.want)
		}
	}
}

// With qBittorrent the line still counts the torrents of our category.
func TestStatusPageQBTTorrents(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.0.4"))
		case "/api/v2/torrents/info":
			json.NewEncoder(w).Encode([]map[string]any{
				{"hash": strings.Repeat("a", 40), "name": "Ours", "category": "eminenza"},
				{"hash": strings.Repeat("b", 40), "name": "Other", "category": "movies"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := config.Config{QBTURL: srv.URL, QBTCategory: "eminenza"}
	dl, err := app.NewDownloader(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := runCheck(t, cfg, dl, "qBittorrent"), "versione v5.0.4 · 1 torrent · categoria «eminenza»"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}

// The line Solver of the Status page (messages 463 and 678): the name and the
// version of GET / when it says them, «non usato» without FLARESOLVERR_URL,
// and a service that does not answer as such, without its address.
func TestStatusPageSolver(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"msg":"FlareSolverr is ready!","version":"3.3.21","userAgent":"Mozilla/5.0"}`)
	}))
	defer srv.Close()
	cfg := config.Config{QBTURL: "http://127.0.0.1:1", FlareSolverrURL: srv.URL}
	if got := runCheck(t, cfg, nil, "Solver"); got != "FlareSolverr 3.3.21" {
		t.Errorf("text = %q, want «FlareSolverr 3.3.21»", got)
	}
	for body, want := range map[string]string{`{"msg":"Byparr is working!","version":"2.1.0"}`: "Byparr 2.1.0", `{"msg":"ready","version":"3"}`: "versione 3",
		`{"msg":"ready"}`: "", "<html>pronto</html>": ""} {
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		if got := runCheck(t, config.Config{FlareSolverrURL: other.URL}, nil, "Solver"); got != want {
			t.Errorf("%s: text = %q, want %q", body, got, want)
		}
		other.Close()
	}

	for _, ch := range webChecks(config.Config{}, nil, nil, nil, nil) {
		if ch.Name == "Solver" && (ch.Configured || ch.Off != "non usato") {
			t.Error("the solver in use without FLARESOLVERR_URL")
		}
	}

	down := httptest.NewServer(http.NotFoundHandler())
	addr := down.URL
	down.Close()
	for _, ch := range webChecks(config.Config{FlareSolverrURL: addr}, nil, nil, nil, nil) {
		if ch.Name != "Solver" {
			continue
		}
		_, err := ch.Run(context.Background())
		msg, ok := svcerr.Message(err)
		if err == nil || !ok || strings.Contains(msg, strings.TrimPrefix(addr, "http://")) {
			t.Errorf("solver down: %v, message %q (%v)", err, msg, ok)
		}
	}
}

// fakeProwlarrIndexers answers the list of indexers of Prowlarr and counts
// the calls.
func fakeProwlarrIndexers(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/indexer" {
			http.NotFound(w, r)
			return
		}
		*calls++
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": 1, "name": "Uno", "enable": true, "protocol": "torrent"},
			{"id": 2, "name": "Due", "enable": true, "protocol": "torrent"},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// statusLine runs the checks of the Status page as the page does and returns
// the line named name.
func statusLine(t *testing.T, checks []view.Check, name string) view.Connection {
	t.Helper()
	for _, c := range view.RunChecks(context.Background(), checks, func(err error) string { return "errore: " + err.Error() }) {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no line named %s", name)
	return view.Connection{}
}

// With INDEXER=both the line of Prowlarr asks the Prowlarr inside Both and
// lists its indexers, instead of «Errore imprevisto».
// said is what a connection says: its facts one after the other, or why it is
// not ok.
func said(c view.Connection) string {
	return view.JoinNonEmpty(" · ", append(c.Facts, c.Detail)...)
}

func TestStatusPageProwlarrWithBoth(t *testing.T) {
	var calls int
	srv := fakeProwlarrIndexers(t, &calls)
	px, err := indexer.NewProwlarr(indexer.ProwlarrOptions{URL: srv.URL, APIKey: "SECRETKEY"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{ProwlarrURL: srv.URL, ProwlarrAPIKey: "SECRETKEY", IndexerMode: "both"}
	svc := &requests.Service{Indexer: &indexer.Both{Prowlarr: px, Embedded: px}}
	got := statusLine(t, webChecks(cfg, nil, nil, svc, nil), "Prowlarr")
	if got.Status != "ok" || said(got) != "2 indexer per le ricerche · Uno, Due" {
		t.Errorf("line = %+v, want ok with the two indexers", got)
	}
	if calls != 1 {
		t.Errorf("Prowlarr asked %d times, want 1", calls)
	}
}

// With INDEXER=embedded the line of Prowlarr says it is not in use and asks
// nothing, even with Prowlarr configured.
func TestStatusPageProwlarrWithEmbedded(t *testing.T) {
	var calls int
	srv := fakeProwlarrIndexers(t, &calls)
	cfg := config.Config{ProwlarrURL: srv.URL, ProwlarrAPIKey: "SECRETKEY", IndexerMode: "embedded"}
	svc := &requests.Service{Indexer: &indexer.Both{}}
	got := statusLine(t, webChecks(cfg, nil, nil, svc, nil), "Prowlarr")
	if got.Status != "off" || got.Detail != "non usato" {
		t.Errorf("line = %+v, want off «non usato»", got)
	}
	if calls != 0 {
		t.Errorf("Prowlarr asked %d times, want 0", calls)
	}
}

// The line of the integrated indexers: only with embedded or both; how many
// are enabled, how many of those had the last search in error.
func TestStatusPageIntegratedIndexers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if got := statusLine(t, webChecks(config.Config{IndexerMode: "both"}, nil, nil, nil, st), "Indexer"); said(got) != "nessun indexer aggiunto (pagina Indexers)" {
		t.Errorf("empty table: %+v", got)
	}
	for i, c := range []struct {
		on, ok bool
		last   bool
	}{{true, true, true}, {true, false, true}, {true, false, false}, {false, false, true}} {
		id, err := st.AddIndexer(ctx, store.Indexer{DefID: fmt.Sprintf("def%d", i), Origin: "catalog", Schema: 11, DefSHA: "x", DefYAML: []byte("id: x"), Name: fmt.Sprintf("ix%d", i), Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if !c.on {
			if err := st.SetIndexerEnabled(ctx, id, false); err != nil {
				t.Fatal(err)
			}
		}
		if c.last {
			if err := st.RecordIndexerSearch(ctx, id, time.Now(), c.ok, 0, map[bool]string{false: "giù"}[c.ok]); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := statusLine(t, webChecks(config.Config{IndexerMode: "embedded"}, nil, nil, nil, st), "Indexer")
	if got.Status != "ok" || said(got) != "3 attivi su 4 · 1 in errore all'ultima ricerca" {
		t.Errorf("line = %+v", got)
	}
	if got := statusLine(t, webChecks(config.Config{}, nil, nil, nil, st), "Indexer"); got.Status != "off" || got.Detail != "non usato" {
		t.Errorf("with INDEXER=prowlarr: %+v", got)
	}
}

// The line «Catalogo»: none downloaded, then the last check with the
// updates waiting, or its error (message 463).
func TestStatusPageCatalogLine(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dataDir := t.TempDir()
	cfg := config.Config{IndexerMode: "both", DataDir: dataDir}
	if got := statusLine(t, webChecks(cfg, nil, nil, nil, st), "Catalogo"); got.Status != "ok" || said(got) != "nessun catalogo scaricato (pagina Indexers)" {
		t.Errorf("no catalog: %+v", got)
	}
	dir := catalog.Folder(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "elenco.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := statusLine(t, webChecks(cfg, nil, nil, nil, st), "Catalogo"); got.Status != "ok" || said(got) != "catalogo non ancora controllato" {
		t.Errorf("never checked: %+v", got)
	}
	// Why is in the log only: it can have an address, a user, a token.
	state := `{"checked_at":"2026-12-20T10:00:00Z","error":"catalog list: Get \"http://pippo:pluto@192.0.2.7/gettone\": giù"}`
	if err := os.WriteFile(filepath.Join(dataDir, catalog.Dir, "stato.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := ""
	for _, c := range view.RunChecks(t.Context(), webChecks(cfg, nil, nil, nil, st), func(err error) string {
		msg, _ := svcerr.Message(err)
		if raw += err.Error(); msg == "" {
			msg = err.Error()
		}
		return msg
	}) {
		if c.Name == "Catalogo" && (c.Status != "bad" || !strings.HasPrefix(c.Detail, "controllato 2026-12-20 ") || !strings.HasSuffix(c.Detail, ": non riuscito, vedi il log; riprova da solo al prossimo controllo")) {
			t.Errorf("failed check: %+v", c)
		}
	}
	if !strings.Contains(raw, "gettone") {
		t.Errorf("the log has no reason: %s", raw)
	}
}

// With the disk of the downloads not there at the start the line of the
// engine is one notice that says what to do, and the folder is not made.
func TestStatusPageDiskGone(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "downloads")
	cfg := config.Config{
		Downloader: config.DownloaderEmbedded, DownloadDir: folder, TorrentStateDir: filepath.Join(t.TempDir(), "state"),
		TorrentBind: "127.0.0.1", TorrentDNS: "127.0.0.1:1", TorrentEncryption: config.EncryptionPrefer, TorrentMaxConnsPerOne: 50,
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hash, now := strings.Repeat("a", 40), time.Now()
	if err := st.AddEngineTorrent(context.Background(), store.EngineTorrent{Hash: hash, V1: hash, Role: "managed",
		Magnet: "magnet:?xt=urn:btih:" + hash, AddedAt: now, CompleteAt: now, OwnedAt: now}); err != nil {
		t.Fatal(err)
	}
	dl, closeDL, err := app.OpenDownloader(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	for _, ch := range webChecks(cfg, nil, dl, nil, nil) {
		if ch.Name != "Motore torrent" {
			continue
		}
		text, err := ch.Run(context.Background())
		if msg, _ := svcerr.Message(err); msg != diskGoneText {
			t.Errorf("check = %q, %v; want the notice of the disk", text, err)
		}
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Errorf("folder of the downloads: %v, want it not made", err)
	}
}

// The solver of the Status page is the one in force now: saved, none, and the
// one of the environment again, with no restart.
func TestTheSolverCheckFollowsTheSetting(t *testing.T) {
	mk := func(name string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"msg":"%s is ready!","version":"1.0"}`, name)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	saved := mk("Salvato")
	checks := webChecks(config.Config{FlareSolverrURL: mk("Ambiente")}, nil, nil, nil, st)
	step := func(change error, status, detail string) {
		t.Helper()
		if got := statusLine(t, checks, "Solver"); change != nil || got.Status != status || said(got) != detail {
			t.Errorf("%+v, %v", got, change)
		}
	}
	step(nil, "ok", "Ambiente 1.0")
	step(st.SetSetting(t.Context(), "FLARESOLVERR_URL", saved), "ok", "Salvato 1.0")
	step(st.SetSetting(t.Context(), "FLARESOLVERR_URL", ""), "off", "non usato")
	step(st.UnsetSetting(t.Context(), "FLARESOLVERR_URL"), "ok", "Ambiente 1.0")
}

// flushFailing is the reading of an engine whose disk does not take the data.
func flushFailing(context.Context, download.Downloader) (app.DownloaderStatus, error) {
	return app.DownloaderStatus{Torrents: 3, FlushFailures: 2}, nil
}

// An engine that answers and cannot write is one thing to look at, and it is
// not said to be down.
func TestStatusPageEngineThatCannotWrite(t *testing.T) {
	cfg := config.Config{Downloader: config.DownloaderEmbedded}
	checks := webChecksWith(cfg, nil, nil, nil, nil, flushFailing)
	conns := view.RunChecks(t.Context(), checks[1:2], func(err error) string { msg, _ := svcerr.Message(err); return msg })
	const want = "non riesce a scrivere i file sul disco, 2 volte di fila (disco pieno o guasto? vedi il log)"
	h := view.JudgeHealth(view.HealthInput{Connections: conns, Now: time.Now()})
	if h.OK || len(h.Problems) != 1 || h.Problems[0] != (view.Problem{What: "Motore torrent", Why: want}) || h.Line != "1 connessione su 1 risponde, motore acceso." {
		t.Errorf("health = %+v", h)
	}
	if ts := view.ConnectionTiles(conns, "porta 1"); ts[0].State != "da guardare" || ts[0].Status != "bad" || strings.Join(ts[0].Lines, "|") != "porta 1|"+want {
		t.Errorf("tile = %+v", ts)
	}
}

// The monitor that does not start: with nothing to search with it is off, and
// says why; for any other error it is a problem.
func TestNoRounds(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	broken := filepath.Join(t.TempDir(), "scoring.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cfg    config.Config
		failed bool
		why    string
	}{
		{config.Config{IndexerMode: "prowlarr"}, false, "nessun indexer configurato"},
		{config.Config{IndexerMode: "embedded", ScoringFile: broken}, true, "vedi il log dell'avvio"},
	} {
		_, _, err := app.NewServiceWith(c.cfg, st, nil, nil, nil)
		if err == nil {
			t.Fatal("no error")
		}
		if got := noRounds(err); got.Failed != c.failed || !strings.Contains(got.Why, c.why) {
			t.Errorf("%v: %+v", err, got)
		}
	}
}

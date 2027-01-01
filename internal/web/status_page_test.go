package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/build"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/view"
)

// statusEnv is an app where all is well: two connections, the engine, the disk.
func statusEnv(t *testing.T, mutate func(*Options)) *env {
	return newEnvWith(t, func(o *Options) {
		o.Config.Scheduler = true
		o.Checks = []view.Check{
			{Name: "TMDB", Configured: true, Run: func(context.Context) ([]string, error) { return []string{"token valido"}, nil }},
			{Name: view.EngineCheck, Configured: true, Run: func(context.Context) ([]string, error) { return []string{"motore integrato", "1 torrent"}, nil }},
			{Name: "Solver", Off: "non usato"},
		}
		o.Downloads = &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: strings.Repeat("a", 40), Progress: 1, State: download.StateActive}}}, stats: &view.EngineStats{Port: 36001}}
		start := o.Now().Add(-2 * time.Hour)
		o.Boot = func() view.Boot {
			return view.Boot{Started: start, Off: 2800 * time.Millisecond, OffKnown: true, Ready: 600 * time.Millisecond}
		}
		o.DiskSpace = func() (view.DiskSpace, error) { return view.DiskSpace{Free: 3 << 30, Used: 1 << 30}, nil }
		if mutate != nil {
			mutate(o)
		}
	})
}

func TestStatusDashboardAllWell(t *testing.T) {
	e := statusEnv(t, nil)
	w := e.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Tutto a posto</h1>", "2 connessioni su 2 rispondono, motore acceso.", `<dl class="stfacts n4">`, ">2\u00a0h</dd>", ">3,4\u00a0s</dd>", "ferma 2,8\u00a0s, pronta in 0,6\u00a0s",
		">3,00\u00a0GiB</dd>", `<rect width="25"`, "25% occupato, su 4,00\u00a0GiB", "0 in download, 1 in semina", "porta 36001 (TCP): da fuori", `<span class="cstate">non usato</span>`,
		`<a class="btn primary" href="stato">Ricontrolla</a>`)
	mustNotContain(t, w, "stprobs", " open>")
	if n := strings.Count(body(w), "<details class=\"stgroup\">"); n != 5 {
		t.Errorf("%d groups of the settings, want 5, closed", n)
	}
	if c := w.Header().Get("Cache-Control"); c != "no-store" {
		t.Errorf("Cache-Control %q", c)
	}
	// Each count is that of its rows.
	for _, g := range regexp.MustCompile(`(?s)<details class="stgroup">.*?</details>`).FindAllString(body(w), -1) {
		n := regexp.MustCompile(`class="stcount">(\d+)<`).FindStringSubmatch(g)
		if n == nil || n[1] != strconv.Itoa(strings.Count(g, "<dt>")) {
			t.Errorf("count %v, rows %d", n, strings.Count(g, "<dt>"))
		}
	}
}

// The memory is the third number, before the disk, read at every opening; one
// that is not known has no box, one without a limit no bar.
func TestStatusSaysTheMemory(t *testing.T) {
	use, ok := view.MemoryUse{Used: 412 << 20, Limit: 1 << 30}, true
	e := statusEnv(t, func(o *Options) { o.Memory = func() (view.MemoryUse, bool) { return use, ok } })
	w := e.get("/stato")
	mustContain(t, w, `<dl class="stfacts n5">`, "<dt>Memoria</dt><dd class=\"stnum\">412\u00a0MiB</dd>", `<rect width="40"`, "40% di 1,00\u00a0GiB")
	page := body(w)
	if a, b, c := strings.Index(page, "Ultimo riavvio</dt>"), strings.Index(page, "Memoria</dt>"), strings.Index(page, "Spazio libero</dt>"); a > b || b > c {
		t.Errorf("the boxes are out of place: %d, %d, %d", a, b, c)
	}
	use = view.MemoryUse{Used: 500 << 20}
	w = e.get("/stato")
	mustContain(t, w, "500\u00a0MiB</dd>\n    <dd class=\"stnote\">nessun limite</dd>")
	ok = false
	w = e.get("/stato")
	mustContain(t, w, `<dl class="stfacts n4">`)
	mustNotContain(t, w, "Memoria</dt>")
}

// Each fact of a connection is a line of its own, and the program has its
// version and its day apart, the time without the date.
func TestStatusAFactALine(t *testing.T) {
	c, d := build.Commit, build.Date
	t.Cleanup(func() { build.Commit, build.Date = c, d })
	build.Commit, build.Date = "0123456789abcdef", "2026-12-30"
	e := statusEnv(t, nil)
	w := e.get("/stato")
	mustContain(t, w, `<span class="cline">motore integrato</span>`, `<span class="cline">1 torrent</span>`, `<span class="cline">porta 36001 (TCP)`,
		"<dt>Versione</dt><dd>"+build.Number+" · 0123456</dd>", "<dt>Data</dt><dd>30/12/2026</dd>", "<dt>Ora dell&#39;app</dt><dd>"+e.now.In(time.Local).Format("15:04 MST")+"</dd>")
	for _, l := range regexp.MustCompile(`<span class="cline">([^<]*)</span>`).FindAllStringSubmatch(body(w), -1) {
		if strings.Contains(l[1], "·") {
			t.Errorf("two facts in a line: %s", l[1])
		}
	}
}

// What has no number has no box: qBittorrent, no engine, no measure.
func TestStatusDashboardWithoutNumbers(t *testing.T) {
	mustNotContain(t, newEnv(t).get("/stato"), "stfacts", "Spazio libero", "Ultimo riavvio")
	e := statusEnv(t, func(o *Options) { o.Downloads = &fakeDownloads{err: errors.New("down")} })
	w := e.get("/stato")
	mustContain(t, w, `<dl class="stfacts n3">`)
	mustNotContain(t, w, "in semina</dd>")
}

func TestStatusDashboardSaysWhatIsWrong(t *testing.T) {
	gone := func() (view.DiskSpace, error) {
		return view.DiskSpace{}, &fs.PathError{Op: "statfs", Path: "/mnt/segreta", Err: fs.ErrNotExist}
	}
	e := statusEnv(t, func(o *Options) { o.DiskSpace = gone })
	e.rounds.RecordScheduler(view.Round{At: e.now, Summary: "Il database è occupato", Failed: true})
	w := e.get("/stato")
	mustContain(t, w, "2 cose da guardare</h1>", "<strong>Disco dei download</strong>: la cartella dei download non c", "<strong>Ultimo giro delle ricerche, alle ", "<strong>non riuscito</strong>: Il database è occupato")
	mustNotContain(t, w, "/mnt/segreta", "Spazio libero")

	// The engine that finds no disk says it, and what to do: one thing, not two.
	e = statusEnv(t, func(o *Options) {
		o.DiskSpace = gone
		o.Checks[1].Run = func(context.Context) ([]string, error) {
			return nil, svcerr.WithText("Motore torrent", svcerr.Unreachable, "il disco dei download non c'è", download.ErrDiskGone)
		}
	})
	mustContain(t, e.get("/stato"), "Una cosa da guardare</h1>", "<strong>Motore torrent</strong>: il disco dei download non c", `<span class="cstate">fermo</span>`)
}

// A disk that never answers does not hold the page, and is asked once only.
func TestStatusDoesNotWaitForADeadDisk(t *testing.T) {
	old := statusDiskWait
	statusDiskWait = 50 * time.Millisecond
	t.Cleanup(func() { statusDiskWait = old })
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	asked := make(chan struct{}, 10)
	e := statusEnv(t, func(o *Options) {
		o.DiskSpace = func() (view.DiskSpace, error) { asked <- struct{}{}; <-hold; return view.DiskSpace{}, nil }
	})
	for range 3 {
		start := time.Now()
		mustContain(t, e.get("/stato"), "<strong>Disco dei download</strong>: non risponde")
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("the page took %v", took)
		}
	}
	if n := len(asked); n != 1 {
		t.Errorf("the disk was asked %d times while it did not answer, want 1", n)
	}
}

// Many searches: the first ones on show, the others folded, and how many are
// left out.
func TestStatusFoldsALongListOfSearches(t *testing.T) {
	e := statusEnv(t, nil)
	r := e.addMovie()
	for i := range 17 {
		e.upcoming.Entries = append(e.upcoming.Entries, scheduler.Entry{Request: r, Row: store.Schedule{RequestID: r.ID, NextAt: e.now.Add(time.Duration(i) * time.Hour), State: store.ScheduleActive}})
	}
	open, folded, ok := strings.Cut(body(e.get("/stato")), `<details class="stmore"><summary>Altre 7 ricerche</summary>`)
	if n, m := strings.Count(open, `scope="row"`), strings.Count(folded, `scope="row"`); !ok || n != 8 || m != 7 || !strings.Contains(folded, "E altre 2 dopo queste.") {
		t.Errorf("%d on show, %d folded", n, m)
	}
}

// The rounds that did not start: for an error, one thing to look at, told once
// with INDEXERS=both too; with nothing set up, off and why, and all is well.
func TestStatusSaysWhyThereAreNoRounds(t *testing.T) {
	e := statusEnv(t, func(o *Options) {
		o.Checks = append(o.Checks, view.Check{Name: "Prowlarr", Configured: true, Run: func(context.Context) ([]string, error) {
			return nil, svcerr.WithText("Prowlarr", svcerr.Unreachable, view.SearchDownText, errors.New("x"))
		}})
	})
	e.rounds.Stop(view.NoRounds{Why: "vedi il log di prova", Failed: true})
	w := e.get("/stato")
	mustContain(t, w, "Una cosa da guardare</h1>", "<strong>Controllo dei download fermo</strong>: vedi il log di prova", "<strong>fermo</strong>: vedi il log di prova", "Le ricerche automatiche sono spente.")
	mustNotContain(t, w, "ancora nessun giro")

	e = statusEnv(t, nil)
	e.rounds.Stop(view.NoRounds{Why: "nessun indexer"})
	w = e.get("/stato")
	mustContain(t, w, "Tutto a posto</h1>", "<strong>spento</strong>: nessun indexer")
	mustNotContain(t, w, "ancora nessun giro", "st-failed")
}

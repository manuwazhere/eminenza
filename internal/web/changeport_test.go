package web

import (
	"context"
	"encoding/json"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// searchedEngine is a real engine whose search of a port is made up.
type searchedEngine struct {
	app.DownloadEngine
	res     upnp.SearchResult
	asked   int
	written int
	router  bool
	ctx     context.Context
	wait    func(ctx context.Context) // during the search
}

func (s *searchedEngine) AnotherPort(ctx context.Context, written int, router bool) (upnp.SearchResult, error) {
	s.asked, s.written, s.router, s.ctx = s.asked+1, written, router, ctx
	if s.wait != nil {
		s.wait(ctx)
	}
	return s.res, nil
}

// portEnv is the Settings page with such an engine; the environment has no
// interface chosen and UPnP on.
func portEnv(t *testing.T, res upnp.SearchResult) (*env, *searchedEngine) {
	t.Helper()
	cfg := wholeConfig(t)
	eng, st := openEngine(t, cfg)
	cfg.TorrentBind, cfg.TorrentDNS, cfg.TorrentUPnP = "", "", true
	s := &searchedEngine{DownloadEngine: eng, res: res}
	return newEnvWith(t, func(o *Options) {
		cfg.AllowedHosts = o.Config.AllowedHosts
		o.Config = cfg
		o.Settings = app.NewSettings(cfg, st, eng)
		o.Downloads = routerDownloads{&app.Downloads{DownloadEngine: s, Store: st, Log: slog.New(slog.DiscardHandler)},
			upnp.Status{State: upnp.Answered, Port: 36001, TCP: upnp.Result{Outcome: upnp.Refused, Code: 501}, Next: 40055}}
	}), s
}

var (
	rePortButton = regexp.MustCompile(`<button class="btn newport"[^>]*>`)
	rePortAttr   = regexp.MustCompile(`([a-z-]+)="([^"]*)"`)
)

// portButton are the attributes of «Cambia porta» in the page; nil: none.
func portButton(page string) map[string]string {
	tag := rePortButton.FindString(page)
	if tag == "" {
		return nil
	}
	out := map[string]string{"hidden": ""}
	if strings.Contains(tag, " hidden ") {
		out["hidden"] = "yes"
	}
	for _, a := range rePortAttr.FindAllStringSubmatch(tag, -1) {
		out[a[1]] = html.UnescapeString(a[2])
	}
	return out
}

// pressChangePort sends what settings.js sends: to data-url, the fields of
// data-send with the name and the value they have in the page (over: changed
// by the person).
func pressChangePort(t *testing.T, e *env, page string, over map[string]string) view.PortAnswer {
	t.Helper()
	target, form := portRequest(t, page, over)
	w := e.post(target, form)
	mustStatus(t, w, http.StatusOK)
	var a view.PortAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func portRequest(t *testing.T, page string, over map[string]string) (string, url.Values) {
	t.Helper()
	b, all, form := portButton(page), settingsForm(t, page), url.Values{}
	if b == nil {
		t.Fatal("no button in the page")
	}
	for _, id := range strings.Fields(b["data-send"]) {
		m := regexp.MustCompile(` id="` + id + `" name="([^"]+)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no field %s in the page", id)
		}
		form.Set(m[1], all.Get(m[1]))
		if v, ok := over[m[1]]; ok {
			form.Set(m[1], v)
		}
	}
	return "/" + b["data-url"], form
}

// «Cambia porta» asks for the values written in the page, saved or not, and
// saves nothing.
func TestChangePortForWhatIsWritten(t *testing.T) {
	found := upnp.SearchResult{Outcome: upnp.Found, Port: 40055}
	e, s := portEnv(t, found)
	page := body(e.get("/impostazioni"))
	b := portButton(page)
	if b["aria-label"] != "Cambia porta" || b["title"] != "Cambia porta" || b["type"] != "button" || b["hidden"] != "yes" {
		t.Errorf("button %v", b)
	}
	if !strings.Contains(page, `<p class="sethint portsaid" id="`+b["data-said"]+`" role="status"></p>`) || !strings.Contains(page, `id="`+b["data-router"]+`">Il router`) ||
		!strings.Contains(page, `id="`+b["data-field"]+`" name="TORRENT_PORT"`) {
		t.Errorf("the page lacks what the button names: %v", b)
	}
	for _, c := range []struct {
		over    map[string]string
		res     upnp.SearchResult
		written int
		router  bool
		port    int
		text    string
	}{
		{nil, found, 0, true, 0, "Trovata la porta 40055: vale dal prossimo avvio."},
		{map[string]string{"TORRENT_PORT": "36001"}, found, 36001, true, 40055, "Trovata la porta 40055: premi Salva per usarla dal prossimo avvio."},
		{map[string]string{"TORRENT_UPNP": "false"}, upnp.SearchResult{Outcome: upnp.FreeHere, Port: 12345}, 0, false, 12345, "Proposta la porta 12345"},
		{map[string]string{"TORRENT_BIND": "wg0", "TORRENT_PORT": "36001"}, upnp.SearchResult{Outcome: upnp.FreeHere, Port: 12345}, 36001, false, 12345, "Proposta la porta 12345"},
		{nil, upnp.SearchResult{Outcome: upnp.NoneAccepted}, 0, true, 0, "Il router non ha accettato nessuna delle porte provate"},
	} {
		s.res = c.res
		a := pressChangePort(t, e, page, c.over)
		if s.written != c.written || s.router != c.router || a.Port != c.port || !strings.HasPrefix(a.Text, c.text) || !strings.HasSuffix(a.Router, "Trovata la porta 40055: vale dal prossimo avvio.") {
			t.Errorf("%v: asked %d %v, answered %+v", c.over, s.written, s.router, a)
		}
	}
	if v := settingsSaved(t, e.st); len(v) != 0 {
		t.Errorf("saved = %v", v)
	}

	// The one proposed, saved with the rest of the page.
	form := settingsForm(t, page)
	form.Set("TORRENT_PORT", "40055")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	s.res = found
	if a := pressChangePort(t, e, body(e.get("/impostazioni")), map[string]string{"TORRENT_PORT": "0"}); a.Text != "Trovata la porta 40055: premi Salva, vale dal prossimo avvio." {
		t.Errorf("0 written over a port saved: %+v", a)
	}
}

// The request of a page closed ends the search.
func TestChangePortEndsWithThePage(t *testing.T) {
	e, s := portEnv(t, upnp.SearchResult{Outcome: upnp.Interrupted})
	target, form := portRequest(t, body(e.get("/impostazioni")), nil)
	in := make(chan struct{})
	s.wait = func(ctx context.Context) {
		close(in)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-in
		cancel()
	}()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "arr.lan:8787"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.h.ServeHTTP(discardAnswer{http.Header{}}, r)
	if s.ctx.Err() == nil {
		t.Error("the search goes on")
	}
}

type discardAnswer struct{ h http.Header }

func (d discardAnswer) Header() http.Header         { return d.h }
func (d discardAnswer) Write(b []byte) (int, error) { return len(b), nil }
func (discardAnswer) WriteHeader(int)               {}

// Another site, another name, a request without the fields: nothing is asked
// of the engine. With qBittorrent there is neither the button nor its address.
func TestChangePortRefused(t *testing.T) {
	e, s := portEnv(t, upnp.SearchResult{Outcome: upnp.Found, Port: 40055})
	target, form := portRequest(t, body(e.get("/impostazioni")), nil)
	mustStatus(t, e.do(http.MethodPost, target, form, map[string]string{"Origin": "https://example.org"}), http.StatusForbidden)
	mustStatus(t, e.post(target, url.Values{"TORRENT_PORT": {"0"}}), http.StatusBadRequest)
	if w := e.get(target); w.Code == http.StatusOK {
		t.Errorf("a GET answers %d", w.Code)
	}
	if s.asked != 0 {
		t.Errorf("asked %d times", s.asked)
	}

	q, _ := bindEnv(t, map[string]string{"DOWNLOADER": config.DownloaderQBittorrent}, nil, nil)
	page := body(q.get("/impostazioni"))
	if portButton(page) != nil || strings.Contains(page, "porta-esito") {
		t.Error("the button is there with qBittorrent")
	}
	mustStatus(t, q.post(target, form), http.StatusNotFound)
}

// settings.js reads the attributes that the button has.
func TestChangePortScriptMatchesTheMarkup(t *testing.T) {
	src, err := os.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	e, _ := portEnv(t, upnp.SearchResult{})
	b := portButton(body(e.get("/impostazioni")))
	for _, m := range regexp.MustCompile(`button\.dataset\.([a-z]+)`).FindAllStringSubmatch(string(src), -1) {
		if b["data-"+m[1]] == "" {
			t.Errorf("the button has no data-%s", m[1])
		}
	}
	for _, want := range []string{"button.newport", "button.dataset.url", "button.dataset.send", "button.hidden = false", "Cerco una porta…"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("settings.js lacks %q", want)
		}
	}
}

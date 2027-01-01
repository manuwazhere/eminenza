package web

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/view"
)

// The bar at the bottom of «Download» on a phone (up to 700 px) is one line, a
// button with ↓, ↑ and the lamp of the port, over a line for each thing with
// its name and its value; open as the server writes it, for who has no script.
// Above 700 px there is the bar of always, and never both.
func TestDownloadBarOnAPhoneIsOneLineThatOpens(t *testing.T) {
	f := &fakeDownloads{}
	e := dlEnv(t, f)
	f.items = someTorrents(e.now)
	f.stats = &view.EngineStats{DHT: true, DHTNodes: 3, LastIncoming: e.now.Add(-time.Minute), Port: 36001, UTP: true, Free: 36_200_000_000, FreeKnown: true, AllTimeDown: 5 << 30, AllTimeUp: 7 << 40}
	phone := func(e *env) string {
		w := e.get("/download")
		mustStatus(t, w, http.StatusOK)
		page := body(w)
		page = page[strings.Index(page, `id="dl-phone"`):]
		return page[:strings.Index(page, "</footer>")]
	}
	bar := phone(e)
	text := regexp.MustCompile(`\s+`).ReplaceAllString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(bar, " "), " ")
	for _, want := range []string{"Porta 36001 (TCP&#43;uTP) Porta raggiungibile", "DHT acceso DHT attivo: 3 nodi buoni.", "Connessioni ", "Download 1 attivo, nessuna coda", "Totale ↓ 5,00 GiB · ↑ 7,00 TiB", "Spazio libero 33,71 GiB", "Porta aperta"} {
		if !strings.Contains(text, want) {
			t.Errorf("the bar lacks %q: %s", want, text)
		}
	}
	button := bar[strings.Index(bar, "<button"):]
	for _, want := range []string{`type="button"`, `aria-expanded="true"`, `aria-controls="dl-plist"`, `data-t="down"`, `data-t="up"`, `data-lamp="portOn"`, ", freno attivo"} {
		if !strings.Contains(button, want) {
			t.Errorf("the line of the bar lacks %q", want)
		}
	}
	if strings.Contains(bar, "data-braked") {
		t.Error("the brake is told while it is off")
	}
	f.brake = view.Brake{LastOn: e.now, LastMinute: 2, Reason: "disk"}
	if bar = phone(e); !strings.Contains(bar, `id="dl-phone" data-braked>`) || !strings.Contains(bar, "Il freno ha stretto 2 volte nell&#39;ultimo minuto") {
		t.Error("the brake is not told")
	}
	// The port not proved open, no DHT, the disk not known.
	off := dlEnv(t, &fakeDownloads{items: f.items, stats: &view.EngineStats{}})
	if bar = phone(off); strings.Contains(bar, `dlpdot on`) || !strings.Contains(bar, ">non confermata<") || !strings.Contains(bar, ">spento<") || !strings.Contains(bar, ">non nota<") || !strings.Contains(bar, `id="dl-pfree" hidden`) {
		t.Errorf("the lamps off: %s", bar)
	}

	css := cssWithoutComments(e)
	for _, want := range []string{
		"\n.dlphone { display: none; }", "  .dl .dlstatus > :not(.dlphone) { display: none; }", "  .dlphone.closed .dlplist { display: none; }",
		".dlphone[data-braked] .dlpspeed.down b { color: var(--warn); }", "min-height: 3rem",
		"padding-bottom: max(5rem, calc(var(--dl-bar-h, 20rem) + var(--s3)));", // the last torrent is not covered
	} {
		if !strings.Contains(css, want) {
			t.Errorf("the CSS lacks %q", want)
		}
	}
}

// Closed the first time, as it was left the next ones, also where nothing can be
// kept; a refresh writes the values of both bars and does not touch how it is.
func TestDownloadBarOnAPhoneScript(t *testing.T) {
	src, err := os.ReadFile("static/downloads.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	i := strings.Index(js, "function initPhoneBar()")
	if i < 0 {
		t.Fatal("no script of the bar")
	}
	fn := js[i:]
	fn = fn[:strings.Index(fn, "\n  }\n")]
	for _, want := range []string{`try { open = localStorage.getItem(BAR_KEY) === "1"; } catch`, `try { localStorage.setItem(BAR_KEY, open ? "1" : "0"); } catch`, `setAttribute("aria-expanded", String(open))`, `"--dl-bar-h"`} {
		if !strings.Contains(fn, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	if !strings.Contains(js, `app.querySelectorAll('[data-t="' + k + '"]').forEach`) {
		t.Error("a value that is in both bars is written in one only")
	}
	if n := strings.Count(js, `"aria-expanded", String(open)`); n != 1 {
		t.Errorf("the bar is opened or closed in %d places", n)
	}
}

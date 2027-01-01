package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
)

const rainTag = `<script src="static/rain.js" defer></script>`

// The rain is of the Home of «Terminale» alone: no other page and no other
// theme asks for its script.
func TestTheRainIsOnlyOnTheHomeOfTerminale(t *testing.T) {
	e, _, st := settingsEnv(t, engineConfig(t), nil, nil)
	for _, th := range config.Themes {
		if err := st.SetSetting(t.Context(), "UI_THEME", th.Value); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"/", "/esplora/", "/richieste", "/lista", "/download", "/stato", "/impostazioni", "/titolo/movie/192", "/cerca?q=rosa", "/home/mie", "/non-esiste"} {
			want := th.Value == "terminale" && p == "/"
			if got := strings.Contains(body(e.get(p)), "rain.js"); got != want {
				t.Errorf("%s %s: the rain is there: %v", th.Value, p, got)
			}
		}
	}
	// the name is written small there, and read as it is
	mustContain(t, e.get("/"), rainTag, `<a aria-label="`+AppName+`" class="brand" href="./">`) // the last theme of the list is «Terminale»
	mustStatus(t, e.get("/static/rain.js"), http.StatusOK)
}

// What keeps the rain cheap and quiet; how it behaves is tried in a browser.
func TestTheRainStopsWhereItIsNotSeen(t *testing.T) {
	b, err := fs.ReadFile(assets, "static/rain.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	m := regexp.MustCompile(`var PAUSE = (\d+);`).FindStringSubmatch(js)
	if m == nil {
		t.Fatal("no PAUSE")
	}
	if ms, _ := strconv.Atoi(m[1]); ms < 40 {
		t.Errorf("a drawing every %d ms: more than 25 a second", ms)
	}
	for _, want := range []string{
		`!document.hidden && !calm.matches && !document.querySelector("dialog[open]")`,
		`matchMedia("(prefers-reduced-motion: reduce)")`, `calm.addEventListener("change", again)`,
		`addEventListener("pagehide", stop)`, `addEventListener("pageshow", again)`, `addEventListener("visibilitychange", again)`,
		`setAttribute("aria-hidden", "true")`, `if (!timer && !frame)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("rain.js lacks %s", want)
		}
	}
	if c := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).FindString(js); c != "" {
		t.Errorf("rain.js has a color of its own (%s): they are in theme.css", c)
	}
}

// Every word over the rain is read, with white under all of it, more than the
// brightest letter of the rain (--text) with a light picture over it: the grounds of the
// rows, of the hero and of the header are full enough.
func TestTheWordsOverTheRainAreRead(t *testing.T) {
	b, err := fs.ReadFile(assets, "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := cssText(b)
	vars := themeVars(assets, "terminale")
	get := func(n string) color3 { return vars.color(t, "var(--"+n+")") }
	ground := regexp.MustCompile(`html\[data-theme="terminale"\] ([^{}]+?) \{\s*background: color-mix\(in srgb, var\(--bg\) (\d+)%, transparent\);`)
	found := ""
	for _, m := range ground.FindAllStringSubmatch(css, -1) {
		found += m[1] + " "
		p, _ := strconv.ParseFloat(m[2], 64)
		under := mixed("srgb", get("bg"), p/100, color3{1, 1, 1})
		for _, ink := range []string{"text", "muted", "accent-text", "accent-warm", "bad"} {
			if c := contrast(get(ink), under); c < 4.5 {
				t.Errorf("%s: --%s over the rain is %.2f:1", m[1], ink, c)
			} else {
				t.Logf("--%s over the rain at %s%%: %.2f:1", ink, m[2], c)
			}
		}
	}
	for _, part := range []string{".top", ".herotext", ".sechead h2", ".card .meta", ".card .dlbar", ".note", ".empty", ".allgenres a", "main.home ~ .foot"} {
		if !strings.Contains(found, part) {
			t.Errorf("%s has no ground of its own over the rain", part)
		}
	}
}

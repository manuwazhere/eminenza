package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	playerweb "github.com/manuwazhere/eminenza/internal/player/web"
)

// themeTable are the colors the user chose (message 678): bg, surface,
// surface-2, line, muted, accent, accent-warm. They do not change here to make
// a contrast pass: what is derived from them does.
var themeTable = map[string][7]string{
	"blu-notte": {"#13213a", "#1c2d4c", "#273b60", "#354d78", "#a5b3cd", "#3f68aa", "#ecb94c"},
	"ardesia":   {"#182030", "#222c3f", "#2d3950", "#3b4963", "#a6b0c4", "#476a9f", "#e6b650"},
	"petrolio":  {"#10262b", "#19343a", "#24444b", "#32575f", "#9db5b9", "#27717d", "#eca06a"},
	"prugna":    {"#241b2e", "#32273f", "#413452", "#544468", "#b4a9c0", "#7d5ba6", "#e8bd5a"},
	"grafite":   {"#1f1e1d", "#2b2a28", "#383634", "#4a4744", "#b3aea7", "#7a6a55", "#e6b04a"},
	"terminale": {"#04110a", "#08200f", "#0d2f18", "#14502a", "#6fc48b", "#1f7a44", "#35f27a"},
}

var themeNames = [7]string{"bg", "surface", "surface-2", "line", "muted", "accent", "accent-warm"}

func TestEveryThemeSaysItsColors(t *testing.T) {
	css, err := fs.ReadFile(assets, "static/theme.css")
	if err != nil {
		t.Fatal(err)
	}
	blocks := map[string]string{}
	for _, b := range cssBlock.FindAllSubmatch(cssComment.ReplaceAll(css, nil), -1) {
		name := string(b[1])
		if name == "" { // :root is in the @media of the finger too
			blocks[config.DefaultTheme] += string(b[2])
			continue
		}
		if _, twice := blocks[name]; twice {
			t.Errorf("two blocks of %s", name)
		}
		blocks[name] = string(b[2])
	}
	if len(blocks) != len(config.Themes) || len(themeTable) != len(config.Themes) {
		t.Errorf("%d blocks in theme.css, %d in the table, %d themes", len(blocks), len(themeTable), len(config.Themes))
	}
	root := themeVars(assets, config.DefaultTheme)
	for _, th := range config.Themes {
		own := map[string]string{}
		for _, v := range cssVar.FindAllStringSubmatch(blocks[th.Value], -1) {
			own[v[1]] = v[2]
			if root[v[1]] == "" {
				t.Errorf("%s: --%s is not one of :root", th.Value, v[1])
			}
		}
		for i, n := range themeNames {
			if own[n] != themeTable[th.Value][i] {
				t.Errorf("%s: --%s = %q, want %s", th.Value, n, own[n], themeTable[th.Value][i])
			}
		}
		if strings.Contains(blocks[th.Value], "color-scheme") && th.Value != config.DefaultTheme {
			t.Errorf("%s: color-scheme is of :root alone, dark for all", th.Value)
		}
	}
	if !strings.Contains(blocks[config.DefaultTheme], "color-scheme: dark;") {
		t.Error("no color-scheme: dark")
	}
}

// The look is in theme.css alone: a color written elsewhere would stay the same
// with every theme. The player has the black of a film and the white of the
// subtitles, which do not depend on it.
func TestNoColorOutsideTheTheme(t *testing.T) {
	written := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|oklch|oklab)\(|[:\s](?:white|black|red|green|blue|gray|grey|orange|yellow)\s*[;,)]`)
	player := map[string]bool{"#000": true, "#fff": true, "rgb(": true}
	check := func(name string, body []byte, allowed map[string]bool) {
		for i, line := range strings.Split(cssText(body), "\n") {
			for _, c := range written.FindAllString(line, -1) {
				if !allowed[c] {
					t.Errorf("%s:%d: %s", name, i+1, c)
				}
			}
		}
	}
	css, err := fs.ReadFile(assets, "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	check("app.css", css, nil)
	if css, err = fs.ReadFile(playerweb.Static(), "player.css"); err != nil {
		t.Fatal(err)
	}
	check("player.css", css, player)
}

// cssText is a style sheet without its comments, on the same lines.
func cssText(b []byte) string {
	return string(cssComment.ReplaceAllFunc(b, func(c []byte) []byte { return bytes.Repeat([]byte("\n"), bytes.Count(c, []byte("\n"))) }))
}

// color is a color in sRGB, from 0 to 1.
type color3 [3]float64

func hexColor(h string) color3 {
	var c color3
	for i := range c {
		n, _ := strconv.ParseUint(h[1+2*i:3+2*i], 16, 8)
		c[i] = float64(n) / 255
	}
	return c
}

func linear(v float64) float64 {
	if v <= .04045 {
		return v / 12.92
	}
	return math.Pow((v+.055)/1.055, 2.4)
}

func gamma(v float64) float64 {
	v = min(max(v, 0), 1) // out of sRGB: cut, as a screen does
	if v <= .0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - .055
}

// lch is the color in OKLCH (CSS Color 4).
func (c color3) lch() (l, ch, h float64) {
	r, g, b := linear(c[0]), linear(c[1]), linear(c[2])
	x := math.Cbrt(.4122214708*r + .5363325363*g + .0514459929*b)
	y := math.Cbrt(.2119034982*r + .6806995451*g + .1073969566*b)
	z := math.Cbrt(.0883024619*r + .2817188376*g + .6299787005*b)
	A := 1.9779984951*x - 2.428592205*y + .4505937099*z
	B := .0259040371*x + .7827717662*y - .808675766*z
	return .2104542553*x + .793617785*y - .0040720468*z, math.Hypot(A, B), math.Atan2(B, A)
}

func fromLCH(l, ch, h float64) color3 {
	A, B := ch*math.Cos(h), ch*math.Sin(h)
	x, y, z := l+.3963377774*A+.2158037573*B, l-.1055613458*A-.0638541728*B, l-.0894841775*A-1.291485548*B
	x, y, z = x*x*x, y*y*y, z*z*z
	return color3{gamma(4.0767416621*x - 3.3077115913*y + .2309699292*z), gamma(-1.2684380046*x + 2.6097574011*y - .3413193965*z), gamma(-.0041960863*x - .7034186147*y + 1.707614701*z)}
}

// mixed is color-mix(in space, a p, b), as the browser does it.
func mixed(space string, a color3, p float64, b color3) color3 {
	if space == "srgb" {
		var out color3
		for i := range out {
			out[i] = a[i]*p + b[i]*(1-p)
		}
		return out
	}
	l1, c1, h1 := a.lch()
	l2, c2, h2 := b.lch()
	if c2 < 4e-4 {
		h2 = h1 // a grey has no hue: the one of the other
	}
	turn := math.Remainder(h2-h1, 2*math.Pi)
	return fromLCH(l1*p+l2*(1-p), c1*p+c2*(1-p), h1+turn*(1-p))
}

func (c color3) luminance() float64 {
	return .2126*linear(c[0]) + .7152*linear(c[1]) + .0722*linear(c[2])
}

func contrast(a, b color3) float64 {
	x, y := a.luminance()+.05, b.luminance()+.05
	return max(x, y) / min(x, y)
}

// apart is how far two colors are for the eye (the distance in OKLab).
func apart(a, b color3) float64 {
	l1, c1, h1 := a.lch()
	l2, c2, h2 := b.lch()
	return math.Sqrt((l1-l2)*(l1-l2) + c1*c1 + c2*c2 - 2*c1*c2*math.Cos(h1-h2))
}

var cssMix = regexp.MustCompile(`^color-mix\(in (oklch|srgb), (var\(--[a-z0-9-]+\)|#[0-9a-f]{6}) ([0-9]+)%, (var\(--[a-z0-9-]+\)|white|black)\)$`)

// color works out the value of a custom property of the theme.
func (v cssVars) color(t *testing.T, value string) color3 {
	t.Helper()
	switch {
	case value == "white":
		return color3{1, 1, 1}
	case value == "black":
		return color3{}
	case cssHex.MatchString(value):
		return hexColor(value)
	}
	if m := cssRef.FindStringSubmatch(value); m != nil {
		return v.color(t, v[m[1]])
	}
	m := cssMix.FindStringSubmatch(value)
	if m == nil {
		t.Fatalf("a color the test cannot work out: %q", value)
	}
	p, _ := strconv.ParseFloat(m[3], 64)
	return mixed(m[1], v.color(t, m[2]), p/100, v.color(t, m[4]))
}

// The contrasts of every theme, worked out from theme.css. go test -v -run
// TestTheContrastsOfEveryTheme writes them in a table: of each kind the worst.
func TestTheContrastsOfEveryTheme(t *testing.T) {
	const tint = "tint" // the hover of the main button: --accent-warm at 14% on what is under it
	pages := []string{"bg", "surface", "surface-2"}
	all := append([]string{"accent-soft"}, pages...) // a selected row or pill too
	kinds := []struct {
		name  string
		ink   string
		on    []string
		least float64
	}{
		{"testo", "text", all, 4.5},
		{"grigio", "muted", all, 4.5},
		{"link", "accent-text", all, 4.5},
		{"2° colore", "accent-warm", all, 4.5},
		{"e in hover", "accent-warm", []string{"bg" + tint, "surface" + tint}, 4.5},
		{"verde", "ok-text", append([]string{"ok-soft"}, all...), 4.5},
		{"cornice verde", "ok", []string{"bg", "surface"}, 4.5},
		{"avviso", "warn", pages, 4.5},
		{"errore", "bad", all, 4.5},
		{"su pieno", "accent-ink", []string{"accent-strong"}, 4.2},
		{"su verde", "ok-ink", []string{"ok"}, 4.5},
		{"su avviso", "warn-ink", []string{"warn"}, 4.5},
		{"su errore", "bad-ink", []string{"bad"}, 4.5},
		{"su scartata", "no-ink", []string{"no"}, 4.5},
	}
	table := fmt.Sprintf("%-14s", "")
	for _, th := range config.Themes {
		table += fmt.Sprintf("%10s", th.Value)
	}
	for _, k := range kinds {
		table += fmt.Sprintf("\n%-14s", k.name)
		for _, th := range config.Themes {
			vars := themeVars(assets, th.Value)
			ink, worst := vars.color(t, "var(--"+k.ink+")"), math.Inf(1)
			for _, on := range k.on {
				under, hover := strings.CutSuffix(on, tint)
				ground := vars.color(t, "var(--"+under+")")
				if hover {
					ground = mixed("srgb", ink, .14, ground)
				}
				c := contrast(ink, ground)
				if c < k.least {
					t.Errorf("%s: --%s on --%s is %.2f:1, want %.1f", th.Value, k.ink, on, c, k.least)
				}
				worst = min(worst, c)
			}
			table += fmt.Sprintf("%10s", strings.Replace(fmt.Sprintf("%.2f", worst), ".", ",", 1))
		}
	}
	t.Log("\n" + table)
	// What a state means is not taken for the color of the theme: «In libreria»
	// beside «In download», and an error beside a warning.
	for _, th := range config.Themes {
		vars := themeVars(assets, th.Value)
		get := func(n string) color3 { return vars.color(t, "var(--"+n+")") }
		for _, p := range [][2]string{{"ok", "accent-strong"}, {"ok", "warn"}, {"ok", "bad"}, {"warn", "bad"}, {"ok", "accent-warm"}} {
			if d := apart(get(p[0]), get(p[1])); d < .1 {
				t.Errorf("%s: --%s and --%s are too near (%.3f)", th.Value, p[0], p[1], d)
			}
		}
	}
}

// UI_THEME from the page: at once, on every page, with the icon, the bars of the
// phone and the manifest; an unknown one is refused by the form, and one in the
// database is the default and stops nothing.
func TestTheThemeIsWrittenByTheServer(t *testing.T) {
	e, _, st := settingsEnv(t, engineConfig(t), nil, nil)
	tag := func(theme string) string { return `<html lang="it" data-theme="` + theme + `">` }
	version := regexp.MustCompile(`icona\.svg\?v=([0-9a-f]{8})`)
	page := body(e.get("/impostazioni"))
	mustContain(t, e.get("/impostazioni"), tag("blu-notte"), `<option value="blu-notte" selected>Blu notte (predefinito)</option>`, `<option value="terminale">Terminale</option>`)
	before := version.FindStringSubmatch(page)[1]
	seen, etag := map[string]bool{}, e.get("/manifest.webmanifest").Header().Get("ETag")
	for _, th := range config.Themes[1:] {
		w := e.post("/impostazioni", url.Values{"UI_THEME": {th.Value}, "era.UI_THEME": {"blu-notte"}})
		mustStatus(t, w, http.StatusSeeOther)
		if got := settingsSaved(t, st)["UI_THEME"]; got != th.Value {
			t.Fatalf("saved %q", got)
		}
		mustContain(t, e.get("/"+strings.TrimPrefix(w.Header().Get("Location"), "./")), tag(th.Value), "applicato subito: tema.")
		bg := themeTable[th.Value][0]
		for _, p := range []string{"/", "/stato", "/download", "/titolo/movie/192", "/non-esiste"} {
			mustContain(t, e.get(p), tag(th.Value), `<meta name="theme-color" content="`+bg+`">`)
		}
		v := version.FindStringSubmatch(body(e.get("/")))[1]
		if seen[v] || v == before {
			t.Errorf("%s: the version of the icon is one of another theme", th.Value)
		}
		seen[v] = true
		mustContain(t, e.get("/icona.svg?v="+v), `fill="`+themeTable[th.Value][6]+`"`, `stroke="`+bg+`"`)
		mustContain(t, e.get("/icona.svg"), `stroke="`+bg+`"`)
		var m struct {
			Theme string `json:"theme_color"`
		}
		if err := json.Unmarshal(e.get("/manifest.webmanifest?v="+v).Body.Bytes(), &m); err != nil || m.Theme != bg {
			t.Errorf("%s: manifest %q %v", th.Value, m.Theme, err)
		}
		// A page opened before asks for the manifest with a version: it has the one of
		// now, asked again every time, and 304 while it is the same.
		mf := e.get("/manifest.webmanifest?v=" + before)
		if mf.Code != http.StatusOK || mf.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(body(mf), bg) || !strings.Contains(body(mf), "?v="+v) {
			t.Errorf("%s: the manifest of an old address: %d %v", th.Value, mf.Code, mf.Header())
		}
		if again := e.do(http.MethodGet, "/manifest.webmanifest", nil, map[string]string{"If-None-Match": mf.Header().Get("ETag")}); again.Code != http.StatusNotModified {
			t.Errorf("%s: the same manifest is %d", th.Value, again.Code)
		}
		if tag := mf.Header().Get("ETag"); tag == etag {
			t.Errorf("%s: the ETag of another theme", th.Value)
		} else {
			etag = tag
		}
		// The address of the theme of before is kept for a year: it is still its icon.
		old := e.get("/icona.svg?v=" + before)
		mustContain(t, old, `stroke="#13213a"`)
		if !strings.Contains(old.Header().Get("Cache-Control"), "immutable") {
			t.Error("the icon of a version is not kept")
		}
		for _, p := range []string{"/icona.svg", "/icona.svg?v=12345678"} {
			if cc := e.get(p).Header().Get("Cache-Control"); strings.Contains(cc, "immutable") {
				t.Errorf("%s is kept for ever: %s", p, cc)
			}
		}
	}
	w := e.post("/impostazioni", url.Values{"UI_THEME": {"fucsia"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "Uno dei temi dell&#39;elenco.")

	if err := st.SetSetting(t.Context(), "UI_THEME", "del-futuro"); err != nil {
		t.Fatal(err)
	}
	mustContain(t, e.get("/impostazioni"), tag("blu-notte"), `<option value="blu-notte" selected>`, `name="era.UI_THEME" value="blu-notte"`)
	// Another setting is saved all the same, and the unknown theme stays for the version that knows it.
	mustStatus(t, e.post("/impostazioni", url.Values{"UI_THEME": {"blu-notte"}, "era.UI_THEME": {"blu-notte"}, "TORRENT_MAX_ACTIVE": {"3"}, "era.TORRENT_MAX_ACTIVE": {"0"}}), http.StatusSeeOther)
	if v := settingsSaved(t, st); v["UI_THEME"] != "del-futuro" || v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("saved %v", v)
	}
}

// When the settings cannot be read the pages keep the last theme read, not the
// one of the start; pages are asked together.
func TestTheThemeStaysWhenTheSettingsAreNotRead(t *testing.T) {
	e, _, st := settingsEnv(t, engineConfig(t), nil, nil)
	if err := st.SetSetting(t.Context(), "UI_THEME", "prugna"); err != nil {
		t.Fatal(err)
	}
	all := func() {
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if got := e.srv.theme(); got != "prugna" {
					t.Errorf("theme %q", got)
				}
			})
		}
		wg.Wait()
	}
	all()
	b := &brokenSettings{SettingsBackend: e.srv.opt.Settings}
	e.srv.opt.Settings = b
	all()
}

type brokenSettings struct{ SettingsBackend }

func (*brokenSettings) Settings(context.Context) (map[string]string, error) {
	return nil, errors.New("the database is busy")
}

// A browser that does not know the text after the / drops the whole line: each
// sign has a line without it before.
func TestEverySignHasItsFallback(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	signs := regexp.MustCompile(`(content: "[^"]+")(; content: "[^"]+")? / ""`).FindAllStringSubmatch(cssText(css), -1)
	if len(signs) < 10 {
		t.Fatalf("%d signs found", len(signs))
	}
	for _, m := range signs {
		if m[2] != "; "+m[1] {
			t.Errorf("%s has no fallback", m[0])
		}
	}
}

func TestTheSettingsSayWhatTheyReplace(t *testing.T) {
	e, _, _ := settingsEnv(t, engineConfig(t), nil, nil)
	w := e.get("/impostazioni")
	mustContain(t, w, `<p class="lead">Quello che salvi qui vale al posto dei valori della configurazione di avvio, che restano come predefiniti.</p>`)
	mustNotContain(t, w, "eminenza settings")
}

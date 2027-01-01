package web

import (
	"net/http"
	"regexp"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/view"
)

// A show not requested with its last season out starts on «Solo l'ultima»:
// that radio is on, only that season's box is ticked, and the summary says what
// a «Richiedi» given by distraction would do (one season, not all of them).
func TestSeasonFormStartsOnTheLastSeasonOnly(t *testing.T) {
	e := newEnv(t)
	w := e.get("/titolo/tv/87108")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	radios := reModeRadio.FindAllStringSubmatch(page, -1)
	if len(radios) != 3 || radios[0][4] != "" || radios[1][2] != "last" || radios[1][4] == "" || radios[2][4] != "" {
		t.Fatalf("radios %q, want «Solo l'ultima» the one on", radios)
	}
	var checked []string
	for _, m := range reChecked.FindAllStringSubmatch(page, -1) {
		checked = append(checked, m[1])
	}
	if len(checked) != 1 || checked[0] != "2" {
		t.Errorf("seasons ticked %v, want only the last (2)", checked)
	}
	mustContain(t, w, "Verranno cercati subito 3 episodi usciti della stagione 2.")
	// What the browser sends with the form as it is: one season.
	f := reSeasonsForm.FindStringSubmatch(page)
	if f == nil {
		t.Fatal("no form of the seasons")
	}
	if got := fieldsOf(f[2])["stagione"]; len(got) != 1 || got[0] != "2" {
		t.Errorf("the form sends seasons %v, want [2]", got)
	}
}

// «Scelgo io» opens the list of the seasons; «Tutte le stagioni» and «Solo
// l'ultima» close it (the boxes follow the choice, as before).
func TestScriptClosesTheListOfSeasonsWithTheOtherChoices(t *testing.T) {
	e := newEnv(t)
	js := body(e.get("/static/app.js"))
	for _, s := range []string{`form.querySelector("details.seasonlist")`, `list.open = mode === "pick"`} {
		if !strings.Contains(js, s) {
			t.Errorf("app.js lacks %q", s)
		}
	}
	if strings.Contains(js, "list.open = true") {
		t.Error("app.js still only opens the list")
	}
}

// Between the rows of the page «Esplora» there is the same distance on a
// phone: the grid has its row-gap there, so the row of genres adds only what
// its chips have of their own, taken back (a margin of the big screen on top
// of the gap made twice the distance under the menus and above the titles).
func TestExploreRowsAreEquallySpacedOnAPhone(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	i := strings.Index(css, `grid-template-areas: "seg" "order" "genres" "results"`)
	if i < 0 {
		t.Fatal("no phone rule of the grid of «Esplora»")
	}
	phone := css[i:]
	phone = phone[:strings.Index(phone, "\n}")]
	if !strings.Contains(phone, "row-gap: var(--s3)") || !regexp.MustCompile(`\.genrewrap \{ margin-block: -\.45rem; \}`).MatchString(phone) {
		t.Errorf("phone rule of «Esplora»:\n%s\nwant row-gap s3 and .genrewrap margin-block -.45rem (the chips' own .45rem above and below)", phone)
	}
	if !strings.Contains(css, `.genrewrap { grid-area: genres; margin-block: calc(var(--s4) - .45rem)`) {
		t.Error("the big-screen margin of the genres changed")
	}
}

// «Esplora le puntate» goes when the first touch of «Segui» makes the request:
// the page has a place for it that the button swaps out of band (the section
// itself is not on a page with a request).
func TestExplorePlaceIsSwappedWithTheFollowButton(t *testing.T) {
	e := newEnv(t)
	page := body(e.get("/titolo/tv/87108"))
	f := reSeasonsForm.FindStringSubmatch(page)
	if f == nil {
		t.Fatal("no form of the seasons")
	}
	tag := regexp.MustCompile(`<button[^>]*followtoggle[^>]*>`).FindString(f[2])
	oob := attrOf(tag, "hx-select-oob")
	if !strings.Contains(","+oob+",", ",#esplora-slot,") {
		t.Fatalf("hx-select-oob %q lacks #esplora-slot", oob)
	}
	if n := strings.Count(page, ` id="esplora-slot"`); n != 1 {
		t.Errorf("%d elements #esplora-slot in the page, want one", n)
	}
}

// The line of the library from the build information: version, and «+
// patch» when the module is replaced by a directory.
func TestLibraryLine(t *testing.T) {
	const path = "github.com/anacrolix/torrent"
	for _, c := range []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"local replace", &debug.BuildInfo{Deps: []*debug.Module{{Path: path, Version: "v1.66.0", Replace: &debug.Module{Path: "./third_party/anacrolix-torrent"}}}}, true, "anacrolix v1.66.0\u00a0+\u00a0patch"},
		{"local replace, as the real binary says it", &debug.BuildInfo{Deps: []*debug.Module{{Path: path, Version: "v1.66.0", Replace: &debug.Module{Path: "./third_party/anacrolix-torrent", Version: "(devel)"}}}}, true, "anacrolix v1.66.0\u00a0+\u00a0patch"},
		{"local replace, parent and absolute", &debug.BuildInfo{Deps: []*debug.Module{{Path: path, Version: "v1.66.0", Replace: &debug.Module{Path: "../fork", Version: "(devel)"}}}}, true, "anacrolix v1.66.0\u00a0+\u00a0patch"},
		{"no replace", &debug.BuildInfo{Deps: []*debug.Module{{Path: path, Version: "v1.67.0"}}}, true, "anacrolix v1.67.0"},
		{"replaced by a version", &debug.BuildInfo{Deps: []*debug.Module{{Path: path, Version: "v1.66.0", Replace: &debug.Module{Path: "example.com/fork", Version: "v1.0.1"}}}}, true, "anacrolix v1.66.0, sostituita da example.com/fork v1.0.1"},
		{"not there", &debug.BuildInfo{}, true, ""},
		{"no build info", nil, false, ""},
	} {
		if got := view.LibraryLine(c.info, c.ok); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The Status page shows the library and the Go of the binary with the
// integrated engine, read from the build information of the running binary,
// and nothing of the sort with qBittorrent.
func TestStatusShowsTheLibraryOnlyWithTheEmbeddedEngine(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	want := view.LibraryLine(info, ok)
	if want == "" {
		t.Skip("the test binary has no module information")
	}
	e := newEnvWith(t, func(o *Options) { o.Config.Downloader = config.DownloaderEmbedded })
	w := e.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Libreria torrent", strings.ReplaceAll(want, "+", "&#43;"), "Compilato con", info.GoVersion)
	if !strings.Contains(want, "anacrolix v") {
		t.Errorf("line %q", want)
	}

	q := newEnvWith(t, func(o *Options) { o.Config.Downloader = config.DownloaderQBittorrent })
	w = q.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "Libreria torrent", "anacrolix")
}

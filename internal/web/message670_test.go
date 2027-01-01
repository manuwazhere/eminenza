package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

// An episode to watch is one button with its number, the ▶ and its title, named
// as before; the others are plain text, and no ▶ is left at the end of the row
// (message 670, 3).
func TestAnEpisodeToWatchIsOneButtonWithItsTitle(t *testing.T) {
	p := &watcher{Handler: http.NotFoundHandler(), files: []view.WatchFile{{Season: 1, First: 1, Last: 1}}}
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser, o.Player = newFakeBrowser(t), p })
	r := e.seasonsShow(4)
	list := body(e.do(http.MethodGet, seasonListSrc(t, e, r, 1), nil, htmx))
	rows := strings.Split(list, "<li>")[1:]
	if len(rows) != 4 {
		t.Fatalf("%d rows:\n%s", len(rows), list)
	}
	want := regexp.MustCompile(fmt.Sprintf(`^<span class="epwho"><button class="epgo" type="button" data-guarda="%d-1-1" aria-label="Guarda S01E01" title="Guarda S01E01"><span class="epcode">S01E01</span> <svg class="mark play"[^>]*><path [^>]*/></svg> <span class="epname">Episodio 1</span></button> <span class="epstate st-library">in libreria</span></span>`, r.ID))
	if !want.MatchString(rows[0]) {
		t.Errorf("the episode to watch:\n%s", rows[0])
	}
	if strings.Count(rows[0], "<button") != 1 {
		t.Errorf("more than one button:\n%s", rows[0])
	}
	for _, row := range rows[1:] {
		if strings.Contains(row, "<button") || strings.Contains(row, "<svg") {
			t.Errorf("an episode that is not to watch:\n%s", row)
		}
	}
}

// A choice of the quality takes the place of the one still on its way: the last
// one is what is saved (review 669, D1).
func TestTheLastChoiceOfTheQualityReplacesTheOneOnItsWay(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	page := body(e.get(fmt.Sprintf("/titolo/movie/%d", r.TMDBID)))
	form := regexp.MustCompile(`<form class="qualform" id="qualita-form"[^>]*>`).FindString(page)
	if !strings.Contains(form, `hx-sync="this:replace"`) {
		t.Errorf("the form of the quality: %s", form)
	}
}

// The columns of the downloads stop growing where their widest text has its
// margin; what is left goes to the name. The maximum is never under the
// minimum, which decides the compact view (message 670, 4).
func TestDownloadColumnsHaveAMaximum(t *testing.T) {
	e := newEnv(t)
	css := e.get("/static/app.css").Body.String()
	_, block, ok := strings.Cut(css, "/* --cmax is where")
	if !ok {
		t.Fatal("no maximum in app.css")
	}
	block = block[:strings.Index(block, "\n}")]
	most := map[string]float64{}
	for _, m := range regexp.MustCompile(`col(\.c-[a-z]+|:is\([^)]*\)) \{ --cmax: ([\d.]+)rem;`).FindAllStringSubmatch(block, -1) {
		for _, k := range regexp.MustCompile(`c-([a-z]+)`).FindAllStringSubmatch(m[1], -1) {
			most[k[1]], _ = strconv.ParseFloat(m[2], 64)
		}
	}
	for _, s := range view.DownloadSorts {
		m := regexp.MustCompile(`(?:dltable|dltablewrap) col\.c-`+s.Key+` \{[^}]*--cmin: ([\d.]+)rem`).FindAllStringSubmatch(css, -1)
		if s.Key == "nome" {
			if most["nome"] != 0 {
				t.Error("the name has a maximum")
			}
			continue
		}
		for _, v := range m {
			if least, _ := strconv.ParseFloat(v[1], 64); most[s.Key] < least {
				t.Errorf("%s: at most %v rem, at least %v", s.Key, most[s.Key], least)
			}
		}
		if len(m) == 0 {
			t.Errorf("%s: no minimum found", s.Key)
		}
	}
	if js := e.get("/static/downloads.js").Body.String(); !strings.Contains(js, `getPropertyValue("--cmax")`) {
		t.Error("the script does not read the maximum")
	}
}

package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

var (
	reSeasonDelete = regexp.MustCompile(`<a class="btn small danger-outline" href="([^"]+)">Elimina<span class="sr"> la stagione (\d+)</span></a>`)
	reConfirm      = regexp.MustCompile(`(?s)<form class="confirm" method="post" action="([^"]+)">(.*?)</form>`)
	reConfirmBtn   = regexp.MustCompile(`<button class="btn danger" type="submit">([^<]*)</button>`)
)

// twoSeasons asks for seasons 1 and 2 of a show, each with a pack in the
// downloader.
func (e *env) twoSeasons(followed bool, from int) store.Request {
	e.t.Helper()
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019, Followed: followed, SeenSeason: from},
		[]store.Item{{Season: 1}, {Season: 2}})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, n := range []int{1, 2} {
		h := hash40(fmt.Sprint(n))
		if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: n, ReleaseID: fmt.Sprint("pack", n), InfoHash: h, Title: fmt.Sprintf("Chernobyl.S%02d.ITA", n), Method: "magnet"}); err != nil {
			e.t.Fatal(err)
		}
		e.remover.torrents[h] = download.Torrent{Hash: h, Name: fmt.Sprintf("Chernobyl.S%02d", n), ContentPath: fmt.Sprintf("/downloads/Chernobyl.S%02d", n), Progress: .3}
	}
	return r
}

// panelOf is the panel of a request as the page asks for it (htmx).
func (e *env) panelOf(r store.Request) string {
	e.t.Helper()
	w := e.do(http.MethodGet, fmt.Sprintf("/richieste/%d/stato", r.ID), nil, htmx)
	mustStatus(e.t, w, http.StatusOK)
	return body(w)
}

// «Elimina» in the row of season 1, as a browser follows it: the link of
// the panel, the plan of the season, the confirmation sent with the fields
// of the page. Season 1 goes (its torrent, its rows); season 2 and the
// request stay. The button of the request is «Elimina tutto…».
func TestDeleteASeasonFromTheTable(t *testing.T) {
	e := newEnv(t)
	r := e.twoSeasons(false, 0)
	panel := e.panelOf(r)
	if !strings.Contains(panel, "Elimina tutto…") {
		t.Error("the button of the request is not «Elimina tutto…»")
	}
	links := reSeasonDelete.FindAllStringSubmatch(panel, -1)
	if len(links) != 2 || links[0][2] != "1" || links[1][2] != "2" {
		t.Fatalf("season links = %v", links)
	}
	at, _ := url.Parse("http://arr.lan/")
	link, _ := at.Parse(links[0][1])

	w := e.get(link.RequestURI())
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Elimina la stagione 1", "Stagione 1 di Chernobyl (2019)", "La stagione, i suoi file in libreria, i suoi torrent e i loro file",
		"la stagione 1 dal database", `Chernobyl.S01&#34;, con i file in /downloads/Chernobyl.S01`)
	mustNotContain(t, w, "Chernobyl.S02&#34;")
	page := body(w)
	m := reConfirm.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no confirmation form")
	}
	if b := reConfirmBtn.FindStringSubmatch(m[2]); b == nil || b[1] != "Sì, elimina la stagione 1" {
		t.Errorf("button = %v", b)
	}
	form := url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], in[2])
	}
	if form.Get("stagione") != "1" {
		t.Fatalf("form = %v, want the season in it", form)
	}
	action, _ := at.Parse(m[1])

	w = e.post(action.Path, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Stagione eliminata", "Stagione 1 di Chernobyl (2019)", `href="titolo/tv/87108">Torna alla richiesta`)
	if want := []string{hash40("1") + " true"}; !slices.Equal(e.remover.deleted, want) {
		t.Errorf("deleted = %v, want %v", e.remover.deleted, want)
	}
	items, err := e.st.Items(context.Background(), r.ID)
	if err != nil || len(items) != 1 || items[0].Season != 2 {
		t.Errorf("items = %+v (%v), want season 2 only", items, err)
	}
}

// No «Elimina» for the only season: there is «Elimina tutto…». An address
// written by hand gets the reason, and nothing is deleted. (A show followed
// with all its seasons has it since D43: TestDeleteASeasonOfAFollowedShow.)
func TestNoSeasonDeleteWhereItCannotBe(t *testing.T) {
	e := newEnv(t)
	one, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 1399, Title: "Il trono di spade", Year: 2011}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if reSeasonDelete.MatchString(e.panelOf(one)) {
		t.Error("a season link for the only season")
	}
	w := e.get(fmt.Sprintf("/richieste/%d/elimina?stagione=1", one.ID))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è l&#39;unica stagione della richiesta")
	if len(e.remover.deleted) != 0 {
		t.Errorf("deleted = %v", e.remover.deleted)
	}
}

// R21e (c): a delete of a season from the web that stops a search of the
// request settles it when it is over. Nothing left to search for (both
// seasons sent) and nothing sent: no summary of the stopped search, the one
// of the search before stays. Something left (the season 2 not sent), with
// the automatic searches off: «Per il resto usa «Cerca ora».». Before, the
// panel said «Ricerca interrotta da un'eliminazione della richiesta.», of a
// request still there, and the count of the items of before.
func TestADeleteOfASeasonSettlesTheSearchItStopped(t *testing.T) {
	const before = "Niente da cercare: tutto è già stato inviato."
	for _, c := range []struct {
		name string
		sent []int
		want string
	}{
		{"nothing left", []int{1, 2}, before},
		{"season 2 left", []int{1}, "Ricerca interrotta da un'eliminazione. Per il resto usa «Cerca ora»."},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.searcher.runs = e.st
			r := e.twoSeasons(false, 0)
			for _, n := range c.sent {
				if err := e.st.SetItem(context.Background(), r.ID, n, 0, store.StateSent, ""); err != nil {
					t.Fatal(err)
				}
			}
			e.srv.jobs.begin(r.ID)
			e.srv.jobs.finish(r.ID, true, before)

			links := reSeasonDelete.FindAllStringSubmatch(e.panelOf(r), -1)
			if len(links) != 2 {
				t.Fatalf("season links = %v", links)
			}
			at, _ := url.Parse("http://arr.lan/")
			link, _ := at.Parse(links[0][1])
			m := reConfirm.FindStringSubmatch(body(e.get(link.RequestURI())))
			if m == nil {
				t.Fatal("no confirmation form")
			}
			form := url.Values{}
			for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
				form.Add(in[1], in[2])
			}
			action, _ := at.Parse(m[1])

			e.post(fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{})
			waitFor(t, func() bool { return e.searcher.calls.Load() == 1 && e.st.RequestSearches().Len() == 1 })
			mustStatus(t, e.post(action.Path, form), http.StatusOK)
			waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
			if jb, ok := e.srv.jobs.get(r.ID); !ok || jb.Summary != c.want || jb.State != jobDone {
				t.Errorf("job = %+v (%v), want %q", jb, ok, c.want)
			}
			if p := e.panelOf(r); strings.Contains(p, "eliminazione della richiesta") || (c.want == before && strings.Contains(p, "interrotta")) {
				t.Errorf("the panel speaks of the stopped search:\n%s", p)
			}
		})
	}
}

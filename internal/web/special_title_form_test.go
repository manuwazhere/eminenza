package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

var reOrphanForm = regexp.MustCompile(`(?s)<form method="post" action="(titolo/tv/87108/torrent)">(.*?)</form>`)

// «Aggiungi un torrent…» for a show with no request offers the specials, and
// what it posts plans a title with no season and a target of specials (the
// request of specials only that the confirmation makes), whatever the season
// of the menu says, or even if it says none. A movie never has them.
func TestTitleTorrentFormOffersSpecialsForATitleWithNoRequest(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/titolo/tv/87108/torrent"), `value="speciali"`, "Sono puntate speciali", "senza stagioni")
	mustNotContain(t, e.get("/titolo/movie/7/torrent"), `value="speciali"`)

	for _, f := range []url.Values{
		{"hash": {hash40("a")}, "tipo": {"speciali"}, "stagione": {"1"}, "episodi": {"2,4"}},
		{"hash": {hash40("a")}, "tipo": {"speciali"}, "episodi": {"2,4"}}, // no season at all
	} {
		w := e.post("/titolo/tv/87108/torrent", f)
		mustStatus(t, w, http.StatusOK)
		got := e.adopter.planned[len(e.adopter.planned)-1]
		if got.ForTitle == nil || got.ForTitle.TMDBID != 87108 || len(got.ForTitle.Seasons) != 0 || got.RequestID != 0 {
			t.Fatalf("planned %+v, want a title with no season", got)
		}
		if got.Target == nil || !got.Target.IsSpecial() || !slices.Equal(got.Target.Episodes, []int{2, 4}) {
			t.Errorf("target %+v", got.Target)
		}
	}
	if requestCount(t, e.st) != 0 {
		t.Error("a plan made a request")
	}

	// Bad episodes: nothing is planned. The other kinds still need the season.
	n := len(e.adopter.planned)
	mustStatus(t, e.post("/titolo/tv/87108/torrent", url.Values{"hash": {hash40("a")}, "tipo": {"speciali"}, "episodi": {"x"}}), http.StatusBadRequest)
	mustStatus(t, e.post("/titolo/tv/87108/torrent", url.Values{"hash": {hash40("a")}, "tipo": {"episodi"}, "episodi": {"2"}}), http.StatusBadRequest)
	if len(e.adopter.planned) != n {
		t.Error("a bad form made a plan")
	}
}

// «Collega a un titolo» (the list of the orphans) reaches the same way: the
// form that the page of the orphans writes for a torrent whose target is a
// special of a show with no request is sent as the browser sends it.
func TestOrphanOfASpecialLinksToATitleWithNoRequest(t *testing.T) {
	e := newEnv(t)
	e.orphan("Chernobyl.Speciale.3.ITA", hash40("c"), requests.Suggestion{
		Match:  &requests.Candidate{Kind: tmdb.KindShow, TMDBID: 87108, Title: "Chernobyl", Year: 2019},
		Target: &requests.AdoptTarget{Episodes: []int{3}, Kind: requests.TargetSpecial},
	})
	page := body(e.get("/orfani"))
	m := reOrphanForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form to the title in:\n%s", page)
	}
	action, form := "/"+m[1], url.Values{}
	for _, in := range reInput.FindAllStringSubmatch(m[2], -1) {
		form.Add(in[1], in[2])
	}
	if form.Get("tipo") != "speciali" || form.Get("episodi") != "3" {
		t.Fatalf("form %v", form)
	}
	mustStatus(t, e.post(action, form), http.StatusOK)
	got := e.adopter.planned
	if len(got) != 1 || got[0].ForTitle == nil || len(got[0].ForTitle.Seasons) != 0 || got[0].Target == nil || !got[0].Target.IsSpecial() || !slices.Equal(got[0].Target.Episodes, []int{3}) {
		t.Fatalf("planned %+v", got)
	}
}

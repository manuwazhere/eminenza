package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
)

// The form of a torrent of a show offers «puntate speciali» (season 0, the
// episodes written below), and what it posts reaches the adoption as a special
// target: season 0 with the episodes and the marker, never the season of the
// menu. The title with no request offers it too.
func TestTorrentFormGivesASpecialTarget(t *testing.T) {
	e := newEnv(t)
	s := e.addShow()
	path := fmt.Sprintf("/richieste/%d/torrent", s.ID)

	w := e.get(path + "?tipo=speciali&episodi=5")
	mustContain(t, w, `value="speciali" checked`, "Sono puntate speciali", `value="5"`)
	mustContain(t, e.get("/titolo/tv/1399/torrent"), `value="speciali"`) // a title with no request offers it too (message 300 §1.1)

	w = e.post(path, url.Values{"hash": {hash40("a")}, "tipo": {"speciali"}, "stagione": {"1"}, "episodi": {"4-5"}})
	mustStatus(t, w, http.StatusOK)
	got := e.adopter.planned
	if len(got) != 1 || got[0].Target == nil || !got[0].Target.IsSpecial() || got[0].Target.Season != 0 || !slices.Equal(got[0].Target.Episodes, []int{4, 5}) {
		t.Fatalf("planned = %+v", got)
	}
	if got[0].AddSeason != 0 || got[0].SeasonFromName {
		t.Errorf("the season of the menu was used for a special: %+v", got[0])
	}

	// The other kinds of the form give what they gave.
	e.post(path, url.Values{"hash": {hash40("a")}, "tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"2"}})
	e.post(path, url.Values{"hash": {hash40("a")}, "tipo": {"stagione"}, "stagione": {"1"}})
	got = e.adopter.planned
	if tg := got[1].Target; tg == nil || tg.IsSpecial() || tg.Season != 1 || !slices.Equal(tg.Episodes, []int{2}) {
		t.Errorf("episodes target = %+v", tg)
	}
	if tg := got[2].Target; tg == nil || tg.IsSpecial() || tg.Season != 1 || len(tg.Episodes) != 0 {
		t.Errorf("season target = %+v", tg)
	}

	// No episodes, or bad ones: nothing is planned.
	n := len(e.adopter.planned)
	for _, ep := range []string{"", "x", "0"} {
		w = e.post(path, url.Values{"hash": {hash40("a")}, "tipo": {"speciali"}, "episodi": {ep}})
		mustStatus(t, w, http.StatusBadRequest)
	}
	if len(e.adopter.planned) != n {
		t.Error("a bad form of specials made a plan")
	}
}

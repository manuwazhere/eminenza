package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// overAndWhole makes the shape of Sex and the City: a show
// over on TMDB with six seasons, the 3rd to the 6th asked for, every one
// with its pack sent and imported, completed by the rule of the scheduler.
func (e *env) overAndWhole() store.Request {
	e.t.Helper()
	ctx := context.Background()
	var ss []tmdb.SeasonSummary
	for n := 1; n <= 6; n++ {
		ss = append(ss, tmdb.SeasonSummary{Number: n, Name: fmt.Sprintf("Stagione %d", n), EpisodeCount: 2, AirDate: time.Date(1997+n, 6, 1, 0, 0, 0, 0, time.UTC)})
	}
	e.tmdb.shows[105] = tmdb.Show{Details: tmdb.Details{ID: 105, Title: "Sex and the City", OriginalTitle: "Sex and the City", Year: 1998}, EpisodeRuntime: 30, Status: "Ended", Seasons: ss}
	var items []store.Item
	for n := 3; n <= 6; n++ {
		items = append(items, store.Item{Season: n})
	}
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 105, Title: "Sex and the City", Year: 1998}, items)
	if err != nil {
		e.t.Fatal(err)
	}
	for n := 3; n <= 6; n++ {
		air := time.Date(1997+n, 6, 1, 0, 0, 0, 0, time.UTC)
		eps := []store.Episode{{RequestID: r.ID, Season: n, Episode: 1, AirDate: air}, {RequestID: r.ID, Season: n, Episode: 2, AirDate: air.AddDate(0, 0, 7)}}
		if err := e.st.ReplaceSeason(ctx, r.ID, n, air, eps, e.now); err != nil {
			e.t.Fatal(err)
		}
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: fmt.Sprintf("s%d", n), InfoHash: hash40(fmt.Sprintf("s%d", n)), Title: fmt.Sprintf("Sex.and.the.City.S0%d", n), Method: "magnet", Season: n})
		if err != nil {
			e.t.Fatal(err)
		}
		g.State, g.Progress = store.GrabImported, 1
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			e.t.Fatal(err)
		}
		if err := e.st.SetItem(ctx, r.ID, n, 0, store.StateSent, ""); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := e.st.SetMeta(ctx, r.ID, "Ended", time.Time{}, e.now); err != nil {
		e.t.Fatal(err)
	}
	if r, err = e.st.Request(ctx, r.ID); err != nil {
		e.t.Fatal(err)
	}
	if done, err := requests.SettleCompleted(ctx, e.st, nil, r, e.now.Add(-time.Hour)); err != nil || !done {
		e.t.Fatalf("not completed: %v, %v", done, err)
	}
	return r
}

// D53: «Segui le future stagioni» on a show over and whole (Sex and the City)
// leaves it completed: its status says it is followed in case it comes
// back, never «in ricerca»; «Cerca ora» then finds nothing to search,
// which does not contradict the status.
func TestFollowAShowOverAndWholeStaysCompleted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.overAndWhole()
	mustContain(t, e.get("/titolo/tv/105"), "Disponibile")

	// From the button of the form (R20b).
	if res := e.pressInForm(r, "Segui le future stagioni"); res.code != http.StatusSeeOther {
		t.Fatalf("«Segui le future stagioni»: %d, want 303", res.code)
	}
	got, _ := e.st.Request(ctx, r.ID)
	if !got.Followed || got.CompletedAt.IsZero() {
		t.Fatalf("after «Segui le future stagioni»: followed %v, completed at %v; want followed and still completed", got.Followed, got.CompletedAt)
	}
	panel := e.panelOf(r)
	if !strings.Contains(panel, ">Disponibile, seguita nel caso riprenda</p>") || strings.Contains(panel, "in ricerca") {
		t.Errorf("the status of the panel:\n%s", panel)
	}

	close(e.searcher.release)
	w := e.do(http.MethodPost, fmt.Sprintf("/richieste/%d/cerca", r.ID), url.Values{}, htmx)
	mustStatus(t, w, http.StatusOK)
	waitFor(t, func() bool { return !e.srv.jobs.running(r.ID) })
	panel = e.panelOf(r)
	if !strings.Contains(panel, ">Disponibile, seguita nel caso riprenda</p>") || strings.Contains(panel, "in ricerca") || !strings.Contains(panel, "Niente da cercare") {
		t.Errorf("after «Cerca ora», the panel:\n%s", panel)
	}
}

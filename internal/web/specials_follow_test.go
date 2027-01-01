package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// specialsOnly makes the request of specials only of a show of the fake
// TMDB: one special imported, no season.
func (e *env) specialsOnly(id int, title string) store.Request {
	e.t.Helper()
	ctx := context.Background()
	r, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: id, Title: title, Year: 2024}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	eps := []store.Episode{{RequestID: r.ID, Season: 0, Episode: 1, AirDate: e.now.AddDate(-1, 0, 0)}}
	if err := e.st.ReplaceSeason(ctx, r.ID, 0, e.now, eps, e.now); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, r.ID, 0, 1, store.StateSent, ""); err != nil {
		e.t.Fatal(err)
	}
	return r
}

// The panel and the card of a request of specials only say «Solo puntate
// speciali»: nothing is searched for it, whatever the scheduler.
func TestSpecialsOnlyRequestSaysSoloPuntateSpeciali(t *testing.T) {
	e := newEnv(t)
	r := e.specialsOnly(1399, "Serie in corso")
	mustContain(t, e.get("/titolo/tv/1399"), "Solo puntate speciali")
	grid := body(e.get("/richieste"))
	if !strings.Contains(grid, "Solo puntate speciali") || !strings.Contains(grid, `title="Solo puntate speciali">Solo speciali<`) {
		t.Errorf("the card lacks the status:\n%s", grid)
	}
	for _, bad := range []string{"In ricerca", "Ricerca sospesa"} {
		if strings.Contains(grid, bad) || strings.Contains(e.panelOf(r), bad) {
			t.Errorf("a request of specials only says %q", bad)
		}
	}
}

// «Segui le future stagioni» on a request with no season (decision 3 of
// block 1b): sent as the browser sends it, it follows the show for the seasons
// to come only; no season is asked for.
func TestFollowOfASpecialsOnlyRequestIsTheSeasonsToCome(t *testing.T) {
	e := newEnv(t)
	e.overSeason1()
	r := e.specialsOnly(1399, "Serie in corso")
	_, form := e.followFormOf(r)
	if strings.Contains(form, `name="da"`) || !strings.Contains(form, ">Segui le future stagioni</button>") {
		t.Errorf("the form of a request with no season:\n%s", form)
	}
	if w := e.pressInForm(r, "Segui le future stagioni"); w.code != http.StatusSeeOther {
		t.Fatalf("status = %d: %s", w.code, w.body)
	}
	assertFollowedOnly(t, e, r)
}

func assertFollowedOnly(t *testing.T, e *env, r store.Request) {
	t.Helper()
	ctx := context.Background()
	got, err := e.st.Request(ctx, r.ID)
	if err != nil || !got.Followed {
		t.Fatalf("request = %+v, %v, want followed", got, err)
	}
	items, _ := e.st.Items(ctx, r.ID)
	var keys []string
	for _, it := range items {
		keys = append(keys, fmt.Sprintf("%d/%d", it.Season, it.Episode))
	}
	if !slices.Equal(keys, []string{"0/1"}) {
		t.Errorf("items = %v, want the special as it was and no season", keys)
	}
}

// The button of a show, pressed (its address written by hand) on a request
// with no season, follows the seasons to come too, not a follow of nothing.
func TestHandWrittenFollowOfASpecialsOnlyRequest(t *testing.T) {
	e := newEnv(t)
	e.overSeason1()
	r := e.specialsOnly(1399, "Serie in corso")
	mustStatus(t, e.post("/titolo/tv/1399/segui", url.Values{}), http.StatusSeeOther)
	assertFollowedOnly(t, e, r)
}

// For a show that is over the page offers the button too, in case it comes
// back; with a season chosen it is a follow as any other.
func TestFollowOfASpecialsOnlyRequestOfAnEndedShow(t *testing.T) {
	e := newEnv(t)
	r := e.specialsOnly(87108, "Chernobyl")
	_, form := e.followFormOf(r)
	if !strings.Contains(form, ">Segui le future stagioni</button>") || strings.Contains(form, `name="da"`) {
		t.Errorf("form of an ended show with no season:\n%s", form)
	}
	w := e.post("/titolo/tv/87108/segui", url.Values{})
	mustStatus(t, w, http.StatusSeeOther)
	got, _ := e.st.Request(context.Background(), r.ID)
	if !got.Followed {
		t.Errorf("request = %+v, want it followed", got)
	}
	mustStatus(t, e.post("/titolo/tv/87108/richiedi", url.Values{"stagione": {"1"}}), http.StatusSeeOther)
	if got, _ := e.st.Request(context.Background(), r.ID); !got.Followed {
		t.Errorf("request = %+v, want followed", got)
	}
}

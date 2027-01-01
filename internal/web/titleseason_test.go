package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A torrent for a season that the request of a title does not have: the
// season is added only by the confirmation, with the grab.

func seasonsOfRequest(t *testing.T, e *env, id int64) []int {
	t.Helper()
	items, err := e.st.Items(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, it := range items {
		if it.Episode == 0 {
			out = append(out, it.Season)
		}
	}
	return out
}

// seasonPlan opens the form of the title while it has no request, then the
// request is made (season 1) from another page, and the form is sent for
// season 2 as the browser sends it: the address of the form is the one of the
// title, which now has a request. It returns the form of the confirmation.
func seasonPlan(t *testing.T) (*env, store.Request, string, url.Values, *cancelClient) {
	t.Helper()
	return seasonPlanWith(t, url.Values{"tipo": {"stagione"}, "stagione": {"2"}})
}

// seasonPlanWith is seasonPlan with the fields of the form given: the
// default of the form reached from the orphans is "tipo=nome", where the
// season is read from the name of the torrent.
func seasonPlanWith(t *testing.T, fields url.Values) (*env, store.Request, string, url.Values, *cancelClient) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash40("b"), "Chernobyl.S02.ITA.1080p-GRP", download.StateActive, .2)
	e := realTitleEnv(t, client)
	page := body(e.get("/titolo/tv/87108/torrent"))
	action := torrentFormOf(t, page)
	mustContain(t, e.get("/titolo/tv/87108/torrent"), `name="tipo" value="stagione"`)
	r := e.addShow()
	fields.Set("hash", hash40("b"))
	w := e.post(action, fields)
	mustStatus(t, w, http.StatusOK)
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustContain(t, w, "Verrà aggiunta la stagione 2 a", "Chernobyl (2019)")
	return e, r, confirm, form, client
}

func TestPlanOfASeasonToAddChangesNothingUntilConfirmed(t *testing.T) {
	e, r, _, _, _ := seasonPlan(t)
	// The plan is shown, and dropped: the request has what it had.
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v after the plan, want [1]", got)
	}
	mustStatus(t, e.get("/titolo/tv/87108"), http.StatusOK)
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v after cancelling, want [1]", got)
	}
	if sc, _ := e.st.Schedules(context.Background(), r.ID); len(sc) != 0 {
		t.Errorf("schedules = %+v, want none", sc)
	}
	if it := itemOf(t, e, r.ID, 1); it.State != store.StateRequested {
		t.Errorf("season 1 = %+v", it)
	}
}

func itemOf(t *testing.T, e *env, id int64, season int) store.Item {
	t.Helper()
	items, _ := e.st.Items(context.Background(), id)
	for _, it := range items {
		if it.Season == season && it.Episode == 0 {
			return it
		}
	}
	return store.Item{}
}

func TestConfirmationAddsTheSeasonAndLinksTheTorrent(t *testing.T) {
	e, r, confirm, form, _ := seasonPlan(t)
	ctx := context.Background()
	w := e.post(confirm, form)
	mustStatus(t, w, http.StatusOK)
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("seasons = %v, want [1 2]", got)
	}
	gs, _ := e.st.Grabs(ctx, r.ID)
	if len(gs) != 1 || gs[0].Season != 2 || gs[0].InfoHash != hash40("b") {
		t.Errorf("grabs = %+v, want the torrent linked to season 2", gs)
	}
	if it := itemOf(t, e, r.ID, 2); it.State != store.StateSent {
		t.Errorf("season 2 = %+v, want sent", it)
	}
	if requestCount(t, e.st) != 1 {
		t.Errorf("%d requests", requestCount(t, e.st))
	}
}

func TestSeasonAlreadyInTheRequestSaysNothingToAdd(t *testing.T) {
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash40("b"), "Chernobyl.S01.ITA.1080p-GRP", download.StateActive, .2)
	e := realTitleEnv(t, client)
	action := torrentFormOf(t, body(e.get("/titolo/tv/87108/torrent")))
	r := e.addShow()
	w := e.post(action, url.Values{"hash": {hash40("b")}, "tipo": {"stagione"}, "stagione": {"1"}})
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "Verrà aggiunta la stagione")
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1}) {
		t.Errorf("seasons = %v, want [1]", got)
	}
	if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 1 || gs[0].Season != 1 {
		t.Errorf("grabs = %+v", gs)
	}
}

func TestSeasonToAddThatChangedAfterThePlanIsRefused(t *testing.T) {
	t.Run("season added by others", func(t *testing.T) {
		e, r, confirm, form, _ := seasonPlan(t)
		if err := e.st.SetItem(context.Background(), r.ID, 2, 0, store.StateRequested, ""); err != nil {
			t.Fatal(err)
		}
		w := e.post(confirm, form)
		mustStatus(t, w, http.StatusConflict)
		mustContain(t, w, "la situazione è cambiata")
		if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 0 {
			t.Errorf("grabs = %+v, want none", gs)
		}
		if it := itemOf(t, e, r.ID, 2); it.State != store.StateRequested {
			t.Errorf("season 2 = %+v, want as the others made it", it)
		}
		// A new plan from the form of the title (now the form of the request)
		// is the plain one: the season is there.
		action2 := torrentFormOf(t, body(e.get("/titolo/tv/87108/torrent")))
		w = e.post(action2, url.Values{"hash": {hash40("b")}, "tipo": {"stagione"}, "stagione": {"2"}})
		mustStatus(t, w, http.StatusOK)
		mustNotContain(t, w, "Verrà aggiunta la stagione")
	})
	t.Run("request deleted", func(t *testing.T) {
		e, r, confirm, form, _ := seasonPlan(t)
		if err := e.st.DeleteRequest(context.Background(), r.ID); err != nil {
			t.Fatal(err)
		}
		w := e.post(confirm, form)
		mustStatus(t, w, http.StatusConflict)
		mustContain(t, w, "la situazione è cambiata")
		if requestCount(t, e.st) != 0 {
			t.Errorf("%d requests, want none", requestCount(t, e.st))
		}
	})
}

// With "tipo=nome" the season is read from the name of the torrent: a season
// the request does not have is added by the confirmation, as for the others.
func TestSeasonOfTheNameNotInTheRequestIsAddedOnlyByTheConfirmation(t *testing.T) {
	nome := url.Values{"tipo": {"nome"}}
	t.Run("plan dropped", func(t *testing.T) {
		e, r, _, _, _ := seasonPlanWith(t, url.Values{"tipo": {"nome"}})
		if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1}) {
			t.Errorf("seasons = %v after the plan, want [1]", got)
		}
		if it := itemOf(t, e, r.ID, 1); it.State != store.StateRequested {
			t.Errorf("season 1 = %+v", it)
		}
		if sc, _ := e.st.Schedules(context.Background(), r.ID); len(sc) != 0 {
			t.Errorf("schedules = %+v, want none", sc)
		}
	})
	t.Run("confirmed", func(t *testing.T) {
		e, r, confirm, form, _ := seasonPlanWith(t, nome)
		mustStatus(t, e.post(confirm, form), http.StatusOK)
		if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("seasons = %v, want [1 2]", got)
		}
		gs, _ := e.st.Grabs(context.Background(), r.ID)
		if len(gs) != 1 || gs[0].Season != 2 || gs[0].InfoHash != hash40("b") {
			t.Errorf("grabs = %+v, want the torrent linked to season 2", gs)
		}
		if requestCount(t, e.st) != 1 {
			t.Errorf("%d requests", requestCount(t, e.st))
		}
	})
	t.Run("request changed after the plan", func(t *testing.T) {
		e, r, confirm, form, _ := seasonPlanWith(t, nome)
		if err := e.st.SetItem(context.Background(), r.ID, 2, 0, store.StateRequested, ""); err != nil {
			t.Fatal(err)
		}
		w := e.post(confirm, form)
		mustStatus(t, w, http.StatusConflict)
		mustContain(t, w, "la situazione è cambiata")
		if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 0 {
			t.Errorf("grabs = %+v, want none", gs)
		}
	})
}

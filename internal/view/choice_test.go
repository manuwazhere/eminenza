package view

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

type key = requests.ItemKey

// The words of what there is to choose, singular and plural.
func TestTheWordsOfWhatThereIsToChoose(t *testing.T) {
	c := func(found, fit int) requests.Choice { return requests.Choice{Found: found, Fit: fit} }
	for _, x := range []struct {
		items map[key]requests.Choice
		want  string
		at    key
	}{
		{map[key]requests.Choice{{}: c(14, 6)}, "14 release trovate, 6 adatte", key{}},
		{map[key]requests.Choice{{}: c(1, 1)}, "1 release trovata, 1 adatta", key{}},
		{map[key]requests.Choice{{Season: 2, Episode: 3}: c(4, 1), {Season: 1}: c(3, 2)}, "2 voci: 7 release trovate, 3 adatte", key{Season: 1}},
	} {
		if g := ToChooseOf(x.items); g == nil || g.Text != x.want || (key{Season: g.Season, Episode: g.Episode}) != x.at {
			t.Errorf("%+v, want %q at %v", g, x.want, x.at)
		}
	}
	if ToChooseOf(nil) != nil {
		t.Error("something to choose from nothing")
	}
	m := map[key]requests.Choice{{Season: 1}: c(3, 2), {Season: 1, Episode: 4}: c(9, 9), {Season: 2, Episode: 3}: c(4, 1), {Season: 2, Episode: 5}: c(1, 1), {Season: 3, Episode: 1}: c(1, 1)}
	for season, want := range map[int]string{1: "3 release trovate, 2 adatte", 2: "2 puntate da scegliere", 3: "1 release trovata, 1 adatta"} {
		if g := ToChooseOfSeason(m, season); g == nil || g.Text != want {
			t.Errorf("season %d: %+v, want %q", season, g, want)
		}
	}
	if len(m) != 5 {
		t.Error("the map of the row was changed")
	}
}

// The menu: the value in force is chosen, and the line under it says what
// happens in both ways once the title has its request.
func TestTheMenuOfTheChoice(t *testing.T) {
	for _, byHand := range []bool{false, true} {
		for _, o := range ChoiceOptions(byHand, true) {
			if o.Chosen != ((o.Value == config.ChoiceManual) == byHand) || o.Note == "" {
				t.Errorf("by hand %v: %+v", byHand, o)
			}
		}
	}
	if o := ChoiceOptions(false, false); o[0].Note != "" || o[0].Ask != "Richiedi" || o[1].Ask != "Cerca e scegli" {
		t.Errorf("before the request: %+v", o)
	}
}

// The status: «Da scegliere» instead of «Nessuna release», after what happens
// now and what went wrong; never for a title of the program.
func TestTheStatusOfATitleToChoose(t *testing.T) {
	row := Row{Request: store.Request{Kind: "tv", ByHand: true}, Items: []store.Item{{Season: 1, State: store.StateNotFound}}, ToChoose: map[key]requests.Choice{{Season: 1}: {Found: 3, Fit: 1}}}
	in := PanelIn{Row: row, SchedulerOn: true}
	if st := PanelState(in); st.Text != "Da scegliere" || st.Label != "Da scegliere" || st.Key != BadgeToChoose {
		t.Errorf("%+v", st)
	}
	in.Searching = true
	if st := PanelState(in); st.Key != BadgeSearching {
		t.Errorf("while it searches: %+v", st)
	}
	in.Searching = false
	in.Row.Grabs = []store.Grab{{State: store.GrabImported}}
	if st := PanelState(in); st.Text != "Parziale, da scegliere" || st.Label != "Da scegliere" {
		t.Errorf("partly in the library: %+v", st)
	}
	in.Row.Grabs = []store.Grab{{State: store.GrabStalled}}
	if st := PanelState(in); st.Key != BadgeBlocked {
		t.Errorf("blocked: %+v", st)
	}
	in.Row.Grabs, in.Row.ToChoose = nil, nil
	if st := PanelState(in); st.Key != BadgeNotFound {
		t.Errorf("nothing to choose: %+v", st)
	}
}

// The list reads the saved searches only of the titles by hand, with the maximum
// of the settings, and such a title is not among the problems.
func TestTheListOfTitlesToChoose(t *testing.T) {
	ctx, st := context.Background(), storetest.Open(t)
	defer st.Close()
	for i, byHand := range []bool{false, true} {
		r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: i + 1, Title: fmt.Sprint("Film ", i), ByHand: byHand}, []store.Item{{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.ReplaceFound(ctx, r.ID, 0, 0, []store.FoundRelease{{ReleaseID: "a", Title: "A.2160p", Quality: "WEBDL-2160p", Status: store.FoundAccepted, FoundAt: time.Now()}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetItem(ctx, r.ID, 0, 0, store.StateNotFound, ""); err != nil {
			t.Fatal(err)
		}
	}
	asked := 0
	load := func(most int) map[int]Row {
		l, err := LoadList(ctx, st, func(context.Context, []store.Grab) Live { return Live{} }, nil, true, func(context.Context, bool) (int, error) { asked++; return most, nil })
		if err != nil {
			t.Fatal(err)
		}
		by := map[int]Row{}
		for _, r := range l.Rows {
			by[r.Request.TMDBID] = r
		}
		return by
	}
	by := load(2160)
	if r := by[2]; r.Badge.Key != BadgeToChoose || r.Group() != GroupRunning || !strings.Contains(r.Search, "da scegliere") {
		t.Errorf("by hand: %+v, %s", r.Badge, r.Search)
	}
	if r := by[1]; r.Badge.Key != BadgeNotFound || r.ToChoose != nil || r.Group() != GroupProblem {
		t.Errorf("automatic: %+v", r.Badge)
	}
	if asked != 1 {
		t.Errorf("the maximum asked %d times, want 1: the automatic title costs nothing", asked)
	}
	if r := load(1080)[2]; r.Badge.Key != BadgeNotFound {
		t.Errorf("above the maximum of the settings: %+v", r.Badge)
	}
}

package view

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A pack on its way whose files say which episodes it has is in download for those: the
// others are searched, in the table and in the list of the season (message 608, 3.15).
func TestThePackInDownloadHasItsEpisodes(t *testing.T) {
	var eps []store.Episode
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	for e := 1; e <= 6; e++ {
		eps = append(eps, store.Episode{Season: 1, Episode: e, AirDate: now.AddDate(0, 0, -30)})
	}
	items := []store.Item{{Season: 1, State: store.StatePartial}, {Season: 1, Episode: 5, State: store.StateRequested}, {Season: 1, Episode: 6, State: store.StateRequested}}
	for _, c := range []struct {
		gives []int
		want  string
		down  int
	}{{[]int{1, 2, 3, 4}, "4 di 6 in download", 4}, {nil, "6 di 6 in download", 6}} {
		grabs := []store.Grab{{ID: 1, Season: 1, Title: "Serie S01", State: store.GrabDownloading, Gives: c.gives}}
		if got := SeasonRows(eps, items, nil, grabs)[0].Episodes(); got != c.want {
			t.Errorf("gives %v: %q, want %q", c.gives, got, c.want)
		}
		down := 0
		for _, l := range SeasonEpisodes(1, eps, nil, nil, grabs, now) {
			if l.State == EpisodeInDownload {
				down++
			}
		}
		if down != c.down {
			t.Errorf("gives %v: %d episodes in download, want %d", c.gives, down, c.down)
		}
	}
}

// What the plan says of the episodes that nobody has and are not missing, and of a pack
// of which one is taken (message 608, 3.4 and 3.10).
func TestThePlanSaysWhatIsNotThere(t *testing.T) {
	for _, c := range []struct {
		in   requests.PlanInside
		want string
	}{
		{requests.PlanInside{Known: true, Episodes: []int{1, 2, 3, 4, 5, 6}, Asked: true, Gives: []int{1, 2, 3, 4, 5, 6}, Takes: []int{2}},
			"Nei file: le puntate 1-6|si prende solo la puntata 2|ti mancano tutte"},
		{requests.PlanInside{Known: true, Episodes: []int{3}, Asked: true, NoDate: []int{3}, Lacks: []int{1, 2}},
			"Nei file: la puntata 3|non hai la puntata 3: TMDB non ha la data di uscita|non ha le puntate 1-2, che ti mancano"},
		{requests.PlanInside{Known: true, Episodes: []int{3, 4}, NotOut: []int{3, 4}},
			"Nei file: le puntate 3-4|non hai le puntate 3-4: per TMDB non sono ancora uscite"},
		{requests.PlanInside{Known: true, Episodes: []int{1, 2, 3}, Asked: true, NotOut: []int{3}},
			"Nei file: le puntate 1-3|non hai la puntata 3: per TMDB non è ancora uscita|le altre le hai già, o sono in arrivo"},
		{requests.PlanInside{Known: true, Episodes: []int{1, 2, 3}, Asked: true, Gives: []int{2}, NotAsked: []int{3}},
			"Nei file: le puntate 1-3|di queste ti manca la puntata 2|non hai la puntata 3, che non è fra quelle richieste"},
	} {
		s := insideSection(c.in)
		if got := strings.Join(append([]string{s.Title}, s.Lines...), "|"); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}

// A video with no number is in the list of those left in the torrent (message 608, 3.12).
func TestThePlanNamesAVideoWithNoNumber(t *testing.T) {
	plan := requests.FailedPlan{Action: requests.FailedTitles, Match: &requests.MatchPlan{
		Unnumbered: []string{"Serie/Serie - Il finale.mkv"}, Plan: absolute.Plan{Best: absolute.Result{}}}}
	for _, s := range titleSections(plan) {
		if strings.HasPrefix(s.Title, "Non si sa che puntata") && strings.Join(s.Lines, "|") == "Serie - Il finale.mkv" {
			return
		}
	}
	t.Error("the video is not named")
}

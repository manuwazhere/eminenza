package view

import (
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The plan of «Importa secondo i titoli» shows apart the files put where the
// others leave a place, and those left out (message 560, 2); the page before it
// says how many they are, and recommends another release when it cannot be done.
func TestThePlanByTheTitles(t *testing.T) {
	row := func(name string, e int, title string, st absolute.Status) absolute.Row {
		return absolute.Row{File: absolute.File{Path: "Serie/" + name}, Season: 1, First: e, Last: e, Titles: []string{title}, Status: st}
	}
	plan := requests.FailedPlan{Request: store.Request{ID: 1, Kind: "tv", Title: "Serie"}, Grab: store.Grab{ID: 2, Season: 1}, Action: requests.FailedTitles,
		Match: &requests.MatchPlan{Files: 3, Unknown: []string{"Serie/S01E09.mkv"}, Plan: absolute.Plan{Best: absolute.Result{Order: "secondo i titoli", Rows: []absolute.Row{
			row("S01E01 - Il pilota.mkv", 1, "Il pilota", absolute.OK), row("S01E03 - Le nozze.mkv", 2, "Le nozze", absolute.Mismatch), row("S01E04.mkv", 3, "", absolute.NoTitle)}}}}}
	var got []string
	for _, s := range FailedPlanText(plan).Sections {
		got = append(got, s.Title+": "+strings.Join(s.Lines, "|"))
	}
	text := strings.Join(got, "\n")
	for _, want := range []string{
		"Vanno alla puntata del titolo, non a quella del numero:: S01E03 - Le nozze.mkv → S01E02 «Le nozze»\n",
		"Da controllare: senza titolo, messi dove li lasciano gli altri: S01E04.mkv → S01E03\n",
		"Non si sa che puntata sono: restano nel torrent: S01E09.mkv\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan lacks %q:\n%s", want, text)
		}
	}
	ch := requests.FailedChoices{Titles: &plan, Choices: []requests.FailedChoice{{Action: requests.FailedTitles}, {Action: requests.FailedNumbers}, {Action: requests.FailedDiscard}}}
	ways := ResolveWays(ch)
	if !ways[0].Recommended || ways[0].Action != requests.FailedTitles || ways[0].Lines[len(ways[0].Lines)-1] != "2 file non hanno un titolo che dica la puntata: guarda il piano" {
		t.Errorf("the first way %+v", ways[0])
	}
	ch.Choices[0].Unavailable, ch.Choices[0].Cause = "la S01E06 c'è già", requests.CauseThere
	if ways = ResolveWays(ch); !ways[0].Recommended || ways[0].Action != requests.FailedDiscard {
		t.Errorf("with the episode there already the first way is %+v", ways[0])
	}
	// For another reason nothing is recommended, and the text alone is no reason.
	ch.Choices[0].Cause = ""
	if ways = ResolveWays(ch); slices.ContainsFunc(ways, func(w ResolveWay) bool { return w.Recommended }) || ways[0].Action != requests.FailedTitles {
		t.Errorf("for a reason that advises nothing the ways are %+v", ways)
	}
}

// The files that keep their number because no title says their episode are to be
// checked too, and counted (review 571, 3.8).
func TestThePlanByTheTitlesTellsTheNumbersKept(t *testing.T) {
	row := func(name string, e int, st absolute.Status) absolute.Row {
		return absolute.Row{File: absolute.File{Path: "Serie/" + name}, Season: 1, First: e, Last: e, Titles: []string{""}, Status: st}
	}
	plan := requests.FailedPlan{Request: store.Request{ID: 1, Kind: "tv", Title: "Serie"}, Grab: store.Grab{ID: 2, Season: 1}, Action: requests.FailedTitles,
		Match: &requests.MatchPlan{Files: 3, Plan: absolute.Plan{Best: absolute.Result{Rows: []absolute.Row{
			row("S01E02 - Il pilota.mkv", 1, absolute.Mismatch), row("S01E03 - Visita.mkv", 3, absolute.Unsaid), row("S01E04 - Posta.mkv", 4, absolute.Unsaid)}}}}}
	i := slices.IndexFunc(FailedPlanText(plan).Sections, func(s Section) bool {
		return s.Title == "Da controllare: il titolo non dice la puntata, tengono il numero" && strings.Join(s.Lines, "|") == "S01E03 - Visita.mkv → S01E03|S01E04 - Posta.mkv → S01E04"
	})
	if i < 0 {
		t.Errorf("the plan does not tell them: %+v", FailedPlanText(plan).Sections)
	}
	ways := ResolveWays(requests.FailedChoices{Titles: &plan, Choices: []requests.FailedChoice{{Action: requests.FailedTitles}}})
	if got := ways[0].Lines[len(ways[0].Lines)-1]; got != "2 file non hanno un titolo che dica la puntata: guarda il piano" {
		t.Errorf("the page before it says %q", got)
	}
}

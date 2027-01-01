package view

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func matchPlan(rows ...absolute.Row) requests.FailedPlan {
	return requests.FailedPlan{Request: store.Request{ID: 96, Kind: "tv", Title: "DuckTales", Year: 1987}, Grab: store.Grab{ID: 37, Season: 1, Title: "DuckTales S01-04e001-100", Note: "import non riuscito"},
		Action: requests.FailedMatch, Match: &requests.MatchPlan{Files: len(rows), Plan: absolute.Plan{Best: absolute.Result{Order: "Stagioni", Rows: rows, Fits: true}}}}
}

// The plan of «Abbina con TMDB»: the rows to check first, then every file by
// season; the joined file as E51-E52 with both titles.
func TestMatchPlanText(t *testing.T) {
	plan := matchPlan(
		absolute.Row{File: absolute.File{Path: "DVD1/DuckTales 013 - Tutt'altro.mp4", Number: 13}, Season: 1, First: 13, Last: 13, Titles: []string{"Il mistero del fantasma"}, Status: absolute.Mismatch},
		absolute.Row{File: absolute.File{Path: "DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4", Number: 51}, Season: 1, First: 51, Last: 52, Titles: []string{"Lo specchio magico", "I Bassotti in fuorigioco"}, Status: absolute.OK},
		absolute.Row{File: absolute.File{Path: "DVD2/DuckTales 066 - Il tempo è denaro.mp4", Number: 66}, Season: 2, First: 1, Last: 1, Titles: []string{"Il tempo è denaro"}, Status: absolute.OK},
	)
	pt := FailedPlanText(plan)
	var titles []string
	var check, all Section
	for _, s := range pt.Sections {
		titles = append(titles, s.Title)
		switch s.Title {
		case "Da controllare:":
			check = s
		case "L'abbinamento:":
			all = s
		}
	}
	if len(check.Lines) != 1 || check.Lines[0] != "DuckTales 013 - Tutt'altro.mp4 → S01E13 «Il mistero del fantasma» (titolo diverso)" {
		t.Errorf("to check = %q (sections %q)", check.Lines, titles)
	}
	if len(all.Groups) != 2 || all.Groups[0].Summary != "Stagione 1: 2 file" || all.Groups[1].Summary != "Stagione 2: 1 file" {
		t.Fatalf("groups = %+v", all.Groups)
	}
	if got := all.Groups[0].Lines[1]; got != "DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4 → S01E51-E52 «Lo specchio magico», «I Bassotti in fuorigioco»" {
		t.Errorf("joined row = %q", got)
	}
	if b, danger := FailedButton(plan); b != "Conferma l'abbinamento" || danger {
		t.Errorf("button = %q %v", b, danger)
	}
	if FailedActionLabel(requests.FailedMatch) != "Riconosci le puntate con TMDB" || FailedTitle(requests.FailedMatch) != "Riconoscere le puntate con TMDB" {
		t.Error("labels")
	}

	// A file left with no episode: nothing to confirm.
	plan = matchPlan(absolute.Row{File: absolute.File{Path: "DuckTales 101 - Extra.mp4", Number: 101}, Status: absolute.Missing})
	plan.Problem = "il numero dei file non torna con le puntate di TMDB"
	if b, _ := FailedButton(plan); b != "" {
		t.Errorf("button = %q, want none", b)
	}
	text := ""
	for _, s := range FailedPlanText(plan).Sections {
		text += s.Title + "\n" + strings.Join(s.Lines, "\n") + "\n"
	}
	if !strings.Contains(text, "Non si può abbinare: il numero dei file non torna") || !strings.Contains(text, "DuckTales 101 - Extra.mp4: nessuna puntata di TMDB rimasta") {
		t.Errorf("text = %s", text)
	}
}

// A part says which episodes it does not have, not that the number of the files
// does not fit (message 554, 3).
func TestThePlanOfAPartSaysWhatItLacks(t *testing.T) {
	t.Parallel()
	plan := matchPlan(absolute.Row{File: absolute.File{Path: "01 - Il pilota.mkv", Number: 1, Title: "Il pilota"}, Season: 1, First: 1, Last: 1, Titles: []string{"Il pilota"}, Status: absolute.OK},
		absolute.Row{File: absolute.File{Path: "02.mkv", Number: 2}, Season: 1, First: 2, Last: 2, Titles: []string{"La fuga"}, Status: absolute.NoTitle})
	plan.Match.Plan.Auto, plan.Match.Plan.Part, plan.Match.Plan.Best.Fits, plan.Match.Plan.Best.Leftover = true, true, false, 5
	plan.Match.Lacks = []requests.SeasonLack{{Season: 1, Episodes: []int{3, 4, 5, 8}}, {Season: 2, Episodes: []int{1}}}
	text := ""
	for _, s := range FailedPlanText(plan).Sections {
		text += s.Title + "\n" + strings.Join(s.Lines, "\n") + "\n"
	}
	for _, want := range []string{"2 file, abbinati alle puntate di TMDB: sono solo una parte. I numeri tornano, e nessun titolo dice altro.",
		"Le puntate che mancano, e che si continuano a cercare:\nStagione 1: 3–5 e 8\nStagione 2: 1\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in %s", want, text)
		}
	}
	for _, not := range []string{"non torna con", "restano senza file", "Da controllare"} {
		if strings.Contains(text, not) {
			t.Errorf("%q is in %s", not, text)
		}
	}
	if b, _ := FailedButton(plan); b != "Conferma l'abbinamento" {
		t.Errorf("button = %q", b)
	}
}

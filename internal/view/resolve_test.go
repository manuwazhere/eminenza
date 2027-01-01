package view

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The labels and the lines of «Risolvi…» come from the plans (message 403,
// step 3): one case for each row of the table approved by the user, plus
// the season with another download and the one linked at the next round.
func TestResolveWaysFromThePlans(t *testing.T) {
	pack := func(numbers []int, add ...int) *requests.SeriesPlan {
		sp := &requests.SeriesPlan{}
		for _, n := range numbers {
			sp.Seasons = append(sp.Seasons, requests.SeriesSeason{Number: n, Add: slices.Contains(add, n)})
		}
		return sp
	}
	s1to4 := []int{1, 2, 3, 4}
	tests := []struct {
		name       string
		scope      requests.ImportScope
		series     *requests.SeriesPlan
		importing  string
		lines      []string
		seriesWay  string // "" when not offered
		seriesLine string
	}{
		{"S1 on S01-S04", requests.ImportScope{Seasons: []int{1}, Outside: []int{2, 3, 4}, Complete: true}, pack(s1to4, 2, 3, 4),
			"Importa solo la stagione 1", nil,
			"Prendi la serie completa", "nel torrent ci sono tutte le puntate della serie (S01-S04, 100 file): aggiunge le stagioni 2, 3 e 4 alla richiesta"},
		{"S1, S2 on S01-S04", requests.ImportScope{Seasons: []int{1, 2}, Outside: []int{3, 4}, Complete: true}, pack(s1to4, 3, 4),
			"Importa solo le stagioni 1 e 2", nil,
			"Prendi la serie completa", "nel torrent ci sono tutte le puntate della serie (S01-S04, 100 file): aggiunge le stagioni 3 e 4 alla richiesta"},
		{"S1, S3 on S01-S04", requests.ImportScope{Seasons: []int{1, 3}, Outside: []int{2, 4}, Complete: true}, pack(s1to4, 2, 4),
			"Importa solo le stagioni 1 e 3", nil,
			"Prendi la serie completa", "nel torrent ci sono tutte le puntate della serie (S01-S04, 100 file): aggiunge le stagioni 2 e 4 alla richiesta"},
		{"S1, S2, S5 on S01-S04", requests.ImportScope{Seasons: []int{1, 2}, Missing: []int{5}, Outside: []int{3, 4}}, pack(s1to4, 3, 4),
			"Importa solo le stagioni 1 e 2", []string{"la 5 non è nel torrent: si cerca a parte"},
			"Prendi anche le stagioni 3 e 4 (tutto il torrent)", "nel torrent ci sono le stagioni S01-S04 (100 file), non tutta la serie: aggiunge le stagioni 3 e 4 alla richiesta"},
		{"S1 on S01-S02 of four", requests.ImportScope{Seasons: []int{1}, Outside: []int{2}}, pack([]int{1, 2}, 2),
			"Importa solo la stagione 1", nil,
			"Prendi anche la stagione 2 (tutto il torrent)", "nel torrent ci sono le stagioni S01-S02 (100 file), non tutta la serie: aggiunge la stagione 2 alla richiesta"},
		{"S1-S4 on S01-S04", requests.ImportScope{Seasons: s1to4, Complete: true}, nil,
			"Importa le stagioni 1-4", nil, "", ""},
		{"S2 with another download", requests.ImportScope{Seasons: []int{1}, Covered: []requests.SeriesSeason{{Number: 2, Covered: "«altra» (in download)", Busy: true}},
			Outside: []int{3, 4}, Complete: true}, pack(s1to4, 3, 4),
			"Importa solo la stagione 1", []string{"la 2 ha già un altro download"},
			"Prendi la serie completa", "nel torrent ci sono tutte le puntate della serie (S01-S04, 100 file): aggiunge le stagioni 3 e 4 alla richiesta"},
		{"S2 and S3 asked, not linked yet", requests.ImportScope{Seasons: []int{1}, Pending: []int{2, 3}, Outside: []int{4}, Complete: true}, pack(s1to4, 4),
			"Importa solo la stagione 1", []string{"la 2 e la 3 sono nel torrent: si collegano al prossimo giro"},
			"Prendi la serie completa", "nel torrent ci sono tutte le puntate della serie (S01-S04, 100 file): aggiunge la stagione 4 alla richiesta"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ch := requests.FailedChoices{Scope: tc.scope, Match: &requests.FailedPlan{Match: &requests.MatchPlan{Files: 100}}}
			ch.Choices = []requests.FailedChoice{{Action: requests.FailedRetry}}
			if tc.series != nil {
				tc.series.Complete = tc.scope.Complete
				ch.Series = &requests.FailedPlan{Series: tc.series}
				ch.Choices = append(ch.Choices, requests.FailedChoice{Action: requests.FailedSeries})
			}
			ch.Choices = append(ch.Choices, requests.FailedChoice{Action: requests.FailedMatch})
			ways := ResolveWays(ch)
			var match, series *ResolveWay
			for i := range ways {
				switch ways[i].Action {
				case requests.FailedMatch:
					match = &ways[i]
				case requests.FailedSeries:
					series = &ways[i]
				}
			}
			wantLines := append([]string{"i file numerati 001-100 vengono riconosciuti dai titoli delle puntate su TMDB"}, tc.lines...)
			if match.Label != tc.importing || !slices.Equal(match.Lines, wantLines) {
				t.Errorf("import: %q %q; want %q %q", match.Label, match.Lines, tc.importing, wantLines)
			}
			switch {
			case tc.seriesWay == "" && series != nil:
				t.Errorf("series offered: %+v", series)
			case tc.seriesWay != "" && (series == nil || series.Label != tc.seriesWay || !slices.Equal(series.Lines, []string{tc.seriesLine})):
				t.Errorf("series: %+v; want %q %q", series, tc.seriesWay, tc.seriesLine)
			}
			if tc.series != nil {
				if b, _ := FailedButton(requests.FailedPlan{Action: requests.FailedSeries, Series: tc.series}); b != tc.seriesWay {
					t.Errorf("confirmation of the series = %q, want %q", b, tc.seriesWay)
				}
			}
		})
	}
}

// The other ways out have their line «quando conviene»; an unavailable
// matching keeps its plain label.
func TestResolveWaysOthers(t *testing.T) {
	ch := requests.FailedChoices{Choices: []requests.FailedChoice{{Action: requests.FailedRetry}, {Action: requests.FailedMatch, Unavailable: "no"},
		{Action: requests.FailedAsIs}, {Action: requests.FailedDiscard}}}
	for _, w := range ResolveWays(ch) {
		if len(w.Lines) != 1 || len(w.Lines[0]) < 9 || w.Lines[0][:9] != "Conviene " {
			t.Errorf("%s: lines %q", w.Action, w.Lines)
		}
		if w.Action == requests.FailedMatch && w.Label != "Riconosci le puntate con TMDB" {
			t.Errorf("unavailable matching = %q", w.Label)
		}
		if w.Danger != (w.Action == requests.FailedDiscard) {
			t.Errorf("%s: danger %t", w.Action, w.Danger)
		}
	}
}

// The recommended way (message 403, step 5): first, with its reason, only
// when the matching is automatic; the whole series when the torrent has
// seasons out of the request, «Importa…» when it has none.
func TestResolveWaysRecommended(t *testing.T) {
	auto := func(on bool) *requests.FailedPlan {
		p := &requests.FailedPlan{Match: &requests.MatchPlan{Files: 100}}
		p.Match.Plan.Auto = on
		p.Match.Plan.Best.Rows = append(p.Match.Plan.Best.Rows, absoluteRowOK())
		return p
	}
	choices := []requests.FailedChoice{{Action: requests.FailedRetry}, {Action: requests.FailedSeries}, {Action: requests.FailedMatch}, {Action: requests.FailedDiscard}}
	tests := []struct {
		name    string
		ch      requests.FailedChoices
		first   requests.FailedAction // "" when none is recommended
		whyPart string
	}{
		{"seasons to add, automatic", requests.FailedChoices{Choices: choices, Match: auto(true), Series: matchedSeries(t),
			Scope: requests.ImportScope{Seasons: []int{1}, Outside: []int{2, 3, 4}, Complete: true}}, requests.FailedSeries, "il torrent ha anche la 2, la 3 e la 4"},
		{"nothing to add, automatic", requests.FailedChoices{Choices: []requests.FailedChoice{{Action: requests.FailedRetry}, {Action: requests.FailedMatch}}, Match: auto(true),
			Scope: requests.ImportScope{Seasons: []int{1, 2, 3, 4}, Complete: true}}, requests.FailedMatch, "non ci sono stagioni da aggiungere"},
		{"matching to check", requests.FailedChoices{Choices: choices, Match: auto(false), Series: &requests.FailedPlan{Series: &requests.SeriesPlan{}},
			Scope: requests.ImportScope{Seasons: []int{1}, Outside: []int{2}}}, "", ""},
		{"series greyed", requests.FailedChoices{Choices: []requests.FailedChoice{{Action: requests.FailedSeries, Unavailable: "no"}, {Action: requests.FailedMatch}},
			Match: auto(true), Series: matchedSeries(t), Scope: requests.ImportScope{Seasons: []int{1}, Outside: []int{2}}}, "", ""},
		{"no plan of the matching", requests.FailedChoices{Choices: choices, Scope: requests.ImportScope{Seasons: []int{1}}}, "", ""},
		// K4a: SxxEyy names, stopped for the seasons outside the request.
		{"named pack stopped", requests.FailedChoices{Choices: choices, Grab: store.Grab{Season: 1, Note: stoppedNote}, Series: &requests.FailedPlan{Series: &requests.SeriesPlan{}},
			Scope: requests.ImportScope{Seasons: []int{1}, Outside: []int{2}}}, requests.FailedSeries, "i nomi dei file dicono le puntate e il torrent ha anche la 2"},
		{"named pack not stopped", requests.FailedChoices{Choices: choices, Grab: store.Grab{Season: 1, Note: "import non riuscito: altro"}, Series: &requests.FailedPlan{Series: &requests.SeriesPlan{}},
			Scope: requests.ImportScope{Seasons: []int{1}, Outside: []int{2}}}, "", ""},
	}
	for _, tc := range tests {
		ways := ResolveWays(tc.ch)
		var rec []requests.FailedAction
		for _, w := range ways {
			if w.Recommended {
				rec = append(rec, w.Action)
			}
		}
		switch {
		case tc.first == "" && len(rec) > 0:
			t.Errorf("%s: recommended %v", tc.name, rec)
		case tc.first != "" && (len(rec) != 1 || ways[0].Action != tc.first || !ways[0].Recommended || !strings.Contains(ways[0].Why, tc.whyPart)):
			t.Errorf("%s: ways %+v, want %s first", tc.name, ways, tc.first)
		}
		if len(ways) != len(tc.ch.Choices) {
			t.Errorf("%s: %d ways for %d choices", tc.name, len(ways), len(tc.ch.Choices))
		}
	}
}

// absoluteRowOK is a row of a matching with its episodes.
func absoluteRowOK() absolute.Row {
	return absolute.Row{Season: 1, First: 1, Last: 1, Status: absolute.OK}
}

// matchedSeries is a plan of the whole series that saves its matching.
func matchedSeries(t *testing.T) *requests.FailedPlan {
	t.Helper()
	return &requests.FailedPlan{Series: &requests.SeriesPlan{Matching: &requests.MatchPlan{Files: 100}}}
}

// A plan of the whole series that replaces other downloads (G2-6c): the way
// is open and says which downloads it replaces, and it is never the
// recommended one (message 407), even with an automatic matching and
// seasons to add.
func TestResolveWaysSeriesThatReplaces(t *testing.T) {
	auto := &requests.FailedPlan{Match: &requests.MatchPlan{Files: 100}}
	auto.Match.Plan.Auto = true
	auto.Match.Plan.Best.Rows = append(auto.Match.Plan.Best.Rows, absoluteRowOK())
	sp := &requests.SeriesPlan{Matching: &requests.MatchPlan{Files: 100}, Complete: true,
		Seasons:  []requests.SeriesSeason{{Number: 1, Linked: true}, {Number: 2, Busy: true, Covered: "«S02» (in download)"}, {Number: 3, Add: true}, {Number: 4, Add: true}},
		Replaces: []requests.ReplacePlan{{Grab: store.Grab{ID: 9, Season: 2, Title: "S02", State: store.GrabDownloading}, Remove: true, Note: "torrent tolto"}}}
	choices := []requests.FailedChoice{{Action: requests.FailedRetry}, {Action: requests.FailedSeries}, {Action: requests.FailedMatch}}
	for _, tc := range []struct {
		name    string
		outside []int
		line    string
	}{
		{"seasons to add", []int{3, 4}, "aggiunge le stagioni 3 e 4 alla richiesta e sostituisce l'altro download della stagione 2"},
		{"nothing to add", nil, "sostituisce l'altro download della stagione 2"},
	} {
		ch := requests.FailedChoices{Choices: choices, Match: auto, Series: &requests.FailedPlan{Series: sp},
			Scope: requests.ImportScope{Seasons: []int{1}, Outside: tc.outside, Covered: []requests.SeriesSeason{sp.Seasons[1]}, Complete: true}}
		ways := ResolveWays(ch)
		i := slices.IndexFunc(ways, func(w ResolveWay) bool { return w.Action == requests.FailedSeries })
		if i < 0 || ways[i].Unavailable != "" || ways[i].Recommended || len(ways[i].Lines) != 1 || !strings.HasSuffix(ways[i].Lines[0], tc.line) {
			t.Errorf("%s: series way = %+v", tc.name, ways)
		}
		if tc.outside == nil && (!ways[0].Recommended || ways[0].Action != requests.FailedMatch) {
			t.Errorf("%s: want «Importa…» recommended, ways %+v", tc.name, ways)
		}
		if tc.outside != nil && slices.ContainsFunc(ways, func(w ResolveWay) bool { return w.Recommended }) {
			t.Errorf("%s: a way recommended: %+v", tc.name, ways)
		}
	}
	// The plan says which downloads go and how.
	pt := SeriesPlanText(*sp)
	text := fmt.Sprint(pt.Sections)
	for _, want := range []string{"stagione 2, 0 puntate su TMDB: ha già «S02» (in download): si sostituisce, e la stagione va con questo torrent",
		"Sostituisce, nella stessa conferma, gli altri download di queste stagioni:", "S02 (", "torrent tolto"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan text lacks %q:\n%s", want, text)
		}
	}
}

// stoppedNote is the note of an import stopped for a season outside the
// request (K4a).
const stoppedNote = "import non riuscito: il torrent ha anche la stagione 2, che non è nella richiesta: apri «Risolvi…» per prenderle o per importare solo la stagione 1"

// After that stop «Riprova l'import» says what it does: only the season of
// the grab.
func TestResolveRetryOfAStoppedImport(t *testing.T) {
	ch := requests.FailedChoices{Choices: []requests.FailedChoice{{Action: requests.FailedRetry}}, Grab: store.Grab{Season: 1, Note: stoppedNote}}
	w := ResolveWays(ch)[0]
	if w.Label != "Importa solo la stagione 1" || len(w.Lines) != 1 || !strings.Contains(w.Lines[0], "le altre stagioni restano nel torrent") {
		t.Errorf("way = %+v", w)
	}
	ch.Grab.Note = "import non riuscito: altro"
	if w := ResolveWays(ch)[0]; w.Label != FailedActionLabel(requests.FailedRetry) {
		t.Errorf("way = %+v", w)
	}
}

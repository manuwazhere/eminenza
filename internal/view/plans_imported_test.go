package view

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func importedPlan(files ...string) requests.AdoptPlan {
	plan := requests.AdoptPlan{
		Request: store.Request{ID: 3, Kind: "movie", Title: "Film"},
		Title:   "Film.2020.1080p",
		Replaces: []requests.ReplacePlan{{
			Grab: store.Grab{ID: 5, Title: "Film.2020.720p", State: store.GrabImported}, Imported: true, Remove: true,
			Note: "resta in libreria e a seminare finché il torrent nuovo non è importato; poi: torrent tolto", LibraryFiles: files,
		}},
	}
	plan.Target, plan.InQBT = &requests.AdoptTarget{}, true
	return plan
}

func sectionByTitle(pt PlanText, title string) (Section, bool) {
	for _, s := range pt.Sections {
		if s.Title == title {
			return s, true
		}
	}
	return Section{}, false
}

func allText(pt PlanText) string {
	var b strings.Builder
	for _, s := range pt.Sections {
		b.WriteString(s.Title + "\n")
		for _, l := range s.Lines {
			b.WriteString(l + "\n")
		}
		for _, g := range s.Groups {
			b.WriteString(g.Summary + "\n")
			for _, d := range g.Dirs {
				b.WriteString(d.Dir + "\n" + strings.Join(d.Names, "\n") + "\n")
			}
		}
	}
	return b.String()
}

// A replacement of an imported item lists the library files that go away as
// an upper bound, says the old torrent is not touched now, and is the same
// text for the same plan.
func TestAdoptPlanTextListsTheLibraryFilesOfAnImportedReplace(t *testing.T) {
	t.Parallel()
	files := []string{"/lib/movies/Film (2020)/Film (2020).it.srt", "/lib/movies/Film (2020)/Film (2020).mkv"}
	pt := AdoptPlanText(importedPlan(files...))
	sec, ok := sectionByTitle(pt, "Dalla libreria andranno via:")
	if !ok || !slices.Equal(sec.Lines, files) {
		t.Fatalf("section = %+v (found %v), want the files in order", sec, ok)
	}
	text := allText(pt)
	for _, want := range []string{
		"i file con lo stesso nome del nuovo vengono sostituiti dal nuovo, non persi",
		"è il massimo che può andare via",
		"Il torrent vecchio non viene toccato ora: resta a seminare finché il nuovo non è importato",
		"solo a import riuscito, tutto o niente",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
	if again := AdoptPlanText(importedPlan(files...)); allText(again) != text {
		t.Errorf("the text of the same plan differs")
	}
	// The order of the plan does not matter, and a repeat shows once.
	shuffled := AdoptPlanText(importedPlan(files[1], files[0], files[1]))
	if got, _ := sectionByTitle(shuffled, "Dalla libreria andranno via:"); !slices.Equal(got.Lines, files) {
		t.Errorf("lines = %q, want sorted and without repeats", got.Lines)
	}
}

// Many files are folded by folder, as the files to import are.
func TestAdoptPlanTextFoldsManyLibraryFiles(t *testing.T) {
	t.Parallel()
	var files []string
	for i := 1; i <= foldOver+2; i++ {
		files = append(files, fmt.Sprintf("/lib/series/Serie/Stagione 1/Serie S01E%02d.mkv", i))
	}
	sec, ok := sectionByTitle(AdoptPlanText(importedPlan(files...)), "Dalla libreria andranno via:")
	if !ok || len(sec.Lines) != 0 || len(sec.Groups) != 1 || !strings.Contains(sec.Groups[0].Summary, "8 file") {
		t.Fatalf("section = %+v, want one folded group of 8 files", sec)
	}
}

// A replace of something not imported has no such section or note.
func TestAdoptPlanTextNothingForAReplaceNotImported(t *testing.T) {
	t.Parallel()
	plan := importedPlan("/lib/a.mkv")
	plan.Replaces[0].Imported, plan.Replaces[0].LibraryFiles = false, nil
	text := allText(AdoptPlanText(plan))
	for _, no := range []string{"Dalla libreria", "non viene toccato ora", "tutto o niente"} {
		if strings.Contains(text, no) {
			t.Errorf("plan has %q:\n%s", no, text)
		}
	}
}

func TestAdoptOutcomeTextWaitingImport(t *testing.T) {
	t.Parallel()
	lines := AdoptOutcomeText(importedPlan("/lib/a.mkv"), requests.AdoptResult{WaitingImport: []string{"abc"}})
	got := strings.Join(lines, "\n")
	for _, want := range []string{"Il torrent sostituito abc resta a seminare", "la libreria non è cambiata", "dopo l'import del torrent nuovo, tutto o niente"} {
		if !strings.Contains(got, want) {
			t.Errorf("outcome lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.Join(AdoptOutcomeText(importedPlan(), requests.AdoptResult{}), "\n"), "la libreria non è cambiata") {
		t.Errorf("the line is there without a waiting torrent")
	}
}

func TestAdoptErrorTextForAnImportedRefusal(t *testing.T) {
	t.Parallel()
	pack := fmt.Errorf("%w: %s", requests.ErrAdoptImported, "Serie.S01.PACK")
	got := AdoptErrorText(pack)
	for _, want := range []string{"«Serie.S01.PACK»", "puntata singola al posto di un pacchetto", "pacchetto della stagione intera", "elimina prima dalla libreria"} {
		if !strings.Contains(got, want) {
			t.Errorf("message lacks %q: %s", want, got)
		}
	}
	if strings.Contains(got, "non si può sostituire: ") && strings.Contains(got, requests.ErrAdoptImported.Error()) {
		t.Errorf("the old text is still there: %s", got)
	}
	out := fmt.Errorf("%w: %s: un file importato è fuori dalla libreria (%s)", requests.ErrAdoptImported, "Film", "/altrove/f.mkv")
	if got := AdoptErrorText(out); !strings.Contains(got, "fuori dalla libreria (/altrove/f.mkv)") || !strings.Contains(got, "«Film»") || strings.Contains(got, "pacchetto") {
		t.Errorf("message = %s", got)
	}
	if !errors.Is(pack, requests.ErrAdoptImported) {
		t.Fatal("the error value changed")
	}
	other := fmt.Errorf("%w: Vecchio (in download); per sostituirlo usa -replace", requests.ErrAdoptCovered)
	if got := AdoptErrorText(other); got != requests.CoveredMessage(other) {
		t.Errorf("another error changed: %s", got)
	}
}

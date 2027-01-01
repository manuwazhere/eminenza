package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D40: the refusals of «Usa questa» on a replaced release say what to do.
func TestAdoptErrorTextForTheRefusalsOfAReplacedRelease(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		want string
	}{
		{requests.ErrReviveRetiring, "Il torrent di questa release sta seminando fino al minimo prima di andare via: riprova quando è finito."},
		{requests.ErrReviveReplacerActive, "Annulla prima la scelta di «Titolo» (in download), che ha sostituito questa release, poi riprova."},
	} {
		err := c.err
		if c.err != requests.ErrReviveRetiring {
			err = fmt.Errorf("%w: «Titolo» (in download)", c.err)
		}
		if got := AdoptErrorText(err); got != c.want {
			t.Errorf("AdoptErrorText(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// The plan of a release brought back says it, with no file to read: a torrent
// still in the client is taken up again, one gone with its imports is imported again.
func TestAdoptPlanTextOfAReplacedReleaseBroughtBack(t *testing.T) {
	t.Parallel()
	plan := requests.AdoptPlan{Request: store.Request{ID: 3, Kind: "movie", Title: "Film"}, Title: "Film.2020.1080p", Name: "Film.2020.1080p", InfoHash: strings.Repeat("a", 40)}
	plan.Target = &requests.AdoptTarget{}
	plan.InQBT, plan.Size = true, 4<<30
	plan.Revive = &requests.RevivePlan{How: requests.ReviveInClient, Paused: true}
	text := allText(AdoptPlanText(plan))
	for _, want := range []string{"il suo torrent è ancora fra i download", "senza riscaricare", "è fermo: riparte"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
	plan.InQBT, plan.Revive = false, &requests.RevivePlan{How: requests.ReviveImported}
	if text := allText(AdoptPlanText(plan)); !strings.Contains(text, "ancora in libreria") || !strings.Contains(text, "senza rimandarla") {
		t.Errorf("plan = %s", text)
	}
	plan.Chosen = &requests.Chosen{ReleaseID: "x"}
	out := strings.Join(AdoptOutcomeText(plan, requests.AdoptResult{Revived: true, LeftToMonitor: []string{"bb"}}), "\n")
	if !strings.Contains(out, "Release ripresa: Film.2020.1080p") || !strings.Contains(out, "lo toglie il monitor al prossimo giro") {
		t.Errorf("outcome = %s", out)
	}
}

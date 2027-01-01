package view

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// D55: the plan of a cancel says the download cancelled, what happens to its
// torrent and what comes back, and that the library is not touched.
func TestCancelPlanText(t *testing.T) {
	t.Parallel()
	plan := requests.CancelPlan{
		Request: store.Request{ID: 3, Kind: "movie", Title: "Film", Year: 2020},
		Chosen:  store.Grab{ID: 7, Title: "Film.G", State: store.GrabReplaced},
		Grab:    store.Grab{ID: 9, Title: "Film.C", State: store.GrabDownloading},
		Moved:   true,
		Olds: []requests.CancelOld{
			{Grab: store.Grab{Title: "Film.OLD"}, How: requests.CancelOldImported},
			{Grab: store.Grab{Title: "Film.PAUSED"}, How: requests.CancelOldInClient, Paused: true},
		},
		Torrent: requests.CancelTorrentRemove, Files: true, ContentPath: "/downloads/Film.C",
	}
	pt := CancelPlanText(plan)
	if !strings.HasPrefix(pt.Heading, "Annulla la sostituzione: richiesta 3") {
		t.Errorf("heading = %q", pt.Heading)
	}
	text := allText(pt)
	for _, want := range []string{"«Film.G» non è più il download della voce: al suo posto c'è «Film.C»",
		"«Film.C» (in download): la release è scartata", "si toglie con i file (/downloads/Film.C)",
		"«Film.OLD»: è ancora in libreria e resta importata", "«Film.PAUSED»: il suo torrent è ancora fra i download e si riprende", "(è fermo: riparte)",
		"I file della libreria non si toccano."} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
	plan.Moved, plan.Torrent, plan.Files, plan.FilesWhy = false, requests.CancelTorrentRemove, false, "li usa anche il torrent «X»"
	if text := allText(CancelPlanText(plan)); strings.Contains(text, "non è più il download della voce") || !strings.Contains(text, "si toglie; i file restano (li usa anche il torrent «X»)") {
		t.Errorf("plan:\n%s", text)
	}
	for tor, want := range map[requests.CancelTorrent]string{
		requests.CancelTorrentNone:    "non è più fra i download",
		requests.CancelTorrentShared:  "serve anche a un'altra richiesta",
		requests.CancelTorrentRetire:  "resta a seminare fino al minimo",
		requests.CancelTorrentForeign: "non è più nella nostra categoria",
	} {
		plan.Torrent = tor
		if text := allText(CancelPlanText(plan)); !strings.Contains(text, want) {
			t.Errorf("%s: plan lacks %q:\n%s", tor, want, text)
		}
	}
}

// The refusals of a cancel are said with their words; any other error is not.
func TestCancelErrorText(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("%w: «Film.OLD»", requests.ErrCancelOldGone)
	if got := CancelErrorText(err); got != "Il vecchio non c'è più: scegli un'altra release, che sostituisce questa: «Film.OLD»." {
		t.Errorf("text = %q", got)
	}
	if got := CancelErrorText(errors.New("database locked")); strings.Contains(got, "locked") {
		t.Errorf("text = %q", got)
	}
}

// The notes of a cancel are shown in the panel of the request (D55).
func TestReplacementNotesShowACancel(t *testing.T) {
	t.Parallel()
	grabs := []store.Grab{
		{Title: "Film.C", State: store.GrabReplaced, Note: "sostituzione annullata a mano: torrent tolto con i file"},
		{Title: "Film.X", State: store.GrabDownloading, Note: "qualcosa d'altro"},
	}
	got := ReplacementNotes(grabs)
	if len(got) != 1 || got[0] != "Film.C: sostituzione annullata a mano: torrent tolto con i file" {
		t.Errorf("notes = %q", got)
	}
}

package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The three notes of a replacement of an imported grab that waits or did not
// happen (D36) are said in the panel of the request, next to its status, as
// «title: note»; any other note of a grab is not (the user's choice).
const (
	waitingNote   = "sostituzione in attesa: il download nuovo non è più nel client; toglilo o riprovalo"
	undoneNote    = "sostituzione non fatta: il download nuovo non è stato importato, resta quello di prima"
	swapUndone    = "sostituzione non fatta: import non riuscito, resta quello di prima"
	changedNote   = "la sostituzione confermata non è più valida: scegli di nuovo «Usa questa»"
	ordinaryNote  = "resta in libreria e a seminare finché il torrent nuovo non è importato"
	replaceNoteLi = `<ul class="replnotes"`
)

func (e *env) noteGrab(r store.Request, hash string, state store.GrabState, note string) store.Grab {
	e.t.Helper()
	g := e.addGrab(r, hash, state, 1)
	g.Note = note
	if err := e.st.UpdateGrab(context.Background(), g); err != nil {
		e.t.Fatal(err)
	}
	return g
}

func TestPanelShowsTheNotesOfAReplacement(t *testing.T) {
	// The test strings are the ones of the service: if one changes there, this
	// fails here instead of silently hiding the note.
	for _, n := range []string{waitingNote, undoneNote, swapUndone} {
		if !requests.IsReplacementNote(n) {
			t.Fatalf("%q is not a replacement note any more", n)
		}
	}
	for name, c := range map[string]struct {
		state store.GrabState
		note  string
	}{
		"waiting":       {store.GrabReplaced, waitingNote},
		"old restored":  {store.GrabImported, undoneNote},
		"new import ko": {store.GrabImportFailed, swapUndone},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			r := e.addMovie()
			e.noteGrab(r, hash40("a"), c.state, c.note)
			want := "<li>" + html.EscapeString("Il nome della rosa 1986 ITA 1080p: "+requests.NoteText(c.note)) + "</li>"
			// The page of the request and the refresh of the panel (htmx).
			for what, page := range map[string]string{"stato": e.panelOf(r), "page": body(e.get(titlePath(r)))} {
				if !strings.Contains(page, replaceNoteLi) || !strings.Contains(page, want) {
					t.Errorf("%s: the panel has no %q:\n%s", what, want, page)
				}
			}
		})
	}
}

func TestPanelLeavesOutTheOtherNotes(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.noteGrab(r, hash40("a"), store.GrabImported, ordinaryNote)
	e.noteGrab(r, hash40("b"), store.GrabImportFailed, changedNote)
	e.noteGrab(r, hash40("c"), store.GrabDownloading, "qualcosa d'altro")
	for what, page := range map[string]string{"stato": e.panelOf(r), "page": body(e.get(titlePath(r)))} {
		for _, part := range []string{replaceNoteLi, "replnotes", ordinaryNote, changedNote, "qualcosa d&#39;altro"} {
			if strings.Contains(page, part) {
				t.Errorf("%s: the panel has %q", what, part)
			}
		}
	}
	// No note at all: nothing added.
	f := newEnv(t)
	r = f.addMovie()
	f.addGrab(r, hash40("a"), store.GrabImported, 1)
	if page := f.panelOf(r); strings.Contains(page, "replnotes") {
		t.Errorf("a panel with no notes has the list:\n%s", page)
	}
}

// Two grabs with a note of a replacement: both are said, the others not.
func TestPanelShowsEveryNoteOfAReplacement(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.noteGrab(r, hash40("a"), store.GrabReplaced, waitingNote)
	e.noteGrab(r, hash40("b"), store.GrabImportFailed, swapUndone)
	e.noteGrab(r, hash40("c"), store.GrabImported, ordinaryNote)
	page := e.panelOf(r)
	if n := strings.Count(page, "<li>"); n != 2 {
		t.Errorf("%d notes in the panel, want 2:\n%s", n, page)
	}
	if strings.Contains(page, ordinaryNote) {
		t.Error("the ordinary note is in the panel")
	}
}

func titlePath(r store.Request) string { return fmt.Sprintf("/titolo/%s/%d", r.Kind, r.TMDBID) }

// Replacing an imported grab with no library set is refused with its own
// words, as a conflict (409), not with those of the swap that cannot take
// everything.
func TestImportedRefusalWithoutALibraryMessage(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	e.adopter.planErr = fmt.Errorf("%w: Serie.S01.PACK: %w", requests.ErrAdoptImported, requests.ErrAdoptNoLibrary)
	r := e.addMovie()
	e.savedSearch(r)
	listPath := fmt.Sprintf("/richieste/%d/release", r.ID)
	list := body(e.get(listPath))
	rows := formsIn(list, listPath, list)
	w := e.post(rows[0].action, rows[0].values)
	action, form := formWithAction(t, body(w), "/collega/sostituisci")
	w = e.post(action, form)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "Non si può sostituire «Serie.S01.PACK»", "non c&#39;è una libreria impostata (MOVIES_DIR e TV_DIR)")
	mustNotContain(t, w, "pacchetto della stagione intera")
}

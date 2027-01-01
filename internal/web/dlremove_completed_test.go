package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// A torrent added by hand planned as not complete is removed as such: the
// engine is told (incomplete), and when it completed meanwhile it refuses
// (ErrBecameComplete): the page says it was not removed and why, 409. A
// complete one is removed as complete. The confirmation is the form the
// page sends.
func TestRemoveIncompleteThatCompletedMeanwhile(t *testing.T) {
	half := manual('a', "Film", "/dl/Film", 0)
	half.T.Progress = 0.5
	f := &fakeDownloads{items: []view.DownloadItem{half, manual('b', "Serie", "/dl/Serie", 1.2)},
		removeErr: map[string]error{hashOf('a'): fmt.Errorf("delete torrent: %w", download.ErrBecameComplete)}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'), hashOf('b'))
	if plan == "" || !strings.Contains(page, "non completo (") {
		t.Fatalf("plan:\n%s", page)
	}
	w := confirmShown(t, e, page)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "«Film»: non tolto, nel frattempo si è completato: rifai la scelta, il piano nuovo dice se è sotto il minimo")
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.incomplete[hashOf('a')] || f.incomplete[hashOf('b')] {
		t.Errorf("incomplete told = %v, want only %s", f.incomplete, hashOf('a'))
	}
}

// A retiring torrent not complete that completes between the plan and the
// confirmation goes as planned: it is removed at once, complete or not,
// with no yes below the minimum, so neither the plan nor the engine refuse
// it (fourth review of 21 November, note 4: a 409 that protected nothing).
func TestRemoveRetiringThatCompletedMeanwhile(t *testing.T) {
	old := view.DownloadItem{T: download.Torrent{Hash: hashOf('a'), Name: "Vecchio", Progress: .5, State: download.StateActive, Role: download.RoleRetiring, ContentPath: "/dl/Vecchio", Ratio: .3}}
	f := &fakeDownloads{items: []view.DownloadItem{old}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'))
	if plan == "" || !strings.Contains(page, "smette di seminare e si toglie subito, con i file: /dl/Vecchio") {
		t.Fatalf("plan:\n%s", page)
	}
	f.mu.Lock()
	f.items[0].T.Progress = 1
	f.mu.Unlock()
	w := confirmShown(t, e, page)
	mustStatus(t, w, http.StatusOK)
	if got := f.ran(); len(got) != 1 || got[0] != "rimuovi "+hashOf('a')+" file" {
		t.Errorf("ran %v, want the retiring torrent removed with its files", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if told, ok := f.incomplete[hashOf('a')]; !ok || told {
		t.Errorf("incomplete told = %v (asked %t), want false", told, ok)
	}
}

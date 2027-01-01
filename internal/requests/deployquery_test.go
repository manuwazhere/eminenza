package requests

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The query D48 of the conditions of a deploy, as docs/note/progetto.md has
// it, finds a partial replacement exactly when it is stopped (UpgradeStopped):
// one that took the place of the old download would keep it full for good, and
// stop every deploy after it (message 550, 2).
func TestTheQueryOfTheDeploysAgreesWithUpgradeStopped(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("../../docs/note"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no docs/note: the public copy of the repository does not have the notes")
	}
	doc, err := os.ReadFile("../../docs/note/progetto.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)\\*\\*D48 allargata\\*\\*.*?```\\s*(SELECT .*?)\\s*```").FindSubmatch(doc)
	if m == nil {
		t.Fatal("the query D48 is not in progetto.md")
	}
	path := filepath.Join(t.TempDir(), "eminenza.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 8, Title: "Serie Finta", Year: 2025}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]bool{}
	add := func(state store.GrabState, method, note string, open bool) {
		t.Helper()
		title := fmt.Sprint("G", len(want))
		g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, ReleaseID: title, InfoHash: hashOf(title), Title: title, Method: method})
		if err != nil {
			t.Fatal(err)
		}
		g.State, g.Note = state, note
		if err := st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		if state == store.GrabPartial && UpgradeStopped(g) != open {
			t.Errorf("UpgradeStopped of %q = %v, want %v", note, !open, open)
		}
		want[g.ID] = open
	}
	one, more := importNote(1, map[string]int{"hardlink": 1}), importNote(3, map[string]int{"copy": 3})
	add(store.GrabPartial, MethodUpgrade, one, false)
	add(store.GrabPartial, MethodUpgrade, more+"; al posto di quella che c'era", false)
	add(store.GrabPartial, MethodUpgrade, more+"; scelta di nuovo a mano", false)
	add(store.GrabPartial, MethodUpgrade, replaceUndoneNote, false)
	add(store.GrabPartial, MethodUpgrade, lackedOldNote, false)
	add(store.GrabPartial, MethodUpgrade, "pacchetto peggiore di S01E01: tenute le puntate, rimosso con i suoi file", true)
	add(store.GrabPartial, MethodUpgrade, "", true)
	add(store.GrabPartial, "torrent", "", false)
	add(store.GrabImported, MethodUpgrade, one, false)
	add(store.GrabReplaced, MethodUpgrade, "", false)
	add(store.GrabDownloading, MethodUpgrade, replaceUndoneNote, true)
	add(store.GrabImportFailed, MethodUpgrade, swapUndoneNote, true)
	add(store.GrabStalled, MethodUpgrade, one, true)

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := map[int64]bool{}
	for rows.Next() {
		var id, request int64
		var state, method string
		var pending bool
		if err := rows.Scan(&id, &request, &state, &method, &pending); err != nil {
			t.Fatal(err)
		}
		found[id] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for id, open := range want {
		if found[id] != open {
			t.Errorf("grab %d: found %v, want %v", id, found[id], open)
		}
	}
}

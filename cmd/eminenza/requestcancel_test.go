//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/store"
)

// cancelSetup is a film whose download (old, its torrent still in the client,
// waiting with its mark) was replaced by hand by another (new, downloading).
func cancelSetup(t *testing.T) (*fakeQBT, store.Grab, store.Grab) {
	t.Helper()
	oldHash, newHash := strings.Repeat("a", 40), strings.Repeat("b", 40)
	f, _ := adoptSetup(t,
		qbt.Torrent{Hash: oldHash, Name: "Rosa.OLD", Category: "eminenza", State: "downloading", Progress: 0.3, ContentPath: "/downloads/Rosa.OLD"},
		qbt.Torrent{Hash: newHash, Name: "Rosa.NEW", Category: "eminenza", State: "downloading", Progress: 0.2, ContentPath: "/downloads/Rosa.NEW"})
	st, err := store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	old, err := st.AddGrab(ctx, store.Grab{RequestID: 1, ReleaseID: "old", InfoHash: oldHash, Title: "Rosa.OLD", Method: "torrent", State: store.GrabReplaced})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRemovePending(ctx, old.ID, true); err != nil {
		t.Fatal(err)
	}
	nw, err := st.AddGrab(ctx, store.Grab{RequestID: 1, ReleaseID: "new", InfoHash: newHash, Title: "Rosa.NEW", Method: "adopted", State: store.GrabDownloading})
	if err != nil {
		t.Fatal(err)
	}
	return f, old, nw
}

// request cancel-replacement shows the plan; -dry-run and an answer other
// than yes change nothing; confirmed, the new torrent goes and the old
// download comes back.
func TestRequestCancelReplacement(t *testing.T) {
	f, old, nw := cancelSetup(t)
	args := func(extra ...string) []string {
		return append(append([]string{"cancel-replacement"}, extra...), "1", fmt.Sprint(nw.ID))
	}
	var out bytes.Buffer
	if err := runRequest(args("-dry-run"), &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"Annulla la sostituzione: richiesta 1", "«Rosa.NEW» (in download)", "«Rosa.OLD»: il suo torrent è ancora fra i download"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry run lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Procedo?") {
		t.Errorf("dry run asked:\n%s", out.String())
	}
	old0 := stdin
	t.Cleanup(func() { stdin = old0 })
	stdin = strings.NewReader("n\n")
	out.Reset()
	if err := runRequest(args(), &out, &out); err != nil || !strings.Contains(out.String(), "Annullato, nulla è stato cambiato.") {
		t.Fatalf("answer no: %v\n%s", err, out.String())
	}
	if gs := grabsOf(t, 1); gs[1].State != store.GrabDownloading || len(f.deletes) != 0 {
		t.Fatalf("something changed: %+v, deletes %v", gs, f.deletes)
	}

	out.Reset()
	if err := runRequest(args("-yes"), &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !slices.Equal(f.deletes, []string{nw.InfoHash + " false"}) && !slices.Equal(f.deletes, []string{nw.InfoHash + " true"}) {
		t.Errorf("deletes = %v, want the new torrent", f.deletes)
	}
	for _, g := range grabsOf(t, 1) {
		switch g.ID {
		case old.ID:
			if g.State != store.GrabDownloading || g.RemovePending {
				t.Errorf("old = %+v, want it back", g)
			}
		case nw.ID:
			if g.State != store.GrabReplaced {
				t.Errorf("new = %+v, want it cancelled", g)
			}
		}
	}
	if !strings.Contains(out.String(), "«Rosa.NEW»: sostituzione annullata a mano") {
		t.Errorf("output:\n%s", out.String())
	}
	// Again: nothing to cancel.
	if err := runRequest(args("-yes"), &out, &out); err == nil || !strings.Contains(err.Error(), "già annullata") {
		t.Errorf("second cancel: %v", err)
	}
}

// With serve holding DATA_DIR, cancel-replacement is refused before any
// effect (it takes serve.lock before it opens the database).
func TestRequestCancelReplacementRefusedWhileServeRuns(t *testing.T) {
	f, _, nw := cancelSetup(t)
	release, err := app.LockServe(os.Getenv("DATA_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.mu.Lock()
	f.lists = 0
	f.mu.Unlock()
	err = runRequest([]string{"cancel-replacement", "-yes", "1", fmt.Sprint(nw.ID)}, &bytes.Buffer{}, &bytes.Buffer{})
	if !errors.Is(err, app.ErrServeRunning) {
		t.Fatalf("err = %v, want refused while serve runs", err)
	}
	if f.lists != 0 || len(f.deletes) != 0 {
		t.Errorf("qBittorrent asked: lists %d, deletes %v", f.lists, f.deletes)
	}
	if gs := grabsOf(t, 1); gs[1].State != store.GrabDownloading {
		t.Errorf("grabs = %+v", gs)
	}
}

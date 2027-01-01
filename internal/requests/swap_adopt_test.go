package requests

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The adopt/replace side of D36: replacing an imported grab, and the fifth
// state of a replacement («old imported: wait for the import of the new»).

// downloads is the folder of the downloads of the swap tests, as the service sees it.
func (w *swapEnv) downloads() string {
	d := filepath.Join(w.root, "downloads")
	w.svc.SavePath = d
	return d
}

// partial puts a torrent of ours that is still downloading and returns its hash.
func (w *swapEnv) partial(name string) string {
	h := hashOf(name)
	save := w.downloads()
	w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: name, State: download.StateActive, Progress: 0.4,
		SavePath: save, ContentPath: filepath.Join(save, name)}))
	return h
}

// complete finishes the torrent of a hash: its files on disk and known to the fake client.
func (w *swapEnv) complete(t *testing.T, h string, files map[string]string) {
	t.Helper()
	save := w.downloads()
	var qf []download.File
	for name, content := range files {
		write(t, filepath.Join(save, filepath.FromSlash(name)), content)
		qf = append(qf, download.File{Name: name, Size: int64(len(content)), Progress: 1, Wanted: true})
	}
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == h {
			w.qbt.Entries[i].Progress, w.qbt.Entries[i].State = 1, download.StateActive
		}
	}
	w.qbt.files[h] = qf
}

func readFile(p string) (string, error) {
	b, err := os.ReadFile(p)
	return string(b), err
}

// dropImports deletes the imports rows of a grab, through another connection
// (the store has no call for it: only a swap deletes rows).
func (w *swapEnv) dropImports(grab int64) error {
	db, err := sql.Open("sqlite", w.path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`DELETE FROM imports WHERE grab_id = ?`, grab)
	return err
}

// has tells whether the client still has the torrent.
func (w *swapEnv) has(h string) bool {
	for _, tr := range w.qbt.Entries {
		if tr.Hash == h {
			return true
		}
	}
	return false
}

// importedFilm builds an imported film (old grab, its torrent complete, its
// three files in the library with rows) and returns the old grab and the
// library dests (video, .it.srt, .en.srt).
func importedFilm(t *testing.T) (*swapEnv, store.Grab, []string) {
	w := newSwapEnv(t, false)
	w.downloads()
	// The first grab of the env (a blocked torrent) would cover the film too.
	if err := w.st.DeleteGrab(context.Background(), w.monitorEnv.grab.ID); err != nil {
		t.Fatal(err)
	}
	old := w.grab(t, 0, 0, "Rosa.1986.OLD", store.GrabImported)
	w.torrent(t, old, map[string]string{"Rosa.1986.OLD/old.mkv": "OLD-VIDEO"})
	d := filepath.Join(movieDir(w), "Il nome della rosa (1986)")
	dests := []string{d + ".mkv", d + ".it.srt", d + ".en.srt"}
	w.oldFile(t, old, dests[0], "OLD-VIDEO", 0, 0)
	w.oldFile(t, old, dests[1], "OLD-SUB", 0, 0)
	w.oldFile(t, old, dests[2], "OLD-EN", 0, 0)
	return w, old, dests
}

func (w *swapEnv) adoptPlan(t *testing.T, name string, tg *AdoptTarget) (AdoptPlan, error) {
	t.Helper()
	return w.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: w.req.ID, Hash: w.partial(name), Replace: true, Target: tg})
}

// The plan lists the library files of the old grab and says it is imported.
func TestPlanListsTheLibraryFilesOfAnImportedGrab(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	plan, err := w.adoptPlan(t, "Rosa.1986.NEW", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(dests)
	slices.Sort(want)
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != old.ID || !plan.Replaces[0].Imported || !slices.Equal(plan.Replaces[0].LibraryFiles, want) {
		t.Fatalf("replaces = %+v, want the old grab, imported, with %v", plan.Replaces, want)
	}
}

// A row of the old grab outside the library is refused at the plan: the swap would fail on it.
func TestPlanRefusesAnImportedFileOutsideTheLibrary(t *testing.T) {
	t.Parallel()
	w, old, _ := importedFilm(t)
	if err := w.st.AddImport(context.Background(), store.Import{RequestID: w.req.ID, GrabID: old.ID, Source: "/x", Dest: filepath.Join(w.root, "elsewhere", "x.mkv"), Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.adoptPlan(t, "Rosa.1986.NEW", nil); !errors.Is(err, ErrAdoptImported) || !strings.Contains(err.Error(), "fuori dalla libreria") {
		t.Fatalf("err = %v, want ErrAdoptImported for a file outside the library", err)
	}
}

// The files of the library change between the plan and the confirmation:
// nothing is done (ErrAdoptChanged).
func TestAdoptChangedWhenTheImportsChange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(t *testing.T, w *swapEnv, old store.Grab, dests []string)
	}{
		{"a row more", func(t *testing.T, w *swapEnv, old store.Grab, dests []string) {
			w.oldFile(t, old, dests[0]+".extra.srt", "X", 0, 0)
		}},
		{"a row less", func(t *testing.T, w *swapEnv, old store.Grab, dests []string) {
			if err := w.dropImports(old.ID); err != nil {
				t.Fatal(err)
			}
			w.oldFile(t, old, dests[0], "OLD-VIDEO", 0, 0) // one row of three is left
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, old, dests := importedFilm(t)
			plan, err := w.adoptPlan(t, "Rosa.1986.NEW", nil)
			if err != nil {
				t.Fatal(err)
			}
			c.change(t, w, old, dests)
			if _, err := w.svc.Adopt(context.Background(), plan); !errors.Is(err, ErrAdoptChanged) {
				t.Fatalf("err = %v, want ErrAdoptChanged", err)
			}
			gs, _ := w.st.Grabs(context.Background(), w.req.ID)
			if len(gs) != 1 || gs[0].State != store.GrabImported || gs[0].RemovePending {
				t.Errorf("grabs = %+v, want the old one untouched", gs)
			}
		})
	}
}

// Which imported grabs a target may replace: the swap must match the old
// grab and lose none of its files. Whatever is accepted is matched by the
// swap after the adoption.
func TestImportedReplaceRule(t *testing.T) {
	t.Parallel()
	const season = 1
	cases := []struct {
		name   string
		old    store.Grab // season 1
		target AdoptTarget
		ok     bool
	}{
		{"pack by pack", store.Grab{Title: "S.S01.OLD"}, AdoptTarget{Season: season}, true},
		{"pack by a single episode", store.Grab{Title: "S.S01.OLD"}, AdoptTarget{Season: season, Episodes: []int{2}}, false},
		{"pack by two episodes", store.Grab{Title: "S.S01.OLD"}, AdoptTarget{Season: season, Episodes: []int{2, 3}}, false},
		{"episode by pack", store.Grab{Episode: 2, Title: "S.S01E02.OLD"}, AdoptTarget{Season: season}, true},
		{"episode by the same episode", store.Grab{Episode: 2, Title: "S.S01E02.OLD"}, AdoptTarget{Season: season, Episodes: []int{2}}, true},
		{"two episodes by the same two", store.Grab{Episode: 3, Title: "S.S01E03E04.OLD"}, AdoptTarget{Season: season, Episodes: []int{3, 4}}, true},
		{"two episodes by the first only", store.Grab{Episode: 3, Title: "S.S01E03E04.OLD"}, AdoptTarget{Season: season, Episodes: []int{3}}, false},
		{"two episodes by the second only", store.Grab{Episode: 3, Title: "S.S01E03E04.OLD"}, AdoptTarget{Season: season, Episodes: []int{4}}, false},
		// The swap matches by set (message 540, 2), not by the first episode.
		{"two episodes by three, from before", store.Grab{Episode: 3, Title: "S.S01E03E04.OLD"}, AdoptTarget{Season: season, Episodes: []int{2, 3, 4}}, true},
		{"two episodes by three, from the same one", store.Grab{Episode: 3, Title: "S.S01E03E04.OLD"}, AdoptTarget{Season: season, Episodes: []int{3, 4, 5}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newSwapEnv(t, true)
			w.downloads()
			ctx := context.Background()
			c.old.Season = season
			old := w.grab(t, season, c.old.Episode, c.old.Title, store.GrabImported)
			w.oldFile(t, old, filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", "Season 01", map[int]string{0: "S - S01E01.mkv", 2: "S - S01E02.mkv", 3: "S - S01E03-E04.mkv"}[c.old.Episode]), "OLD", season, max(1, c.old.Episode))
			name := "Serie.Finta.NEW." + c.name
			plan, err := w.svc.PlanAdopt(ctx, AdoptRequest{RequestID: w.req.ID, Hash: w.partial(name), Replace: true, Target: &c.target})
			if !c.ok {
				if !errors.Is(err, ErrAdoptImported) {
					t.Fatalf("err = %v, want ErrAdoptImported", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Replaces) != 1 || !plan.Replaces[0].Imported || len(plan.Replaces[0].LibraryFiles) != 1 {
				t.Fatalf("replaces = %+v", plan.Replaces)
			}
			res, err := w.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			// The swap of the new grab does take the old one.
			got, err := w.svc.oldGrabsToReplace(ctx, res.Grab)
			if err != nil || len(got) != 1 || got[0].ID != old.ID {
				t.Fatalf("old grabs of the new one = %+v, %v, want %d: a plan was accepted that the swap does not match", got, err, old.ID)
			}
		})
	}
}

// Adopting over an imported film: nothing is removed, the monitor waits while
// the new torrent downloads, then the import swaps the files and the same
// round takes the old torrent away with the usual decision.
func TestImportedFilmReplacedEndToEnd(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	ctx := context.Background()
	newName := "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) || !slices.Equal(res.WaitingImport, []string{old.InfoHash}) {
		t.Fatalf("deletes = %v, old torrent there = %v, result = %+v: the old torrent must seed on", w.qbt.deletes, w.has(old.InfoHash), res)
	}
	oldNow := w.grabNow(t, old.ID)
	if oldNow.State != store.GrabReplaced || !oldNow.RemovePending {
		t.Fatalf("old grab = %+v", oldNow)
	}

	// The new torrent is downloading: rounds change nothing.
	for i := 0; i < 2; i++ {
		w.check(t)
	}
	if len(w.qbt.deletes) != 0 || !w.grabNow(t, old.ID).RemovePending {
		t.Fatalf("deletes = %v, old = %+v: nothing may go while the new one downloads", w.qbt.deletes, w.grabNow(t, old.ID))
	}
	if b, _ := readFile(dests[0]); b != "OLD-VIDEO" {
		t.Fatalf("the library file = %q, want the old one", b)
	}

	// It completes: this round imports it (the swap), and the old torrent is
	// decided in the same round (the second pass of finishReplacements).
	w.complete(t, hashOf(newName), map[string]string{"Rosa.1986.NEW/rosa.1986.mkv": "NEW-VIDEO", "Rosa.1986.NEW/ita.srt": "NEW-SUB"})
	rep := w.check(t)
	if g := w.grabNow(t, res.Grab.ID); g.State != store.GrabImported {
		t.Fatalf("new grab = %+v", g)
	}
	if b, _ := readFile(dests[0]); b != "NEW-VIDEO" {
		t.Errorf("video = %q, want the new one", b)
	}
	if b, _ := readFile(dests[1]); b != "NEW-SUB" {
		t.Errorf("subtitle = %q, want the new one", b)
	}
	if _, err := readFile(dests[2]); err == nil {
		t.Errorf("the old English subtitle is still in the library")
	}
	if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want %s (the usual decision: files too, they are in the downloads folder and not the new one's)", w.qbt.deletes, want)
	}
	if g := w.grabNow(t, old.ID); g.RemovePending || g.State != store.GrabReplaced {
		t.Errorf("old grab = %+v, want replaced with the mark off", g)
	}
	if len(rep.Orphans) != 0 {
		t.Errorf("orphans of the round = %v: the old torrent is the grab's, not an orphan", rep.Orphans)
	}
	w.check(t)
	if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Errorf("deletes after another round = %v, want the same single removal", w.qbt.deletes)
	}
	if !w.has(hashOf(newName)) {
		t.Errorf("the new torrent is gone")
	}
}

// finishReplacement of an old grab in the library: the five states.
func TestFinishReplacementOfAnImportedGrab(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// setup: the old grab replaced with its mark, a new grab in the given state.
	setup := func(t *testing.T, state store.GrabState) (*swapEnv, store.Grab, store.Grab) {
		w, old, _ := importedFilm(t)
		w.replaced(t, old)
		ng := w.grab(t, 0, 0, "Rosa.1986.NEW", state)
		w.torrent(t, ng, map[string]string{"Rosa.1986.NEW/new.mkv": "NEW"})
		return w, w.grabNow(t, old.ID), ng
	}
	for _, st := range []store.GrabState{store.GrabDownloading, store.GrabCompleted, store.GrabStalled, store.GrabMissing} {
		t.Run("waits while the new one is "+string(st), func(t *testing.T) {
			w, old, _ := setup(t, st)
			w.svc.finishReplacement(ctx, old)
			if got := w.grabNow(t, old.ID); !got.RemovePending || got.State != store.GrabReplaced {
				t.Errorf("old grab = %+v, want the mark kept", got)
			}
			if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
				t.Errorf("deletes = %v: the old torrent must stay", w.qbt.deletes)
			}
		})
	}
	t.Run("goes on once the new one is imported", func(t *testing.T) {
		w, old, ng := setup(t, store.GrabCompleted)
		w.svc.finishReplacement(ctx, old)
		if len(w.qbt.deletes) != 0 {
			t.Fatalf("deletes = %v before the import", w.qbt.deletes)
		}
		if err := w.st.SetGrabState(ctx, ng.ID, store.GrabImported); err != nil {
			t.Fatal(err)
		}
		w.svc.finishReplacement(ctx, old)
		if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
			t.Errorf("deletes = %v, want %s", w.qbt.deletes, want)
		}
		if got := w.grabNow(t, old.ID); got.RemovePending {
			t.Errorf("old grab = %+v, want the mark off", got)
		}
	})
	t.Run("an old one without rows goes on as before, whatever the new one does", func(t *testing.T) {
		w, old, _ := setup(t, store.GrabDownloading)
		if err := w.dropImports(old.ID); err != nil {
			t.Fatal(err)
		}
		w.svc.finishReplacement(ctx, old)
		if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
			t.Errorf("deletes = %v, want %s (the four-state logic)", w.qbt.deletes, want)
		}
	})
	restored := func(t *testing.T, w *swapEnv, old store.Grab) {
		t.Helper()
		got := w.grabNow(t, old.ID)
		if got.State != store.GrabImported || got.RemovePending || got.Note != replaceUndoneNote {
			t.Errorf("old grab = %+v, want imported again, the mark off, with the note", got)
		}
		if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
			t.Errorf("deletes = %v: the old torrent must be kept", w.qbt.deletes)
		}
		if !strings.Contains(w.events(t), EventReplaceUndone) {
			t.Errorf("events = %s", w.events(t))
		}
		// What the event list shows (the CLI prints the message): Italian,
		// saying the replacement was not done and the old one stays.
		evs, err := w.st.Events(context.Background(), old.RequestID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range evs {
			if e.Kind == EventReplaceUndone {
				found = true
				if !strings.Contains(e.Message, "sostituzione non fatta") || !strings.Contains(e.Message, "resta quello di prima") {
					t.Errorf("message = %q, want the Italian words of the undone replacement", e.Message)
				}
			}
		}
		if !found {
			t.Errorf("no %s event", EventReplaceUndone)
		}
		if b, err := readFile(filepath.Join(movieDir(w), "Il nome della rosa (1986).mkv")); err != nil || b != "OLD-VIDEO" {
			t.Errorf("library file = %q, %v", b, err)
		}
	}
	t.Run("restored when the new one failed its import", func(t *testing.T) {
		w, old, _ := setup(t, store.GrabImportFailed)
		w.svc.finishReplacement(ctx, old)
		restored(t, w, old)
	})
	t.Run("restored when the new one is gone", func(t *testing.T) {
		w, old, ng := setup(t, store.GrabDownloading)
		if err := w.st.DeleteGrab(ctx, ng.ID); err != nil {
			t.Fatal(err)
		}
		w.svc.finishReplacement(ctx, old)
		restored(t, w, old)
	})
}

// The new grab cannot be imported (a dest held by a file of nobody's): the
// old film is imported again with the note that the replacement did not
// happen, its torrent and files untouched, and later rounds change nothing.
func TestImportedFilmReplacementFailsAtTheImport(t *testing.T) {
	t.Parallel()
	w, old, dests := importedFilm(t)
	ctx := context.Background()
	// The old grab owns the video and the English subtitle only; the .it.srt
	// is a file of nobody's, where the new subtitle would go.
	if err := w.dropImports(old.ID); err != nil {
		t.Fatal(err)
	}
	w.oldFile(t, old, dests[0], "OLD-VIDEO", 0, 0)
	w.oldFile(t, old, dests[2], "OLD-EN", 0, 0)
	foreign := dests[1]
	write(t, foreign, "NOBODYS")
	newName := "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	w.complete(t, hashOf(newName), map[string]string{"Rosa.1986.NEW/rosa.1986.mkv": "NEW-VIDEO", "Rosa.1986.NEW/ita.srt": "NEW-SUB"})
	for i := 0; i < 3; i++ {
		w.check(t)
		if g := w.grabNow(t, res.Grab.ID); g.State != store.GrabImportFailed {
			t.Fatalf("round %d: new grab = %+v, want import_failed", i, g)
		}
		got := w.grabNow(t, old.ID)
		if got.State != store.GrabImported || got.RemovePending || got.Note != replaceUndoneNote {
			t.Fatalf("round %d: old grab = %+v, want imported again, mark off, note %q", i, got, replaceUndoneNote)
		}
		if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
			t.Fatalf("round %d: deletes = %v: the old torrent must stay", i, w.qbt.deletes)
		}
	}
	for i, p := range dests {
		if b, _ := readFile(p); b != []string{"OLD-VIDEO", "NOBODYS", "OLD-EN"}[i] {
			t.Errorf("%s = %q, want the old content", p, b)
		}
	}
	if b, _ := readFile(foreign); b != "NOBODYS" {
		t.Errorf("a file of nobody's was touched: %q", b)
	}
}

package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// filmUntilTheNewOneCompletes adopts over the imported film and completes the
// new torrent (without a round): the next Check imports it.
func filmUntilTheNewOneCompletes(t *testing.T) (w *swapEnv, old, nw store.Grab, dests []string, newName string) {
	t.Helper()
	w, old, dests = importedFilm(t)
	newName = "Rosa.1986.NEW"
	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.Adopt(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	w.complete(t, hashOf(newName), map[string]string{"Rosa.1986.NEW/rosa.1986.mkv": "NEW-VIDEO", "Rosa.1986.NEW/ita.srt": "NEW-SUB"})
	return w, old, res.Grab, dests, newName
}

// The old torrent of a replacement goes in the round that imports the new
// one, not at the next: the second pass of finishReplacements. The round that
// follows changes nothing, and the old torrent is not an orphan of the round.
func TestOldTorrentGoesInTheRoundOfTheImport(t *testing.T) {
	t.Parallel()
	w, old, nw, _, _ := filmUntilTheNewOneCompletes(t)
	var logs bytes.Buffer
	w.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	rep := w.check(t)
	if g := w.grabNow(t, nw.ID); g.State != store.GrabImported {
		t.Fatalf("new grab = %+v", g)
	}
	if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Fatalf("deletes = %v, want %s in the round of the import", w.qbt.deletes, want)
	}
	if g := w.grabNow(t, old.ID); g.RemovePending || g.State != store.GrabReplaced || !strings.Contains(g.Note, "dopo l'import del torrent nuovo") || strings.Contains(g.Note, "ripreso") {
		t.Errorf("old grab = %+v, want replaced, the mark off, the note of the normal end", g)
	}
	if len(rep.Orphans) != 0 {
		t.Errorf("orphans = %v: the torrent just removed is the one of a replaced grab", rep.Orphans)
	}
	if l := logLine(logs.String(), "replacement completed after the import of the new one"); !strings.Contains(l, "level=INFO") {
		t.Errorf("end of the replacement: %q, want an INFO line\n%s", l, logs.String())
	}
	if l := logLine(logs.String(), "replacement cut halfway completed"); l != "" {
		t.Errorf("a WARN of a replacement cut halfway in the normal case: %q", l)
	}
	w.check(t)
	if len(w.qbt.deletes) != 1 {
		t.Errorf("deletes after another round = %v, want the single removal", w.qbt.deletes)
	}
}

// An old torrent complete and below the seeding minimum of the engine seeds
// on to it (retire), in the round of the import too, with the note.
func TestOldTorrentSeedsOnInTheRoundOfTheImport(t *testing.T) {
	t.Parallel()
	w, old, _, _, _ := filmUntilTheNewOneCompletes(t)
	rt := &retiringTorrents{Torrents: w.svc.Torrents}
	w.svc.Torrents = rt
	w.check(t)
	if !slices.Equal(rt.retired, []string{old.InfoHash}) || len(w.qbt.deletes) != 0 {
		t.Errorf("retired %v, deletes %v: want the old torrent left to seed to the minimum", rt.retired, w.qbt.deletes)
	}
	g := w.grabNow(t, old.ID)
	if g.RemovePending || !strings.Contains(g.Note, "resta a seminare fino al minimo di rapporto") {
		t.Errorf("old grab = %+v, want the mark off and the note of the torrent that seeds on", g)
	}
}

// The files of the old torrent that are the new one's stay (filesVerdict):
// the torrent goes, the files do not.
func TestOldFilesTheNewOneUsesStayInTheRoundOfTheImport(t *testing.T) {
	t.Parallel()
	w, old, _, _, newName := filmUntilTheNewOneCompletes(t)
	// The new torrent lives in the folder of the old one.
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == hashOf(newName) {
			w.qbt.Entries[i].ContentPath = w.monitorEnv.torrent(old.InfoHash).ContentPath
		}
	}
	w.check(t)
	if want := old.InfoHash + " false"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want %s (the torrent without its files)", w.qbt.deletes, want)
	}
	if g := w.grabNow(t, old.ID); g.RemovePending || !strings.Contains(g.Note, "file tenuti") {
		t.Errorf("old grab = %+v, want the mark off and the files kept", g)
	}
}

// A held pack that replaces the episodes: their torrents go in the round that
// imports the pack (old_grabs of the swap: only the two in the library), with their files, and the round after changes nothing.
func TestHeldPackReplacedEpisodesGoInTheRoundOfTheImport(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	var logs bytes.Buffer
	h.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
	e1 := h.imported(t, 1, ep720(1), "torrent")
	e2 := h.imported(t, 2, ep720(2), "torrent")
	e3 := h.downloading(t, 3, ep720(3), store.GrabDownloading)
	h.completeAll(t)

	rep := h.check(t)
	if got := h.state(t, h.pack); got != store.GrabImported {
		t.Fatalf("pack = %s", got)
	}
	old := []store.Grab{e1, e2, e3}
	for _, g := range old {
		if got := h.deleted(g.InfoHash); got != "true" {
			t.Errorf("torrent of %s: delete %q, want it removed with its files in the round of the import", g.Title, got)
		}
		now := h.grabNow(t, g.ID)
		if now.RemovePending || now.State != store.GrabReplaced || !strings.Contains(now.Note, "dopo l'import del pacchetto") || strings.Contains(now.Note, "ripreso") {
			t.Errorf("%s = %+v, want replaced, the mark off, the note of the pack", g.Title, now)
		}
	}
	if h.deleted(h.pack.InfoHash) != "" {
		t.Error("the torrent of the pack was removed")
	}
	if len(rep.Orphans) != 0 {
		t.Errorf("orphans = %v", rep.Orphans)
	}
	if l := logLine(logs.String(), "replacement cut halfway completed"); l != "" {
		t.Errorf("a WARN of a replacement cut halfway in the normal case: %q", l)
	}
	swapped := logLine(logs.String(), "library swap done")
	if swapped == "" {
		t.Fatalf("no line \"library swap done\" for the import of the pack\n%s", logs.String())
	}
	if got, want := oldGrabsOfLine(t, swapped), []int64{e1.ID, e2.ID}; !slices.Equal(got, want) {
		t.Errorf("old_grabs = %v, want %v", got, want)
	}
	n := len(h.qbt.deletes)
	h.check(t)
	if len(h.qbt.deletes) != n {
		t.Errorf("deletes %v: the round after changed something", h.qbt.deletes)
	}
}

// oldGrabsOfLine reads the old_grabs field of a "library swap done" line, sorted.
func oldGrabsOfLine(t *testing.T, line string) []int64 {
	t.Helper()
	_, rest, ok := strings.Cut(line, "old_grabs=")
	if !ok {
		t.Fatalf("no old_grabs in %q", line)
	}
	if strings.HasPrefix(rest, `"`) {
		rest = rest[1:]
		rest, _, _ = strings.Cut(rest, `"`)
	} else {
		rest, _, _ = strings.Cut(rest, " ")
	}
	var ids []int64
	for _, f := range strings.Fields(strings.Trim(rest, "[]")) {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			t.Fatalf("old_grabs in %q: %v", line, err)
		}
		ids = append(ids, n)
	}
	slices.Sort(ids)
	return ids
}

// The swap of an imported grab leaves an INFO line with the grabs and the
// files; an import with nothing replaced leaves none.
func TestLibrarySwapDoneLine(t *testing.T) {
	t.Parallel()
	t.Run("with an old grab", func(t *testing.T) {
		w, old, nw, _, _ := filmUntilTheNewOneCompletes(t)
		var logs bytes.Buffer
		w.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
		w.check(t)
		l := logLine(logs.String(), "library swap done")
		if !strings.Contains(l, "level=INFO") || !strings.Contains(l, fmt.Sprintf("grab=%d ", nw.ID)) || !strings.Contains(l, "files=2") {
			t.Fatalf("line = %q, want an INFO line with the new grab and its two files\n%s", l, logs.String())
		}
		if got := oldGrabsOfLine(t, l); !slices.Equal(got, []int64{old.ID}) {
			t.Errorf("old_grabs = %v, want [%d]", got, old.ID)
		}
	})
	t.Run("nothing replaced", func(t *testing.T) {
		w := newSwapEnv(t, false)
		var logs bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logs, nil))
		ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabCompleted)
		w.torrent(t, ng, map[string]string{"Rosa/rosa.1986.mkv": "NEW-VIDEO"})
		g, _ := w.svc.swap(context.Background(), w.req, ng, w.planned(t, ng), nil, log)
		if g.State != store.GrabImported {
			t.Fatalf("grab = %+v", g)
		}
		if l := logLine(logs.String(), "library swap done"); l != "" {
			t.Errorf("a swap line without old grabs: %q", l)
		}
		if logLine(logs.String(), "file imported") == "" {
			t.Errorf("no \"file imported\" line: the log was not the one of the swap\n%s", logs.String())
		}
	})
}

// A complete pack that goes says it goes with its own files; an incomplete
// one, with its partial files.
func TestHeldAwayTextFollowsTheCompletenessOfThePack(t *testing.T) {
	t.Parallel()
	t.Run("complete", func(t *testing.T) {
		h := newWorseHeldEnv(t, "it")
		for i := 1; i <= 3; i++ {
			h.imported(t, i, ep1080(i), "torrent")
		}
		h.completeAll(t)
		h.check(t)
		g := h.grabNow(t, h.pack.ID)
		if !strings.Contains(g.Note, "rimosso con i suoi file") || strings.Contains(g.Note, "parziali") {
			t.Errorf("pack note = %q, want «rimosso con i suoi file»", g.Note)
		}
	})
	t.Run("incomplete", func(t *testing.T) {
		h := newWorseHeldEnv(t, "it")
		for i := 1; i <= 3; i++ {
			h.imported(t, i, ep720(i), "torrent")
		}
		h.incomplete()
		h.check(t)
		g := h.grabNow(t, h.pack.ID)
		if !strings.Contains(g.Note, "rimosso con i file parziali") {
			t.Errorf("pack note = %q, want «rimosso con i file parziali»", g.Note)
		}
	})
}

// The dry line of a pack that goes because every episode is imported follows
// the same rule (a complete pack does not come through here in a round, so
// the function is called on its own).
func TestHeldDroppedDryLineFollowsTheCompletenessOfThePack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		complete bool
		want     string
	}{
		{"incomplete", false, "il pacchetto verrebbe tolto con i file parziali"},
		{"complete", true, "il pacchetto verrebbe tolto con i suoi file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			for i := 1; i <= 3; i++ {
				h.imported(t, i, ep720(i), "torrent")
			}
			if c.complete {
				h.completeAll(t)
			} else {
				h.incomplete()
			}
			cc, done, err := h.svc.dropHeldIfAllImported(context.Background(), h.pack, Check{Torrent: h.dl(t, h.pack)}, h.svc.log(), true)
			if err != nil || !done {
				t.Fatalf("done = %v, err = %v", done, err)
			}
			if !strings.Contains(cc.Action, c.want) {
				t.Errorf("action = %q, want it to say %q", cc.Action, c.want)
			}
		})
	}
}

// getFails fails the reading of one torrent, other than by its absence.
type getFails struct {
	Torrents
	hash string
}

func (g getFails) Get(ctx context.Context, id string) (download.Torrent, error) {
	if id == g.hash {
		return download.Torrent{}, errors.New("client unreachable")
	}
	return g.Torrents.Get(ctx, id)
}

// Every writer of a note that a replacement leaves with the mark writes one
// that isNormalReplacementNote knows: a text changed without the constant
// makes the end of the replacement a WARN again, and this test falls.
func TestEveryWriterOfAWaitingNoteIsRecognised(t *testing.T) {
	t.Parallel()
	t.Run("D38, the metadata of the new torrent", func(t *testing.T) {
		w := newWaitEnv(t)
		if n := w.oldGrab(t).Note; !isNormalReplacementNote(n) {
			t.Errorf("note %q is not recognised", n)
		}
	})
	t.Run("D36, adoption over an imported grab", func(t *testing.T) {
		w, old, _ := importedFilm(t)
		plan, err := w.adoptPlan(t, "Rosa.1986.NEW", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.Adopt(context.Background(), plan); err != nil {
			t.Fatal(err)
		}
		if g := w.grabNow(t, old.ID); !g.RemovePending || !isNormalReplacementNote(g.Note) {
			t.Errorf("old grab = %+v, want the mark and a recognised note", g)
		}
	})
	t.Run("D36, retry of a failed swap", func(t *testing.T) {
		w, old, _, dests := failedSwap(t)
		if err := os.Remove(dests[1]); err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.RetryImports(context.Background(), w.req.ID); err != nil {
			t.Fatal(err)
		}
		if g := w.grabNow(t, old.ID); !g.RemovePending || !isNormalReplacementNote(g.Note) {
			t.Errorf("old grab = %+v, want the mark and a recognised note", g)
		}
	})
	t.Run("D36, the note put back when the new one is not missing", func(t *testing.T) {
		g := store.Grab{Note: replaceWaitingNote}
		// waitingAgain writes keptInLibraryNote; the constant is what it writes.
		if !isNormalReplacementNote(keptInLibraryNote) || isNormalReplacementNote(g.Note) {
			t.Errorf("keptInLibraryNote not recognised, or the missing note is")
		}
	})
	t.Run("D42, a pack replaces the episodes", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		e1 := h.imported(t, 1, ep720(1), "torrent")
		h.completeAll(t)
		// The old torrent cannot be read in the round: its mark stays, with
		// the note the pack import wrote.
		h.svc.Torrents = getFails{Torrents: h.svc.Torrents, hash: e1.InfoHash}
		h.check(t)
		g := h.grabNow(t, e1.ID)
		if !g.RemovePending || !isNormalReplacementNote(g.Note) {
			t.Errorf("episode grab = %+v, want the mark and a recognised note", g)
		}
	})
	t.Run("a note of nobody's is not normal", func(t *testing.T) {
		for _, n := range []string{"", "in sostituzione (sostituito a mano): il torrent va ancora tolto", replaceWaitingNote} {
			if isNormalReplacementNote(n) {
				t.Errorf("note %q is recognised", n)
			}
		}
	})
}

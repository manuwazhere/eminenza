package requests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// importedSpecial builds a show of the swap env with its season 0 saved
// (episodes 5 and 6), the special 5 imported (old grab, its torrent complete,
// its file in «Season 00» with its row) and returns the old grab and the dest.
func importedSpecial(t *testing.T) (*swapEnv, store.Grab, string) {
	t.Helper()
	w := newSwapEnv(t, true)
	w.downloads()
	ctx := context.Background()
	eps := []store.Episode{{RequestID: w.req.ID, Season: 0, Episode: 5}, {RequestID: w.req.ID, Season: 0, Episode: 6}}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 0, time.Time{}, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetItem(ctx, w.req.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	old := w.grab(t, 0, 5, "Serie.Finta.S00E05.OLD", store.GrabImported)
	w.torrent(t, old, map[string]string{"Serie.Finta.S00E05.OLD/old.S00E05.mkv": "OLD-VIDEO"})
	dest := filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", "Season 00", "Serie Finta (2025) - S00E05.mkv")
	w.oldFile(t, old, dest, "OLD-VIDEO", 0, 5)
	return w, old, dest
}

// Which imported grabs a target may replace, for specials: the same rules as
// for the episodes of a season, and a special never matches the film nor an
// episode with the same number in another season.
func TestImportedSpecialReplaceRule(t *testing.T) {
	t.Parallel()
	special := func(eps ...int) AdoptTarget { return AdoptTarget{Episodes: eps, Kind: TargetSpecial} }
	cases := []struct {
		name   string
		old    store.Grab
		target AdoptTarget
		ok     bool
	}{
		{"the same special", store.Grab{Episode: 5, Title: "S.S00E05.OLD"}, special(5), true},
		{"two specials by the same two", store.Grab{Episode: 5, Title: "S.S00E05E06.OLD"}, special(5, 6), true},
		{"two specials by the first only", store.Grab{Episode: 5, Title: "S.S00E05E06.OLD"}, special(5), false},
		{"a special by two that include it", store.Grab{Episode: 5, Title: "S.S00E05.OLD"}, special(5, 6), true},
		{"another special", store.Grab{Episode: 5, Title: "S.S00E05.OLD"}, special(6), false},
		{"an episode of season 1 by a special", store.Grab{Season: 1, Episode: 5, Title: "S.S01E05.OLD"}, special(5), false},
		{"the film by a special", store.Grab{Title: "Film.OLD"}, special(5), false},
		{"a special by the film", store.Grab{Episode: 5, Title: "S.S00E05.OLD"}, AdoptTarget{Kind: TargetMovie}, false},
		{"a special by a pack of season 1", store.Grab{Episode: 5, Title: "S.S00E05.OLD"}, AdoptTarget{Season: 1, Kind: TargetSeason}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := importedReplaceable(c.old, nil, c.target); got != c.ok {
				t.Errorf("importedReplaceable = %v, want %v", got, c.ok)
			}
		})
	}
	// The swap criterion itself keeps the film and the specials apart.
	film, special5 := store.Grab{}, store.Grab{Episode: 5}
	if swapMatches(special5, nil, holdingOf(film)) || swapMatches(film, nil, holdingOf(special5)) || !swapMatches(film, nil, holdingOf(film)) || !swapMatches(special5, nil, holdingOf(special5)) {
		t.Error("swapMatches mixes the film and the specials of season 0")
	}
}

// An imported special replaced by another release of the same episode,
// whole: the plan lists its file, nothing goes while the new one downloads,
// and when it is complete the swap puts the new file at the same place
// («Season 00», S00E05), the old torrent goes by the usual decision and
// nothing else changes (no season item, no film item, no schedule row).
func TestImportedSpecialReplacedEndToEnd(t *testing.T) {
	t.Parallel()
	w, old, dest := importedSpecial(t)
	ctx := context.Background()
	newName := "Serie.Finta.S00E05.NEW"
	before := itemKeys(t, w.st, w.req.ID)

	plan, err := w.adoptPlan(t, newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tg := *plan.Target; !tg.IsSpecial() || !slices.Equal(tg.Episodes, []int{5}) {
		t.Fatalf("target = %+v", tg)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != old.ID || !plan.Replaces[0].Imported || !slices.Equal(plan.Replaces[0].LibraryFiles, []string{dest}) {
		t.Fatalf("replaces = %+v, want the old special, imported, with its file", plan.Replaces)
	}
	res, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if g := res.Grab; g.Season != 0 || g.Episode != 5 {
		t.Fatalf("new grab = %+v", g)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabReplaced || !o.RemovePending {
		t.Fatalf("old grab = %+v", o)
	}
	for i := 0; i < 2; i++ {
		w.check(t)
	}
	if len(w.qbt.deletes) != 0 || !w.has(old.InfoHash) {
		t.Fatalf("deletes = %v: nothing may go while the new one downloads", w.qbt.deletes)
	}
	if b, _ := readFile(dest); b != "OLD-VIDEO" {
		t.Fatalf("library file = %q, want the old one", b)
	}

	w.complete(t, hashOf(newName), map[string]string{newName + "/Serie.Finta.S00E05.NEW.mkv": "NEW-VIDEO"})
	w.check(t)
	if g := w.grabNow(t, res.Grab.ID); g.State != store.GrabImported {
		t.Fatalf("new grab = %+v", g)
	}
	if b, _ := readFile(dest); b != "NEW-VIDEO" {
		t.Errorf("library file = %q, want the new one at the same place", b)
	}
	ims, _ := w.st.Imports(ctx, w.req.ID)
	if len(ims) != 1 || ims[0].GrabID != res.Grab.ID || ims[0].Season != 0 || ims[0].Episode != 5 || ims[0].Dest != dest {
		t.Errorf("imports = %+v, want one row of the new grab (0, 5) at %s", ims, dest)
	}
	if want := old.InfoHash + " true"; !slices.Equal(w.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want %s", w.qbt.deletes, want)
	}
	if g := w.grabNow(t, old.ID); g.RemovePending || g.State != store.GrabReplaced {
		t.Errorf("old grab = %+v", g)
	}
	if !slices.Equal(itemKeys(t, w.st, w.req.ID), before) || stateOf(t, w.st, w.req.ID, 0, 5) != store.StateSent {
		t.Errorf("items = %v, want as before %v", itemKeys(t, w.st, w.req.ID), before)
	}
	if sc, _ := w.st.Schedules(ctx, w.req.ID); len(sc) != 0 {
		t.Errorf("schedule = %+v", sc)
	}
	if _, err := os.Stat(filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", "Season 01")); err == nil {
		t.Error("a Season 01 was made")
	}
}

// The plan of a special still asks to replace: without it the imported one
// covers the item.
func TestImportedSpecialNeedsReplace(t *testing.T) {
	t.Parallel()
	w, _, _ := importedSpecial(t)
	_, err := w.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: w.req.ID, Hash: w.partial("Serie.Finta.S00E05.NEW")})
	if !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want ErrAdoptCovered", err)
	}
}

// The film is not replaced by a special nor the other way: an imported
// special does not cover another special.
func TestImportedSpecialIsNotReplacedByAnotherSpecial(t *testing.T) {
	t.Parallel()
	w, _, _ := importedSpecial(t)
	plan, err := w.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: w.req.ID, Hash: w.partial("Serie.Finta.S00E06.NEW")})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 0 {
		t.Errorf("replaces = %+v", plan.Replaces)
	}
}

// «Annulla scelta» on a special chosen over an imported one: the new grab is
// replaced and its release discarded, its torrent goes, the old special is
// imported again with its file untouched, and the item stays sent.
func TestCancelTheReplacementOfAnImportedSpecial(t *testing.T) {
	t.Parallel()
	w, old, dest := importedSpecial(t)
	ctx := context.Background()
	plan, err := w.adoptPlan(t, "Serie.Finta.S00E05.NEW", nil)
	if err != nil {
		t.Fatal(err)
	}
	ares, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	u := ares.Grab
	before := w.snap(t)
	items := itemKeys(t, w.st, w.req.ID)

	cp, res := cancelNow(t, w.svc, w.req.ID, u.ID)
	if cp.Moved || len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != old.ID || cp.Olds[0].How != CancelOldImported || cp.Torrent != CancelTorrentRemove {
		t.Fatalf("plan = %+v", cp)
	}
	if g := w.grabNow(t, u.ID); g.State != store.GrabReplaced || !IsReplacementNote(g.Note) {
		t.Errorf("cancelled grab = %s %q", g.State, g.Note)
	}
	if o := w.grabNow(t, old.ID); o.State != store.GrabImported || o.RemovePending {
		t.Errorf("old grab = %+v, want imported again", o)
	}
	if len(res.Restored) != 1 || res.Restored[0].ID != old.ID {
		t.Errorf("result = %+v", res)
	}
	if want := []string{u.InfoHash + " true"}; !slices.Equal(w.qbt.deletes, want) {
		t.Errorf("deletes = %v, want only the torrent of the new grab", w.qbt.deletes)
	}
	disc, _ := w.st.Discarded(ctx, w.req.ID)
	if !disc[u.ReleaseID] {
		t.Errorf("discarded = %v, want the cancelled release", disc)
	}
	if b, _ := readFile(dest); b != "OLD-VIDEO" || !before.sameLibrary(w.snap(t)) || !w.has(old.InfoHash) {
		t.Error("the library or the old torrent was touched")
	}
	if got := itemKeys(t, w.st, w.req.ID); !slices.Equal(got, items) || stateOf(t, w.st, w.req.ID, 0, 5) != store.StateSent {
		t.Errorf("items = %v, want %v with (0,5) sent", got, items)
	}
	if sc, _ := w.st.Schedules(ctx, w.req.ID); len(sc) != 0 {
		t.Errorf("schedule = %+v: a special never gets a library row", sc)
	}
}

// «Usa questa» on a release of a special whose grab was replaced by hand
// («Ripristina»): its torrent still in the client is taken up again where it
// is, the newer grab of the special is replaced, and nothing of the film
// (0, 0) or of a season appears.
func TestReviveASpecial(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := specialShow(t)
	a := rel("Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-AAA", gibs(2), 10)
	b := rel("Serie.Finta.S00E05.ITA.720p.WEB-DL.x264-BBB", gibs(1), 10)
	var found []store.FoundRelease
	for _, r := range []indexer.Release{a, b} {
		found = append(found, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: r.Title, Indexer: "fake", InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100})
	}
	if err := e.st.ReplaceFound(ctx, e.show.ID, 0, 5, found); err != nil {
		t.Fatal(err)
	}
	idx := &countingIndexer{fakeIndexer: &fakeIndexer{payloads: map[string]indexer.Payload{}}}
	idx.failTitle = map[string]bool{a.Title: true} // the file of the revived one must not be asked for
	e.svc.Indexer = idx
	var resumed []string
	var mu sync.Mutex
	e.svc.Torrents = resumingService{Torrents: e.svc.Torrents, mu: &mu, resumed: &resumed}

	ha := e.ours(a.Title, 0.4)
	e.qbt.Entries[len(e.qbt.Entries)-1].State = download.StatePaused
	hb := e.ours(b.Title, 0.2)
	ga, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[0].ReleaseID, InfoHash: ha, Title: a.Title, Method: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	gb, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[1].ReleaseID, InfoHash: hb, Title: b.Title, Method: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	ga.State, ga.Note, ga.ProgressAt = store.GrabReplaced, "sostituito a mano", e.now.Add(-48*time.Hour)
	if err := e.st.UpdateGrab(ctx, ga); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRemovePending(ctx, ga.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := discardGrab(ctx, e.st, ga, "test"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, e.show.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	items := itemKeys(t, e.st, e.show.ID)

	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: found[0].ReleaseID, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Target.IsSpecial() || plan.Revive == nil || plan.Revive.How != ReviveInClient || plan.Revive.Grab.ID != ga.ID {
		t.Fatalf("plan = target %+v revive %+v", plan.Target, plan.Revive)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != gb.ID {
		t.Fatalf("replaces = %+v, want the newer grab of the special", plan.Replaces)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Revived || res.Grab.ID != ga.ID || !slices.Equal(resumed, []string{ha}) || len(e.qbt.added) != 0 {
		t.Errorf("res = %+v, resumed %v, added %v", res, resumed, e.qbt.added)
	}
	gs := grabsOf2(t, e.st, e.show.ID)
	for _, g := range gs {
		switch g.ID {
		case ga.ID:
			if g.State != store.GrabDownloading || g.RemovePending || g.Season != 0 || g.Episode != 5 {
				t.Errorf("revived grab = %+v", g)
			}
		case gb.ID:
			if g.State != store.GrabReplaced || g.RemovePending {
				t.Errorf("newer grab = %+v", g)
			}
		}
	}
	if len(gs) != 2 || !slices.Contains(e.qbt.deletes, hb+" true") {
		t.Errorf("grabs = %d, deletes = %v", len(gs), e.qbt.deletes)
	}
	if got := itemKeys(t, e.st, e.show.ID); !slices.Equal(got, items) || stateOf(t, e.st, e.show.ID, 0, 5) != store.StateSent {
		t.Errorf("items = %v, want %v", got, items)
	}
}

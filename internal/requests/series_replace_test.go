package requests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// «Prendi la serie completa» replaces the other downloads of its seasons
// (G2-6c, message 403 §6 and 407): one confirmation, an old torrent shared by
// several seasons considered once, an imported season swapped at the import
// of the pack (D36), one in download removed right after, as seedDecision and
// filesVerdict say.

// oldDownload puts in the client a torrent of ours, in the folder of the
// downloads, with a grab of the request in state for each season (each
// asked, its item sent), and returns its hash and the grabs.
func oldDownload(t *testing.T, e *monitorEnv, name string, state store.GrabState, seasons ...int) (string, []store.Grab) {
	t.Helper()
	ctx := context.Background()
	h := hashOf(name)
	tr := downloadtest.Ours(download.Torrent{Hash: h, Name: name, State: download.StateActive, Progress: 0.4, Size: 1 << 30,
		SavePath: e.svc.SavePath, ContentPath: e.svc.SavePath + "/" + name})
	if state != store.GrabDownloading {
		tr.State, tr.Progress = download.StateActive, 1
	}
	e.qbt.Entries = append(e.qbt.Entries, tr)
	var out []store.Grab
	for _, n := range seasons {
		if _, err := itemOf(e.st, e.req.ID, n, 0); errors.Is(err, store.ErrNotFound) {
			askSeason(t, e, n)
		}
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, Season: n, ReleaseID: "old-" + name, InfoHash: h, Title: name, Method: "torrent", State: state})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetItem(ctx, e.req.ID, n, 0, store.StateSent, "inviato"); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return h, out
}

// grabByID is the grab id of the request now.
func grabByID(t *testing.T, e *monitorEnv, id int64) store.Grab {
	t.Helper()
	i := slices.IndexFunc(e.grabs(t), func(g store.Grab) bool { return g.ID == id })
	if i < 0 {
		t.Fatalf("grab %d gone", id)
	}
	return e.grabs(t)[i]
}

// packGrabOf is the grab of season n on the torrent of the pack.
func packGrabOf(t *testing.T, e *monitorEnv, pack store.Grab, n int) store.Grab {
	t.Helper()
	for _, g := range e.grabs(t) {
		if g.Season == n && g.InfoHash == pack.InfoHash && g.State != store.GrabReplaced {
			return g
		}
	}
	t.Fatalf("season %d has no grab of the pack: %+v", n, e.grabs(t))
	return store.Grab{}
}

func seriesPlanOf(t *testing.T, e *monitorEnv, g store.Grab) FailedPlan {
	t.Helper()
	plan, err := e.svc.PlanFailed(context.Background(), e.req.ID, g.ID, FailedSeries)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Series == nil {
		t.Fatalf("plan = %+v", plan)
	}
	return plan
}

// A season in download by another torrent: the plan replaces it, the
// confirmation gives the season its grab on the pack and marks the old one
// replaced in the same transaction, and its torrent goes right after, with
// its files (no other torrent in their place).
func TestSeriesReplacesASeasonInDownload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _, g := duckSeriesEnv(t)
	h, olds := oldDownload(t, e, "DuckTales.S02.ITA.720p", store.GrabDownloading, 2)
	plan := seriesPlanOf(t, e, g)
	sp := plan.Series
	if plan.Problem != "" || len(sp.Seasons) != 4 {
		t.Fatalf("plan = %+v", sp)
	}
	if sn := sp.Seasons[1]; !sn.Busy || sn.Add || sn.Covered != "«DuckTales.S02.ITA.720p» (in download)" {
		t.Errorf("season 2 = %+v", sn)
	}
	if len(sp.Replaces) != 1 || sp.Replaces[0].Grab.ID != olds[0].ID || !sp.Replaces[0].Remove || !sp.Replaces[0].Files || sp.Replaces[0].Imported || sp.Replaces[0].Note != "torrent tolto" {
		t.Fatalf("replaces = %+v", sp.Replaces)
	}
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Replaced.Removed, []string{h}) {
		t.Errorf("result = %+v", res.Replaced)
	}
	if !slices.Equal(e.qbt.deletes, []string{h + " true"}) {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	old := grabByID(t, e, olds[0].ID)
	if old.State != store.GrabReplaced || old.RemovePending || !strings.Contains(old.Note, "sostituito a mano dalla serie completa") {
		t.Errorf("old grab = %+v", old)
	}
	if s2 := packGrabOf(t, e, g, 2); s2.State != store.GrabDownloading {
		t.Errorf("grab of season 2 = %+v", s2)
	}
	if it, err := itemOf(e.st, e.req.ID, 2, 0); err != nil || it.State != store.StateSent || it.Note != "pacchetto serie S01-S04" {
		t.Errorf("season 2 = %+v, %v", it, err)
	}
	if d, err := e.st.Discarded(ctx, e.req.ID); err != nil || !d["old-DuckTales.S02.ITA.720p"] {
		t.Errorf("discarded = %v, %v", d, err)
	}
	if ev := e.events(t); !strings.Contains(ev, EventReplaced) || !strings.Contains(ev, EventSeriesTaken) {
		t.Errorf("events = %s", ev)
	}
}

// An imported season and one in download, in one confirmation: the torrent
// of the imported one is not touched and its library files stay until the
// pack imports season 2 (the swap, D36), then it goes; the one in download
// goes at once.
func TestSeriesReplacesAnImportedSeasonAndOneInDownload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, tv, g := duckSeriesEnv(t)
	hx, imported := oldDownload(t, e, "DuckTales.S02.ITA.DVDRip", store.GrabImported, 2)
	dir := filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", "Season 02")
	lib := filepath.Join(dir, "Serie Finta (2026) - S02E01.avi")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("vecchio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddImport(ctx, store.Import{RequestID: e.req.ID, GrabID: imported[0].ID, Season: 2, Episode: 1, Source: "/downloads/DuckTales.S02.ITA.DVDRip/e01.avi", Dest: lib, Method: "hardlink", Size: 7}); err != nil {
		t.Fatal(err)
	}
	hy, inDownload := oldDownload(t, e, "DuckTales.S03.ITA.720p", store.GrabDownloading, 3)
	plan := seriesPlanOf(t, e, g)
	sp := plan.Series
	if plan.Problem != "" || len(sp.Replaces) != 2 {
		t.Fatalf("plan = %+v", sp)
	}
	if rp := sp.Replaces[0]; rp.Grab.ID != imported[0].ID || !rp.Imported || !slices.Equal(rp.LibraryFiles, []string{lib}) {
		t.Errorf("replace of the imported = %+v", rp)
	}
	if rp := sp.Replaces[1]; rp.Grab.ID != inDownload[0].ID || rp.Imported || !rp.Remove || !rp.Files {
		t.Errorf("replace of the one in download = %+v", rp)
	}
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Replaced.WaitingImport, []string{hx}) || !slices.Equal(res.Replaced.Removed, []string{hy}) {
		t.Errorf("result = %+v", res.Replaced)
	}
	if !slices.Equal(e.qbt.deletes, []string{hy + " true"}) {
		t.Fatalf("deletes = %v", e.qbt.deletes)
	}
	old := grabByID(t, e, imported[0].ID)
	if old.State != store.GrabReplaced || !old.RemovePending {
		t.Errorf("old imported grab = %+v", old)
	}
	s2 := packGrabOf(t, e, g, 2)
	if reps, err := e.st.Replacements(ctx, s2.ID); err != nil || !slices.Equal(reps[imported[0].ID], []string{lib}) {
		t.Errorf("replacement saved for the grab of season 2 = %v, %v", reps, err)
	}
	if _, err := os.Stat(lib); err != nil {
		t.Errorf("the old library file went before the import: %v", err)
	}
	// The monitor: the matching, the import of every season with the swap of
	// season 2, then the old torrent of season 2 goes.
	e.check(t)
	e.svc.MatchPending(ctx)
	e.check(t)
	e.check(t)
	if s2 = grabByID(t, e, s2.ID); s2.State != store.GrabImported {
		t.Fatalf("grab of season 2 = %+v", s2)
	}
	if _, err := os.Stat(lib); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old library file after the swap: %v", err)
	}
	if !slices.Contains(e.qbt.deletes, hx+" true") {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	if old = grabByID(t, e, imported[0].ID); old.RemovePending {
		t.Errorf("old imported grab = %+v", old)
	}
}

// An old pack of seasons 2 and 3: two grabs, one torrent, removed once.
func TestSeriesReplacesASharedOldPackOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _, g := duckSeriesEnv(t)
	h, olds := oldDownload(t, e, "DuckTales.S02-S03.ITA.720p", store.GrabDownloading, 2, 3)
	plan := seriesPlanOf(t, e, g)
	sp := plan.Series
	if plan.Problem != "" || len(sp.Replaces) != 2 {
		t.Fatalf("plan = %+v", sp)
	}
	if a, b := sp.Replaces[0], sp.Replaces[1]; a.Grab.ID != olds[0].ID || !a.Remove || !a.Files || b.Grab.ID != olds[1].ID || b.Remove || b.Note != "torrent già considerato" {
		t.Fatalf("replaces = %+v", sp.Replaces)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.qbt.deletes, []string{h + " true"}) {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	for _, o := range olds {
		if x := grabByID(t, e, o.ID); x.State != store.GrabReplaced || x.RemovePending {
			t.Errorf("old grab = %+v", x)
		}
	}
	for n := 2; n <= 4; n++ {
		packGrabOf(t, e, g, n)
	}
}

// The new pack has seasons 1 and 2 only, the old one 2 and 3: season 2 is
// replaced, and the old torrent stays, with its files, for season 3.
func TestSeriesKeepsAnOldPackForASeasonNotReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _, g := duckSeriesEnv(t)
	old := g
	old.State = store.GrabReplaced
	if err := e.st.UpdateGrab(ctx, old); err != nil {
		t.Fatal(err)
	}
	g.ID, g.Title, g.ReleaseID = 0, "DuckTales Avventure di paperi S01-S02 ITA", "pacchetto-s01-s02"
	g, err := e.st.AddGrab(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	_, olds := oldDownload(t, e, "DuckTales.S02-S03.ITA.720p", store.GrabDownloading, 2, 3)
	plan := seriesPlanOf(t, e, g)
	sp := plan.Series
	if plan.Problem != "" || len(sp.Replaces) != 1 {
		t.Fatalf("plan = %+v (%s)", sp, plan.Problem)
	}
	if rp := sp.Replaces[0]; rp.Grab.ID != olds[0].ID || rp.Remove || rp.Files || rp.Note != "torrent tenuto: serve anche alla stagione 3" {
		t.Fatalf("replace = %+v", rp)
	}
	if _, err := e.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	if x := grabByID(t, e, olds[0].ID); x.State != store.GrabReplaced || x.RemovePending {
		t.Errorf("old grab of season 2 = %+v", x)
	}
	if x := grabByID(t, e, olds[1].ID); x.State != store.GrabDownloading {
		t.Errorf("grab of season 3 = %+v", x)
	}
}

// The plan confirmed is the plan shown, replacements included: an old grab
// whose state changed, or an old torrent that now shares its place with
// another one (its files would stay), is a plan that changed, and nothing
// is done.
func TestSeriesReplacePlanChanged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, e *monitorEnv, old store.Grab)
	}{
		{"state of the old grab", func(t *testing.T, e *monitorEnv, old store.Grab) {
			old.State = store.GrabCompleted
			if err := e.st.UpdateGrab(context.Background(), old); err != nil {
				t.Fatal(err)
			}
		}},
		{"another torrent in the same place", func(t *testing.T, e *monitorEnv, old store.Grab) {
			e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hashOf("altro"), Name: "altro", State: download.StateActive,
				Progress: 0.1, SavePath: e.svc.SavePath, ContentPath: e.svc.SavePath + "/DuckTales.S02.ITA.720p"}))
		}},
		{"another download of the season", func(t *testing.T, e *monitorEnv, old store.Grab) {
			if _, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.req.ID, Season: 2, ReleaseID: "terza", InfoHash: strings.Repeat("d", 40),
				Title: "DuckTales S02 terza", Method: "magnet", State: store.GrabDownloading}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			e, _, _, g := duckSeriesEnv(t)
			_, olds := oldDownload(t, e, "DuckTales.S02.ITA.720p", store.GrabDownloading, 2)
			plan := seriesPlanOf(t, e, g)
			if plan.Problem != "" || len(plan.Series.Replaces) != 1 {
				t.Fatalf("plan = %+v", plan.Series)
			}
			before := len(e.grabs(t))
			tc.change(t, e, olds[0])
			after := len(e.grabs(t))
			if _, err := e.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedChanged) {
				t.Fatalf("confirm = %v, want ErrFailedChanged", err)
			}
			if len(e.qbt.deletes) != 0 || len(e.grabs(t)) != after || after-before > 1 {
				t.Errorf("deletes %v, grabs %d (%d before the change)", e.qbt.deletes, len(e.grabs(t)), before)
			}
			if x := grabByID(t, e, olds[0].ID); x.State == store.GrabReplaced || x.RemovePending {
				t.Errorf("old grab = %+v", x)
			}
			if _, err := itemOf(e.st, e.req.ID, 3, 0); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("season 3 added: %v", err)
			}
		})
	}
}

// An adoption of season 2 over an old pack of seasons 1 and 2: the old
// torrent stays for season 1 (before G2-6c it went with its files).
func TestAdoptKeepsAnOldPackForAnotherSeason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	old := e.ours("Serie.Finta.S01-S02.ITA.720p", 0.5)
	var olds []store.Grab
	for _, n := range []int{1, 2} {
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: n, ReleaseID: "vecchio", InfoHash: old, Title: "Serie Finta S01-S02", Method: "torrent", State: store.GrabDownloading})
		if err != nil {
			t.Fatal(err)
		}
		olds = append(olds, g)
	}
	h := e.ours("Serie.Finta.S02.ITA.1080p", 0.1)
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.show.ID, Hash: h, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != olds[1].ID || plan.Replaces[0].Remove || plan.Replaces[0].Note != "torrent tenuto: serve anche alla stagione 1" {
		t.Fatalf("replaces = %+v", plan.Replaces)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	// A replacement cut halfway on that torrent (the mark left set) keeps it too.
	if err := e.st.SetRemovePending(ctx, olds[1].ID, true); err != nil {
		t.Fatal(err)
	}
	e.svc.finishReplacements(ctx)
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes after the monitor = %v", e.qbt.deletes)
	}
	pending, err := e.st.RemovePendingGrabs(ctx)
	if err != nil || len(pending) != 0 {
		t.Errorf("pending = %+v, %v", pending, err)
	}
}

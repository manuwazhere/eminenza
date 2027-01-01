package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// chooseEnv is an adoptEnv whose search saved two releases of the movie: an
// accepted one and one the scoring refused.
func chooseEnv(t *testing.T) (*adoptEnv, store.FoundRelease, store.FoundRelease) {
	t.Helper()
	e := newAdoptEnv(t)
	good := rel("Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", 4*gib, 10)
	bad := rel("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ENG-GRP", 2*gib, 5)
	fg := store.FoundRelease{ReleaseID: good.ID(), Status: store.FoundAccepted, Title: good.Title, Indexer: "fake", InfoHash: good.InfoHash, DownloadURL: good.DownloadURL, Size: good.Size, Score: 100, Quality: "1080p BluRay"}
	fb := store.FoundRelease{ReleaseID: bad.ID(), Status: store.FoundRejected, Reason: "non italiana (-10000 punti)", Title: bad.Title, Indexer: "fake", InfoHash: bad.InfoHash, DownloadURL: bad.DownloadURL, Size: bad.Size, Score: -10000, Quality: "720p BluRay"}
	if err := e.st.ReplaceFound(context.Background(), e.movie.ID, 0, 0, []store.FoundRelease{fg, fb}); err != nil {
		t.Fatal(err)
	}
	e.svc.Indexer = &fakeIndexer{payloads: map[string]indexer.Payload{
		good.Title: {Torrent: torrentOf(good.Title)},
		bad.Title:  {Torrent: torrentOf(bad.Title)},
	}}
	return e, fg, fb
}

func TestChooseAcceptedReleaseOfAFreeItem(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	ctx := context.Background()
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.added) != 0 || e.item(t, e.movie, 0, 0).State == store.StateSent {
		t.Fatal("the plan changed something")
	}
	if plan.Chosen == nil || plan.Chosen.ReleaseID != fg.ReleaseID || len(plan.Replaces) != 0 {
		t.Errorf("plan = %+v", plan)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	g := res.Grab
	if g.Method != MethodManual || g.ReleaseID != fg.ReleaseID || g.Score != 100 || g.Indexer != "fake" {
		t.Errorf("grab = %+v", g)
	}
	if e.item(t, e.movie, 0, 0).State != store.StateSent || len(e.qbt.added) != 1 {
		t.Errorf("item %+v, added %v", e.item(t, e.movie, 0, 0), e.qbt.added)
	}
	if got := e.events(t, e.movie); got != "chosen" {
		t.Errorf("events = %s", got)
	}
}

func TestChooseRefusedReleaseNeedsOverride(t *testing.T) {
	t.Parallel()
	e, _, fb := chooseEnv(t)
	ctx := context.Background()
	_, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fb.ReleaseID})
	if !errors.Is(err, ErrChooseRefused) || !strings.Contains(err.Error(), "non italiana") {
		t.Fatalf("err = %v, want the refusal with its reason", err)
	}
	e.untouched(t)
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fb.ReleaseID, Override: true})
	if err != nil {
		t.Fatal(err)
	}
	warned := false
	for _, w := range plan.Warnings {
		warned = warned || strings.Contains(w, "scartato questa release (non italiana")
	}
	if !warned {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
}

func TestChooseCoveredItemNeedsReplace(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	e.qbt.addPath = savePath // the new torrent's path is known: the old one goes with its files
	ctx := context.Background()
	oldName := "Il.Nome.Della.Rosa.1986.480p.DVDRip.x264.ITA-OLD"
	old := e.ours(oldName, 0.4)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: oldName, Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")

	_, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want ErrAdoptCovered", err)
	}
	if msg := CoveredMessage(err); strings.Contains(msg, "-replace") || !strings.Contains(msg, "ha già un download") {
		t.Errorf("web message = %q", msg)
	}
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID, Replace: true})
	if err != nil || len(plan.Replaces) != 1 || !plan.Replaces[0].Remove {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := e.st.Grabs(ctx, e.movie.ID)
	if len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].ID != res.Grab.ID || gs[1].Method != MethodManual {
		t.Errorf("grabs = %+v", gs)
	}
	if d, _ := e.st.Discarded(ctx, e.movie.ID); !d[old] {
		t.Errorf("discarded = %v", d)
	}
	if got := e.events(t, e.movie); got != "replaced,chosen" {
		t.Errorf("events = %s", got)
	}

	// An imported download is replaced too (D36, category L; it was
	// ErrAdoptImported): the plan says so and lists its library files.
	e2, fg2, _ := chooseEnv(t)
	e2.svc.Library = &library.Importer{MoviesDir: "/lib/movies"} // an imported grab is replaced only with a library set
	imp, _ := e2.st.AddGrab(ctx, store.Grab{RequestID: e2.movie.ID, ReleaseID: "x", InfoHash: strings.Repeat("a", 40), Title: oldName, Method: "torrent"})
	imp.State = store.GrabImported
	e2.st.UpdateGrab(ctx, imp)
	if err := e2.st.AddImport(ctx, store.Import{RequestID: e2.movie.ID, GrabID: imp.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	plan2, err := e2.svc.PlanChoose(ctx, ChooseRequest{RequestID: e2.movie.ID, ReleaseID: fg2.ReleaseID, Replace: true})
	if err != nil || len(plan2.Replaces) != 1 || !plan2.Replaces[0].Imported || !slices.Equal(plan2.Replaces[0].LibraryFiles, []string{"/lib/movies/Rosa.mkv"}) {
		t.Fatalf("plan = %+v, %v, want the imported grab replaced with its library file", plan2.Replaces, err)
	}
	if _, err := e2.svc.Adopt(ctx, plan2); err != nil {
		t.Fatal(err)
	}
	gs2, _ := e2.st.Grabs(ctx, e2.movie.ID)
	if len(gs2) != 2 || gs2[0].State != store.GrabReplaced || !gs2[0].RemovePending {
		t.Errorf("grabs = %+v, want the old one replaced and marked", gs2)
	}
}

// A search of the server may send a release between the plan and the
// confirmation: the transaction that records the choice sees it and stops.
func TestChooseLosesToADownloadThatCameMeanwhile(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	ctx := context.Background()
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	other := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.1)
	e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: other, InfoHash: other, Title: "altro", Method: "torrent"})
	_, err = e.svc.Adopt(ctx, plan)
	if !errors.Is(err, ErrAdoptChanged) && !errors.Is(err, ErrAdoptCovered) {
		t.Fatalf("err = %v, want the change to be seen", err)
	}
	if gs, _ := e.st.Grabs(ctx, e.movie.ID); len(gs) != 1 {
		t.Errorf("grabs = %+v, want only the one that came first", gs)
	}
}

func TestChooseGoneAndNoIndexer(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	ctx := context.Background()
	if _, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: "nope"}); !errors.Is(err, ErrChooseGone) {
		t.Errorf("err = %v, want ErrChooseGone", err)
	}
	e.svc.Indexer = nil
	if _, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID}); !errors.Is(err, ErrNoIndexer) {
		t.Errorf("err = %v, want ErrNoIndexer", err)
	}
}

// Unlike an adopted torrent, a manual choice that stalls is replaced by the
// monitor with the next accepted release.
func TestManualChoiceThatStallsIsReplacedByTheMonitor(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	ctx := context.Background()
	second := rel("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-DUE", 2*gib, 8)
	found, _ := e.st.Found(ctx, e.movie.ID, 0, 0)
	found = append(found, store.FoundRelease{ReleaseID: second.ID(), Status: store.FoundAccepted, Title: second.Title, Indexer: "fake", InfoHash: second.InfoHash, DownloadURL: second.DownloadURL, Size: second.Size, Score: 100, Quality: "720p BluRay", FoundAt: found[0].FoundAt})
	e.st.ReplaceFound(ctx, e.movie.ID, 0, 0, found)
	e.svc.Indexer.(*fakeIndexer).payloads[second.Title] = indexer.Payload{Torrent: torrentOf(second.Title)}

	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	for i := range e.qbt.Entries {
		e.qbt.Entries[i].State, e.qbt.Entries[i].Availability = download.StateStalled, 0.4
	}
	e.now = e.now.Add(7 * time.Hour)
	rep, err := e.svc.Check(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	c := rep.Checks[0]
	if c.Replacement == nil || c.Replacement.Title != second.Title {
		t.Errorf("check = %+v, want the manual choice replaced by the next release", c)
	}
}

// Another copy of a torrent the request has (message 490), with its own
// release ID and the same info hash (the copy of Il Corallo Blu of a grab
// sent before): «Usa questa copia» is refused before the indexer is asked
// for it, never a plan that replaces the torrent with itself.
func TestChooseCopyOfATorrentSentIsRefusedBeforeFetching(t *testing.T) {
	t.Parallel()
	e, fg, _ := chooseEnv(t)
	ctx := context.Background()
	plan, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: fg.ReleaseID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	found, err := e.st.Found(ctx, e.movie.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	cp := fg
	cp.ReleaseID, cp.Title, cp.Indexer, cp.InfoHash = strings.ToUpper(fg.InfoHash), fg.Title+" copia", "Il Corallo Blu", strings.ToUpper(fg.InfoHash)
	cp.FoundAt = found[0].FoundAt
	if err := e.st.ReplaceFound(ctx, e.movie.ID, 0, 0, append(found, cp)); err != nil {
		t.Fatal(err)
	}
	// Fetching it would fail: the refusal comes before.
	e.svc.Indexer.(*fakeIndexer).failTitle = map[string]bool{cp.Title: true}
	if _, err := e.svc.PlanChoose(ctx, ChooseRequest{RequestID: e.movie.ID, ReleaseID: cp.ReleaseID}); !errors.Is(err, ErrAdoptLinked) {
		t.Fatalf("err = %v, want ErrAdoptLinked", err)
	}
	if len(e.qbt.added) != 1 {
		t.Errorf("added %v, want the first send alone", e.qbt.added)
	}
}

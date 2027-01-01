package requests

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// swapEnv is a monitor env with a library, a movie request (the env's own)
// or a series, and helpers to build the pre-state of a swap straight in the
// store: old grabs replaced with their imports rows and files in the
// library, a new grab completed with its torrent files on disk.
type swapEnv struct {
	*monitorEnv
	im   *library.Importer
	root string
	req  store.Request
}

func newSwapEnv(t *testing.T, series bool) *swapEnv {
	t.Helper()
	e := newMonitorEnv(t)
	root := t.TempDir()
	n, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	im := &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	e.svc.Library = im
	e.qbt.Entries = nil // the blocked torrent of the env is not part of these tests
	e.qbt.files = map[string][]download.File{}
	w := &swapEnv{monitorEnv: e, im: im, root: root, req: e.req}
	if series {
		w.req, _, err = e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2025}, []store.Item{{Season: 1}, {Season: 2}})
		if err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func hashOf(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// grab adds a grab of the request; the movie env's own first grab is not used.
func (w *swapEnv) grab(t *testing.T, season, episode int, title string, state store.GrabState) store.Grab {
	t.Helper()
	g, err := w.st.AddGrab(context.Background(), store.Grab{RequestID: w.req.ID, Season: season, Episode: episode, ReleaseID: title, InfoHash: hashOf(title),
		Title: title, Method: "torrent", State: state, Quality: "WEBDL-1080p"})
	if err != nil {
		t.Fatal(err)
	}
	w.sentFor(t, g)
	return g
}

// replaced marks g as replaced by an adoption, its torrent still to go.
func (w *swapEnv) replaced(t *testing.T, g store.Grab) {
	t.Helper()
	ctx := context.Background()
	if err := w.st.SetGrabState(ctx, g.ID, store.GrabReplaced); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetRemovePending(ctx, g.ID, true); err != nil {
		t.Fatal(err)
	}
	w.sentAll(t)
}

// oldFile puts a file in the library and the imports row of g for it.
func (w *swapEnv) oldFile(t *testing.T, g store.Grab, dest, content string, season, episode int) {
	t.Helper()
	write(t, dest, content)
	if err := w.st.AddImport(context.Background(), store.Import{RequestID: w.req.ID, GrabID: g.ID, Season: season, Episode: episode,
		Source: "/downloads/old/" + filepath.Base(dest), Dest: dest, Method: "hardlink", Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	w.sentAll(t)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sentAll is sentFor for every grab there is: the tests build the old one, its
// files and the new one in any order.
func (w *swapEnv) sentAll(t *testing.T) {
	t.Helper()
	grabs, err := w.st.Grabs(context.Background(), w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		w.sentFor(t, g)
	}
}

// sentFor saves for g, on its way and not chosen by hand, the older grabs
// replaced in the library that it covers, as the service does when it records it.
func (w *swapEnv) sentFor(t *testing.T, g store.Grab) {
	t.Helper()
	if byHand(g) || g.State == store.GrabHeld && g.Method != MethodUpgrade || g.State == store.GrabReplaced || inTheLibrary(g) {
		return
	}
	grabs, err := w.st.Grabs(context.Background(), w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := w.st.Imports(context.Background(), w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range grabs {
		if o.ID >= g.ID || o.State != store.GrabReplaced || !swapMatches(o, imports, holdingOf(g)) {
			continue
		}
		var dests []string
		for _, im := range rowsOf(o, imports) {
			dests = append(dests, im.Dest)
		}
		if err := w.st.SaveReplacement(context.Background(), w.req.ID, g.ID, o.ID, dests); err != nil {
			t.Fatal(err)
		}
	}
}

// torrent makes the torrent of g complete, its files on disk and known to the fake client.
func (w *swapEnv) torrent(t *testing.T, g store.Grab, files map[string]string) {
	t.Helper()
	w.sentFor(t, g)
	save := filepath.Join(w.root, "downloads")
	var qf []download.File
	for name, content := range files {
		write(t, filepath.Join(save, filepath.FromSlash(name)), content)
		qf = append(qf, download.File{Name: name, Size: int64(len(content)), Progress: 1, Wanted: true})
	}
	w.qbt.Entries = append(w.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: g.InfoHash, Name: g.Title, State: download.StateActive, Progress: 1, SavePath: save,
		ContentPath: filepath.Join(save, g.Title)}))
	w.qbt.files[g.InfoHash] = qf
}

// planned is what the import of g would do now.
func (w *swapEnv) planned(t *testing.T, g store.Grab) []library.Item {
	t.Helper()
	tr := w.dl(t, g)
	items, err := w.svc.planImport(context.Background(), g, tr)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (w *swapEnv) dl(t *testing.T, g store.Grab) *download.Torrent {
	t.Helper()
	ts, err := w.svc.Torrents.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i := range ts {
		if ts[i].Has(g.IDs()...) {
			return &ts[i]
		}
	}
	t.Fatalf("no torrent for %s", g.Title)
	return nil
}

// importNow runs the import of g as the monitor would, without the rest of a round.
func (w *swapEnv) importNow(t *testing.T, g store.Grab) (store.Grab, string) {
	t.Helper()
	return w.svc.importGrab(context.Background(), g, w.dl(t, g), w.svc.log(), false)
}

// fresh is a new service on the same store, library and fake client: what a restart gives.
func (w *swapEnv) fresh() *Service {
	return &Service{Store: w.st, Indexer: w.ix, Torrents: w.svc.Torrents, StallAfter: w.svc.StallAfter, SavePath: w.svc.SavePath, Library: w.im,
		Now: w.svc.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func (w *swapEnv) grabNow(t *testing.T, id int64) store.Grab {
	t.Helper()
	gs, err := w.st.Grabs(context.Background(), w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("no grab %d", id)
	return store.Grab{}
}

// libSnap is the library (relative path -> content) and the imports rows
// ("grab:relative dest") of the whole request, and the grab states.
type libSnap struct {
	Files   map[string]string
	Imports []string
	States  map[int64]string
}

func (w *swapEnv) snap(t *testing.T) libSnap {
	t.Helper()
	s := libSnap{Files: map[string]string{}, States: map[int64]string{}}
	for _, dir := range []string{w.im.MoviesDir, w.im.TVDir} {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				b, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(w.root, p)
				s.Files[rel] = string(b)
			}
			return nil
		})
	}
	ims, err := w.st.Imports(context.Background(), w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range ims {
		rel, _ := filepath.Rel(w.root, im.Dest)
		s.Imports = append(s.Imports, fmt.Sprintf("%d:%s", im.GrabID, rel))
	}
	sort.Strings(s.Imports)
	gs, _ := w.st.Grabs(context.Background(), w.req.ID)
	for _, g := range gs {
		s.States[g.ID] = string(g.State)
	}
	return s
}

func (s libSnap) String() string {
	var b strings.Builder
	var names []string
	for n := range s.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(&b, "  %s = %q\n", n, s.Files[n])
	}
	fmt.Fprintf(&b, "  imports %v\n  states %v\n", s.Imports, s.States)
	return b.String()
}

// sameLibrary compares files and imports (not the grab states).
func (s libSnap) sameLibrary(o libSnap) bool {
	if len(s.Files) != len(o.Files) || !slices.Equal(s.Imports, o.Imports) {
		return false
	}
	for k, v := range s.Files {
		if ov, ok := o.Files[k]; !ok || ov != v {
			return false
		}
	}
	return true
}

// noLeftovers fails on a hidden file or a ".partial" in the library, and on an
// imports row whose file is missing.
func (w *swapEnv) noLeftovers(t *testing.T, when string) {
	t.Helper()
	for _, dir := range []string{w.im.MoviesDir, w.im.TVDir} {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && (strings.HasPrefix(d.Name(), ".") || strings.HasSuffix(d.Name(), ".partial")) {
				t.Errorf("%s: temporary file left: %s", when, p)
			}
			return nil
		})
	}
	ims, _ := w.st.Imports(context.Background(), w.req.ID)
	for _, im := range ims {
		if _, err := os.Stat(im.Dest); err != nil {
			t.Errorf("%s: imports row for a missing file: %s", when, im.Dest)
		}
	}
}

func (w *swapEnv) noJournal(t *testing.T, when string) {
	t.Helper()
	if sws, err := w.st.ListSwaps(context.Background()); err != nil || len(sws) != 0 {
		t.Errorf("%s: journal left: %+v, %v", when, sws, err)
	}
}

// --- scenarios ---

type scenario struct {
	*swapEnv
	newGrab  store.Grab
	oldGrabs []store.Grab
	// oldOnly are library files of the old grabs that the swap must remove;
	// keep are files of the library that are in no old row and must stay.
	oldOnly, keep []string
	newDests      []string
}

func movieDir(w *swapEnv) string {
	return filepath.Join(w.im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]")
}

// movieSameNames: the old movie has the video and the .it.srt under the same
// names the new one gets, and an .en.srt only the old one has; a poster is in
// no row.
func movieSameNames(t *testing.T) *scenario {
	w := newSwapEnv(t, false)
	old := w.grab(t, 0, 0, "Rosa.1986.OLD", store.GrabReplaced)
	w.replaced(t, old)
	ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabCompleted)
	w.torrent(t, ng, map[string]string{"Rosa/rosa.1986.mkv": "NEW-VIDEO-LONGER", "Rosa/ita.srt": "NEW-SUB"})
	d := filepath.Join(movieDir(w), "Il nome della rosa (1986)")
	w.oldFile(t, old, d+".mkv", "OLD-VIDEO", 0, 0)
	w.oldFile(t, old, d+".it.srt", "OLD-SUB", 0, 0)
	w.oldFile(t, old, d+".en.srt", "OLD-EN", 0, 0)
	write(t, filepath.Join(movieDir(w), "poster.jpg"), "POSTER")
	return &scenario{swapEnv: w, newGrab: ng, oldGrabs: []store.Grab{old}, oldOnly: []string{d + ".en.srt"},
		keep: []string{filepath.Join(movieDir(w), "poster.jpg")}, newDests: []string{d + ".mkv", d + ".it.srt"}}
}

// movieOtherExtension: the old video is an .avi, the new one an .mkv.
func movieOtherExtension(t *testing.T) *scenario {
	w := newSwapEnv(t, false)
	old := w.grab(t, 0, 0, "Rosa.1986.OLD", store.GrabReplaced)
	w.replaced(t, old)
	ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabCompleted)
	w.torrent(t, ng, map[string]string{"Rosa/rosa.1986.mkv": "NEW-VIDEO", "Rosa/ita.srt": "NEW-SUB-2"})
	d := filepath.Join(movieDir(w), "Il nome della rosa (1986)")
	w.oldFile(t, old, d+".avi", "OLD-VIDEO", 0, 0)
	w.oldFile(t, old, d+".it.srt", "OLD-SUB", 0, 0)
	return &scenario{swapEnv: w, newGrab: ng, oldGrabs: []store.Grab{old}, oldOnly: []string{d + ".avi"}, newDests: []string{d + ".mkv", d + ".it.srt"}}
}

// seasonPack: episodes 1 and 2 of season 1 are in the library from two grabs;
// the pack has episodes 1 to 3 and a subtitle for the first. Episode 1 was an
// .mp4 (old only), episode 2 has the name the pack gives. Season 2 and the
// poster are in no replaced grab.
func seasonPack(t *testing.T) *scenario {
	w := newSwapEnv(t, true)
	e1 := w.grab(t, 1, 1, "Serie.Finta.S01E01.OLD", store.GrabReplaced)
	e2 := w.grab(t, 1, 2, "Serie.Finta.S01E02.OLD", store.GrabReplaced)
	w.replaced(t, e1)
	w.replaced(t, e2)
	s2 := w.grab(t, 2, 1, "Serie.Finta.S02E01.GOOD", store.GrabImported)
	ng := w.grab(t, 1, 0, "Serie.Finta.S01.NEW", store.GrabCompleted)
	w.torrent(t, ng, map[string]string{
		"Serie.Finta.S01/Serie.Finta.S01E01.mkv": "NEW-E1", "Serie.Finta.S01/Serie.Finta.S01E02.mkv": "NEW-E2-LONGER",
		"Serie.Finta.S01/Serie.Finta.S01E03.mkv": "NEW-E3", "Serie.Finta.S01/Serie.Finta.S01E01.ita.srt": "NEW-SUB-E1",
	})
	var dests []string
	for _, it := range w.planned(t, ng) {
		dests = append(dests, it.Dest)
	}
	bySuffix := func(s string) string {
		for _, d := range dests {
			if strings.HasSuffix(d, s) {
				return d
			}
		}
		t.Fatalf("no planned dest ending %s in %v", s, dests)
		return ""
	}
	d1, d2 := bySuffix("S01E01.mkv"), bySuffix("S01E02.mkv")
	old1 := strings.TrimSuffix(d1, ".mkv") + ".mp4"
	w.oldFile(t, e1, old1, "OLD-E1", 1, 1)
	w.oldFile(t, e2, d2, "OLD-E2", 1, 2)
	other := filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", "Season 02", "Serie Finta - S02E01.mkv")
	w.oldFile(t, s2, other, "S2-E1", 2, 1)
	poster := filepath.Join(w.im.TVDir, "Serie Finta (2025) [tmdbid-7]", "poster.jpg")
	write(t, poster, "POSTER")
	return &scenario{swapEnv: w, newGrab: ng, oldGrabs: []store.Grab{e1, e2}, oldOnly: []string{old1}, keep: []string{other, poster}, newDests: dests}
}

func (sc *scenario) importIt(t *testing.T) (store.Grab, string) {
	t.Helper()
	return sc.importNow(t, sc.newGrab)
}

// afterSwapChecks are what must hold once the swap is whole.
func (sc *scenario) afterSwapChecks(t *testing.T, when string, before, after libSnap) {
	t.Helper()
	for _, p := range sc.oldOnly {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s: old file not removed: %s", when, p)
		}
	}
	for _, p := range sc.keep {
		rel, _ := filepath.Rel(sc.root, p)
		if got, ok := after.Files[rel]; !ok || got != before.Files[rel] {
			t.Errorf("%s: file of the library in no old row touched: %s", when, p)
		}
	}
	for _, d := range sc.newDests {
		rel, _ := filepath.Rel(sc.root, d)
		if got := after.Files[rel]; !strings.HasPrefix(got, "NEW") {
			t.Errorf("%s: new file missing or old at %s: %q", when, rel, got)
		}
	}
	for _, im := range after.Imports {
		for _, og := range sc.oldGrabs {
			if strings.HasPrefix(im, fmt.Sprintf("%d:", og.ID)) {
				t.Errorf("%s: imports row of an old grab left: %s", when, im)
			}
		}
	}
	sc.noLeftovers(t, when)
	sc.noJournal(t, when)
}

// --- tests ---

func TestSwapMovieSameNames(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	before := sc.snap(t)
	g, note := sc.importIt(t)
	if g.State != store.GrabImported || !strings.Contains(note, "2 file importati") {
		t.Fatalf("grab = %+v, note %q", g, note)
	}
	after := sc.snap(t)
	sc.afterSwapChecks(t, "after", before, after)
	d := filepath.Join(movieDir(sc.swapEnv), "Il nome della rosa (1986)")
	rel := func(p string) string { r, _ := filepath.Rel(sc.root, p); return r }
	if after.Files[rel(d+".it.srt")] != "NEW-SUB" {
		t.Errorf("the new .it.srt is not at its name: %v", after.Files)
	}
	for name := range after.Files {
		if strings.Contains(name, ".2.") {
			t.Errorf("a numbered name: %s", name)
		}
	}
	if len(after.Imports) != 2 || after.Imports[0] != fmt.Sprintf("%d:%s", sc.newGrab.ID, rel(d+".it.srt")) {
		t.Errorf("imports = %v", after.Imports)
	}
	if got := sc.grabNow(t, sc.newGrab.ID); got.State != store.GrabImported {
		t.Errorf("saved grab = %+v", got)
	}
	if !strings.Contains(sc.events(t), "imported") {
		t.Errorf("events = %s", sc.events(t))
	}
	// The new file is the one of the torrent (a hardlink), not a copy of the old.
	src := filepath.Join(sc.root, "downloads", "Rosa", "rosa.1986.mkv")
	a, _ := os.Stat(src)
	b, _ := os.Stat(d + ".mkv")
	if !os.SameFile(a, b) {
		t.Error("the new video is not a hardlink of the torrent file")
	}
}

func TestSwapMovieOtherExtension(t *testing.T) {
	t.Parallel()
	sc := movieOtherExtension(t)
	before := sc.snap(t)
	if g, _ := sc.importIt(t); g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	sc.afterSwapChecks(t, "after", before, sc.snap(t))
}

// The test of 27 November: episodes imported one by one, replaced by a pack.
func TestSwapSeasonPackReplacesImportedEpisodes(t *testing.T) {
	t.Parallel()
	sc := seasonPack(t)
	before := sc.snap(t)
	if g, _ := sc.importIt(t); g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	after := sc.snap(t)
	sc.afterSwapChecks(t, "after", before, after)
	if len(after.Imports) != 5 { // 3 episodes, 1 subtitle, season 2
		t.Errorf("imports = %v", after.Imports)
	}
	// The old grabs stay replaced: their torrents are for the replacement logic.
	for _, og := range sc.oldGrabs {
		if got := sc.grabNow(t, og.ID); got.State != store.GrabReplaced {
			t.Errorf("old grab = %+v", got)
		}
	}
}

// A plain import (nothing replaced) never touches the journal.
func TestPlainImportDoesNotUseTheJournal(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	withLibrary(t, e, map[string]int{"Rosa/rosa.1986.mkv": 100})
	e.svc.swapStep = func(step string, n int) error {
		t.Errorf("swap step %s on a plain import", step)
		return nil
	}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	if sws, _ := e.st.ListSwaps(context.Background()); len(sws) != 0 {
		t.Errorf("journal = %+v", sws)
	}
}

// A replaced grab without imports rows, or of another season, is not an old grab.
func TestOldGrabsCriterion(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	ctx := context.Background()
	noRows := w.grab(t, 1, 1, "A.S01E01", store.GrabReplaced)
	other := w.grab(t, 2, 0, "B.S02", store.GrabReplaced)
	w.oldFile(t, other, filepath.Join(w.im.TVDir, "s2.mkv"), "x", 2, 1)
	ep5 := w.grab(t, 1, 5, "C.S01E05", store.GrabReplaced)
	w.oldFile(t, ep5, filepath.Join(w.im.TVDir, "e5.mkv"), "x", 1, 5)
	pack := w.grab(t, 1, 0, "D.S01", store.GrabReplaced)
	w.oldFile(t, pack, filepath.Join(w.im.TVDir, "pack - S01E01.mkv"), "x", 1, 1)
	active := w.grab(t, 1, 3, "E.S01E03", store.GrabImported)
	w.oldFile(t, active, filepath.Join(w.im.TVDir, "e3.mkv"), "x", 1, 3)
	_ = noRows
	ng3 := w.grab(t, 1, 3, "F.S01E03", store.GrabCompleted)
	got, err := w.svc.oldGrabsToReplace(ctx, ng3)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, g := range got {
		ids = append(ids, g.ID)
	}
	// Not the pack (CommitSwap deletes every row of a replaced grab: the
	// other episodes of the pack would be lost), not ep5 (another episode),
	// not s2, not the imported one.
	if len(ids) != 0 {
		t.Errorf("old grabs of an episode 3 = %v, want none (an old pack never matches a single episode)", ids)
	}
	ngPack := w.grab(t, 1, 0, "G.S01", store.GrabCompleted)
	got, _ = w.svc.oldGrabsToReplace(ctx, ngPack)
	ids = nil
	for _, g := range got {
		ids = append(ids, g.ID)
	}
	if !slices.Equal(ids, []int64{ep5.ID, pack.ID}) {
		t.Errorf("old grabs of a pack = %v, want %d and %d", ids, ep5.ID, pack.ID)
	}
	ep3 := w.grab(t, 1, 3, "H.S01E03", store.GrabReplaced)
	w.oldFile(t, ep3, filepath.Join(w.im.TVDir, "e3old.mkv"), "x", 1, 3)
	ng3b := w.grab(t, 1, 3, "I.S01E03", store.GrabCompleted)
	got, _ = w.svc.oldGrabsToReplace(ctx, ng3b)
	ids = nil
	for _, g := range got {
		ids = append(ids, g.ID)
	}
	if !slices.Equal(ids, []int64{ep3.ID}) {
		t.Errorf("old grabs of an episode 3 with an old episode 3 = %v, want only %d", ids, ep3.ID)
	}
}

// swap with no old grabs is just journalled placing.
func TestSwapWithNothingToReplace(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, false)
	ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabCompleted)
	w.torrent(t, ng, map[string]string{"Rosa/rosa.1986.mkv": "NEW-VIDEO"})
	items := w.planned(t, ng)
	var steps []string
	w.svc.swapStep = func(step string, n int) error { steps = append(steps, step); return nil }
	g, _ := w.svc.swap(context.Background(), w.req, ng, items, nil, w.svc.log())
	if g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	if !slices.Contains(steps, "begin") || !slices.Contains(steps, "finish") {
		t.Errorf("steps = %v", steps)
	}
	b, err := os.ReadFile(items[0].Dest)
	if err != nil || string(b) != "NEW-VIDEO" {
		t.Errorf("dest = %q, %v", b, err)
	}
	w.noLeftovers(t, "after")
	w.noJournal(t, "after")
	// A dest taken by another file: ErrExists, as for any import, no effect.
	ng2 := w.grab(t, 0, 0, "Rosa.1986.NEW2", store.GrabCompleted)
	w.torrent(t, ng2, map[string]string{"Rosa2/rosa.1986.mkv": "OTHER"})
	g2, _ := w.svc.swap(context.Background(), w.req, ng2, w.planned(t, ng2), nil, w.svc.log())
	if g2.State != store.GrabImportFailed || !strings.Contains(g2.Note, "import non riuscito") {
		t.Errorf("grab = %+v", g2)
	}
	if b, _ := os.ReadFile(items[0].Dest); string(b) != "NEW-VIDEO" {
		t.Error("existing file overwritten")
	}
	w.noLeftovers(t, "after the refused one")
}

// movieForeignSubtitle: the old movie has only its video in the rows; a
// subtitle at the name of the new .it.srt belongs to nobody.
func movieForeignSubtitle(t *testing.T) *scenario {
	w := newSwapEnv(t, false)
	old := w.grab(t, 0, 0, "Rosa.1986.OLD", store.GrabReplaced)
	w.replaced(t, old)
	ng := w.grab(t, 0, 0, "Rosa.1986.NEW", store.GrabCompleted)
	w.torrent(t, ng, map[string]string{"Rosa/rosa.1986.mkv": "NEW-VIDEO", "Rosa/ita.srt": "NEW-SUB"})
	d := filepath.Join(movieDir(w), "Il nome della rosa (1986)")
	w.oldFile(t, old, d+".mkv", "OLD-VIDEO", 0, 0)
	write(t, d+".it.srt", "NOBODYS")
	return &scenario{swapEnv: w, newGrab: ng, oldGrabs: []store.Grab{old}}
}

// The import fails before the commit: nothing changes for the old, which are
// imported again, their mark of removal off; the new grab is import_failed.
func TestSwapFailureLeavesTheOldIntact(t *testing.T) {
	t.Parallel()
	failures := map[string]func(t *testing.T) *scenario{
		"a dest held by a file of nobody's": movieForeignSubtitle,
		"the second link fails": func(t *testing.T) *scenario {
			sc := movieSameNames(t)
			calls := 0
			sc.im.Link = func(o, n string) error {
				calls++
				if calls == 2 {
					return errors.New("disk on fire")
				}
				return os.Link(o, n)
			}
			return sc
		},
		"an old file outside the library": func(t *testing.T) *scenario {
			sc := movieSameNames(t)
			outside := filepath.Join(sc.root, "elsewhere", "precious.mkv")
			write(t, outside, "PRECIOUS")
			sc.oldFile(t, sc.oldGrabs[0], outside, "PRECIOUS", 0, 0)
			return sc
		},
	}
	for name, build := range failures {
		t.Run(name, func(t *testing.T) {
			sc := build(t)
			before := sc.snap(t)
			g, note := sc.importIt(t)
			if g.State != store.GrabImportFailed || g.Note != "sostituzione non fatta: import non riuscito, resta quello di prima" || note != g.Note {
				t.Fatalf("grab = %+v, note %q", g, note)
			}
			after := sc.snap(t)
			if !before.sameLibrary(after) {
				t.Errorf("the library or its rows changed:\nbefore\n%safter\n%s", before, after)
			}
			sc.noLeftovers(t, "after the failure")
			sc.noJournal(t, "after the failure")
			for _, og := range sc.oldGrabs {
				got := sc.grabNow(t, og.ID)
				if got.State != store.GrabImported || got.RemovePending {
					t.Errorf("old grab = %+v", got)
				}
			}
			if got := sc.grabNow(t, sc.newGrab.ID); got.State != store.GrabImportFailed || got.Note != g.Note {
				t.Errorf("saved new grab = %+v", got)
			}
			if ev := sc.events(t); !strings.HasSuffix(ev, "import_error") {
				t.Errorf("events = %s", ev)
			}
			if b, err := os.ReadFile(filepath.Join(sc.root, "elsewhere", "precious.mkv")); err == nil && string(b) != "PRECIOUS" {
				t.Error("a file outside the library was touched")
			}
			if b, err := os.ReadFile(filepath.Join(movieDir(sc.swapEnv), "Il nome della rosa (1986).it.srt")); err == nil && name == "a dest held by a file of nobody's" && string(b) != "NOBODYS" {
				t.Error("a file in no old row was overwritten")
			}
		})
	}
}

// A journal makes the import wait: no importGrab, no RetryImports.
func TestNoImportWhileTheJournalHasRows(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	ctx := context.Background()
	stop := errors.New("cut")
	sc.svc.swapStep = func(step string, n int) error {
		if step == "begin" {
			return stop
		}
		return nil
	}
	sc.importIt(t)
	sc.svc.swapStep = nil
	before := sc.snap(t)
	if has, _ := sc.st.HasSwapForGrab(ctx, sc.newGrab.ID); !has {
		t.Fatal("no journal")
	}
	g, note := sc.importIt(t)
	if g.State != store.GrabCompleted || !strings.Contains(note, "sostituzione in corso") {
		t.Errorf("grab = %+v, note %q", g, note)
	}
	if !before.sameLibrary(sc.snap(t)) {
		t.Error("an import went on under a journal")
	}
	// RetryImports skips a grab with a journal.
	sc.st.SetGrabState(ctx, sc.newGrab.ID, store.GrabImportFailed)
	if n, err := sc.svc.RetryImports(ctx, sc.req.ID); err == nil || n != 0 {
		t.Errorf("RetryImports = %d, %v", n, err)
	}
	if got := sc.grabNow(t, sc.newGrab.ID); got.State != store.GrabImportFailed {
		t.Errorf("grab = %+v", got)
	}
}

// A request held by another process is left to the next round.
func TestRecoveryLeavesABusyRequest(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	stop := errors.New("cut")
	sc.svc.swapStep = func(step string, n int) error {
		if step == "temp" {
			return stop
		}
		return nil
	}
	sc.importIt(t)
	unlock, err := sc.st.RequestLocks().Lock(context.Background(), sc.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.fresh().recoverSwaps(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sws, _ := sc.st.ListSwaps(context.Background()); len(sws) != 1 {
		t.Errorf("a busy request was resumed: %+v", sws)
	}
	unlock()
	if err := sc.fresh().recoverSwaps(context.Background()); err != nil {
		t.Fatal(err)
	}
	sc.noJournal(t, "after")
	sc.noLeftovers(t, "after")
}

// A committed swap that lost its temporary file, its dest and its source
// needs a person: import_failed with a note, once, the journal stays.
func TestSwapStuckWhenTheSourceIsGone(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	ctx := context.Background()
	stop := errors.New("cut")
	sc.svc.swapStep = func(step string, n int) error {
		if step == "commit" {
			return stop
		}
		return nil
	}
	sc.importIt(t)
	sws, _ := sc.st.ListSwaps(ctx)
	if len(sws) != 1 || sws[0].State != store.SwapCommitted {
		t.Fatalf("journal = %+v", sws)
	}
	f := sws[0].Files[0]
	os.Remove(f.Temp)
	os.Remove(f.Dest) // the old one is gone too
	os.Remove(f.Source)
	// the torrent file is also the other name of the temp: gone
	for range 2 {
		if err := sc.fresh().recoverSwaps(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if sws, _ := sc.st.ListSwaps(ctx); len(sws) != 1 {
		t.Errorf("the journal of a swap needing a person was deleted: %+v", sws)
	}
	g := sc.grabNow(t, sc.newGrab.ID)
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "intervento a mano") {
		t.Errorf("grab = %+v", g)
	}
	if n := strings.Count(sc.events(t), "import_error"); n != 1 {
		t.Errorf("events = %s", sc.events(t))
	}
}

// --- cuts ---

// swapSteps runs the swap of a scenario to the end and lists its steps.
func swapSteps(t *testing.T, build func(*testing.T) *scenario) []string {
	sc := build(t)
	var steps []string
	sc.svc.swapStep = func(step string, n int) error {
		steps = append(steps, fmt.Sprintf("%s/%d", step, n))
		return nil
	}
	if g, _ := sc.importIt(t); g.State != store.GrabImported {
		t.Fatalf("the reference swap failed: %+v", g)
	}
	return steps
}

// Cut after every step: the stop leaves disk and database as they are, a new
// service goes back (placing) or forward (committed), and a second pass of
// the recovery changes nothing.
func TestSwapCutAfterEveryStep(t *testing.T) {
	t.Parallel()
	scenarios := map[string]func(*testing.T) *scenario{"movie": movieSameNames, "movie other extension": movieOtherExtension, "pack": seasonPack, "double over two": doubleOverTwo}
	for name, build := range scenarios {
		steps := swapSteps(t, build)
		ref := build(t)
		refBefore := ref.snap(t)
		ref.importIt(t)
		refAfter := ref.snap(t)
		for k, cutAt := range steps {
			t.Run(fmt.Sprintf("%s/cut after %s", name, cutAt), func(t *testing.T) {
				sc := build(t)
				before := sc.snap(t)
				ctx := context.Background()
				i := 0
				stop := errors.New("cut here")
				sc.svc.swapStep = func(step string, n int) error {
					if i++; i == k+1 {
						return stop
					}
					return nil
				}
				sc.importIt(t)
				sc.svc.swapStep = nil
				committed := false
				if sws, _ := sc.st.ListSwaps(ctx); len(sws) == 1 {
					committed = sws[0].State == store.SwapCommitted
				} else if len(sws) == 0 && cutAt != fmt.Sprintf("finish/%d", 0) {
					t.Fatalf("journal = %+v", sws)
				} else {
					committed = true
				}
				// The old is never gone without the new in place.
				cutNow := sc.snap(t)
				oldMissing := false
				for _, p := range append(slices.Clone(sc.oldOnly), nil...) {
					if _, err := os.Lstat(p); err != nil {
						oldMissing = true
					}
				}
				if oldMissing {
					for _, d := range sc.newDests {
						rel, _ := filepath.Rel(sc.root, d)
						if !strings.HasPrefix(cutNow.Files[rel], "NEW") {
							t.Errorf("an old file is gone and %s is not new yet", rel)
						}
					}
				}
				if !committed && !cutNow.sameLibrary(before) && !strings.HasPrefix(cutAt, "begin") && !strings.HasPrefix(cutAt, "temp") {
					t.Errorf("a swap not committed changed the library or the rows:\n%s", cutNow)
				}

				// A new service: the recovery of a round.
				if err := sc.fresh().recoverSwaps(ctx); err != nil {
					t.Fatal(err)
				}
				first := sc.snap(t)
				sc.noLeftovers(t, "after the recovery")
				sc.noJournal(t, "after the recovery")
				if committed {
					if !first.sameLibrary(refAfter) {
						t.Errorf("committed: after the recovery\n%swant\n%s", first, refAfter)
					}
					if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabImported {
						t.Errorf("committed: new grab = %+v", g)
					}
				} else {
					if !first.sameLibrary(refBefore) {
						t.Errorf("placing: after the recovery\n%swant\n%s", first, refBefore)
					}
					if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabCompleted {
						t.Errorf("placing: new grab = %+v", g)
					}
				}
				// Twice is the same.
				if err := sc.fresh().recoverSwaps(ctx); err != nil {
					t.Fatal(err)
				}
				if second := sc.snap(t); !second.sameLibrary(first) || fmt.Sprint(second.States) != fmt.Sprint(first.States) {
					t.Errorf("a second recovery changed things:\n%swas\n%s", second, first)
				}
				// A round of the monitor finishes the job: the new grab ends imported.
				if _, err := sc.fresh().Check(ctx, false); err != nil {
					t.Fatal(err)
				}
				final := sc.snap(t)
				if !final.sameLibrary(refAfter) {
					t.Errorf("after a round of the monitor\n%swant\n%s", final, refAfter)
				}
				sc.afterSwapChecks(t, "final", before, final)
				if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabImported {
					t.Errorf("final new grab = %+v", g)
				}
			})
		}
	}
}

// The recovery is itself cut after every step and finished by another: same end.
func TestRecoveryCutAfterEveryStep(t *testing.T) {
	t.Parallel()
	build := seasonPack
	ref := build(t)
	ref.importIt(t)
	refAfter := ref.snap(t)
	stop := errors.New("cut")
	// Cut the swap right after its commit, then count the steps of the recovery.
	cut := func() *scenario {
		sc := build(t)
		sc.svc.swapStep = func(step string, n int) error {
			if step == "commit" {
				return stop
			}
			return nil
		}
		sc.importIt(t)
		sc.svc.swapStep = nil
		return sc
	}
	var steps []string
	sc := cut()
	r := sc.fresh()
	r.swapStep = func(step string, n int) error { steps = append(steps, step); return nil }
	if err := r.recoverSwaps(context.Background()); err != nil {
		t.Fatal(err)
	}
	for k := range steps {
		t.Run(fmt.Sprintf("cut after recovery step %d %s", k, steps[k]), func(t *testing.T) {
			sc := cut()
			i := 0
			r := sc.fresh()
			r.swapStep = func(step string, n int) error {
				if i++; i == k+1 {
					return stop
				}
				return nil
			}
			if err := r.recoverSwaps(context.Background()); !errors.Is(err, stop) {
				t.Fatalf("recoverSwaps = %v", err)
			}
			if err := sc.fresh().recoverSwaps(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := sc.snap(t); !got.sameLibrary(refAfter) {
				t.Errorf("after the second recovery\n%swant\n%s", got, refAfter)
			}
			sc.noLeftovers(t, "after")
			sc.noJournal(t, "after")
		})
	}
}

// A temporary file lost after the commit is made again from the source, and
// recovery of a swap cut before the commit also takes away a ".partial".
func TestRecoveryPlacesAgainFromTheSource(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	before := sc.snap(t)
	ctx := context.Background()
	stop := errors.New("cut")
	sc.svc.swapStep = func(step string, n int) error {
		if step == "commit" {
			return stop
		}
		return nil
	}
	sc.importIt(t)
	sws, _ := sc.st.ListSwaps(ctx)
	for _, f := range sws[0].Files {
		if err := os.Remove(f.Temp); err != nil {
			t.Fatal(err)
		}
	}
	if err := sc.fresh().recoverSwaps(ctx); err != nil {
		t.Fatal(err)
	}
	after := sc.snap(t)
	sc.afterSwapChecks(t, "after", before, after)
	if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabImported {
		t.Errorf("grab = %+v", g)
	}
}

func TestRecoveryRemovesAPartialFile(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	ctx := context.Background()
	stop := errors.New("cut")
	sc.svc.swapStep = func(step string, n int) error {
		if step == "temp" && n == 0 {
			return stop
		}
		return nil
	}
	sc.importIt(t)
	sws, _ := sc.st.ListSwaps(ctx)
	partial := sws[0].Files[1].Temp + ".partial"
	write(t, partial, "half a copy")
	if err := sc.fresh().recoverSwaps(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(partial); err == nil {
		t.Error(".partial left")
	}
	sc.noLeftovers(t, "after")
	sc.noJournal(t, "after")
}

// On another filesystem the temporary files are copies: the journal knows
// them by device and inode all the same.
func TestSwapCopiesOnEXDEV(t *testing.T) {
	t.Parallel()
	build := func(t *testing.T) *scenario {
		sc := movieSameNames(t)
		sc.im.Link = func(o, n string) error { return &os.LinkError{Op: "link", Old: o, New: n, Err: syscall.EXDEV} }
		return sc
	}
	sc := build(t)
	ref := build(t)
	ref.importIt(t)
	refAfter := ref.snap(t)
	before := sc.snap(t)
	if g, note := sc.importIt(t); g.State != store.GrabImported || !strings.Contains(note, "2 copie") {
		t.Fatalf("grab = %+v, note %q", g, note)
	}
	sc.afterSwapChecks(t, "after", before, sc.snap(t))
	steps := swapSteps(t, build)
	for k := range steps {
		sc := build(t)
		i := 0
		sc.svc.swapStep = func(string, int) error {
			if i++; i == k+1 {
				return errors.New("cut")
			}
			return nil
		}
		sc.importIt(t)
		sc.svc.swapStep = nil
		if _, err := sc.fresh().Check(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if got := sc.snap(t); !got.sameLibrary(refAfter) {
			t.Errorf("cut after %s: %s want %s", steps[k], got, refAfter)
		}
		sc.noLeftovers(t, steps[k])
		sc.noJournal(t, steps[k])
	}
}

// A file already renamed onto its dest is recognised by device and inode:
// forward recovery needs neither its temporary file nor its source any more.
func TestForwardRecoveryKnowsADoneFileWithoutItsSource(t *testing.T) {
	t.Parallel()
	sc := movieSameNames(t)
	before := sc.snap(t)
	ctx := context.Background()
	sc.svc.swapStep = func(step string, n int) error {
		if step == "swap" && n == 0 {
			return errors.New("cut")
		}
		return nil
	}
	sc.importIt(t)
	sws, _ := sc.st.ListSwaps(ctx)
	if err := os.Remove(sws[0].Files[0].Source); err != nil { // the torrent is gone
		t.Fatal(err)
	}
	if err := sc.fresh().recoverSwaps(ctx); err != nil {
		t.Fatal(err)
	}
	sc.afterSwapChecks(t, "after", before, sc.snap(t))
	if g := sc.grabNow(t, sc.newGrab.ID); g.State != store.GrabImported {
		t.Errorf("grab = %+v", g)
	}
}

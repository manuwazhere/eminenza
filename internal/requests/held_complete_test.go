package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// heldEnv is a series request, season 1 of three episodes, with a library, the
// profile of today and a held pack (D42) whose torrent is not there yet: a
// test says what the episodes are and whether the pack is complete.
type heldEnv struct {
	*swapEnv
	pack store.Grab
}

const (
	heldPack     = "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-GRP"
	heldPackName = "Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-GRP.mkv"
)

// ep720 and ep1080 are the titles of an episode release worse and better
// than the pack; epSame is the quality of the pack.
func ep720(n int) string  { return fmt.Sprintf("Serie.Finta.S01E%02d.720p.WEB-DL.x264.ITA-GRP", n) }
func ep1080(n int) string { return fmt.Sprintf("Serie.Finta.S01E%02d.1080p.BluRay.x264.ITA-GRP", n) }
func epSame(n int) string { return fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-OTHER", n) }

// heldWorsePack is a pack below 1080p: one of 1080p takes the place of any
// episode (message 540, 3), this one only of those not better than it.
const heldWorsePack = "Serie.Finta.S01.720p.WEB-DL.x264.ITA-GRP"

func newWorseHeldEnv(t *testing.T, original string) *heldEnv {
	t.Helper()
	return newHeldEnvOf(t, original, heldWorsePack)
}

func newHeldEnv(t *testing.T, original string, packMethod ...string) *heldEnv {
	t.Helper()
	return newHeldEnvOf(t, original, heldPack, packMethod...)
}

func newHeldEnvOf(t *testing.T, original, title string, packMethod ...string) *heldEnv {
	t.Helper()
	ctx := context.Background()
	w := newSwapEnv(t, true)
	profile, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Profile = profile
	w.svc.SavePath = filepath.Join(w.root, "downloads")
	r, _, err := w.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 8, Title: "Serie Finta", Year: 2025, OriginalLanguage: original, Runtime: 50}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	w.req = r
	var eps []store.Episode
	for i := 1; i <= 3; i++ {
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: w.now.AddDate(0, 0, -30+7*i), Runtime: 50})
	}
	if err := w.st.ReplaceSeason(ctx, r.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetItem(ctx, r.ID, 1, 0, store.StateChosen, heldItemNote); err != nil {
		t.Fatal(err)
	}
	h := &heldEnv{swapEnv: w}
	method := "torrent"
	if len(packMethod) > 0 {
		method = packMethod[0]
	}
	h.pack = h.addGrab(t, 0, title, store.GrabHeld, method, 3<<30)
	return h
}

func (h *heldEnv) addGrab(t *testing.T, episode int, title string, state store.GrabState, method string, size int64) store.Grab {
	t.Helper()
	g, err := h.st.AddGrab(context.Background(), store.Grab{RequestID: h.req.ID, Season: 1, Episode: episode, ReleaseID: title, InfoHash: hashOf(title),
		Title: title, Method: method, State: state, Quality: "WEBDL-1080p", Size: size})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// imported is an episode in the library: its grab, its file and its torrent
// (complete, seeding in the downloads).
func (h *heldEnv) imported(t *testing.T, episode int, title, method string) store.Grab {
	t.Helper()
	g := h.addGrab(t, episode, title, store.GrabImported, method, 1<<30)
	dest := filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", title+".mkv")
	h.oldFile(t, g, dest, "OLD-E"+fmt.Sprint(episode), 1, episode)
	h.torrent(t, g, map[string]string{title + "/" + title + ".mkv": "OLD-E" + fmt.Sprint(episode)})
	return g
}

// downloading is an episode on its way: a torrent at 50%.
func (h *heldEnv) downloading(t *testing.T, episode int, title string, state store.GrabState) store.Grab {
	t.Helper()
	g := h.addGrab(t, episode, title, state, "torrent", 1<<30)
	save := filepath.Join(h.root, "downloads")
	h.qbt.Entries = append(h.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: g.InfoHash, Name: g.Title, State: download.StateActive, Progress: 0.5, SavePath: save,
		ContentPath: filepath.Join(save, g.Title)}))
	return g
}

// complete makes the torrent of the pack complete, with the files of the
// episodes given (a file name is the one of heldPackName, or any other).
func (h *heldEnv) complete(t *testing.T, names ...string) {
	t.Helper()
	files := map[string]string{}
	for _, n := range names {
		files[h.pack.Title+"/"+n] = "PACK-" + n
	}
	h.torrent(t, h.pack, files)
}

func (h *heldEnv) completeAll(t *testing.T) {
	t.Helper()
	var names []string
	for i := 1; i <= 3; i++ {
		names = append(names, fmt.Sprintf(heldPackName, i))
	}
	h.complete(t, names...)
}

// incomplete is the torrent of the pack at 40%.
func (h *heldEnv) incomplete() {
	save := filepath.Join(h.root, "downloads")
	h.qbt.Entries = append(h.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h.pack.InfoHash, Name: h.pack.Title, State: download.StateActive, Progress: 0.4, SavePath: save,
		ContentPath: filepath.Join(save, h.pack.Title)}))
}

func (h *heldEnv) state(t *testing.T, g store.Grab) store.GrabState {
	t.Helper()
	return h.grabNow(t, g.ID).State
}

func (h *heldEnv) deleted(hash string) string {
	for _, d := range h.qbt.deletes {
		if strings.HasPrefix(d, hash+" ") {
			return strings.TrimPrefix(d, hash+" ")
		}
	}
	return ""
}

func (h *heldEnv) discarded(t *testing.T) map[string]bool {
	t.Helper()
	d, err := h.st.Discarded(context.Background(), h.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (h *heldEnv) importsOf(t *testing.T, g store.Grab) []string {
	t.Helper()
	ims, err := h.st.Imports(context.Background(), h.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, im := range ims {
		if im.GrabID == g.ID {
			out = append(out, episodesText(ImportedEpisodes(im)))
		}
	}
	slices.Sort(out)
	return out
}

// episodesText is "2" or "2+3".
func episodesText(eps []int) string {
	var s []string
	for _, e := range eps {
		s = append(s, fmt.Sprint(e))
	}
	return strings.Join(s, "+")
}

func (h *heldEnv) removePending(t *testing.T, g store.Grab) bool {
	t.Helper()
	return h.grabNow(t, g.ID).RemovePending
}

// everything is what dry must leave as it is: grabs, imports, events,
// discarded releases, the library, and what qBittorrent was asked.
func (h *heldEnv) everything(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	gs, _ := h.st.Grabs(ctx, h.req.ID)
	for _, g := range gs {
		fmt.Fprintf(&b, "grab %d %s %q %v %.1f\n", g.ID, g.State, g.Note, g.RemovePending, g.Progress)
	}
	b.WriteString(h.snap(t).String())
	b.WriteString("events " + h.events(t) + "\n")
	fmt.Fprintf(&b, "discarded %v\ndeletes %v added %v\n", h.discarded(t), h.qbt.deletes, h.qbt.added)
	items, _ := h.st.Items(ctx, h.req.ID)
	fmt.Fprintf(&b, "items %+v\n", items)
	return b.String()
}

func (h *heldEnv) events(t *testing.T) string {
	t.Helper()
	ev, err := h.st.Events(context.Background(), h.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, x := range ev {
		kinds = append(kinds, x.Kind)
	}
	return strings.Join(kinds, ",")
}

func (h *heldEnv) packCheck(t *testing.T) Check {
	t.Helper()
	rep := h.check(t)
	for _, c := range rep.Checks {
		if c.Grab.ID == h.pack.ID {
			return c
		}
	}
	t.Fatalf("no check of the pack in %+v", rep.Checks)
	return Check{}
}

// A held pack that completes and is not worse than any episode of its
// season takes the whole season: the episodes in the library go (their files
// and rows), their grabs and the one still in download are replaced, their
// releases discarded and their torrents removed. Two more rounds restore
// nothing, and the one in download is never imported.
func TestHeldCompleteNotWorseReplacesTheWholeSeason(t *testing.T) {
	t.Parallel()
	t.Run("an episode in download", func(t *testing.T) { heldNotWorseSeason(t, false) })
	// Complete and waiting for its import: the round that swaps must not
	// import it over the pack.
	t.Run("an episode complete, not imported", func(t *testing.T) { heldNotWorseSeason(t, true) })
}

func heldNotWorseSeason(t *testing.T, e3Complete bool) {
	h := newHeldEnv(t, "it")
	e1 := h.imported(t, 1, ep720(1), "torrent")
	e2 := h.imported(t, 2, ep720(2), "torrent")
	var e3 store.Grab
	if e3Complete {
		e3 = h.addGrab(t, 3, ep720(3), store.GrabCompleted, "torrent", 1<<30)
		h.torrent(t, e3, map[string]string{ep720(3) + "/" + ep720(3) + ".mkv": "E3-NOT-IMPORTED"})
	} else {
		e3 = h.downloading(t, 3, ep720(3), store.GrabDownloading)
	}
	oldFiles := []string{filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", ep720(1)+".mkv"), filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", ep720(2)+".mkv")}
	h.completeAll(t)
	// The rows of the pack are there before any old torrent goes (the second
	// pass of finishReplacements runs after the import): what the pack has
	// in the library at each removal is written down.
	var atRemoval []int
	h.svc.Torrents = deleteSpy{Torrents: h.svc.Torrents, on: func(hash string) {
		atRemoval = append(atRemoval, len(h.importsOf(t, h.pack)))
	}}

	c := h.packCheck(t)
	if c.Grab.State != store.GrabImported {
		t.Fatalf("pack = %s %q, want imported", c.Grab.State, c.Grab.Note)
	}
	if len(atRemoval) != 3 {
		t.Errorf("removals seen = %v, want the three old torrents", atRemoval)
	}
	for _, n := range atRemoval {
		if n != 3 {
			t.Errorf("rows of the pack at a removal = %v, want 3 each (the import comes before the removal)", atRemoval)
			break
		}
	}
	if got := h.importsOf(t, h.pack); len(got) != 3 {
		t.Errorf("imports of the pack = %v, want its three files", got)
	}
	for _, g := range []store.Grab{e1, e2, e3} {
		if got := h.state(t, g); got != store.GrabReplaced {
			t.Errorf("%s = %s, want replaced (a stale copy of the round must not bring it back)", g.Title, got)
		}
		if now := h.grabNow(t, g.ID); now.RemovePending || !strings.Contains(now.Note, "dopo l'import del pacchetto") {
			t.Errorf("%s = %+v, want the mark off (the old torrent went in this round) and the note of the end after the import of the pack", g.Title, now)
		}
		if !h.discarded(t)[g.ReleaseID] {
			t.Errorf("%s: release not discarded", g.Title)
		}
	}
	if h.discarded(t)[h.pack.ReleaseID] {
		t.Error("the release of the pack was discarded")
	}
	for _, f := range oldFiles {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("old file %s is still in the library (%v)", f, err)
		}
	}
	items, _ := h.st.Items(context.Background(), h.req.ID)
	if i := slices.IndexFunc(items, func(it store.Item) bool { return it.Season == 1 && it.Episode == 0 }); i < 0 || items[i].State != store.StateSent {
		t.Errorf("season item = %+v, want sent", items)
	}
	h.noLeftovers(t, "after the swap")
	h.noJournal(t, "after the swap")
	for _, g := range []store.Grab{e1, e2, e3} {
		if got := h.deleted(g.InfoHash); got != "true" {
			t.Errorf("torrent of %s: delete %q in the round of the swap, want it removed with its files", g.Title, got)
		}
	}

	after := h.snap(t)
	h.check(t)
	h.check(t)
	for _, g := range []store.Grab{e1, e2, e3} {
		if got := h.state(t, g); got != store.GrabReplaced {
			t.Errorf("after two more rounds %s = %s, want replaced", g.Title, got)
		}
		if h.removePending(t, g) {
			t.Errorf("after two more rounds %s keeps the mark of removal", g.Title)
		}
		if got := h.deleted(g.InfoHash); got != "true" {
			t.Errorf("torrent of %s: delete %q, want its files too", g.Title, got)
		}
	}
	if got := h.state(t, h.pack); got != store.GrabImported {
		t.Errorf("pack after three rounds = %s", got)
	}
	if h.deleted(h.pack.InfoHash) != "" {
		t.Error("the pack torrent was removed")
	}
	if now := h.snap(t); !now.sameLibrary(after) {
		t.Errorf("the library changed after the swap:\n%s\nbefore:\n%s", now, after)
	}
}

// deleteSpy calls on before each Delete of a torrent.
type deleteSpy struct {
	Torrents
	on func(hash string)
}

func (d deleteSpy) Delete(ctx context.Context, hash string, files bool) error {
	d.on(hash)
	return d.Torrents.Delete(ctx, hash, files)
}

// A tie on everything is "not worse": the pack swaps the season.
func TestHeldCompleteTieIsNotWorse(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	h.imported(t, 1, epSame(1), "torrent")
	h.completeAll(t)
	if c := h.packCheck(t); c.Grab.State != store.GrabImported {
		t.Fatalf("pack = %s %q, want imported", c.Grab.State, c.Grab.Note)
	}
}

// A pack with every episode missing from the library and no grab left but
// replaced ones is imported as a plain pack.
func TestHeldCompleteWithNothingInTheSeasonIsImported(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	h.completeAll(t)
	if c := h.packCheck(t); c.Grab.State != store.GrabImported || len(h.importsOf(t, h.pack)) != 3 {
		t.Fatalf("pack = %s %q, imports %v", c.Grab.State, c.Grab.Note, h.importsOf(t, h.pack))
	}
}

// A pack worse than an episode gives only the episodes the library lacks (no
// imports, no grab of its own), then goes with its torrent, partial, its
// release discarded; the episodes it did not touch stay as they were, and the
// one still in download goes on to its import.
func TestHeldCompleteWorseGivesOnlyTheMissingEpisodes(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	e1 := h.imported(t, 1, ep1080(1), "torrent")
	h.completeAll(t)

	c := h.packCheck(t)
	if c.Grab.State != store.GrabPartial {
		t.Fatalf("pack = %s %q, want partial", c.Grab.State, c.Grab.Note)
	}
	if got, want := h.importsOf(t, h.pack), []string{"2", "3"}; !slices.Equal(got, want) {
		t.Errorf("imports of the pack = %v, want %v", got, want)
	}
	if got := h.importsOf(t, e1); len(got) != 1 || got[0] != "1" {
		t.Errorf("the file of the episode in the library = %v", got)
	}
	if got := h.state(t, e1); got != store.GrabImported || h.removePending(t, e1) {
		t.Errorf("episode 1 = %s, pending %v: must be untouched", got, h.removePending(t, e1))
	}
	if got := h.deleted(h.pack.InfoHash); got != "true" {
		t.Errorf("the pack torrent: delete %q, want it removed with its files (complete, no seeding minimum)", got)
	}
	if !h.discarded(t)[h.pack.ReleaseID] {
		t.Error("the release of the pack is not discarded")
	}
	if h.deleted(e1.InfoHash) != "" {
		t.Error("the torrent of the episode in the library went")
	}
	if got := h.events(t); !strings.Contains(got, EventHeldPartial) {
		t.Errorf("events = %s", got)
	}
	// Later rounds leave it as it is.
	before := h.everything(t)
	h.check(t)
	h.check(t)
	if now := h.everything(t); now != before {
		t.Errorf("a later round changed things:\n%s\nbefore:\n%s", now, before)
	}
}

// With an episode still in download (an active grab), the pack gives the
// others and leaves that one to its own torrent.
func TestHeldCompleteWorseLeavesAnEpisodeInDownload(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	e2 := h.downloading(t, 2, ep720(2), store.GrabDownloading)
	h.completeAll(t)
	// Episode 2 is worse than the pack, episode 1 is better: worse than one.
	if c := h.packCheck(t); c.Grab.State != store.GrabPartial {
		t.Fatalf("pack = %s %q", c.Grab.State, c.Grab.Note)
	}
	if got, want := h.importsOf(t, h.pack), []string{"3"}; !slices.Equal(got, want) {
		t.Errorf("imports of the pack = %v, want only the episode nobody has", got)
	}
	if got := h.state(t, e2); got != store.GrabDownloading {
		t.Errorf("episode 2 = %s, want it left downloading", got)
	}
}

// A file of the pack with several episodes is imported only if all of them
// are missing.
func TestHeldCompleteWorseMultiEpisodeFile(t *testing.T) {
	t.Parallel()
	multi := "Serie.Finta.S01E02E03.1080p.WEB-DL.x264.ITA-GRP.mkv"
	for _, c := range []struct {
		name   string
		cover  int // an episode of the multi file that already has a grab, 0 for none
		wanted []string
	}{
		{"both missing", 0, []string{"1", "2+3"}},
		{"one of them in download", 3, []string{"1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newWorseHeldEnv(t, "it")
			// An episode better than the pack that is not in the pack's files:
			// the pack is worse, and the library lacks episodes 1 to 3.
			h.imported(t, 4, ep1080(4), "torrent")
			if c.cover != 0 {
				h.downloading(t, c.cover, ep720(c.cover), store.GrabDownloading)
			}
			h.complete(t, fmt.Sprintf(heldPackName, 1), multi)
			if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
				t.Fatalf("pack = %s", got)
			}
			if got := h.importsOf(t, h.pack); !slices.Equal(got, sorted(c.wanted)) {
				t.Errorf("imports of the pack = %v, want %v", got, sorted(c.wanted))
			}
		})
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

// With nothing missing the worse pack just goes, replaced: it has no
// imports to be partial for.
func TestHeldCompleteWorseWithNothingMissingGoesReplaced(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	for i := 1; i <= 3; i++ {
		h.imported(t, i, ep1080(i), "torrent")
	}
	h.completeAll(t)
	if got := h.packCheck(t).Grab.State; got != store.GrabReplaced {
		t.Fatalf("pack = %s, want replaced", got)
	}
	if got := h.deleted(h.pack.InfoHash); got != "true" {
		t.Errorf("pack torrent delete %q", got)
	}
	if !h.discarded(t)[h.pack.ReleaseID] {
		t.Error("release not discarded")
	}
}

// A grab chosen by hand is better than any pack, whatever the profile says.
func TestHeldCompleteHandChosenIsBetter(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method string
		want   store.GrabState
	}{
		{MethodAdopted, store.GrabPartial},
		{MethodManual, store.GrabPartial},
		{"torrent", store.GrabImported},
	} {
		t.Run(c.method, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			h.imported(t, 1, ep720(1), c.method) // worse than the pack by the profile
			h.completeAll(t)
			if got := h.packCheck(t).Grab.State; got != c.want {
				t.Fatalf("pack = %s, want %s", got, c.want)
			}
		})
	}
}

// The comparison is made with the profile of today from the titles, not
// with the score saved when the grab was sent: an episode saved with a
// high score that today's profile rejects (no ITA tag, an English show) is
// worse than the pack.
func TestHeldCompareUsesTheProfileOfToday(t *testing.T) {
	t.Parallel()
	p, err := scoring.Load("", 1)
	if err != nil {
		t.Fatal(err)
	}
	req := store.Request{OriginalLanguage: "en", Runtime: 50}
	eps := []store.Episode{{Season: 1, Episode: 1, Runtime: 50}, {Season: 1, Episode: 2, Runtime: 50}, {Season: 1, Episode: 3, Runtime: 50}}
	target := seasonTarget(p, req, eps, 1)
	if target.Episodes != 3 || target.Minutes != 50 || target.Original != "en" {
		t.Fatalf("target = %+v", target)
	}
	pack := store.Grab{Title: heldPack, Size: 3 << 30, Score: 0}
	for _, c := range []struct {
		name  string
		o     store.Grab
		worse bool
	}{
		{"same quality is a tie", store.Grab{Title: epSame(1), Size: 1 << 30}, false},
		{"better resolution", store.Grab{Title: "Serie.Finta.S01E01.2160p.WEB-DL.x264.ITA-GRP", Size: 1 << 30}, true},
		{"worse resolution", store.Grab{Title: ep720(1), Size: 1 << 30}, false},
		{"better source", store.Grab{Title: ep1080(1), Size: 1 << 30}, true},
		{"old saved score is not read", store.Grab{Title: "Serie.Finta.S01E01.1080p.WEB-DL.x264-GRP", Size: 1 << 30, Score: 500}, false},
		{"a quality rejected today is worse than the pack", store.Grab{Title: "Serie.Finta.S01E01.480p.WEB-DL.x264.ITA-GRP", Size: 1 << 30, Score: 500}, false},
		{"a source rejected today", store.Grab{Title: "Serie.Finta.S01E01.1080p.HDTV.x264.ITA-GRP", Size: 1 << 30, Score: 500}, false},
		{"adopted", store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodAdopted}, true},
		{"manual", store.Grab{Title: ep720(1), Size: 1 << 30, Method: MethodManual}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			worse, why := packWorseThan(p, target, pack, c.o)
			if worse != c.worse {
				t.Errorf("worse = %v (%s), want %v", worse, why, c.worse)
			}
		})
	}
	t.Run("seeders are the same on both sides", func(t *testing.T) {
		// With a minimum of seeders in the profile nothing is rejected for
		// them: a tie stays a tie.
		seeded := *p
		seeded.MinSeeders = 3
		if worse, why := packWorseThan(&seeded, target, pack, store.Grab{Title: epSame(1), Size: 1 << 30}); worse {
			t.Errorf("a tie was worse with a minimum of seeders: %s", why)
		}
	})
	t.Run("the pack over the limit is worse", func(t *testing.T) {
		big := store.Grab{Title: heldPack, Size: 30 << 30} // 10 GiB an episode, limit 6,6
		if worse, _ := packWorseThan(p, target, big, store.Grab{Title: epSame(1), Size: 1 << 30}); !worse {
			t.Error("a pack over the size limit must be worse than an episode within it")
		}
	})
	t.Run("the pack rejected today is worse than anything", func(t *testing.T) {
		bad := store.Grab{Title: "Serie.Finta.S01.1080p.WEB-DL.x264-GRP", Size: 3 << 30} // no ITA: score -10000
		if worse, _ := packWorseThan(p, target, bad, store.Grab{Title: ep720(1), Size: 1 << 30}); !worse {
			t.Error("a pack rejected today must be worse")
		}
		if worse, _ := packWorseThan(p, target, bad, store.Grab{Title: "Serie.Finta.S01E01.480p.WEB-DL.x264-GRP", Size: 1 << 30}); !worse {
			t.Error("both rejected: the pack stays worse (the library is not swapped for a rejected pack)")
		}
	})
}

// A grab saved with an old score that is high, with a title today's profile
// scores low, does not make the pack worse: through the whole monitor.
func TestHeldCompleteIgnoresTheSavedScore(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "en")
	title := "Serie.Finta.S01E01.1080p.BluRay.x264-GRP" // no ITA tag: rejected today for an English show
	g, err := h.st.AddGrab(context.Background(), store.Grab{RequestID: h.req.ID, Season: 1, Episode: 1, ReleaseID: title, InfoHash: hashOf(title), Title: title,
		Method: "torrent", State: store.GrabImported, Quality: "Bluray-1080p", Size: 1 << 30, Score: 500})
	if err != nil {
		t.Fatal(err)
	}
	h.oldFile(t, g, filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", "Serie.Finta.S01E01.old.mkv"), "OLD", 1, 1)
	h.completeAll(t)
	if got := h.packCheck(t).Grab.State; got != store.GrabImported {
		t.Fatalf("pack = %s, want imported: the episode is rejected today whatever score it was saved with", got)
	}
}

// An import that cannot be done leaves the pack held and nothing removed or
// replaced; once what stops it is gone, the next round does it.
func TestHeldCompleteImportFailureStaysHeld(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(*testing.T, *heldEnv) string // returns a dest to occupy
	}{
		{"worse: missing episodes", func(t *testing.T, h *heldEnv) string {
			h.imported(t, 1, ep1080(1), "torrent")
			return filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", "Serie Finta - S01E03 - Episode 3.mkv")
		}},
		{"not worse: whole season", func(t *testing.T, h *heldEnv) string {
			h.imported(t, 1, ep720(1), "torrent")
			h.downloading(t, 2, ep720(2), store.GrabDownloading)
			return filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", "Serie Finta - S01E03 - Episode 3.mkv")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			dest := c.setup(t, h)
			h.completeAll(t)
			// The name the import gives episode 3 is found, not guessed.
			var d3 string
			for _, it := range h.planned(t, h.pack) {
				if slices.Contains(it.Episodes, 3) {
					d3 = it.Dest
				}
			}
			if d3 == "" {
				t.Fatalf("no destination for episode 3 (guessed %s)", dest)
			}
			write(t, d3, "SOMEBODY ELSE")
			before := h.everything(t)

			c1 := h.packCheck(t)
			if c1.Grab.State != store.GrabHeld || !strings.HasPrefix(c1.Grab.Note, heldWaitPrefix) {
				t.Fatalf("pack = %s %q, want held with the reason", c1.Grab.State, c1.Grab.Note)
			}
			if len(h.qbt.deletes) != 0 {
				t.Errorf("deletes = %v, want none: nothing removed while the import fails", h.qbt.deletes)
			}
			now := h.everything(t)
			stripNotes := func(s string) string {
				var out []string
				for _, l := range strings.Split(s, "\n") {
					if i := strings.Index(l, `"`); strings.HasPrefix(l, "grab ") && i > 0 {
						l = l[:i]
					}
					out = append(out, l)
				}
				return strings.Join(out, "\n")
			}
			if stripNotes(now) != stripNotes(before) {
				t.Errorf("a failed import changed things:\n%s\nbefore:\n%s", now, before)
			}
			h.noLeftovers(t, "after the failure")
			h.noJournal(t, "after the failure")
			// Again: still held, still nothing.
			if got := h.packCheck(t).Grab.State; got != store.GrabHeld {
				t.Errorf("second round: pack = %s", got)
			}
			// What stops it is gone: it is done.
			if err := os.Remove(d3); err != nil {
				t.Fatal(err)
			}
			if got := h.packCheck(t).Grab.State; got != store.GrabPartial && got != store.GrabImported {
				t.Errorf("after the obstacle: pack = %s", got)
			}
		})
	}
}

// A swap that was committed and not finished (a cut) keeps the pack: its
// torrent, the source of the swap, is not removed before the next round has
// finished it.
func TestHeldCompleteWorseCutAfterCommitKeepsTheTorrent(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	h.completeAll(t)
	h.svc.swapStep = func(step string, n int) error {
		if step == "commit" {
			return errors.New("cut")
		}
		return nil
	}
	h.check(t)
	if len(h.qbt.deletes) != 0 {
		t.Fatalf("the pack torrent went with a swap cut after its commit: %v", h.qbt.deletes)
	}
	h.svc.swapStep = nil
	h.check(t) // recovery, then the pack goes
	if got := h.state(t, h.pack); got != store.GrabPartial {
		t.Errorf("pack = %s, want partial after recovery", got)
	}
	if got := h.deleted(h.pack.InfoHash); got != "true" {
		t.Errorf("pack torrent delete %q", got)
	}
	h.noLeftovers(t, "after recovery")
	h.noJournal(t, "after recovery")
}

// The pack complete and below the seeding minimum of the engine seeds on to
// it, as any torrent that goes.
type retiringTorrents struct {
	Torrents
	retired []string
}

func (r *retiringTorrents) SeedRatios() (float64, float64) { return 1, 0 }
func (r *retiringTorrents) Retire(_ context.Context, hash string) error {
	r.retired = append(r.retired, hash)
	return nil
}

func TestHeldCompleteWorseSeedsOnBelowTheMinimum(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	h.completeAll(t)
	rt := &retiringTorrents{Torrents: h.svc.Torrents}
	h.svc.Torrents = rt
	if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
		t.Fatalf("pack = %s", got)
	}
	if !slices.Equal(rt.retired, []string{h.pack.InfoHash}) || h.deleted(h.pack.InfoHash) != "" {
		t.Errorf("retired %v, deletes %v: want the pack left to seed to the minimum, not removed", rt.retired, h.qbt.deletes)
	}
}

// Every episode of the season imported before the pack completes: it goes
// with its partial files, without asking. One still in download, or one that
// failed its import, keeps it as a reserve.
func TestHeldIncompleteGoesWhenEveryEpisodeIsImported(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		last func(*testing.T, *heldEnv)
		goes bool
	}{
		{"all imported", func(t *testing.T, h *heldEnv) { h.imported(t, 3, ep720(3), "torrent") }, true},
		{"one still in download", func(t *testing.T, h *heldEnv) { h.downloading(t, 3, ep720(3), store.GrabDownloading) }, false},
		{"every episode imported, one more of them in download", func(t *testing.T, h *heldEnv) {
			h.imported(t, 3, ep720(3), "torrent")
			h.downloading(t, 2, epSame(2), store.GrabDownloading) // a better release of episode 2, on its way
		}, false},
		{"one failed", func(t *testing.T, h *heldEnv) { h.addGrab(t, 3, ep720(3), store.GrabImportFailed, "torrent", 1<<30) }, false},
		{"one sent, not seen yet", func(t *testing.T, h *heldEnv) {
			// A grab downloading whose torrent the client does not show is missing.
			h.addGrab(t, 3, ep720(3), store.GrabMissing, "torrent", 1<<30)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			h.imported(t, 1, ep720(1), "torrent")
			h.imported(t, 2, ep720(2), "torrent")
			c.last(t, h)
			h.incomplete()
			h.check(t)
			if c.goes {
				if got := h.state(t, h.pack); got != store.GrabReplaced {
					t.Errorf("pack = %s, want replaced", got)
				}
				if got := h.deleted(h.pack.InfoHash); got != "true" {
					t.Errorf("pack torrent delete %q, want its partial files too", got)
				}
				if !h.discarded(t)[h.pack.ReleaseID] {
					t.Error("release not discarded")
				}
				if !strings.Contains(h.events(t), EventHeldDropped) {
					t.Errorf("events = %s", h.events(t))
				}
				return
			}
			if got := h.state(t, h.pack); got != store.GrabHeld {
				t.Errorf("pack = %s, want it kept as a reserve", got)
			}
			if h.deleted(h.pack.InfoHash) != "" {
				t.Error("the pack torrent went")
			}
		})
	}
}

// The files of the pack stay when another torrent of the client has files
// in the same place: the one decision for files (filesVerdict).
func TestHeldIncompleteGoesButItsFilesStayForAnotherTorrent(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	for i := 1; i <= 3; i++ {
		h.imported(t, i, ep720(i), "torrent")
	}
	h.incomplete()
	save := filepath.Join(h.root, "downloads")
	h.qbt.Entries = append(h.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hashOf("other"), Name: "Other", State: download.StateActive, Progress: 1,
		SavePath: save, ContentPath: filepath.Join(save, heldPack, "inside")}))
	h.check(t)
	if got := h.state(t, h.pack); got != store.GrabReplaced {
		t.Fatalf("pack = %s", got)
	}
	if got := h.deleted(h.pack.InfoHash); got != "false" {
		t.Errorf("pack torrent delete %q, want the torrent without its files", got)
	}
}

// A held pack gone from the client with some of its files in the library is
// partial, not replaced: its imports keep counting.
func TestHeldGoneWithImportsIsPartial(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	dest := filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", "Serie.Finta.S01E02.pack.mkv")
	h.oldFile(t, h.pack, dest, "PACK-E2", 1, 2)
	h.check(t)
	if got := h.state(t, h.pack); got != store.GrabPartial {
		t.Errorf("pack = %s, want partial", got)
	}
	if got := h.importsOf(t, h.pack); len(got) != 1 {
		t.Errorf("imports of the pack = %v", got)
	}
	if !h.discarded(t)[h.pack.ReleaseID] {
		t.Error("the release of the partial pack must be discarded for good")
	}
}

// brokenTorrents shows the torrent of the pack as the embedded engine shows
// a broken one.
type brokenTorrents struct {
	Torrents
	hash                     string
	invalid, conflict, erred bool
}

func (b brokenTorrents) List(ctx context.Context) ([]download.Torrent, error) {
	ts, err := b.Torrents.List(ctx)
	for i := range ts {
		if ts[i].Has(b.hash) {
			switch {
			case b.invalid:
				ts[i].State, ts[i].Detail, ts[i].Invalid = download.StateError, "invalid torrent", true
			case b.conflict:
				ts[i].State, ts[i].Detail, ts[i].Conflict = download.StateError, "conflict", true
			case b.erred:
				ts[i].State, ts[i].Detail = download.StateError, "missingFiles"
			}
		}
	}
	return ts, err
}

// A held pack whose torrent has paths outside its folder is discarded for
// good and goes without its files; one in conflict goes without files too,
// its grab removed and its release kept; one in error stays held with the
// reason, and the note goes when the error does.
func TestHeldBrokenTorrents(t *testing.T) {
	t.Parallel()
	t.Run("invalid", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		h.incomplete()
		h.svc.Torrents = brokenTorrents{Torrents: h.svc.Torrents, hash: h.pack.InfoHash, invalid: true}
		h.check(t)
		if got := h.state(t, h.pack); got != store.GrabReplaced {
			t.Errorf("pack = %s, want replaced", got)
		}
		if got := h.deleted(h.pack.InfoHash); got != "false" {
			t.Errorf("delete %q, want the torrent removed without files", got)
		}
		if !h.discarded(t)[h.pack.ReleaseID] {
			t.Error("the release must be discarded for good")
		}
	})
	t.Run("conflict", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		h.incomplete()
		h.svc.Torrents = brokenTorrents{Torrents: h.svc.Torrents, hash: h.pack.InfoHash, conflict: true}
		h.check(t)
		gs, _ := h.st.Grabs(context.Background(), h.req.ID)
		if slices.ContainsFunc(gs, func(g store.Grab) bool { return g.ID == h.pack.ID }) {
			t.Error("the grab of the pack in conflict is still there")
		}
		if got := h.deleted(h.pack.InfoHash); got != "false" {
			t.Errorf("delete %q, want the torrent removed without files", got)
		}
		if h.discarded(t)[h.pack.ReleaseID] {
			t.Error("the release of a send that failed must not be discarded")
		}
	})
	t.Run("error", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		h.incomplete()
		base := h.svc.Torrents
		h.svc.Torrents = brokenTorrents{Torrents: base, hash: h.pack.InfoHash, erred: true}
		c := h.packCheck(t)
		if c.Grab.State != store.GrabHeld || !strings.Contains(c.Grab.Note, "file mancanti") {
			t.Errorf("pack = %s %q", c.Grab.State, c.Grab.Note)
		}
		if len(h.qbt.deletes) != 0 {
			t.Errorf("deletes = %v", h.qbt.deletes)
		}
		h.svc.Torrents = base
		if c := h.packCheck(t); c.Grab.State != store.GrabHeld || c.Grab.Note != heldNote {
			t.Errorf("after the error: %s %q, want the usual note", c.Grab.State, c.Grab.Note)
		}
	})
}

// Dry saves nothing, removes nothing, swaps nothing.
func TestHeldCompleteDryChangesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		build func(*testing.T, *heldEnv)
	}{
		{"not worse", func(t *testing.T, h *heldEnv) {
			h.imported(t, 1, ep720(1), "torrent")
			h.downloading(t, 2, ep720(2), store.GrabDownloading)
			h.completeAll(t)
		}},
		{"worse", func(t *testing.T, h *heldEnv) {
			h.imported(t, 1, ep1080(1), "torrent")
			h.completeAll(t)
		}},
		{"every episode imported", func(t *testing.T, h *heldEnv) {
			for i := 1; i <= 3; i++ {
				h.imported(t, i, ep720(i), "torrent")
			}
			h.incomplete()
		}},
		{"invalid", func(t *testing.T, h *heldEnv) {
			h.incomplete()
			h.svc.Torrents = brokenTorrents{Torrents: h.svc.Torrents, hash: h.pack.InfoHash, invalid: true}
		}},
		{"conflict", func(t *testing.T, h *heldEnv) {
			h.incomplete()
			h.svc.Torrents = brokenTorrents{Torrents: h.svc.Torrents, hash: h.pack.InfoHash, conflict: true}
		}},
		{"waiting for a send", func(t *testing.T, h *heldEnv) {
			h.imported(t, 1, ep720(1), "torrent")
			h.addGrab(t, 2, ep720(2), store.GrabReserved, "torrent", 1<<30)
			h.completeAll(t)
		}},
		{"gone", func(t *testing.T, h *heldEnv) {}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			c.build(t, h)
			before := h.everything(t)
			rep, err := h.svc.Check(context.Background(), true)
			if err != nil {
				t.Fatal(err)
			}
			if now := h.everything(t); now != before {
				t.Errorf("dry changed things:\n%s\nbefore:\n%s", now, before)
			}
			var said bool
			for _, ck := range rep.Checks {
				if ck.Grab.ID == h.pack.ID && ck.Action != "" {
					said = true
				}
			}
			if !said {
				t.Errorf("dry said nothing of the pack: %+v", rep.Checks)
			}
			h.noJournal(t, "after dry")
		})
	}
}

// The old grab of an imported episode that an adoption replaced does not
// wait for a held pack that came after it: a held pack replaces nothing.
func TestOldImportedStateDoesNotWaitForAHeldPack(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	old := h.imported(t, 1, ep720(1), "torrent")
	// An adoption replaced it: replaced, still to go, its file in the library.
	h.replaced(t, old)
	nw := h.addGrab(t, 1, ep1080(1), store.GrabImported, MethodAdopted, 1<<30)
	h.oldFile(t, nw, filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", "new-E1.mkv"), "NEW", 1, 1)
	// The held pack is newer than the old grab (it was held after).
	pack := h.addGrab(t, 0, "Serie.Finta.S01.720p.WEB-DL.x264.ITA-LATER", store.GrabHeld, "torrent", 3<<30)
	_ = pack
	if got := h.svc.oldImportedState(context.Background(), old, h.svc.log()); got != oldNotImported {
		t.Errorf("oldImportedState = %v, want oldNotImported: the new episode is imported, a held pack is not a replacement", got)
	}
}

// The request is finished when its last download is a partial pack: its
// search is over and every download is imported.
func TestHeldPartialPackFinishesTheRequest(t *testing.T) {
	t.Parallel()
	h := newWorseHeldEnv(t, "it")
	if err := h.st.SetCompleted(context.Background(), h.req.ID, h.now); err != nil {
		t.Fatal(err)
	}
	h.imported(t, 1, ep1080(1), "torrent")
	h.completeAll(t)
	if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
		t.Fatalf("pack = %s", got)
	}
	if got := h.events(t); !strings.Contains(got, EventFinished) {
		t.Errorf("events = %s, want the request finished", got)
	}
}

// With a grab of the season being sent, or a swap under way for one of its
// grabs, the pack waits: nothing is imported, replaced or removed.
func TestHeldCompleteWaitsForASendOrASwap(t *testing.T) {
	t.Parallel()
	t.Run("a send", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		h.imported(t, 1, ep720(1), "torrent")
		h.addGrab(t, 2, ep720(2), store.GrabReserved, "torrent", 1<<30)
		h.completeAll(t)
		before := h.everything(t)
		c := h.packCheck(t)
		if c.Grab.State != store.GrabHeld || !strings.HasPrefix(c.Grab.Note, heldWaitPrefix) {
			t.Fatalf("pack = %s %q, want held, waiting", c.Grab.State, c.Grab.Note)
		}
		if len(h.qbt.deletes) != 0 || len(h.importsOf(t, h.pack)) != 0 {
			t.Errorf("something changed: deletes %v, imports %v\n%s", h.qbt.deletes, h.importsOf(t, h.pack), before)
		}
	})
	t.Run("a swap", func(t *testing.T) {
		h := newHeldEnv(t, "it")
		e1 := h.imported(t, 1, ep720(1), "torrent")
		h.completeAll(t)
		if _, err := h.st.BeginSwap(context.Background(), h.req.ID, e1.ID, []store.SwapFile{{Temp: filepath.Join(h.im.TVDir, ".x.tmp"), Dest: filepath.Join(h.im.TVDir, "x.mkv"), Source: "/s", Method: "hardlink"}}, nil); err != nil {
			t.Fatal(err)
		}
		// Not through Check: its first step recovers a journal like this one.
		c, err := h.svc.completeHeld(context.Background(), h.pack, h.dl(t, h.pack), h.svc.log(), false)
		if err != nil {
			t.Fatal(err)
		}
		if c.Grab.State != store.GrabHeld || !strings.HasPrefix(c.Grab.Note, heldWaitPrefix) {
			t.Fatalf("pack = %s %q, want held, waiting", c.Grab.State, c.Grab.Note)
		}
		if len(h.importsOf(t, h.pack)) != 0 {
			t.Error("the pack was imported over a swap under way")
		}
	})
}

// A swap never loses a file: an episode the pack does not have stays in the
// library with its grab, its release and its torrent, and one in download
// goes on downloading.
func TestHeldCompleteNotWorseKeepsTheEpisodesThePackLacks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		e3   func(*testing.T, *heldEnv) store.Grab
		want store.GrabState
	}{
		{"in the library", func(t *testing.T, h *heldEnv) store.Grab { return h.imported(t, 3, ep720(3), "torrent") }, store.GrabImported},
		{"in download", func(t *testing.T, h *heldEnv) store.Grab {
			return h.downloading(t, 3, ep720(3), store.GrabDownloading)
		}, store.GrabDownloading},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHeldEnv(t, "it")
			e1 := h.imported(t, 1, ep720(1), "torrent")
			e2 := h.imported(t, 2, ep720(2), "torrent")
			e3 := c.e3(t, h)
			h.complete(t, fmt.Sprintf(heldPackName, 1), fmt.Sprintf(heldPackName, 2)) // no episode 3
			e3File := filepath.Join(h.im.TVDir, "Serie Finta (2025)", "Season 01", ep720(3)+".mkv")

			// Partial: it does not hold episode 3, which another release may
			// have to be found for (message 540).
			if got := h.packCheck(t).Grab.State; got != store.GrabPartial {
				t.Fatalf("pack = %s", got)
			}
			h.check(t)
			for _, g := range []store.Grab{e1, e2} {
				if got := h.state(t, g); got != store.GrabReplaced {
					t.Errorf("%s = %s, want replaced: the pack has it", g.Title, got)
				}
			}
			if got := h.state(t, e3); got != c.want || h.removePending(t, e3) {
				t.Errorf("episode 3 = %s (pending %v), want %s untouched", got, h.removePending(t, e3), c.want)
			}
			if h.discarded(t)[e3.ReleaseID] {
				t.Error("the release of episode 3 was discarded")
			}
			if h.deleted(e3.InfoHash) != "" {
				t.Error("the torrent of episode 3 went")
			}
			if c.want == store.GrabImported {
				if b, err := os.ReadFile(e3File); err != nil || string(b) != "OLD-E3" {
					t.Errorf("the file of episode 3 in the library: %q, %v", b, err)
				}
				if got := h.importsOf(t, e3); len(got) != 1 {
					t.Errorf("imports of episode 3 = %v, want its row", got)
				}
			}
		})
	}
}

// A wait that goes on is told once in the log, not at every round.
func TestHeldWaitIsLoggedOnce(t *testing.T) {
	t.Parallel()
	h := newHeldEnv(t, "it")
	h.imported(t, 1, ep1080(1), "torrent")
	h.completeAll(t)
	var buf bytes.Buffer
	h.svc.Log = slog.New(slog.NewTextHandler(&buf, nil))
	var d3 string
	for _, it := range h.planned(t, h.pack) {
		if slices.Contains(it.Episodes, 3) {
			d3 = it.Dest
		}
	}
	write(t, d3, "SOMEBODY ELSE")
	for i := 0; i < 3; i++ {
		if got := h.packCheck(t).Grab.State; got != store.GrabHeld {
			t.Fatalf("round %d: pack = %s", i, got)
		}
	}
	if n := strings.Count(buf.String(), "held pack waits"); n != 1 {
		t.Errorf("the wait was logged %d times in three rounds, want once:\n%s", n, buf.String())
	}
}

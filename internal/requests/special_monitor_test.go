package requests

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	specialBlocked = "Chernobyl.S00E05.ITA.1080p.WEB-DL.x264-GRP"
	specialAlt     = "Chernobyl.S00E05.ITA.720p.WEB-DL.x264-GRP"
)

// newSpecialMonitor is newMonitorEnv for a special: the show Chernobyl (season
// 1 asked for, season 0 saved with episodes 5 and 6) with the release
// specialBlocked sent for (0, 5) and a last search saved for it with the
// alternatives after it. The first check has seen the progress.
func newSpecialMonitor(t *testing.T, alternatives ...string) *monitorEnv {
	t.Helper()
	ctx := context.Background()
	e := newMonitorEnv(t)
	sr, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	eps := []store.Episode{{RequestID: sr.ID, Season: 0, Episode: 5}, {RequestID: sr.ID, Season: 0, Episode: 6}}
	if err := e.st.ReplaceSeason(ctx, sr.ID, 0, time.Time{}, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteRequest(ctx, e.req.ID); err != nil {
		t.Fatal(err)
	}
	e.found = nil
	var rows []store.FoundRelease
	for _, name := range append([]string{specialBlocked}, alternatives...) {
		r := rel(name, 2*gib, 10)
		e.found = append(e.found, r)
		rows = append(rows, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: name, Indexer: r.Indexer,
			GUID: r.GUID, InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100, Quality: "WEBDL-1080p"})
	}
	if err := e.st.ReplaceFound(ctx, sr.ID, 0, 5, rows); err != nil {
		t.Fatal(err)
	}
	b := e.found[0]
	g, err := e.st.AddGrab(ctx, store.Grab{RequestID: sr.ID, Season: 0, Episode: 5, ReleaseID: b.ID(), InfoHash: b.InfoHash, Title: b.Title, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, sr.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	e.req, e.grab = sr, g
	e.qbt.Entries = []downloadtest.Entry{downloadtest.Ours(download.Torrent{Hash: b.InfoHash, Name: b.Title, State: download.StateStalled, Progress: 0.3, Availability: 0.4,
		ContentPath: "/downloads/" + b.Title})}
	e.check(t)
	return e
}

// A special that stalls is replaced by the next release of its saved list as
// an episode is: the release is discarded for good, the new grab is (0, 5),
// and nothing of season 0 as a season, nor of the schedule, appears.
func TestSpecialBlockedIsReplacedByTheMonitor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newSpecialMonitor(t, specialAlt)
	e.now = e.now.Add(7 * time.Hour)
	rep := e.check(t)

	c := rep.Checks[0]
	if c.Grab.State != store.GrabReplaced || c.Replacement == nil || c.Replacement.Title != specialAlt || c.Replacement.Season != 0 || c.Replacement.Episode != 5 {
		t.Fatalf("check = %+v", c)
	}
	if len(e.qbt.added) != 1 || e.qbt.added[0] != e.found[1].InfoHash {
		t.Errorf("added = %v", e.qbt.added)
	}
	if d, _ := e.st.Discarded(ctx, e.req.ID); !d[e.found[0].ID()] {
		t.Errorf("discarded = %v, want the blocked release", d)
	}
	if got := itemKeys(t, e.st, e.req.ID); !slices.Equal(got, [][2]int{{0, 5}, {1, 0}}) {
		t.Errorf("items = %v", got)
	}
	if got := stateOf(t, e.st, e.req.ID, 1, 0); got != store.StateRequested {
		t.Errorf("season 1 = %q", got)
	}
	if sc, _ := e.st.Schedules(ctx, e.req.ID); len(sc) != 0 {
		t.Errorf("schedule = %+v: a special is never scheduled", sc)
	}
}

// Without an alternative the blocked special stays, as any episode would; the
// item and the season stay as they are, and nothing is discarded.
func TestSpecialBlockedWithoutAlternativeStays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newSpecialMonitor(t)
	e.now = e.now.Add(7 * time.Hour)
	g := e.check(t).Checks[0].Grab
	e.untouched(t)
	if g.State != store.GrabStalled || !strings.Contains(g.Note, "nessuna alternativa accettata") {
		t.Errorf("grab = %+v", g)
	}
	if got := stateOf(t, e.st, e.req.ID, 0, 5); got != store.StateSent {
		t.Errorf("item = %q", got)
	}
	if d, _ := e.st.Discarded(ctx, e.req.ID); len(d) != 0 {
		t.Errorf("discarded = %v", d)
	}
}

// The torrent of a special is imported to «Season 00» of the show with the
// name of an episode, with its subtitles; a file of another episode, a file
// with an episode but no season and a file of season 1 are left where they are.
func TestSpecialIsImportedToSeasonZero(t *testing.T) {
	t.Parallel()
	e := newSpecialMonitor(t)
	im, _ := withLibrary(t, e, map[string]int{
		specialBlocked + "/Chernobyl.S00E05.ITA.1080p.mkv":     100,
		specialBlocked + "/Chernobyl.S00E05.ITA.srt":           1,
		specialBlocked + "/Chernobyl.E05.ITA.1080p.mkv":        50, // no season: not a special
		specialBlocked + "/Chernobyl.S00E06.ITA.1080p.mkv":     40, // another special
		specialBlocked + "/Chernobyl.S01E05.ITA.1080p.mkv":     30, // another season
		specialBlocked + "/Chernobyl.S00E05.sample.1080p.mkv":  1,
		specialBlocked + "/Chernobyl.S00E05.ITA.1080p.nfo.txt": 1,
	})
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported || !strings.Contains(g.Note, "2 file importati") {
		t.Fatalf("grab = %+v", g)
	}
	base := filepath.Join(im.TVDir, "Chernobyl (2019) [tmdbid-87108]", "Season 00", "Chernobyl (2019) - S00E05")
	for _, ext := range []string{".mkv", ".it.srt"} {
		if _, err := os.Stat(base + ext); err != nil {
			t.Errorf("not imported: %v", err)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(base))
	if len(entries) != 2 {
		t.Errorf("Season 00 holds %d files, want the video and its subtitle", len(entries))
	}
	if _, err := os.Stat(filepath.Join(im.TVDir, "Chernobyl (2019) [tmdbid-87108]", "Season 01")); err == nil {
		t.Error("a Season 01 was made for a special")
	}
	imports, _ := e.st.Imports(context.Background(), e.req.ID)
	if len(imports) != 2 {
		t.Fatalf("imports = %+v", imports)
	}
	for _, im := range imports {
		if im.Season != 0 || im.Episode != 5 || im.GrabID != g.ID {
			t.Errorf("import = %+v", im)
		}
	}
	// The items are as they were: the special sent, no state for season 0 as a season.
	if got := itemKeys(t, e.st, e.req.ID); !slices.Equal(got, [][2]int{{0, 5}, {1, 0}}) {
		t.Errorf("items = %v", got)
	}
	if r := mustRequest(t, e.st, e.req.ID); !r.CompletedAt.IsZero() {
		t.Error("the request was completed by a special")
	}
	if sc, _ := e.st.Schedules(context.Background(), e.req.ID); len(sc) != 0 {
		t.Errorf("schedule = %+v", sc)
	}
}

// The film is imported to the folder of the movies, and a special to the one of
// the series: the destination follows the kind of the request, never season 0.
func TestMovieStillGoesToTheMoviesDir(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	im, _ := withLibrary(t, e, map[string]int{blockedName + "/" + blockedName + ".mkv": 100})
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported || g.Season != 0 || g.Episode != 0 {
		t.Fatalf("grab = %+v", g)
	}
	dest := filepath.Join(im.MoviesDir, "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	if _, err := os.Stat(dest); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(im.TVDir); err == nil {
		t.Error("the series folder was touched by a movie")
	}
	imports, _ := e.st.Imports(context.Background(), e.req.ID)
	if len(imports) != 1 || imports[0].Season != 0 || imports[0].Episode != 0 {
		t.Errorf("imports = %+v", imports)
	}
}

// An automatic replacement never takes a special: the library rows leave it
// out, and UpgradeItem says it is searched by hand.
func TestUpgradeNeverTouchesASpecial(t *testing.T) {
	t.Parallel()
	e := newSpecialMonitor(t)
	res, err := e.svc.UpgradeItem(context.Background(), e.req.ID, 0, 5)
	if err != nil || res.Status != UpgradeSkipped || !strings.Contains(res.Note, "speciale") {
		t.Errorf("result = %+v, %v", res, err)
	}
	if len(e.qbt.added) != 0 {
		t.Error("something was sent")
	}
}

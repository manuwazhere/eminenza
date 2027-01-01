package requests

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// monitorEnv is a movie request with one torrent sent, a client in memory
// and a clock the test moves.
type monitorEnv struct {
	st    *store.Store
	qbt   *fakeClient
	ix    *fakeIndexer
	svc   *Service
	now   time.Time
	req   store.Request
	grab  store.Grab
	found []indexer.Release
	path  string // of the database: another Store on it is another process
	falls *falls // the service falls at a point (fall_test.go); nil: never
}

const (
	blockedName = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP"
	alt720      = "Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-GRP"
	alt720b     = "Il.Nome.Della.Rosa.1986.720p.WEB-DL.x264.ITA-OTHER"
)

// newMonitorEnv sends blockedName and saves a last search with it first and
// the given alternatives after it, all accepted.
func newMonitorEnv(t *testing.T, alternatives ...string) *monitorEnv {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	st := storetest.OpenAt(t, path)
	t.Cleanup(func() { st.Close() })
	f := newFakeClient()
	e := &monitorEnv{st: st, qbt: f, ix: &fakeIndexer{}, now: time.Now(), path: path}
	e.svc = &Service{Store: st, Indexer: e.ix, Torrents: f, StallAfter: 6 * time.Hour, SavePath: "/downloads",
		Now: func() time.Time { return e.now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	var err error
	e.req, _, err = st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	var rows []store.FoundRelease
	for _, name := range append([]string{blockedName}, alternatives...) {
		r := rel(name, 4*gib, 10)
		e.found = append(e.found, r)
		rows = append(rows, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: name, Indexer: r.Indexer,
			GUID: r.GUID, InfoHash: r.InfoHash, DownloadURL: r.DownloadURL, Size: r.Size, Score: 100, Quality: "Bluray-720p"})
	}
	if err := st.ReplaceFound(ctx, e.req.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	b := e.found[0]
	e.grab, err = st.AddGrab(ctx, store.Grab{RequestID: e.req.ID, ReleaseID: b.ID(), InfoHash: b.InfoHash, Title: b.Title, Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	st.SetItem(ctx, e.req.ID, 0, 0, store.StateSent, "")
	f.Entries = []downloadtest.Entry{downloadtest.Ours(download.Torrent{Hash: b.InfoHash, Name: b.Title, State: download.StateStalled, Progress: 0.3, Availability: 0.4,
		ContentPath: "/downloads/" + b.Title})}
	// The first check sees the progress: it starts the stall clock.
	e.check(t)
	return e
}

func (e *monitorEnv) torrent(hash string) *downloadtest.Entry {
	for i := range e.qbt.Entries {
		if e.qbt.Entries[i].Hash == hash {
			return &e.qbt.Entries[i]
		}
	}
	return nil
}

func (e *monitorEnv) check(t *testing.T) CheckReport {
	t.Helper()
	var rep CheckReport
	err, _ := e.serve(func(ctx context.Context) (err error) {
		rep, err = e.svc.Check(ctx, false)
		return err
	})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return rep
}

func (e *monitorEnv) grabs(t *testing.T) []store.Grab {
	t.Helper()
	gs, err := e.st.Grabs(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

func (e *monitorEnv) events(t *testing.T) string {
	t.Helper()
	ev, err := e.st.Events(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, x := range ev {
		kinds = append(kinds, x.Kind)
	}
	return strings.Join(kinds, ",")
}

// untouched fails if anything was removed from or added to qBittorrent.
func (e *monitorEnv) untouched(t *testing.T) {
	t.Helper()
	if len(e.qbt.deletes) != 0 || len(e.qbt.added) != 0 {
		t.Errorf("qBittorrent changed: deletes %v, added %v", e.qbt.deletes, e.qbt.added)
	}
}

func TestCheckNotBlocked(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		after        time.Duration
		state        download.State
		availability float64
		progress     float64
	}{
		{"below STALL_HOURS", 5 * time.Hour, download.StateStalled, 0.4, 0.3},
		{"availability 1.0", 7 * time.Hour, download.StateStalled, 1.0, 0.3},
		{"not stalled", 7 * time.Hour, download.StateActive, 0.4, 0.3},
		{"paused", 7 * time.Hour, download.StatePaused, 0.4, 0.3},
		{"recent progress", 7 * time.Hour, download.StateStalled, 0.4, 0.35},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			e.now = e.now.Add(c.after)
			tr := e.torrent(e.grab.InfoHash)
			tr.State, tr.Availability, tr.Progress = c.state, c.availability, c.progress
			rep := e.check(t)
			if len(rep.Checks) != 1 || rep.Checks[0].Grab.State != store.GrabDownloading {
				t.Errorf("checks = %+v, want downloading", rep.Checks)
			}
			e.untouched(t)
		})
	}
}

// Progress resets the stall clock: 7 hours after a progress seen 2 hours
// in, the torrent has been idle for 5 hours only.
func TestCheckStallClockFromLastProgress(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	start := e.now
	e.now = start.Add(2 * time.Hour)
	e.torrent(e.grab.InfoHash).Progress = 0.5
	e.check(t)
	e.now = start.Add(7 * time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
		t.Errorf("state = %s, want downloading (idle 5h only)", g.State)
	}
	e.now = start.Add(8*time.Hour + time.Minute)
	if g := e.check(t).Checks[0].Grab; g.State == store.GrabDownloading {
		t.Error("still downloading after 6h without progress")
	}
}

func TestCheckReplacesWithLowerResolution(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	rep := e.check(t)

	blocked, alt := e.found[0], e.found[1]
	if want := blocked.InfoHash + " true"; len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
		t.Errorf("deletes = %v, want the blocked torrent with its files", e.qbt.deletes)
	}
	if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash || !e.torrent(alt.InfoHash).Ours {
		t.Errorf("added = %v, want the 720p alternative in our category", e.qbt.added)
	}
	c := rep.Checks[0]
	if c.Grab.State != store.GrabReplaced || c.Replacement == nil || c.Replacement.Title != alt720 {
		t.Errorf("check = %+v", c)
	}
	discarded, _ := e.st.Discarded(context.Background(), e.req.ID)
	if !discarded[blocked.ID()] || len(discarded) != 1 {
		t.Errorf("discarded = %v, want the blocked release only", discarded)
	}
	gs := e.grabs(t)
	if len(gs) != 2 || gs[0].State != store.GrabReplaced || gs[1].State != store.GrabDownloading || gs[1].ReleaseID != alt.ID() {
		t.Errorf("grabs = %+v", gs)
	}
	if got := e.events(t); got != "replaced,sent" {
		t.Errorf("events = %s", got)
	}
}

// The blocked torrent goes with its partial files only when they are
// strictly inside QBT_SAVE_PATH, as for a deletion or an adoption: with the
// setting empty, or the files elsewhere, it goes without them.
func TestCheckReplaceDeletesFilesOnlyInsideSavePath(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, savePath, content string
		files                   bool
	}{
		{"inside", "/downloads", "/downloads/" + blockedName, true},
		{"QBT_SAVE_PATH empty", "", "/downloads/" + blockedName, false},
		{"outside", "/downloads", "/altrove/" + blockedName, false},
		{"the folder itself", "/downloads", "/downloads", false},
		{"escaping with ..", "/downloads", "/downloads/../etc", false},
		{"no metadata yet", "/downloads", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			e.svc.SavePath = c.savePath
			e.torrent(e.grab.InfoHash).ContentPath = c.content
			e.now = e.now.Add(7 * time.Hour)
			rep := e.check(t)
			want := e.grab.InfoHash + " false"
			if c.files {
				want = e.grab.InfoHash + " true"
			}
			if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != want {
				t.Errorf("deletes = %v, want [%s]", e.qbt.deletes, want)
			}
			if g := rep.Checks[0].Grab; g.State != store.GrabReplaced || strings.Contains(g.Note, "con i file parziali") != c.files {
				t.Errorf("grab = %s %q", g.State, g.Note)
			}
		})
	}
}

// A discarded release is never proposed again, neither by the monitor nor
// by a new search.
func TestCheckDiscardedNeverAgain(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720, alt720b)
	e.now = e.now.Add(7 * time.Hour)
	e.check(t) // blocked 1080p replaced by alt720

	// alt720 blocks too: the next one is alt720b, never the discarded 1080p.
	at := e.torrent(e.found[1].InfoHash)
	at.State, at.Progress, at.Availability = download.StateStalled, 0.1, 0.2
	e.check(t) // sees the progress
	e.now = e.now.Add(7 * time.Hour)
	e.check(t)
	if len(e.qbt.added) != 2 || e.qbt.added[1] != e.found[2].InfoHash {
		t.Errorf("added = %v, want alt720 then alt720b", e.qbt.added)
	}

	// alt720b blocks as well: nothing left, the 1080p is not tried again.
	bt := e.torrent(e.found[2].InfoHash)
	bt.State, bt.Progress, bt.Availability = download.StateStalled, 0.1, 0.2
	e.check(t)
	e.now = e.now.Add(7 * time.Hour)
	rep := e.check(t)
	if len(e.qbt.added) != 2 || len(e.qbt.deletes) != 2 {
		t.Errorf("added %v, deletes %v: want no third replacement", e.qbt.added, e.qbt.deletes)
	}
	last := rep.Checks[len(rep.Checks)-1].Grab
	if last.State != store.GrabStalled || !strings.Contains(last.Note, "nessuna alternativa") {
		t.Errorf("last grab = %+v", last)
	}

	// Both are in the list a new search excludes (search.Options.Excluded).
	excluded, _ := e.st.Discarded(context.Background(), e.req.ID)
	if !excluded[e.found[0].ID()] || !excluded[e.found[1].ID()] {
		t.Errorf("discarded = %v", excluded)
	}
}

func TestCheckNoAlternativeKeepsTorrent(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t) // the last search found only the blocked release
	e.now = e.now.Add(7 * time.Hour)
	rep := e.check(t)
	e.untouched(t)
	g := rep.Checks[0].Grab
	if g.State != store.GrabStalled || !strings.Contains(g.Note, "nessuna alternativa accettata") || !strings.Contains(g.Note, "availability 0.40") {
		t.Errorf("grab = %+v", g)
	}
	if strings.Contains(g.Note, "stalledDL") || strings.Contains(g.Note, "stato ") {
		t.Errorf("note carries the raw qBittorrent state: %q", g.Note)
	}
	if e.torrent(e.grab.InfoHash) == nil {
		t.Error("blocked torrent removed")
	}
	discarded, _ := e.st.Discarded(context.Background(), e.req.ID)
	if len(discarded) != 0 {
		t.Errorf("discarded = %v, want none", discarded)
	}
	// Checked again: still blocked, one event only.
	e.now = e.now.Add(time.Hour)
	e.check(t)
	if got := e.events(t); got != "stalled" {
		t.Errorf("events = %s", got)
	}

	// It moves again: back to downloading.
	e.torrent(e.grab.InfoHash).Progress = 0.31
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabDownloading {
		t.Errorf("state = %s after progress, want downloading", g.State)
	}
	if got := e.events(t); got != "stalled,resumed" {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
}

// An alternative found later is used on the next round.
func TestCheckBlockedThenAlternativeAppears(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.now = e.now.Add(7 * time.Hour)
	e.check(t)
	r := rel(alt720, 3*gib, 5)
	found, _ := e.st.Found(context.Background(), e.req.ID, 0, 0)
	found = append(found, store.FoundRelease{ReleaseID: r.ID(), Status: store.FoundAccepted, Title: alt720, InfoHash: r.InfoHash, DownloadURL: r.DownloadURL})
	e.st.ReplaceFound(context.Background(), e.req.ID, 0, 0, found)
	e.now = e.now.Add(time.Hour)
	e.check(t)
	if len(e.qbt.added) != 1 || e.qbt.added[0] != r.InfoHash {
		t.Errorf("added = %v, want the new alternative", e.qbt.added)
	}
}

func TestCheckOtherCategoriesNeverTouched(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	// The same torrent moved by hand to another category, stalled for long.
	tr := e.torrent(e.grab.InfoHash)
	tr.Ours = false
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Theirs(download.Torrent{Hash: strings.Repeat("e", 40), Name: "Other", State: download.StateStalled, Availability: 0}))
	e.now = e.now.Add(48 * time.Hour)
	rep := e.check(t)
	e.untouched(t)
	if g := rep.Checks[0].Grab; g.State != store.GrabMissing {
		t.Errorf("state = %s, want missing", g.State)
	}
	if len(rep.Orphans) != 0 {
		t.Errorf("orphans = %+v, want none from other categories", rep.Orphans)
	}
}

func TestCheckOrphansNotTouched(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t)
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: strings.Repeat("e", 40), Name: "Orphan", State: download.StateStalled}))
	e.now = e.now.Add(48 * time.Hour)
	rep := e.check(t)
	if len(rep.Orphans) != 1 || rep.Orphans[0].Name != "Orphan" {
		t.Errorf("orphans = %+v", rep.Orphans)
	}
	e.untouched(t)
}

func TestCheckCompleted(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	tr := e.torrent(e.grab.InfoHash)
	tr.Progress, tr.State = 1, download.StateActive
	e.now = e.now.Add(48 * time.Hour)
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabCompleted {
		t.Errorf("state = %s", g.State)
	}
	// Without a library it waits there to be imported; one event only.
	if gs, _ := e.st.ActiveGrabs(context.Background()); len(gs) != 1 {
		t.Errorf("completed grab not followed: %+v", gs)
	}
	e.check(t)
	if got := e.events(t); got != "completed" {
		t.Errorf("events = %s", got)
	}
	e.untouched(t)
}

func TestCheckDryRun(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.now = e.now.Add(7 * time.Hour)
	rep, err := e.svc.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if c := rep.Checks[0]; !strings.Contains(c.Action, "verrebbe sostituito da "+alt720) {
		t.Errorf("action = %q", c.Action)
	}
	e.untouched(t)
	if gs := e.grabs(t); len(gs) != 1 || gs[0].State != store.GrabDownloading {
		t.Errorf("grabs = %+v", gs)
	}
	if got := e.events(t); got != "" {
		t.Errorf("events = %s", got)
	}
}

// A magnet that never gets its metadata (metaDL) for more than STALL_HOURS
// is blocked like a stalled download, whatever the availability says: it is
// replaced by the next accepted release if there is one, otherwise it stays
// in qBittorrent marked "bloccato".
func TestCheckMetadataNeverArrives(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		after        time.Duration
		availability float64
		alternatives []string
		want         store.GrabState
	}{
		{"below STALL_HOURS", 5 * time.Hour, -1, []string{alt720}, store.GrabDownloading},
		{"replaced", 7 * time.Hour, -1, []string{alt720}, store.GrabReplaced},
		{"replaced, availability ignored", 7 * time.Hour, 1, []string{alt720}, store.GrabReplaced},
		{"no alternative", 7 * time.Hour, 0, nil, store.GrabStalled},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newMonitorEnv(t, c.alternatives...)
			e.ix.magnet = map[string]bool{alt720: true}
			tr := e.torrent(e.grab.InfoHash)
			tr.State, tr.Progress, tr.Availability = download.StateMeta, 0, c.availability
			e.now = e.now.Add(c.after)
			g := e.check(t).Checks[0].Grab
			if g.State != c.want {
				t.Fatalf("grab = %+v, want %s", g, c.want)
			}
			switch c.want {
			case store.GrabReplaced:
				if len(e.qbt.deletes) != 1 || e.qbt.deletes[0] != e.grab.InfoHash+" true" {
					t.Errorf("deletes = %v, want the stuck magnet with its files", e.qbt.deletes)
				}
				alt := e.found[1]
				if len(e.qbt.added) != 1 || e.qbt.added[0] != alt.InfoHash {
					t.Errorf("added = %v, want the next release", e.qbt.added)
				}
				if d, _ := e.st.Discarded(context.Background(), e.req.ID); !d[e.found[0].ID()] {
					t.Error("stuck release not discarded")
				}
				if gs := e.grabs(t); len(gs) != 2 || gs[1].Method != "magnet" {
					t.Errorf("grabs = %+v", gs)
				}
			case store.GrabStalled:
				e.untouched(t)
				if !strings.Contains(g.Note, "metadati non ricevuti") || !strings.Contains(g.Note, "nessuna alternativa accettata") {
					t.Errorf("note = %q", g.Note)
				}
				if e.torrent(e.grab.InfoHash) == nil {
					t.Error("stuck torrent removed")
				}
			default:
				e.untouched(t)
			}
		})
	}
}

// The monitor forgets when it saw a download complete once its grab is no
// longer followed (here, its request deleted): the database may give the id
// to the next grab.
func TestCheckForgetsTheCompletionOfAGrabGone(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	tr := e.torrent(e.grab.InfoHash)
	tr.Progress, tr.State = 1, download.StateActive
	e.check(t)
	if _, ok := e.svc.completedSeen[e.grab.ID]; !ok {
		t.Fatalf("completion of grab %d not remembered: %v", e.grab.ID, e.svc.completedSeen)
	}
	if err := e.st.DeleteRequest(context.Background(), e.req.ID); err != nil {
		t.Fatal(err)
	}
	e.check(t)
	if len(e.svc.completedSeen) != 0 {
		t.Errorf("completions remembered after the request was deleted = %v, want none", e.svc.completedSeen)
	}
}

// A grab with the id of another one, seen complete before, does not take
// its time: the hash tells them apart.
func TestCompletionSeenIsOfTheSameGrab(t *testing.T) {
	t.Parallel()
	s := &Service{}
	t0 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	old := store.Grab{ID: 7, InfoHash: strings.Repeat("a", 40)}
	reused := store.Grab{ID: 7, InfoHash: strings.Repeat("b", 40)}

	s.noteCompleted(old, t0)
	if _, ok := s.takeCompleted(reused); ok {
		t.Error("the grab with a reused id took the completion of the old one")
	}

	s.noteCompleted(old, t0)
	s.noteCompleted(reused, t0.Add(time.Hour))
	if at, ok := s.takeCompleted(reused); !ok || !at.Equal(t0.Add(time.Hour)) {
		t.Errorf("completion of the grab with a reused id = %v, %v; want its own, %v", at, ok, t0.Add(time.Hour))
	}

	s.noteCompleted(old, t0)
	s.forgetCompleted([]store.Grab{reused})
	if len(s.completedSeen) != 0 {
		t.Errorf("after a round that follows another grab with the id: %v, want nothing", s.completedSeen)
	}
	s.noteCompleted(old, t0)
	s.forgetCompleted([]store.Grab{old})
	if at, ok := s.takeCompleted(old); !ok || !at.Equal(t0) {
		t.Errorf("completion of a grab still followed = %v, %v; want %v", at, ok, t0)
	}
}

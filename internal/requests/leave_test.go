package requests

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// asideWorld is a season over of 4 episodes with nothing in the library, and
// the only pack on the site has names that say nothing.
func asideWorld(t *testing.T) *namedWorld {
	t.Helper()
	w := newNamedWorld(t, 4, 4)
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-MUTE", muteFiles("a"), false)
	return w
}

// muteFiles are four files whose names say no episode, with mark in them.
func muteFiles(mark string) (out []namedFile) {
	for i, n := range []string{"alfa", "beta", "gamma", "delta"} {
		out = append(out, namedFile{name: "Serie Finta " + mark + " " + n + ".mkv", eps: []int{i + 1}, gib: 1})
	}
	return out
}

func plainFiles(eps ...int) (out []namedFile) {
	for _, e := range eps {
		out = append(out, namedFile{name: fmt.Sprintf("Serie.Finta.S01E%02d.1080p.mkv", e), eps: []int{e}, gib: 1})
	}
	return out
}

// day is a round of the scheduler and of the monitor, the day after.
func (w *namedWorld) day(t *testing.T) {
	t.Helper()
	w.now = w.now.Add(25 * time.Hour)
	w.due(t)
	w.arrive(t)
}

func (w *namedWorld) named(t *testing.T, group string) (g store.Grab, ok bool) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return strings.HasSuffix(g.Title, "-"+group) })
	if i < 0 {
		return g, false
	}
	return grabs[i], true
}

func (w *namedWorld) isAside(t *testing.T, group string) store.Grab {
	t.Helper()
	g, ok := w.named(t, group)
	if !ok || g.State != store.GrabImportFailed || !g.SetAside {
		t.Fatalf("%s = %+v, want a failed import set aside", group, g)
	}
	return g
}

func (w *namedWorld) inLibraryNow(t *testing.T, eps ...int) {
	t.Helper()
	if got := w.shown(t, 1); !slices.Equal(sortedCopy(got), eps) {
		t.Fatalf("library = %v, want %v", got, eps)
	}
}

// Point 1: the episodes are searched at once, the torrent stays, another pack is
// taken before the episodes, and the note says that they are all there. Of the
// ways out «Scarta» is told that they are.
func TestAPackThatCannotBeReadIsReplacedByAnother(t *testing.T) {
	t.Parallel()
	w := asideWorld(t)
	w.day(t)
	g := w.isAside(t, "MUTE")
	if st := w.states(t); st[0] == store.StateSent {
		t.Fatalf("items = %v, want the season searched again", st)
	}
	torrents := len(w.qbt.Entries)
	for e := 1; e <= 4; e++ {
		w.put(t, fmt.Sprintf("Serie.Finta.S01E%02d.2160p.WEB-DL.x264.ITA-ONE%d", e, e), plainFiles(e), false)
	}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-GOOD", plainFiles(1, 2, 3, 4), false)
	w.now = w.now.Add(25 * time.Hour)
	w.due(t)
	if _, ok := w.named(t, "ONE1"); ok {
		t.Fatal("an episode taken with a pack on the site")
	}
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedRetry)
	if err != nil || len(plan.Coming) != 1 || !strings.HasSuffix(plan.Coming[0].Title, "-GOOD") || plan.AllThere {
		t.Fatalf("plan = %+v, %v, want the pack on its way told", plan.aside, err)
	}
	w.due(t)
	if len(w.qbt.Entries) != torrents+1 {
		t.Fatalf("%d torrents, want one more than %d: one at a time, and no episode under it", len(w.qbt.Entries), torrents)
	}
	w.arrive(t)
	w.inLibraryNow(t, 1, 2, 3, 4)
	g = w.isAside(t, "MUTE")
	if !strings.HasPrefix(g.Note, allThereNote+" (import non riuscito: ") || g.RemovePending {
		t.Fatalf("note = %q, removal %v", g.Note, g.RemovePending)
	}
	ch, err := w.svc.ChoicesFailed(ctx, w.req.ID, g.ID)
	if err != nil || !ch.AllThere || len(ch.Coming) > 0 {
		t.Fatalf("choices = %+v, %v", ch.aside, err)
	}
	// Another episode comes out: the note is the one of before.
	eps, err := w.st.Episodes(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	eps = append(eps, store.Episode{Season: 1, Episode: 5, AirDate: w.now.AddDate(0, 0, -3)})
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
		t.Fatal(err)
	}
	w.check(t)
	if g = w.isAside(t, "MUTE"); strings.Contains(g.Note, allThereNote) || !strings.HasPrefix(g.Note, "import non riuscito: ") {
		t.Fatalf("note = %q", g.Note)
	}
}

// With no other pack the episodes come one by one, and the same release or the
// same torrent under another name is never taken again.
func TestWithNoOtherPackTheEpisodesAreTaken(t *testing.T) {
	t.Parallel()
	w := asideWorld(t)
	w.day(t)
	w.isAside(t, "MUTE")
	twin := w.site[0]
	twin.Title = strings.Replace(twin.Title, "MUTE", "TWIN", 1)
	twin.GUID, twin.InfoHash = "twin", "" // known only from its file
	w.ix.payloads[twin.Title] = w.ix.payloads[w.site[0].Title]
	w.site = append(w.site, twin)
	w.put(t, "Serie.Finta.S01E03.1080p.WEB-DL.x264.ITA-ONE", plainFiles(3), false)
	w.day(t)
	w.day(t)
	w.inLibraryNow(t, 3)
	if _, ok := w.named(t, "TWIN"); ok {
		t.Fatal("the same torrent taken from another site")
	}
	if g := w.isAside(t, "MUTE"); strings.Contains(g.Note, allThereNote) {
		t.Fatalf("note = %q", g.Note)
	}
}

// Point 2: a second pack only when its files say the episodes, and with two set
// aside (the second by a wrong size of the first look: its files said them) only
// the episodes.
func TestTheBrakesOnWhatTakesThePlace(t *testing.T) {
	t.Parallel()
	w := asideWorld(t)
	w.day(t)
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-MUTE2", muteFiles("b"), false)
	w.day(t)
	if _, ok := w.named(t, "MUTE2"); ok {
		t.Fatal("a second pack that cannot be read")
	}
	r := w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-LIAR", plainFiles(1, 2, 3, 4), false)
	w.now = w.now.Add(25 * time.Hour)
	w.due(t)
	w.files[r.InfoHash] = muteFiles("c") // on the disk they are not what it said
	w.arrive(t)
	w.isAside(t, "LIAR")
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-THIRD", plainFiles(1, 2, 3, 4), false)
	w.put(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-ONE", plainFiles(2), false)
	w.day(t)
	if _, ok := w.named(t, "THIRD"); ok {
		t.Fatal("a third pack with two set aside")
	}
	w.inLibraryNow(t, 2)
}

// Message 616: with two downloads of an episode set aside, the third that stops
// keeps it and waits; one of several episodes counts for each of them.
func TestTheThirdDownloadOfAnEpisodeWaits(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"S01E02", "S01E02E03"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			w := asideWorld(t)
			w.site = nil
			stop := func(name, group string, eps ...int) {
				t.Helper()
				r := w.put(t, "Serie.Finta."+name+".1080p.WEB-DL.x264.ITA-"+group, plainFiles(eps...), false)
				w.now = w.now.Add(25 * time.Hour)
				w.due(t)
				if _, ok := w.named(t, group); !ok {
					t.Fatalf("%s not taken", group)
				}
				w.files[r.InfoHash] = plainFiles(1, 4) // on the disk they are not what it said
				w.arrive(t)
			}
			if first == "S01E02" {
				stop(first, "A", 2)
			} else {
				stop(first, "A", 2, 3)
			}
			w.isAside(t, "A")
			stop("S01E02", "B", 2)
			w.isAside(t, "B")
			stop("S01E02", "C", 2)
			g, _ := w.named(t, "C")
			if g.State != store.GrabImportFailed || g.SetAside {
				t.Fatalf("the third = %+v, want it stopped and not set aside", g)
			}
			w.put(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-D", plainFiles(2), false)
			w.put(t, "Serie.Finta.S01E03.1080p.WEB-DL.x264.ITA-E", plainFiles(3), false)
			w.day(t)
			if _, ok := w.named(t, "D"); ok {
				t.Fatal("a fourth download of the episode")
			}
			if st := w.states(t); st[2] != store.StateSent {
				t.Fatalf("items = %v, want the episode sent", st)
			}
			w.inLibraryNow(t, 3) // the others go on
		})
	}
}

// oldFailure is an import that failed before this rule: the season is sent, and
// nothing says that it was set aside.
func oldFailure(t *testing.T, method string) (*namedWorld, store.Grab) {
	t.Helper()
	w := asideWorld(t)
	w.now = w.now.Add(25 * time.Hour)
	w.due(t)
	g, _ := w.named(t, "MUTE")
	if method != "" {
		if err := w.st.DeleteGrab(ctx, g.ID); err != nil {
			t.Fatal(err)
		}
		g.ID, g.Method = 0, method
		var err error
		if g, err = w.st.AddGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	lib := w.svc.Library
	w.svc.Library = nil // the round of before
	w.arrive(t)
	w.svc.Library = lib
	g.State, g.Progress, g.Note = store.GrabImportFailed, 1, "import non riuscito: nessun file video con un numero di episodio riconoscibile"
	if err := w.st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	if st := w.states(t); st[0] != store.StateSent {
		t.Fatalf("setup: items = %v", st)
	}
	return w, g
}

func TestAFailureOfBeforeIsSetAsideAtTheFirstRound(t *testing.T) {
	t.Parallel()
	w, _ := oldFailure(t, "")
	w.check(t)
	w.isAside(t, "MUTE")
	if st := w.states(t); st[0] == store.StateSent {
		t.Fatalf("items = %v, want the season searched", st)
	}
}

// What it is not for: each is left as it is, with its season sent.
func TestWhatIsNotSetAside(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, method string
		change       func(t *testing.T, w *namedWorld, g store.Grab)
	}{
		{"chosen by hand", MethodManual, nil},
		{"linked by hand", MethodAdopted, nil},
		{"automatic replacement", MethodUpgrade, nil},
		{"with files in the library", "", func(t *testing.T, w *namedWorld, g store.Grab) {
			if err := w.st.AddImport(ctx, store.Import{RequestID: g.RequestID, GrabID: g.ID, Season: 1, Episode: 1, Dest: "/x/S01E01.mkv"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"a movie", MethodManual, func(t *testing.T, w *namedWorld, g store.Grab) {
			g.ID, g.Season, g.Method, g.ReleaseID = 0, 0, "torrent", "movie"
			m, err := w.st.AddGrab(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			w.check(t)
			if m, err = w.st.Grab(ctx, m.ID); err != nil || m.State != store.GrabImportFailed || m.SetAside {
				t.Fatalf("movie = %+v, %v", m, err)
			}
		}},
		{"chosen again by a person", "", func(t *testing.T, w *namedWorld, g store.Grab) {
			// As reviveInPlace does: the method stays the one of the program.
			if err := w.st.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventRevived, Message: "x"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"torrent gone", "", func(_ *testing.T, w *namedWorld, _ store.Grab) { w.qbt.Entries = nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, g := oldFailure(t, c.method)
			if c.change != nil {
				c.change(t, w, g)
			}
			w.check(t)
			if got, _ := w.named(t, "MUTE"); got.SetAside {
				t.Fatalf("set aside: %+v", got)
			}
			if st := w.states(t); st[0] != store.StateSent {
				t.Fatalf("items = %v, want the season sent", st)
			}
		})
	}
}

// The reason is the type of the error, whatever its text is; a movie has no
// season (setAsideStuck).
func TestWhatIsOfTheFiles(t *testing.T) {
	t.Parallel()
	s := &Service{}
	toMatch := errAbsoluteToMatch(nil)
	for _, c := range []struct {
		name, note string
		err        error
		want       bool
	}{
		{"names", "", fmt.Errorf("x: %w", &library.FilesError{}), true},
		{"matching", "", &library.MatchError{}, true},
		{"titles", "", &titlesError{}, true},
		{"numbers TMDB does not confirm", absoluteToConfirm, toMatch, true},
		{"numbers TMDB has not said yet", absoluteToMatch, toMatch, false},
		{"seasons outside", "", &errOutside{1, []int{2}}, false},
		{"file there", "", fmt.Errorf("x: %w", library.ErrExists), false},
		{"disk or downloader", "", errors.New("nessun file video"), false},
		{"nothing", "", nil, false},
	} {
		if got := s.ofItsFiles(store.Grab{Note: c.note}, c.err); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// One that fails again for another reason holds its episodes as before.
func TestAnotherFailureEndsTheSettingAside(t *testing.T) {
	t.Parallel()
	w := asideWorld(t)
	w.day(t)
	g := w.isAside(t, "MUTE")
	if err := w.st.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventImportErr, Message: "disk"}); err != nil {
		t.Fatal(err)
	}
	if g, _ = w.named(t, "MUTE"); g.SetAside || !covers(g, targetOf(true, 1, []int{1})) {
		t.Fatalf("grab = %+v, want it to hold its episodes", g)
	}
}

// The same release and the same torrent are refused for themselves, not only
// because their names cannot be read: TMDB may say them one day.
func TestTheSameTorrentIsRefused(t *testing.T) {
	t.Parallel()
	w := asideWorld(t)
	w.day(t)
	g := w.isAside(t, "MUTE")
	req, err := w.st.Request(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{Service: w.svc, req: req}
	v, err := r.viewOf(ctx, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []store.Grab{{Season: 1, ReleaseID: g.ReleaseID, Title: g.Title}, {Season: 1, ReleaseID: "other", InfoHash: g.InfoHash, Title: g.Title}} {
		if _, err := v.fitOf(c, 0); !errors.Is(err, errGivesNothing) {
			t.Errorf("%s %s: %v, want it refused", c.ReleaseID, c.InfoHash, err)
		}
	}
	p := &Pick{Season: 1, Release: w.site[0], view: v}
	if err := r.refuseSetAside(ctx, p, p.Release, []string{g.InfoHash}); !leftForNow(err) {
		t.Errorf("same torrent: %v, want it left", err)
	}
	if err := r.refuseSetAside(ctx, p, p.Release, []string{hashOf("x")}); err != nil {
		t.Errorf("another torrent: %v", err)
	}
}

// Imported from «Risolvi…», one set aside holds its episodes again: none is
// searched any more.
func TestOneSetAsideThatIsImportedHoldsAgain(t *testing.T) {
	t.Parallel()
	for _, action := range []FailedAction{FailedRetry, FailedAsIs} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			w := asideWorld(t)
			w.day(t)
			g := w.isAside(t, "MUTE")
			if action == FailedRetry { // its names say the episodes now
				w.files[g.InfoHash] = plainFiles(1, 2, 3, 4)
				files := map[string]string{}
				for _, f := range w.files[g.InfoHash] {
					files[w.folderOf(g)+"/"+f.name] = f.truth()
				}
				w.complete(t, g.InfoHash, files)
			}
			plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, action)
			if err != nil || plan.Problem != "" {
				t.Fatalf("plan = %q, %v", plan.Problem, err)
			}
			if _, err := w.svc.DoFailed(ctx, plan); err != nil {
				t.Fatal(err)
			}
			w.check(t)
			if g, _ = w.named(t, "MUTE"); g.State != store.GrabImported {
				t.Fatalf("grab = %+v", g)
			}
			st := w.states(t)
			for e := 1; e <= 4; e++ {
				if st[0] != store.StateSent && st[e] != store.StateSent {
					t.Errorf("episode %d still searched: %v", e, st)
				}
			}
		})
	}
}

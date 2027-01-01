package requests

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The defects found reading again the work of December 23, 2026 (message 558, 3).

// A choice by the titles is saved for the torrent. Linked again for the episode
// its number says, that choice says nothing of it: the names are read, and the
// question is asked again, instead of a failure with no way out.
func TestAMatchingOfAnotherEpisodeIsNoAnswer(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	const title = "Serie.Finta.S01E02.1080p.ITA-H"
	plan, err := w.adoptPlan(t, title, nil)
	if err != nil {
		t.Fatal(err)
	}
	w.files[plan.InfoHash] = []namedFile{numbered(2, 6)}
	row := store.MapRow{Path: title + "/" + numbered(2, 6).name, Season: 1, First: 6, Last: 6}
	if err := w.st.SetAbsoluteMap(ctx, w.req.ID, plan.InfoHash, store.MapConfirmed, []store.MapRow{row}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	if g := w.grabOf(t, "H"); !TitlesApart(g.Note) {
		t.Errorf("the download is %s, %q; want the question of the titles", g.State, g.Note)
	}
}

// Files with a number only have no names to read: a pack chosen by hand for
// episodes it does not have stays as it is, and is not matched again at every
// round.
func TestAMatchingWithoutTheEpisodeIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.Parte.1.1080p.ITA-H", &AdoptTarget{Season: 1, Episodes: []int{5, 6}})
	if err != nil {
		t.Fatal(err)
	}
	for e := 1; e <= 3; e++ {
		w.files[plan.InfoHash] = append(w.files[plan.InfoHash], namedFile{"0" + strconv.Itoa(e) + " - " + tmdbTitles[e-1] + ".mkv", []int{e}, 1})
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	matched := func() (n int) {
		events, _ := w.st.Events(ctx, w.req.ID)
		for _, e := range events {
			if e.Kind == EventAbsoluteMatched {
				n++
			}
		}
		return n
	}
	for range 6 {
		w.svc.MatchPending(ctx)
		w.check(t)
	}
	if n := matched(); n > 1 {
		t.Errorf("matched %d times: %q", n, w.grabOf(t, "H").Note)
	}
	w.all(t, "")
}

// A pack chosen by hand in place of what is in the library, whose files have a
// number only and are matched by a person after the import failed: it still takes
// the place of what it was chosen for, and nothing stays twice.
func TestAMatchingConfirmedForAReplacement(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.tmdbTitled(t, true)
	old := w.thereAs(t, 1, 3, "720p", "A", "torrent")
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-H", nil)
	if err != nil {
		t.Fatal(err)
	}
	for e, title := range []string{"Il pilota", "Le nozze", "Tutta un'altra cosa"} {
		w.files[plan.InfoHash] = append(w.files[plan.InfoHash], namedFile{fmt.Sprintf("%02d - %s.mkv", e+1, title), []int{e + 1}, 1})
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	if g := w.grabOf(t, "H"); g.State != store.GrabImportFailed {
		t.Fatalf("the download is %s, %q", g.State, g.Note)
	}
	w.resolve(t, "H", FailedMatch)
	w.check(t)
	w.check(t)
	w.all(t, "1-3")
	if got := " " + w.owners(t); strings.Contains(got, fmt.Sprintf(":%d", old.ID)) {
		t.Errorf("the library is%s: the old one (%d) stays", got, old.ID)
	}
	if g, _ := w.st.Grab(ctx, old.ID); g.State != store.GrabReplaced {
		t.Errorf("the old download is %s, %q", g.State, g.Note)
	}
	imports, _ := w.st.Imports(ctx, w.req.ID)
	if len(imports) != 3 {
		t.Errorf("%d files in the library, want 3: %+v", len(imports), imports)
	}
}

// An automatic replacement of what is in the library whose files say that the
// numbers are of another order is not sent: its import would stop, and nobody
// asked for it.
func TestAnUpgradeInAnotherOrderIsNotSent(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	w.thereAs(t, 2, 2, "720p", "A", "torrent")
	w.put(t, "Serie.Finta.S01E02.1080p.WEB-DL.x264.ITA-U", []namedFile{numbered(2, 6)}, false)
	res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.groups(t); strings.Contains(got, "U") {
		t.Errorf("sent %q: %s", got, res.Note)
	}
}

// A magnet kept because enough of them went in a day waits for a person: a
// restart days after does not judge it again, when it may be nearly complete.
func TestAMagnetKeptForTheLimitStaysAfterARestart(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	for _, g := range []string{"U1", "U2", "U3", "U4"} {
		w.unread(t, g, 6, true)
	}
	for range 8 {
		w.round(t, true)
	}
	g := func() (on []string) {
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			if g.State.Active() {
				on = append(on, g.Title+" "+string(g.State))
			}
		}
		return on
	}
	before, sent := g(), w.groups(t)
	if len(before) != 1 {
		t.Fatalf("on their way %q, sent %q; want one", before, sent)
	}
	w.now = w.now.AddDate(0, 0, 3)
	w.restarted()
	for range 3 {
		w.round(t, true)
	}
	if after := g(); len(after) != 1 || after[0][:len(after[0])-12] != before[0][:len(before[0])-12] || w.groups(t) != sent {
		t.Errorf("after a restart %q, sent %q; it was %q, %q", after, w.groups(t), before, sent)
	}
}

// A release skipped with its file in hand does not stop the ones that follow:
// those of the single episodes together, for a double of the library. The lock
// of the request was closed by then, and their search ended as canceled, at
// every round.
func TestAnUpgradeByGroupAfterAReleaseSkipped(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.tmdbTitled(t, true)
	w.thereAs(t, 2, 3, "720p", "A", "torrent")
	w.put(t, "Serie.Finta.S01E02-E03.1080p.WEB-DL.x264.ITA-U", []namedFile{numbered(2, 5), numbered(3, 6)}, false)
	for _, e := range []int{2, 3} {
		w.put(t, fmt.Sprintf("Serie.Finta.S01E%02d.1080p.WEB-DL.x264.ITA-S%d", e, e), []namedFile{numbered(e, e)}, false)
	}
	res, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.groups(t); strings.Contains(got, "U") || !strings.Contains(got, "S2") || !strings.Contains(got, "S3") {
		t.Errorf("sent %q, want the two episodes: %s", got, res.Note)
	}
}

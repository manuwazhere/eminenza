package requests

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// Finding 1.5: one of a group has numbers with no season and is complete before
// TMDB is read.
func TestGroupWaitsForTMDB(t *testing.T) {
	u := newUndoWorld(t, 1, 6)
	var files []namedFile
	for e := 1; e <= 3; e++ {
		files = append(files, namedFile{fmt.Sprintf("%02d - %s.mkv", e, plainTitles[e-1]), []int{e}, 1})
	}
	u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), files, false)
	u.season(t, "E04-E06", "1080p", "B", 4, 6)
	if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
		t.Fatalf("%s %q %q", res.Status, res.Note, u.groups(t))
	}
	u.justArrived(t, "U")
	u.justArrived(t, "B")
	u.check(t)
	t.Logf("after a round U %s %q, B %s %q", u.of(t, "U").State, u.of(t, "U").Note, u.of(t, "B").State, u.of(t, "B").Note)
	u.rounds(t)
	for _, group := range []string{"U", "B"} {
		if g := u.of(t, group); g.State != store.GrabImported {
			t.Errorf("%s is %s %q, want imported", group, g.State, g.Note)
		}
	}
}

// A day at most: with TMDB that does not say them the group goes, as one alone does.
func TestGroupWaitsForTMDBADayAtMost(t *testing.T) {
	u := newUndoWorld(t, 1, 6)
	var files []namedFile
	for e := 1; e <= 3; e++ {
		files = append(files, namedFile{fmt.Sprintf("%02d - %s.mkv", e, plainTitles[e-1]), []int{e}, 1})
	}
	u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), files, false)
	u.season(t, "E04-E06", "1080p", "B", 4, 6)
	if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
		t.Fatalf("%s %q %q", res.Status, res.Note, u.groups(t))
	}
	u.justArrived(t, "U")
	u.justArrived(t, "B")
	for range 3 { // TMDB is never read
		u.check(t)
	}
	if g, b := u.of(t, "U"), u.of(t, "B"); g.State != store.GrabCompleted || g.Note != upgradeMatchNote || b.State != store.GrabCompleted || !GroupWaiting(b) {
		t.Errorf("U is %s %q, B %s %q: want both complete and waiting", g.State, g.Note, b.State, b.Note)
	}
	u.now = u.now.Add(upgradeMatchWait + time.Hour)
	for range 3 {
		u.check(t)
	}
	for _, group := range []string{"U", "B"} {
		if g := u.of(t, group); g.State != store.GrabReplaced || u.has(g.InfoHash) {
			t.Errorf("a day after %s is %s %q, in the client %v; want given up", group, g.State, g.Note, u.has(g.InfoHash))
		}
	}
	if got := episodeRanges(u.shown(t, 1)); got != "1-6" {
		t.Errorf("library %s, want the old one", got)
	}
}

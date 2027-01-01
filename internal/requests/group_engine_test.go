package requests

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Finding 1.6: the engine does not answer once when the group is imported.
type filesFailAt struct {
	Torrents
	n int // fails the n-th call
}

func (f *filesFailAt) Files(ctx context.Context, hash string) ([]download.File, error) {
	f.n--
	if f.n == 0 {
		return nil, errors.New("no answer")
	}
	return f.Torrents.Files(ctx, hash)
}

func TestGroupEngineHiccup(t *testing.T) {
	for n := 1; n <= 8; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			u := newUndoWorld(t, 1, 6)
			u.season(t, "E01-E03", "1080p", "U", 1, 3)
			u.season(t, "E04-E06", "1080p", "B", 4, 6)
			if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
				t.Fatalf("%s %q %q", res.Status, res.Note, u.groups(t))
			}
			u.justArrived(t, "U")
			u.justArrived(t, "B")
			all := u.svc.Torrents
			u.svc.Torrents = &filesFailAt{all, n}
			u.check(t)
			u.svc.Torrents = all
			u.rounds(t)
			disc, _ := u.st.Discarded(ctx, u.req.ID)
			for _, group := range []string{"U", "B"} {
				if g := u.of(t, group); g.State != store.GrabImported {
					t.Errorf("%s is %s %q, in client %v, discarded %v", group, g.State, g.Note, u.has(g.InfoHash), disc[g.ReleaseID])
				}
			}
		})
	}
}

// filesFailOf never says the files of one torrent once told to.
type filesFailOf struct {
	Torrents
	hash string
}

func (f *filesFailOf) Files(ctx context.Context, hash string) ([]download.File, error) {
	if hash == f.hash {
		return nil, errors.New("no answer")
	}
	return f.Torrents.Files(ctx, hash)
}

// An engine that goes on not answering for one of the group: nothing goes until
// GroupWait ends, and then the group goes as any other not all there.
func TestGroupEngineSilentForDays(t *testing.T) {
	u := newUndoWorld(t, 1, 6)
	u.season(t, "E01-E03", "1080p", "U", 1, 3)
	u.season(t, "E04-E06", "1080p", "B", 4, 6)
	if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
		t.Fatalf("%s %q %q", res.Status, res.Note, u.groups(t))
	}
	u.justArrived(t, "U")
	u.justArrived(t, "B")
	u.svc.Torrents = &filesFailOf{u.svc.Torrents, u.of(t, "B").InfoHash}
	for range 6 {
		u.now = u.now.Add(24 * time.Hour)
		u.check(t)
	}
	for _, group := range []string{"U", "B"} {
		if g := u.of(t, group); g.State != store.GrabCompleted || !u.has(g.InfoHash) {
			t.Errorf("%s is %s %q, in the client %v; want it kept", group, g.State, g.Note, u.has(g.InfoHash))
		}
	}
	u.now = u.now.Add(48 * time.Hour)
	if err := u.svc.expireGroups(ctx); err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"U", "B"} {
		if g := u.of(t, group); g.State != store.GrabReplaced {
			t.Errorf("after GroupWait %s is %s %q, want given up", group, g.State, g.Note)
		}
	}
	if got := episodeRanges(u.shown(t, 1)); got != "1-6" {
		t.Errorf("library %s, want the old one", got)
	}
}

// What is of the files still gives up the group at once: a name that says nothing.
func TestGroupWithUnreadableFilesGoesAtOnce(t *testing.T) {
	u := newUndoWorld(t, 1, 6)
	var files []namedFile
	for e := 1; e <= 3; e++ {
		files = append(files, namedFile{plainTitles[e-1] + ".mkv", []int{e}, 1})
	}
	u.put(t, fmt.Sprintf(undoTitle, "E01-E03", "U"), files, true)
	u.season(t, "E04-E06", "1080p", "B", 4, 6)
	if res := u.up(t); res.Status != UpgradeSent || u.groups(t) != "U B" {
		t.Fatalf("%s %q %q", res.Status, res.Note, u.groups(t))
	}
	u.justArrived(t, "U")
	u.justArrived(t, "B")
	u.check(t)
	for _, group := range []string{"U", "B"} {
		if g := u.of(t, group); g.State != store.GrabReplaced {
			t.Errorf("%s is %s %q, want given up", group, g.State, g.Note)
		}
	}
}

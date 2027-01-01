package requests

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The monitor replaces a blocked torrent whose folder another torrent of
// ours has too (added by hand in the same place): the torrent goes, its
// files stay, and the note says why. A torrent of another category in the
// same place is not looked at (qBittorrent: our category only).
func TestMonitorKeepsFilesAnotherTorrentHas(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		put   func(download.Torrent, ...download.File) downloadtest.Entry
		files bool
	}{
		{"ours", downloadtest.Ours, false},
		{"another category", downloadtest.Theirs, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newMonitorEnv(t, alt720)
			e.qbt.Entries = append(e.qbt.Entries, c.put(download.Torrent{Hash: hash('7'), Name: "Altro", State: download.StateActive, Progress: 1,
				ContentPath: "/downloads/" + blockedName}))
			e.now = e.now.Add(7 * time.Hour)
			rep := e.check(t)
			want := e.grab.InfoHash + " false"
			if c.files {
				want = e.grab.InfoHash + " true"
			}
			if !slices.Equal(e.qbt.deletes, []string{want}) {
				t.Errorf("deletes = %v, want [%s]", e.qbt.deletes, want)
			}
			g := rep.Checks[0].Grab
			if g.State != store.GrabReplaced || strings.Contains(g.Note, "rimosso senza toccare i file (li usa anche il torrent «Altro»)") == c.files {
				t.Errorf("grab = %s %q", g.State, g.Note)
			}
		})
	}
}

// A replacement by hand whose old torrent has its folder shared with a
// third torrent: the plan says the files stay and why, the old torrent goes
// without them, and the outcome tells where they are.
func TestReplaceKeepsFilesAThirdTorrentHas(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	old := e.ours(movieName, 0.4)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: hash('7'), Name: "Terzo", State: download.StateActive, Progress: 1,
		SavePath: savePath, ContentPath: savePath + "/" + movieName}))
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)

	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || plan.Replaces[0].Files || !strings.Contains(plan.Replaces[0].Note, "file tenuti: li usa anche il torrent «Terzo»") {
		t.Fatalf("replaces = %+v, want the files kept, said in the plan", plan.Replaces)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if want := old + " false"; !slices.Equal(e.qbt.deletes, []string{want}) {
		t.Errorf("deletes = %v, want [%s]", e.qbt.deletes, want)
	}
	if len(res.FilesKept) != 1 || res.FilesKept[0].Reason() != "li usa anche il torrent «Terzo»" {
		t.Errorf("files kept = %+v", res.FilesKept)
	}
}

// When the other torrents cannot be read the files stay, in a deletion, a
// replacement by the monitor and one by hand.
func TestFilesStayWhenTheOthersCannotBeRead(t *testing.T) {
	t.Parallel()
	t.Run("deletion", func(t *testing.T) {
		e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
		id := e.request(t, 1, hash('a'))
		e.qbt.ListErr = errClient
		plan, err := e.d.Plan(context.Background(), id, DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		if tp := plan.Torrents[0]; tp.DeleteFiles || tp.Note != "file tenuti: "+keptUnread {
			t.Errorf("plan = %+v, want the files kept", tp)
		}
	})
	t.Run("replacement by hand", func(t *testing.T) {
		e := newAdoptEnv(t)
		ctx := context.Background()
		old := e.ours(movieName, 0.4)
		e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
		e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
		newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
		e.qbt.ListErr = errClient
		plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Replaces) != 1 || plan.Replaces[0].Files || plan.Replaces[0].FilesWhy != keptUnread {
			t.Fatalf("replaces = %+v, want the files kept", plan.Replaces)
		}
		if _, err := e.svc.Adopt(ctx, plan); err != nil {
			t.Fatal(err)
		}
		if want := old + " false"; !slices.Equal(e.qbt.deletes, []string{want}) {
			t.Errorf("deletes = %v, want [%s]", e.qbt.deletes, want)
		}
	})
}

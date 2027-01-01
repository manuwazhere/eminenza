package requests

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// D48: the note «sostituzione avviata…» of the library row says the replacement
// is on its way; when the replacement is imported it goes, not at the next search.
func TestTheNoteOfAReplacementGoesWhenItIsImported(t *testing.T) {
	t.Parallel()
	uw := newUpgradeWorld(t)
	uw.offer(rel(upNew1080, 4*gib, 10))
	if res := uw.upgrade(t); res.Status != UpgradeSent {
		t.Fatalf("result = %+v, want sent", res)
	}
	row, err := uw.st.Schedule(ctx, uw.req.ID, 0, 0)
	if err != nil || row.LastResult != ResultLibraryReplacing || !strings.HasPrefix(row.LastNote, "sostituzione avviata il ") {
		t.Fatalf("row after the send = %+v, %v, want the note", row, err)
	}
	grabs := uw.grabsOf(t)
	n := grabs[len(grabs)-1]
	uw.qbt.Entries = nil // the torrent as the fake client knows it: complete
	uw.torrent(t, n, map[string]string{upNew1080 + "/new.mkv": "NEW-VIDEO"})

	// The check of the monitor imports it (the swap of D36 in the library).
	if _, err := uw.svc.checkLocked(ctx, n, uw.dl(t, n), false, &seek{}); err != nil {
		t.Fatal(err)
	}
	got := uw.grabNow(t, n.ID)
	if got.State != store.GrabImported {
		t.Fatalf("grab = %+v, want imported by the check", got)
	}
	row, err = uw.st.Schedule(ctx, uw.req.ID, 0, 0)
	if err != nil || row.LastResult != "" || row.LastNote != "" {
		t.Errorf("row after the import = %+v, %v, want the note gone", row, err)
	}
	if !row.NextAt.After(row.LastAt) {
		t.Errorf("row = %+v: the times are the row's own and stay", row)
	}
}

// The note goes when the replacement has arrived and no other replacement of
// the season is still on its way.
func TestClearReplacingNotesIsCareful(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		another store.GrabState // a second automatic replacement of the season, in this state ("" none)
		want    string          // LastResult of the row afterwards
	}{
		{"alone", "", ""},
		{"another downloading", store.GrabDownloading, ResultLibraryReplacing},
		{"another already imported", store.GrabImported, ""},
		{"another given up", store.GrabImportFailed, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			uw := newUpgradeWorld(t)
			uw.offer(rel(upNew1080, 4*gib, 10))
			if res := uw.upgrade(t); res.Status != UpgradeSent {
				t.Fatalf("result = %+v", res)
			}
			grabs := uw.grabsOf(t)
			n := grabs[len(grabs)-1]
			if c.another != "" {
				if _, err := uw.st.AddGrab(ctx, store.Grab{RequestID: uw.req.ID, ReleaseID: "x2", InfoHash: strings.Repeat("c", 40), Title: "Altro", Method: MethodUpgrade, State: c.another}); err != nil {
					t.Fatal(err)
				}
			}
			if err := uw.svc.clearReplacingNotes(ctx, n); err != nil {
				t.Fatal(err)
			}
			row, err := uw.st.Schedule(ctx, uw.req.ID, 0, 0)
			if err != nil || row.LastResult != c.want {
				t.Errorf("row = %+v, %v, want result %q", row, err, c.want)
			}
		})
	}
}

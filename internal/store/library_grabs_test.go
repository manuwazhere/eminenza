package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The queries of the automatic replacement (D48): the grabs that stand for a
// file in the library, the grabs of a method, and when a grab was imported.
func TestLibraryGrabsAndMethodQueries(t *testing.T) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	st.SetClock(func() time.Time { return clock })
	a, _, _ := st.AddRequest(ctx, Request{Kind: "movie", TMDBID: 1, Title: "A"}, []Item{{}})
	b, _, _ := st.AddRequest(ctx, Request{Kind: "movie", TMDBID: 2, Title: "B"}, []Item{{}})

	add := func(req Request, name, method string, state GrabState, imports bool, pending bool) Grab {
		t.Helper()
		g, err := st.AddGrab(ctx, Grab{RequestID: req.ID, ReleaseID: name, InfoHash: strings.Repeat(name[:1], 40), Title: name, Method: method, State: state})
		if err != nil {
			t.Fatal(err)
		}
		if imports {
			if err := st.AddImport(ctx, Import{RequestID: req.ID, GrabID: g.ID, Source: "/s/" + name, Dest: "/d/" + name, Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if pending {
			if err := st.SetRemovePending(ctx, g.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		return g
	}
	imported := add(a, "imported", "torrent", GrabImported, true, false)
	waiting := add(b, "waiting", "manual", GrabReplaced, true, true) // replaced, its swap to come: in the library
	add(b, "gone", "manual", GrabReplaced, false, true)              // replaced, nothing in the library
	add(b, "done", "manual", GrabReplaced, true, false)              // replaced, swap done (no mark)
	add(a, "downloading", "upgrade", GrabDownloading, false, false)  // not in the library
	add(a, "failed", "upgrade", GrabImportFailed, false, false)      // not in the library
	up := add(b, "upgraded", "upgrade", GrabImported, true, false)

	got, err := st.LibraryGrabs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, g := range got {
		ids = append(ids, g.ID)
	}
	if want := []int64{imported.ID, waiting.ID, up.ID}; len(ids) != 3 || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Errorf("LibraryGrabs = %v, want %v", ids, want)
	}

	byMethod, err := st.GrabsOfMethod(ctx, "upgrade")
	if err != nil || len(byMethod) != 3 || byMethod[0].Title != "downloading" || byMethod[2].ID != up.ID || byMethod[0].SentAt.IsZero() {
		t.Errorf("GrabsOfMethod(upgrade) = %+v, %v, want the three with their sent time", byMethod, err)
	}
	if none, _ := st.GrabsOfMethod(ctx, "adopted"); len(none) != 0 {
		t.Errorf("GrabsOfMethod(adopted) = %+v", none)
	}

	clock = clock.Add(3 * time.Hour)
	if err := st.AddImport(ctx, Import{RequestID: a.ID, GrabID: imported.ID, Source: "/s/2", Dest: "/d/imported-sub", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	times, err := st.GrabImportTimes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !times[imported.ID].Equal(clock) || !times[waiting.ID].Equal(clock.Add(-3*time.Hour)) || len(times) != 4 {
		t.Errorf("import times = %v, want the last file of each grab", times)
	}
}

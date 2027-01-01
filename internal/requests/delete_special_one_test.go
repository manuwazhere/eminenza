package requests

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// oneSpecialEnv is a show with seasons 1 and 2 and specials 5 and 6, the pack
// of season 1 (a), special 5 (b) and special 6 (c), each with its file in the
// library.
type oneSpecialEnv struct {
	*seasonEnv
	f1, f5, f6 string
}

func newOneSpecialEnv(t *testing.T) *oneSpecialEnv {
	t.Helper()
	e := &oneSpecialEnv{seasonEnv: newSeasonEnv(t, specialTorrents()...)}
	e.fill(t)
	return e
}

func (e *oneSpecialEnv) fill(t *testing.T) {
	t.Helper()
	e.specials(t)
	e.f1 = e.file(t, e.grab(t, 1, 0, hash('a')), 1)
	e.f5 = e.file(t, e.grab(t, 0, 5, hash('b')), 5)
	e.f6 = e.file(t, e.grab(t, 0, 6, hash('c')), 6)
}

// specialRows lists the grabs and the imports of season 0 by episode.
func (e *seasonEnv) specialRows(t *testing.T) (items, grabs, imports []int) {
	t.Helper()
	ctx := context.Background()
	its, _ := e.st.Items(ctx, e.show.ID)
	for _, it := range its {
		if it.Season == 0 {
			items = append(items, it.Episode)
		}
	}
	gs, _ := e.st.Grabs(ctx, e.show.ID)
	for _, g := range gs {
		if g.Season == 0 {
			grabs = append(grabs, g.Episode)
		}
	}
	ims, _ := e.st.Imports(ctx, e.show.ID)
	for _, im := range ims {
		if im.Season == 0 {
			imports = append(imports, im.Episode)
		}
	}
	return
}

func (e *seasonEnv) eventKinds(t *testing.T) []string {
	t.Helper()
	evs, err := e.st.Events(context.Background(), e.show.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Kind+": "+ev.Message)
	}
	return out
}

// A special with its own torrent and its own file: the torrent goes with its
// files, the file goes from the library with its folder left alone (the other
// special is in it), its item, grab and import go. The other special, season 1
// and the saved list of the specials stay as they are, and an event tells it.
func TestDeleteOneSpecial(t *testing.T) {
	t.Parallel()
	e := newOneSpecialEnv(t)
	ctx := context.Background()

	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Special != 5 || plan.Season != 0 || plan.AskFollow {
		t.Fatalf("plan: special %d season %d askfollow %v", plan.Special, plan.Season, plan.AskFollow)
	}
	if len(plan.Torrents) != 1 || plan.Torrents[0].Hash != hash('b') || !plan.Torrents[0].Remove || !plan.Torrents[0].DeleteFiles {
		t.Fatalf("torrents = %+v, want only b, removed with its files", plan.Torrents)
	}
	if len(plan.Library) != 1 || plan.Library[0].Path != e.f5 || !plan.Library[0].Remove {
		t.Fatalf("library = %+v, want only the file of special 5", plan.Library)
	}
	if len(e.qbt.deletes) != 0 || !exists(e.f5) {
		t.Fatal("the plan changed something")
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{hash('b') + " true"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
	if exists(e.f5) || !exists(e.f6) || !exists(e.f1) {
		t.Errorf("files: special 5 there = %v (want gone), special 6 = %v, season 1 = %v (want there)", exists(e.f5), exists(e.f6), exists(e.f1))
	}
	items, grabs, imports := e.specialRows(t)
	if !slices.Equal(items, []int{6}) || !slices.Equal(grabs, []int{6}) || !slices.Equal(imports, []int{6}) {
		t.Errorf("season 0 rows: items %v grabs %v imports %v, want only special 6", items, grabs, imports)
	}
	if _, _, _, eps, sns := e.rowsOfSeasonZero(t); eps != 2 || sns != 1 {
		t.Errorf("the saved specials: %d episodes %d seasons, want 2 and 1", eps, sns)
	}
	si, sg, sm := e.seasonsOf(t)
	if !slices.Contains(si, 1) || !slices.Contains(si, 2) || !slices.Contains(sg, 1) || !slices.Contains(sm, 1) {
		t.Errorf("seasons: items %v grabs %v imports %v, want season 1 and 2 untouched", si, sg, sm)
	}
	if !e.exists(t, e.show.ID) {
		t.Error("the request is gone")
	}
	if ev := e.eventKinds(t); len(ev) != 1 || ev[0] != "special_deleted: speciale S00E05 eliminato (1 file dalla libreria, 1 torrent)" {
		t.Errorf("events = %q", ev)
	}
}

// With the other modes: «keep files» removes the torrent and keeps every file;
// «only the request» keeps the torrent and the files. Both drop the rows.
func TestDeleteOneSpecialOtherModes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mode    DeleteMode
		deletes []string
	}{
		{KeepFiles, []string{hash('b') + " false"}},
		{DBOnly, nil},
	} {
		t.Run(fmt.Sprint(c.mode), func(t *testing.T) {
			e := newOneSpecialEnv(t)
			ctx := context.Background()
			plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, c.mode)
			if err != nil {
				t.Fatal(err)
			}
			if res, err := e.d.Execute(ctx, plan); err != nil {
				t.Fatalf("%v%s", err, failedRows(res))
			}
			if !slices.Equal(e.qbt.deletes, c.deletes) {
				t.Errorf("deletes = %v, want %v", e.qbt.deletes, c.deletes)
			}
			if !exists(e.f5) {
				t.Error("the file of the special went")
			}
			if items, grabs, imports := e.specialRows(t); !slices.Equal(items, []int{6}) || !slices.Equal(grabs, []int{6}) || !slices.Equal(imports, []int{6}) {
				t.Errorf("rows: %v %v %v", items, grabs, imports)
			}
		})
	}
}

// multiGrab is a torrent with two specials (S00E05E06) and its file in the
// library, as an adoption of one leaves them.
func (e *oneSpecialEnv) multiGrab(t *testing.T) (store.Grab, string) {
	t.Helper()
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: "multi", InfoHash: hash('d'), Title: "Show.S00E05E06", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(e.series, "Show (1998)", "Season 00", "Show (1998) - S00E05E06.mkv")
	write(t, p, "x")
	if err := e.st.AddImport(context.Background(), store.Import{RequestID: e.show.ID, GrabID: g.ID, Season: 0, Episode: 5, Source: "/dl/x.mkv", Dest: p, Method: "hardlink"}); err != nil {
		t.Fatal(err)
	}
	return g, p
}

// A torrent and a file that hold two specials: deleting one of them keeps the
// torrent and the file (and the rows that say so), with a note that names the
// other, and drops only the item of the one deleted. Deleting the other
// then removes both: nothing keeps them any more.
func TestDeleteOneSpecialOfAMultiEpisodeTorrent(t *testing.T) {
	t.Parallel()
	e := &oneSpecialEnv{seasonEnv: newSeasonEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('d'), Name: "Show.S00E05E06", ContentPath: savePath + "/Show.S00E05E06", Progress: 1}))}
	e.specials(t)
	ctx := context.Background()
	_, p := e.multiGrab(t)

	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 6, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || plan.Torrents[0].Remove || plan.Torrents[0].DeleteFiles || !strings.Contains(plan.Torrents[0].Note, "tenuto: serve anche a S00E05") {
		t.Fatalf("torrents = %+v, want it kept with a note naming S00E05", plan.Torrents)
	}
	if len(plan.Library) != 1 || plan.Library[0].Remove || !strings.Contains(plan.Library[0].Note, "contiene anche S00E05") {
		t.Fatalf("library = %+v, want the file kept with a note", plan.Library)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 || !exists(p) {
		t.Errorf("deletes = %v, file there = %v: the shared torrent or file went", e.qbt.deletes, exists(p))
	}
	items, grabs, imports := e.specialRows(t)
	if !slices.Equal(items, []int{5}) || !slices.Equal(grabs, []int{5}) || !slices.Equal(imports, []int{5}) {
		t.Errorf("rows: items %v grabs %v imports %v, want the item of 6 gone and the grab and import kept", items, grabs, imports)
	}

	// Now special 5 is alone in the torrent and the file, and the request has
	// season items still: both go.
	plan, err = e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Remove || !plan.Torrents[0].DeleteFiles || len(plan.Library) != 1 || !plan.Library[0].Remove {
		t.Fatalf("second plan: %+v %+v", plan.Torrents, plan.Library)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if exists(p) || !slices.Equal(e.qbt.deletes, []string{hash('d') + " true"}) {
		t.Errorf("file there = %v, deletes = %v", exists(p), e.qbt.deletes)
	}
	if items, grabs, imports := e.specialRows(t); len(items)+len(grabs)+len(imports) != 0 {
		t.Errorf("rows left: %v %v %v", items, grabs, imports)
	}
}

// A torrent that another grab of the request has too (here the pack of season
// 1 shares it) stays, and the note says which season.
func TestDeleteOneSpecialKeepsATorrentASeasonShares(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), Name: "Show", ContentPath: savePath + "/Show", Progress: 1}))
	e.specials(t)
	ctx := context.Background()
	e.grab(t, 1, 0, hash('a'))
	e.grab(t, 0, 5, hash('a'))
	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || plan.Torrents[0].Remove || !strings.Contains(plan.Torrents[0].Note, "alla stagione 1") {
		t.Fatalf("torrents = %+v", plan.Torrents)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if len(e.qbt.deletes) != 0 {
		t.Errorf("deletes = %v", e.qbt.deletes)
	}
	if _, grabs, _ := e.seasonsOf(t); !slices.Equal(grabs, []int{1}) {
		t.Errorf("grabs = %v, want only the pack of season 1", grabs)
	}
}

// The only item of a request is not deleted as a special; a special that is
// not there, a movie and a number that is no episode are refused too, with a
// message of the user's.
func TestPlanSpecialRefusals(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t, specialTorrents()...)
	ctx := context.Background()
	e.specials(t)
	e.grab(t, 0, 5, hash('b'))
	for _, n := range []int{0, -1, 9} {
		if _, err := e.d.PlanSpecial(ctx, e.show.ID, n, DeleteAll); !errors.Is(err, ErrNoSuchSpecial) || !IsUserError(err) {
			t.Errorf("episode %d: err = %v, want ErrNoSuchSpecial", n, err)
		}
	}
	if _, err := e.d.PlanSpecial(ctx, e.request(t, 9), 5, DeleteAll); !errors.Is(err, ErrNoSuchSpecial) {
		t.Errorf("movie: err = %v", err)
	}
	only, _, err := e.st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 106, Title: "One", Year: 2001}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, only.ID, 0, 5, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PlanSpecial(ctx, only.ID, 5, DeleteAll); !errors.Is(err, ErrLastSpecial) || !IsUserError(err) {
		t.Errorf("the only item: err = %v, want ErrLastSpecial", err)
	}
	// Two specials and nothing else: one can go, the other is then the last.
	if err := e.st.SetItem(ctx, only.ID, 0, 6, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	plan, err := e.d.PlanSpecial(ctx, only.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.PlanSpecial(ctx, only.ID, 6, DeleteAll); !errors.Is(err, ErrLastSpecial) {
		t.Errorf("the last special: err = %v, want ErrLastSpecial", err)
	}
	if _, err := e.st.Request(ctx, only.ID); err != nil {
		t.Errorf("the request of specials only is gone: %v", err)
	}
}

// The plan is the one confirmed: a torrent sent for the special after the plan
// (or an import) refuses the delete with nothing removed; a grab of another
// special does not, and neither does the rest of the request.
func TestDeleteOneSpecialRefusesAPlanThatChanged(t *testing.T) {
	t.Parallel()
	e := newOneSpecialEnv(t)
	ctx := context.Background()
	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	// Not about this special: the plan still holds.
	e.grab(t, 2, 0, hash('e'))
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 0, Episode: 7, ReleaseID: "s7", InfoHash: hash('f'), Title: "Show.S00E07", Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	// About it: a new torrent for the same special.
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: 0, Episode: 5, ReleaseID: "again", InfoHash: hash('1'), Title: "Show.S00E05.again", Method: "torrent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("Execute: err = %v, want ErrDeleteChanged", err)
	}
	if len(e.qbt.deletes) != 0 || !exists(e.f5) {
		t.Errorf("something was removed: %v, file there = %v", e.qbt.deletes, exists(e.f5))
	}
	if items, _, _ := e.specialRows(t); !slices.Contains(items, 5) {
		t.Error("the item of the special went")
	}
	// A new plan takes both torrents.
	plan, err = e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 2 {
		t.Fatalf("the new plan has %d torrents, want 2", len(plan.Torrents))
	}

	// A plan made before the grab of another special: it holds.
	e2 := newOneSpecialEnv(t)
	plan2, err := e2.d.PlanSpecial(ctx, e2.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	e2.grab(t, 2, 0, hash('e'))
	if _, err := e2.d.Execute(ctx, plan2); err != nil {
		t.Errorf("a grab of season 2 refused the delete of a special: %v", err)
	}
}

// A file that another torrent of the client has in the same place is never
// deleted: the torrent goes, the files stay, and the note says why (the one
// rule of every removal, filesVerdict). Files outside the downloads folder
// stay too.
func TestDeleteOneSpecialKeepsFilesThatAreNotItsOwn(t *testing.T) {
	t.Parallel()
	e := newSeasonEnv(t,
		downloadtest.Ours(download.Torrent{Hash: hash('b'), Name: "Show.S00E05", ContentPath: savePath + "/Show.S00", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('c'), Name: "Show.S00E06", ContentPath: savePath + "/Show.S00", Progress: 1}),
		downloadtest.Ours(download.Torrent{Hash: hash('e'), Name: "Show.S00E07", ContentPath: "/elsewhere/Show.S00E07", Progress: 1}),
	)
	ctx := context.Background()
	e.specials(t)
	e.grab(t, 0, 5, hash('b'))
	e.grab(t, 0, 6, hash('c'))
	e.grab(t, 0, 7, hash('e'))
	if err := e.st.SetItem(ctx, e.show.ID, 0, 7, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		episode int
		hash    string
		note    string
	}{{5, hash('b'), "file tenuti"}, {7, hash('e'), "fuori da"}} {
		plan, err := e.d.PlanSpecial(ctx, e.show.ID, c.episode, DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		tp := planFor(t, plan, c.hash)
		if !tp.Remove || tp.DeleteFiles || !strings.Contains(tp.Note, c.note) {
			t.Fatalf("episode %d: torrent %+v, want removed with the files kept (%q)", c.episode, tp, c.note)
		}
		if _, err := e.d.Execute(ctx, plan); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{hash('b') + " false", hash('e') + " false"}; !slices.Equal(e.qbt.deletes, want) {
		t.Errorf("deletes = %v, want %v", e.qbt.deletes, want)
	}
}

// A torrent that cannot be removed leaves everything of the special in place
// (rows and files of the library included), so the delete can be tried again.
func TestDeleteOneSpecialTorrentFailureKeepsTheRows(t *testing.T) {
	t.Parallel()
	e := newOneSpecialEnv(t)
	ctx := context.Background()
	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	e.qbt.DeleteErr = errClient
	if _, err := e.d.Execute(ctx, plan); err == nil || !strings.Contains(err.Error(), "special 5") {
		t.Fatalf("Execute: err = %v, want the special not deleted", err)
	}
	if items, grabs, imports := e.specialRows(t); !slices.Equal(items, []int{5, 6}) || !slices.Equal(grabs, []int{5, 6}) || !slices.Equal(imports, []int{5, 6}) {
		t.Errorf("rows: %v %v %v, want all kept", items, grabs, imports)
	}
	if len(e.eventKinds(t)) != 0 {
		t.Errorf("events = %v", e.eventKinds(t))
	}
}

// newSeedOneSpecialEnv is the show of the specials with a downloader that
// seeds to a minimum ratio of 1 (the embedded engine's), holding the given
// torrents; special 5 has torrent b, special 6 torrent c.
func newSeedOneSpecialEnv(t *testing.T, b, c download.Torrent) (*seasonEnv, *seedingTorrents) {
	t.Helper()
	de, s := newSeedEnv(t, b, c)
	e := &seasonEnv{deleteEnv: de, series: t.TempDir()}
	e.d.TVDir = e.series
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 105, Title: "Show", Year: 1998}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	e.show = r
	e.specials(t)
	e.file(t, e.grab(t, 0, 5, b.Hash), 5)
	e.file(t, e.grab(t, 0, 6, c.Hash), 6)
	return e, s
}

// With a downloader that seeds to a minimum ratio the same decision as for the
// request: a complete torrent below the minimum is left to seed to it (Retire),
// one at the minimum goes at once with its files, and the rows of the special
// go. If the decision changes after the plan (the ratio reached the minimum)
// nothing is removed.
func TestDeleteOneSpecialWithAMinimumRatio(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, s := newSeedOneSpecialEnv(t, download.Torrent{Hash: hash('b'), Progress: 1, Ratio: .4}, download.Torrent{Hash: hash('c'), Progress: 1, Ratio: 1})
	plan, err := e.d.PlanSpecial(ctx, e.show.ID, 5, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Torrents) != 1 || !plan.Torrents[0].Retire || plan.Torrents[0].Remove {
		t.Fatalf("torrents = %+v, want b retired", plan.Torrents)
	}
	s.set(hash('b'), func(tt *download.Torrent) { tt.Ratio = 1 })
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("Execute with a decision that changed: err = %v, want ErrDeleteChanged", err)
	}
	if len(s.retired)+len(s.deleted) != 0 {
		t.Fatalf("something was removed: %v %v", s.retired, s.deleted)
	}
	s.set(hash('b'), func(tt *download.Torrent) { tt.Ratio = .4 })
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.retired, []string{hash('b')}) || len(s.deleted) != 0 {
		t.Errorf("retired %v deleted %v, want b retired only", s.retired, s.deleted)
	}
	if items, grabs, _ := e.specialRows(t); !slices.Equal(items, []int{6}) || !slices.Equal(grabs, []int{6}) {
		t.Errorf("rows: %v %v", items, grabs)
	}

	plan, err = e.d.PlanSpecial(ctx, e.show.ID, 6, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.deleted, []string{hash('c') + " true"}) {
		t.Errorf("deleted = %v, want c with its files", s.deleted)
	}
}

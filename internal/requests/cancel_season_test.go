package requests

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

// D55, 2b: the season after the cancel of a pack chosen over its episodes.

// seasonEpisodes saves n episodes of a season of the request, aired long ago
// but the last one when future is true.
func (w *swapEnv) seasonEpisodes(t *testing.T, season, n int, future bool) {
	t.Helper()
	aired := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	var eps []store.Episode
	for e := 1; e <= n; e++ {
		air := aired.AddDate(0, 0, 7*e)
		if future && e == n {
			air = w.now.AddDate(1, 0, 0)
		}
		eps = append(eps, store.Episode{RequestID: w.req.ID, Season: season, Episode: e, AirDate: air})
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, season, aired, eps, w.now); err != nil {
		t.Fatal(err)
	}
}

// setItem writes an item of the request.
func (w *swapEnv) setItem(t *testing.T, season, episode int, state store.State, note string) {
	t.Helper()
	if err := w.st.SetItem(ctx, w.req.ID, season, episode, state, note); err != nil {
		t.Fatal(err)
	}
}

// itemsOf are the items of a season of the request, by episode (0: the season).
func (w *swapEnv) itemsOf(t *testing.T, season int) map[int]store.Item {
	t.Helper()
	items, err := w.st.Items(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]store.Item{}
	for _, it := range items {
		if it.Season == season {
			out[it.Episode] = it
		}
	}
	return out
}

// libraryEpisode is an episode grab imported, with its file in the library.
func (w *swapEnv) libraryEpisode(t *testing.T, season, episode int) store.Grab {
	t.Helper()
	g := w.grab(t, season, episode, fmt.Sprintf("Serie.Finta.S%02dE%02d.ITA", season, episode), store.GrabImported)
	w.oldFile(t, g, filepath.Join(w.im.TVDir, "Serie Finta", fmt.Sprintf("Season %02d", season), fmt.Sprintf("Serie Finta S%02dE%02d.mkv", season, episode)),
		fmt.Sprintf("EP%d", episode), season, episode)
	return g
}

// The whole way, by hand: a pack chosen over two episodes in the library
// (D42) puts its season to sent and drops the episode not found (E3). Its
// cancel brings back the season as the episodes hold it: partial, «2 di 4»,
// E1 and E2 sent as they were, E3 to search again; E4, not aired yet, stays
// without an item as before the pack (the scheduler searches it once aired).
func TestCancelAPackOverEpisodesReopensTheSeason(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	w.seasonEpisodes(t, 1, 4, true)
	for e := 1; e <= 2; e++ {
		w.libraryEpisode(t, 1, e)
		w.setItem(t, 1, e, store.StateSent, "")
	}
	w.setItem(t, 1, 3, store.StateNotFound, "nessuna release accettata")
	w.setItem(t, 1, 0, store.StatePartial, "2 di 4 episodi inviati")
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.ITA", &AdoptTarget{Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	ares, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	before := w.itemsOf(t, 1)
	if before[0].State != store.StateSent {
		t.Fatalf("season after the adoption = %+v, want sent", before[0])
	}
	if _, ok := before[3]; ok {
		t.Fatalf("E3 after the adoption = %+v, want dropped (the pack covers it)", before[3])
	}

	cancelNow(t, w.svc, w.req.ID, ares.Grab.ID)
	items := w.itemsOf(t, 1)
	if s := items[0]; s.State != store.StatePartial || s.Note != "2 di 4 episodi inviati" {
		t.Errorf("season = %s %q, want partial «2 di 4 episodi inviati»", s.State, s.Note)
	}
	for e := 1; e <= 2; e++ {
		if it := items[e]; it.State != store.StateSent {
			t.Errorf("E%d = %+v, want sent as it was", e, it)
		}
	}
	if it, ok := items[3]; !ok || it.State != store.StateRequested || it.Note != cancelEpisodeNote {
		t.Errorf("E3 = %+v (there: %t), want requested again", it, ok)
	}
	if it, ok := items[4]; ok {
		t.Errorf("E4 = %+v, want no item: it has not aired", it)
	}
}

// A guard: the pack covered every episode, and every one comes back from the
// library. The season is sent again («tutti gli episodi inviati»), the
// request completed under the pack stays completed, its «completata» said
// before the pack is not said again, and no event of reopening or of the
// end of the search is written.
func TestCancelAPackOverTheWholeSeasonKeepsTheRequestCompleted(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	w.seasonEpisodes(t, 1, 2, false)
	w.seasonEpisodes(t, 2, 1, false)
	s2 := w.grab(t, 2, 0, "Serie.Finta.S02.ITA", store.GrabImported)
	w.oldFile(t, s2, filepath.Join(w.im.TVDir, "Serie Finta", "Season 02", "Serie Finta S02E01.mkv"), "S2", 2, 1)
	w.setItem(t, 2, 0, store.StateSent, "pacchetto stagione")
	for e := 1; e <= 2; e++ {
		w.libraryEpisode(t, 1, e)
		w.setItem(t, 1, e, store.StateSent, "")
	}
	w.setItem(t, 1, 0, store.StateSent, "tutti gli episodi inviati")
	if err := w.st.SetMeta(ctx, w.req.ID, "Ended", time.Time{}, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetCompleted(ctx, w.req.ID, w.now); err != nil {
		t.Fatal(err)
	}
	if done, err := MarkFinished(ctx, w.st, nil, w.req.ID); err != nil || !done {
		t.Fatalf("finished before the pack = %t, %v", done, err)
	}
	plan, err := w.adoptPlan(t, "Serie.Finta.S01.ITA", &AdoptTarget{Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	ares, err := w.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	completed := w.request(t).CompletedAt
	if completed.IsZero() {
		t.Fatal("the request is not completed under the pack")
	}
	before := len(eventsOf(t, w.st, w.req.ID))

	cancelNow(t, w.svc, w.req.ID, ares.Grab.ID)
	if r := w.request(t); !r.CompletedAt.Equal(completed) {
		t.Errorf("completed at %v, want %v as it was", r.CompletedAt, completed)
	}
	items := w.itemsOf(t, 1)
	if s := items[0]; s.State != store.StateSent || s.Note != "tutti gli episodi inviati" {
		t.Errorf("season = %s %q, want sent «tutti gli episodi inviati»", s.State, s.Note)
	}
	if len(items) != 3 {
		t.Errorf("items = %+v, want the season and its two episodes", items)
	}
	for _, e := range eventsOf(t, w.st, w.req.ID)[before:] {
		// The cancel and the old episodes imported again (commit 2); nothing else.
		if e.Kind != EventReplaceCancelled && e.Kind != EventReplaceUndone {
			t.Errorf("new event %s %q, want none but the cancel and the episodes back", e.Kind, e.Message)
		}
	}
}

// Only the episodes no grab holds are searched again. An episode held by an
// old grab brought back (still replaced in the transaction of the cancel,
// imported after it), by the imports of a partial pack, or by an episode
// grab still downloading is sent, even with no item (a partial pack writes
// none): the scheduler searches every aired episode without a sent item.
// An episode no grab holds, with no item, is requested; one with an item
// keeps it.
func TestCancelAPackSearchesOnlyTheEpisodesNoGrabHolds(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	w.seasonEpisodes(t, 1, 5, false)
	e1 := w.libraryEpisode(t, 1, 1)
	w.replaced(t, e1)
	part := w.grab(t, 1, 0, "Serie.Finta.S01.PARZIALE.ITA", store.GrabPartial)
	w.oldFile(t, part, filepath.Join(w.im.TVDir, "Serie Finta", "Season 01", "Serie Finta S01E02.mkv"), "P2", 1, 2)
	w.grab(t, 1, 3, "Serie.Finta.S01E03.ITA", store.GrabDownloading)
	w.setItem(t, 1, 5, store.StateNotFound, "nessuna release accettata")
	w.setItem(t, 1, 0, store.StateSent, "torrent adottato a mano")
	pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading)
	w.partial(pack.Title)

	cp, _ := cancelNow(t, w.svc, w.req.ID, pack.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].Grab.ID != e1.ID {
		t.Fatalf("olds = %+v, want E1", cp.Olds)
	}
	items := w.itemsOf(t, 1)
	for e := 1; e <= 3; e++ {
		if it, ok := items[e]; !ok || it.State != store.StateSent {
			t.Errorf("E%d = %+v (there: %t), want sent: a grab holds it, it is not searched again", e, it, ok)
		}
	}
	if it := items[4]; it.State != store.StateRequested {
		t.Errorf("E4 = %+v, want requested", it)
	}
	if it := items[5]; it.State != store.StateNotFound || it.Note != "nessuna release accettata" {
		t.Errorf("E5 = %+v, want its item as it was", it)
	}
	if s := items[0]; s.State != store.StatePartial || s.Note != "3 di 5 episodi inviati" {
		t.Errorf("season = %s %q, want partial «3 di 5 episodi inviati»", s.State, s.Note)
	}
}

// A request completed under the pack is open again at once, and the cancel
// does not say it «completata»: an episode is missing again.
func TestCancelAPackReopensACompletedRequest(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	w.seasonEpisodes(t, 1, 2, false)
	w.seasonEpisodes(t, 2, 1, false)
	s2 := w.grab(t, 2, 0, "Serie.Finta.S02.ITA", store.GrabImported)
	w.oldFile(t, s2, filepath.Join(w.im.TVDir, "Serie Finta", "Season 02", "Serie Finta S02E01.mkv"), "S2", 2, 1)
	w.setItem(t, 2, 0, store.StateSent, "pacchetto stagione")
	e1 := w.libraryEpisode(t, 1, 1)
	w.replaced(t, e1)
	w.setItem(t, 1, 1, store.StateSent, "")
	w.setItem(t, 1, 0, store.StateSent, "torrent adottato a mano")
	pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading)
	w.partial(pack.Title)
	if err := w.st.SetMeta(ctx, w.req.ID, "Ended", time.Time{}, w.now); err != nil {
		t.Fatal(err)
	}
	if done, err := Done(ctx, w.st, w.request(t)); err != nil || !done {
		t.Fatalf("done before the cancel = %t, %v: want done under the pack", done, err)
	}
	if err := w.st.SetCompleted(ctx, w.req.ID, w.now); err != nil {
		t.Fatal(err)
	}

	cancelNow(t, w.svc, w.req.ID, pack.ID)
	if r := w.request(t); !r.CompletedAt.IsZero() {
		t.Errorf("completed at %v, want open again: E2 is to search", r.CompletedAt)
	}
	if n := cancelEvents(t, w.st, w.req.ID, EventFinished); n != 0 {
		t.Errorf("%d events «completata», want none", n)
	}
	if it := w.itemsOf(t, 1)[2]; it.State != store.StateRequested {
		t.Errorf("E2 = %+v, want requested", it)
	}
}

// The way of a swap that failed (swapFailed): the episodes are back in the
// library already, the pack is import_failed and its season still sent.
// Cancelling the pack reopens the season as above.
func TestCancelAnImportFailedPackReopensTheSeason(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	w.downloads()
	w.seasonEpisodes(t, 1, 2, false)
	w.libraryEpisode(t, 1, 1)
	w.setItem(t, 1, 1, store.StateSent, "")
	w.setItem(t, 1, 0, store.StateSent, "torrent adottato a mano")
	pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabImportFailed)

	cp, _ := cancelNow(t, w.svc, w.req.ID, pack.ID)
	if len(cp.Olds) != 1 || cp.Olds[0].How != CancelOldBack {
		t.Fatalf("olds = %+v, want E1 back already", cp.Olds)
	}
	items := w.itemsOf(t, 1)
	if s := items[0]; s.State != store.StatePartial || s.Note != "1 di 2 episodi inviati" {
		t.Errorf("season = %s %q, want partial «1 di 2 episodi inviati»", s.State, s.Note)
	}
	if it := items[2]; it.State != store.StateRequested {
		t.Errorf("E2 = %+v, want requested", it)
	}
}

// A pack that replaced another pack, in the library from before the files were
// read: the old one holds the episodes of its files and no more, so the one it
// lacks is searched again (message 581).
func TestCancelAPackOverAPackLeavesTheSeason(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	pack := w.packOverAnOldOne(t, "Serie Finta S01E01.mkv")

	cancelNow(t, w.svc, w.req.ID, pack.ID)
	items := w.itemsOf(t, 1)
	if s := items[0]; s.State != store.StatePartial {
		t.Errorf("season = %s %q, want partial", s.State, s.Note)
	}
	if e := items[1]; e.State != store.StateSent {
		t.Errorf("E01 = %s %q, want sent: it is in the library", e.State, e.Note)
	}
	if e := items[2]; e.State != store.StateRequested {
		t.Errorf("E02 = %s %q, want requested: nobody has it", e.State, e.Note)
	}
}

// The case beside: the names of the files of the old pack do not say their
// episodes, so nobody knows what it lacks. The season stays as it was. Such a
// pack comes back by the replacement saved for the new one only.
func TestCancelAPackOverAPackOfUnreadableFilesLeavesTheSeason(t *testing.T) {
	t.Parallel()
	w := newSwapEnv(t, true)
	pack := w.packOverAnOldOne(t, "Il ritorno.mkv")

	cancelNow(t, w.svc, w.req.ID, pack.ID)
	items := w.itemsOf(t, 1)
	if s := items[0]; s.State != store.StateSent || s.Note != "pacchetto stagione" {
		t.Errorf("season = %s %q, want as it was", s.State, s.Note)
	}
	if len(items) != 1 {
		t.Errorf("items = %+v, want only the season", items)
	}
}

// packOverAnOldOne is a season of two episodes, sent, with an old pack in the
// library that has the first one only, in a file of this name, and a pack on
// its way chosen over it.
func (w *swapEnv) packOverAnOldOne(t *testing.T, file string) store.Grab {
	t.Helper()
	w.downloads()
	w.seasonEpisodes(t, 1, 2, false)
	old := w.grab(t, 1, 0, "Serie.Finta.S01.VECCHIO.ITA", store.GrabImported)
	w.oldFile(t, old, filepath.Join(w.im.TVDir, "Serie Finta", "Season 01", file), "V1", 1, 1)
	w.replaced(t, old)
	w.setItem(t, 1, 0, store.StateSent, "pacchetto stagione")
	pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading)
	w.partial(pack.Title)
	if err := w.st.SaveReplacement(ctx, w.req.ID, pack.ID, old.ID, []string{filepath.Join(w.im.TVDir, "Serie Finta", "Season 01", file)}); err != nil {
		t.Fatal(err)
	}
	return pack
}

// «Aired» is what the scheduler searches (wants): for a show not followed,
// what had aired when the request was made. An episode no grab holds, aired
// after the request was made, gets no item when the show is not followed (the
// scheduler would never search it) and is requested when it is followed.
func TestCancelAPackAiredAsTheSchedulerCountsIt(t *testing.T) {
	t.Parallel()
	for _, followed := range []bool{false, true} {
		t.Run(fmt.Sprintf("followed=%t", followed), func(t *testing.T) {
			w := newSwapEnv(t, true)
			w.downloads()
			created := w.request(t).CreatedAt
			w.now = created.AddDate(0, 0, 30)
			eps := []store.Episode{
				{RequestID: w.req.ID, Season: 1, Episode: 1, AirDate: created.AddDate(0, 0, -30)},
				{RequestID: w.req.ID, Season: 1, Episode: 2, AirDate: created.AddDate(0, 0, 10)},
			}
			if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, eps[0].AirDate, eps, w.now); err != nil {
				t.Fatal(err)
			}
			if followed {
				if err := w.st.SetFollowing(ctx, w.req.ID, true, 1); err != nil {
					t.Fatal(err)
				}
			}
			e1 := w.libraryEpisode(t, 1, 1)
			w.replaced(t, e1)
			w.setItem(t, 1, 1, store.StateSent, "")
			w.setItem(t, 1, 0, store.StateSent, "torrent adottato a mano")
			pack := w.grab(t, 1, 0, "Serie.Finta.S01.ITA", store.GrabDownloading)
			w.partial(pack.Title)

			cancelNow(t, w.svc, w.req.ID, pack.ID)
			items := w.itemsOf(t, 1)
			it, ok := items[2]
			switch {
			case !followed && ok:
				t.Errorf("E2 = %+v, want no item: aired after the request, not followed", it)
			case followed && (!ok || it.State != store.StateRequested):
				t.Errorf("E2 = %+v (there: %t), want requested: followed, aired", it, ok)
			}
			if s := items[0]; s.State != store.StatePartial || s.Note != "1 di 2 episodi inviati" {
				t.Errorf("season = %s %q, want partial «1 di 2 episodi inviati»", s.State, s.Note)
			}
		})
	}
}

// request reads the request of the env again.
func (w *swapEnv) request(t *testing.T) store.Request {
	t.Helper()
	r, err := w.st.Request(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Message 583, seeds 2623, 3521 and 4810 of the test at random: a release of
// episodes chosen over one of them. Its cancel searches again those that only it
// had, and no other.
func TestCancelAReleaseOfEpisodesSearchesWhatOnlyItHad(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, title string
		other       bool // E02 has a download of its own meanwhile
		season      store.State
		e2          store.State
	}{
		{"two episodes over one", "Serie.Finta.S01E01-E02.ITA", false, store.StatePartial, store.StateRequested},
		{"the second has another download meanwhile", "Serie.Finta.S01E01-E02.ITA", true, store.StateSent, store.StateSent},
		{"one episode over itself", "Serie.Finta.S01E01.NUOVA.ITA", true, store.StateSent, store.StateSent},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newSwapEnv(t, true)
			w.downloads()
			w.seasonEpisodes(t, 1, 2, false)
			w.replaced(t, w.libraryEpisode(t, 1, 1))
			w.setItem(t, 1, 0, store.StateSent, "tutti gli episodi inviati")
			w.setItem(t, 1, 1, store.StateSent, "")
			w.setItem(t, 1, 2, store.StateSent, "")
			chosen := w.grab(t, 1, 1, c.title, store.GrabDownloading)
			w.partial(chosen.Title)
			if c.other {
				w.partial(w.grab(t, 1, 2, "Serie.Finta.S01E02.ALTRA.ITA", store.GrabDownloading).Title)
			}

			cancelNow(t, w.svc, w.req.ID, chosen.ID)
			items := w.itemsOf(t, 1)
			if items[0].State != c.season || items[1].State != store.StateSent || items[2].State != c.e2 {
				t.Errorf("items = %+v, want the season %s, E01 sent, E02 %s", items, c.season, c.e2)
			}
			if c.e2 == store.StateRequested && items[2].Note != cancelChoiceNote {
				t.Errorf("E02 = %q, want %q", items[2].Note, cancelChoiceNote)
			}
		})
	}
}

package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

const packSim = "Serie.Finta.Dove.Tutto.E.Concesso.S01-04.ITA.ENG.1080p.DLMux.AAC.x265-PACK"

// newPackSim is a show of four seasons over, with season 1 asked for and the
// pack of all four chosen by hand for it; the pack has the seasons in has.
func newPackSim(t *testing.T, has ...int) (*worldSim, *relSim) {
	t.Helper()
	w := newWorldSim(t, 3, 3, false)
	one := w.tm.seasons[1]
	w.tm.show.Status, w.tm.show.NumberOfSeasons, w.tm.show.Seasons = "Ended", 4, nil
	for n := 1; n <= 4; n++ {
		sd := tmdb.Season{Number: n, AirDate: one.AirDate.AddDate(n-6, 0, 0)}
		for i, e := range one.Episodes {
			e.AirDate = sd.AirDate.AddDate(0, 0, 7*i)
			e.Name = fmt.Sprintf("%s %d", e.Name, n)
			sd.Episodes = append(sd.Episodes, e)
		}
		w.tm.seasons[n] = sd
		w.tm.show.Seasons = append(w.tm.show.Seasons, tmdb.SeasonSummary{Number: n, EpisodeCount: 3, AirDate: sd.AirDate})
	}
	var files []fileSim
	for _, n := range has {
		for e := 1; e <= 3; e++ {
			files = append(files, fileSim{fmt.Sprintf("Serie.Finta.S%02dE%02d.mkv", n, e), []int{e}, 1})
		}
	}
	r := w.offer(packSim, files)
	choosePack(t, w, r, 1)
	w.pass(1)
	return w, r
}

// choosePack is «Usa questa» on the pack for a season, confirmed.
func choosePack(t *testing.T, w *worldSim, r *relSim, season int) requests.AdoptPlan {
	t.Helper()
	if season == 1 {
		x := indexer.Release{Indexer: "sito", Title: r.title, GUID: "http://sito/" + r.hash[:12], InfoHash: r.hash, Size: r.size, DownloadURL: "http://sito/dl/" + r.hash}
		if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 0, []store.FoundRelease{{ReleaseID: x.ID(), GUID: x.GUID, DownloadURL: x.DownloadURL, Indexer: x.Indexer, InfoHash: r.hash, Title: r.title, Size: r.size, Quality: "WEBDL-1080p", Status: store.FoundAccepted}}); err != nil {
			t.Fatal(err)
		}
	}
	found, err := requests.FoundWithOwn(ctx, w.st, w.req.ID, season, 0)
	if err != nil || len(found) == 0 || found[0].InfoHash != r.hash {
		t.Fatalf("the list of season %d does not begin with the pack: %+v %v", season, found, err)
	}
	plan, err := w.svc.PlanChoose(ctx, requests.ChooseRequest{RequestID: w.req.ID, Season: season, ReleaseID: found[0].ReleaseID, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

// addSeasons asks for the seasons 2, 3 and 4, from the page of the title.
func addSeasons(t *testing.T, w *worldSim) {
	t.Helper()
	if _, _, err := w.svc.Create(ctx, tmdb.KindShow, 8, []int{2, 3, 4}); err != nil {
		t.Fatal(err)
	}
}

// others are packs of one season for 2, 3 and 4, on the site.
func others(w *worldSim) {
	for n := 2; n <= 4; n++ {
		var files []fileSim
		for e := 1; e <= 3; e++ {
			files = append(files, fileSim{fmt.Sprintf("Serie.Finta.S%02dE%02d.mkv", n, e), []int{e}, 1})
		}
		w.offer(fmt.Sprintf("Serie.Finta.S%02d.1080p.WEB-DL.x264.ITA-O%d", n, n), files)
	}
}

// have is, for each season, the group of the download it has.
func have(w *worldSim) map[int]string {
	out := map[int]string{}
	for _, g := range w.grabs() {
		if g.State != store.GrabReplaced {
			out[g.Season] += g.Title[strings.LastIndex(g.Title, "-")+1:]
		}
	}
	return out
}

func wantHave(t *testing.T, w *worldSim, want string) {
	t.Helper()
	if got := fmt.Sprint(have(w)); got != want {
		t.Errorf("downloads by season = %s, want %s", got, want)
	}
}

// Westworld (message 591, 2): season 1 from a pack S01-04 chosen by hand, then
// 2, 3 and 4 asked for: the scheduler gives them the pack, and sends nothing.
func TestTheSeasonsAddedTakeThePackThereIs(t *testing.T) {
	t.Parallel()
	t.Run("in download", func(t *testing.T) {
		t.Parallel()
		w, _ := newPackSim(t, 1, 2, 3, 4)
		others(w)
		w.pass(1)
		addSeasons(t, w)
		w.hours(4)
		wantHave(t, w, "map[1:PACK 2:PACK 3:PACK 4:PACK]")
		w.arrive()
		inLibrary(t, w, 1, 2, 3, 4)
	})
	t.Run("imported", func(t *testing.T) {
		t.Parallel()
		w, _ := newPackSim(t, 1, 2, 3, 4)
		others(w)
		onlyOne(t, w)
		addSeasons(t, w)
		w.hours(4)
		wantHave(t, w, "map[1:PACK 2:PACK 3:PACK 4:PACK]")
		inLibrary(t, w, 1, 2, 3, 4)
		if n := len(w.cl.added); n != 1 {
			t.Errorf("sent %q, want the pack once", w.cl.added)
		}
	})
	for _, magnet := range []bool{false, true} {
		t.Run(fmt.Sprintf("without season 3, magnet %v", magnet), func(t *testing.T) {
			t.Parallel()
			w, r := newPackSim(t, 1, 2, 4)
			others(w)
			if magnet { // linked by the title, known at the metadata
				w.cl.find(r.hash).known = false
			}
			addSeasons(t, w)
			w.hours(4)
			w.meta()
			w.hours(8)
			wantHave(t, w, "map[1:PACK 2:PACK 3:O3 4:PACK]")
		})
	}
	t.Run("gone from the client", func(t *testing.T) {
		t.Parallel()
		w, _ := newPackSim(t, 1, 2, 3, 4)
		others(w)
		w.arrive()
		w.cl.ts = nil
		addSeasons(t, w)
		w.hours(4)
		wantHave(t, w, "map[1:PACK 2:O2 3:O3 4:O4]")
	})
	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		w, r := newPackSim(t, 1, 2, 3, 4)
		others(w)
		w.cl.find(r.hash).State = download.StateStalled
		g := w.grabs()[0]
		g.State = store.GrabStalled
		if err := w.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		addSeasons(t, w)
		w.tick()
		if h := have(w); h[2] == "PACK" || h[3] == "PACK" || h[4] == "PACK" {
			t.Errorf("a season waits for a blocked pack: %v", h)
		}
	})
}

// An episode the pack does not have is searched as soon as its files are known.
func TestAnEpisodeThePackLacksIsSearchedAtOnce(t *testing.T) {
	t.Parallel()
	w, r := newPackSim(t, 1, 2, 3, 4)
	tor := w.cl.find(r.hash)
	tor.files = slices.DeleteFunc(tor.files, func(f download.File) bool { return strings.Contains(f.Name, "S02E03") })
	w.offer("Serie.Finta.S02E03.1080p.WEB-DL.x264.ITA-E", []fileSim{{"Serie.Finta.S02E03.mkv", []int{3}, 1}})
	addSeasons(t, w)
	w.hours(8)
	wantHave(t, w, "map[1:PACK 2:PACKE 3:PACK 4:PACK]")
}

// By hand, over what the season has: the pack is the first of the list, nothing is
// sent, and the download there was goes.
func TestThePackThereIsCanBeChosenForASeason(t *testing.T) {
	t.Parallel()
	w, r := newPackSim(t, 1, 2, 3, 4)
	onlyOne(t, w)
	if _, _, err := w.svc.Create(ctx, tmdb.KindShow, 8, []int{2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	other := w.offer("Serie.Finta.S02.1080p.WEB-DL.x264.ITA-OLD", []fileSim{{"Serie.Finta.S02E01.mkv", []int{1}, 1}})
	other.dead = true
	old, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 2, ReleaseID: other.hash, InfoHash: other.hash, Title: other.title, Method: "torrent", State: store.GrabDownloading})
	if err != nil {
		t.Fatal(err)
	}
	found, _ := requests.FoundWithOwn(ctx, w.st, w.req.ID, 2, 0)
	if len(found) != 1 || found[0].Note != "già fra i download, per la stagione 1" {
		t.Fatalf("list = %+v", found)
	}
	plan := choosePack(t, w, r, 2)
	if !plan.InQBT || len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != old.ID {
		t.Errorf("plan: in the client %v, replaces %+v", plan.InQBT, plan.Replaces)
	}
	w.arrive()
	wantHave(t, w, "map[1:PACK 2:PACK]")
	inLibrary(t, w, 1, 2)
	if len(w.cl.added) != 1 {
		t.Errorf("sent %q, want the pack once", w.cl.added)
	}
	if f, _ := requests.FoundWithOwn(ctx, w.st, w.req.ID, 2, 0); len(f) != 0 {
		t.Errorf("still offered for its own season: %+v", f)
	}
}

// onlyOne imports season 1 alone from the pack, as «Risolvi…» asks (K4a).
func onlyOne(t *testing.T, w *worldSim) {
	t.Helper()
	w.arrive()
	plan, err := w.svc.PlanFailed(ctx, w.req.ID, w.grabs()[0].ID, requests.FailedRetry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DoFailed(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.pass(1)
	inLibrary(t, w, 1)
}

func inLibrary(t *testing.T, w *worldSim, seasons ...int) {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := map[int]int{}
	for _, im := range imports {
		n[im.Season]++
	}
	for _, s := range seasons {
		if n[s] != 3 {
			t.Errorf("season %d has %d files in the library, want 3 (%v)", s, n[s], n)
		}
	}
	if t.Failed() {
		for _, g := range w.grabs() {
			t.Logf("S%02d %s %s %q", g.Season, g.Title, g.State, g.Note)
		}
	}
	if len(n) != len(seasons) {
		t.Errorf("files by season %v, want those of %v", n, seasons)
	}
}

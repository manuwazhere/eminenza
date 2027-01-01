package requests

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// asked counts how many times the file of each release is asked for.
func (w *world) asked() map[string]int {
	n := map[string]int{}
	w.svc.Indexer = &hookIndexer{Indexer: w.svc.Indexer, file: func(_ context.Context, r indexer.Release) error {
		n[r.Title]++
		return nil
	}}
	return n
}

func (w *world) noteOf(t *testing.T, episode int) string {
	t.Helper()
	items, err := w.st.Items(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Season == 1 && it.Episode == episode {
			return it.Note
		}
	}
	return ""
}

// A larger release with an episode to keep (message 540, rule 6): with a file
// for each it is taken and gives the missing ones; with the two in one file,
// or a magnet, it is not downloaded, says why, and its file is asked for once.
func TestALargerReleaseWithAnEpisodeToKeep(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		there, method string // episode 2
		quality       string // the double
		spans         []string
		magnet        bool
		sent, holds   string
		note          string
	}{
		{"better there, a file each", "1080p", "torrent", "720p", nil, false, "E01-E02-B", "1B 2A", ""},
		{"better there, one file", "1080p", "torrent", "720p", []string{"E01-E02"}, false, "", "2A", oneFileNote},
		{"better there, a magnet", "1080p", "torrent", "720p", nil, true, "E01-E02-B", "1B 2A", ""},
		{"better there, a magnet with one file", "1080p", "torrent", "720p", []string{"E01-E02"}, true, "E01-E02-B", "2A", ""},
		{"by hand there, a file each", "720p", MethodManual, "2160p", nil, false, "E01-E02-B", "1B 2A", ""},
		{"by hand there, one file", "720p", MethodManual, "2160p", []string{"E01-E02"}, false, "", "2A", oneFileNote},
		{"nothing to keep, one file", "720p", "torrent", "1080p", []string{"E01-E02"}, false, "E01-E02-B", "1B 2B", ""},
		{"nothing to keep, names that say nothing", "720p", "torrent", "1080p", []string{"=Uno.avi", "=Due.avi"}, false, "", "2A", namesUnreadNote},
		{"nothing to keep, a magnet", "720p", "torrent", "1080p", nil, true, "E01-E02-B", "1B 2B", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, 2, 2)
			w.thereAs(t, 2, 2, c.there, "A", c.method)
			b := w.offer(t, 1, 2, c.quality, "B", c.spans...)
			if c.magnet {
				w.ix.payloads[b.Title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + b.InfoHash}
			}
			asked := w.asked()
			for range 3 {
				w.search(t)
				w.finish(t)
			}
			if got := w.sent(t); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			if got := w.holds(t); got != c.holds {
				t.Errorf("library %q, want %q", got, c.holds)
			}
			if asked[b.Title] != 1 {
				t.Errorf("its file asked for %d times, want once", asked[b.Title])
			}
			events, _ := w.st.Events(ctx, w.req.ID)
			told := slices.ContainsFunc(events, func(e store.Event) bool {
				return e.Kind == EventLargerSent && strings.Contains(e.Message, "manca la puntata 1")
			})
			if told != (c.sent != "") {
				t.Errorf("events = %+v", events)
			}
			if c.note == "" {
				return
			}
			if got := w.noteOf(t, 1); got != c.note {
				t.Errorf("note = %q, want %q", got, c.note)
			}
			if d, _ := w.st.Discarded(ctx, w.req.ID); len(d) != 0 {
				t.Errorf("discarded %v: it stays to be chosen by hand", d)
			}
			w.offer(t, 1, 1, "720p", "S")
			w.search(t)
			w.finish(t)
			if got := w.holds(t); got != "1S 2A" {
				t.Errorf("with the episode alone: library %q", got)
			}
		})
	}
}

// A larger release whose import would fail for the names of its files is left
// for the next one, and only when it has episodes that are there: for an empty
// season it may be the only copy (message 544, 2).
func TestALargerReleaseWhoseNamesSayNothing(t *testing.T) {
	t.Parallel()
	for there, want := range map[bool]string{true: "E01-E03-C", false: "E01-E03-B"} {
		w := newWorld(t, 6, 3)
		if there {
			w.thereAs(t, 2, 2, "720p", "A", "torrent")
		}
		w.offer(t, 1, 3, "2160p", "B", "=01 - Uno.avi", "=02 - Due.avi", "=03 - Tre.avi")
		w.offer(t, 1, 3, "1080p", "C")
		w.search(t)
		if got := w.sent(t); got != want {
			t.Errorf("episode 2 there %v: sent %q, want %q", there, got, want)
		}
		w.finish(t)
		if got := w.holds(t); there && got != "1C 2C 3C" {
			t.Errorf("library %q", got)
		}
	}
}

// A pack worse than an episode that is there is the last choice: what is found
// alone is taken alone, and the pack gives only the rest.
func TestAWorsePackGivesOnlyWhatIsNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, 4)
	w.thereAs(t, 2, 2, "1080p", "A", "torrent")
	w.offer(t, 0, 0, "720p", "P")
	w.offer(t, 1, 1, "720p", "S")
	w.search(t)
	if got := w.sent(t); got != "E01-S P" {
		t.Errorf("sent %q, want the episode alone, then the pack", got)
	}
	w.finish(t)
	if got := w.holds(t); got != "1P 2A 3P 4P" && got != "1S 2A 3P 4P" {
		t.Errorf("library %q", got)
	}
	w.steady(t)
}

// The last choice is found only by the search of the season.
func TestAWorsePackFoundOnlyForTheSeason(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	w.thereAs(t, 2, 2, "1080p", "A", "torrent")
	p := w.offer(t, 0, 0, "720p", "P")
	w.ix.search = func(q indexer.Query) []indexer.Release {
		if q.Episode > 0 {
			return nil
		}
		return []indexer.Release{p}
	}
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1P 2A 3P" {
		t.Errorf("library %q, want the pack for what is missing (sent %q)", got, w.sent(t))
	}
	w.steady(t)
}

// A pack turned out not to have an episode: another pack is taken only when its
// files have it, and one that has not is asked for once.
func TestASecondPackOnlyIfItHasTheEpisode(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	w.offer(t, 0, 0, "1080p", "P", "E01", "E02")
	asked := w.asked()
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1P 2P" {
		t.Fatalf("library %q", got)
	}
	q := w.offer(t, 0, 0, "1080p", "Q", "E01", "E02")
	w.steady(t)
	if asked[q.Title] != 1 || w.noteOf(t, 3) == "" {
		t.Errorf("the second pack asked for %d times, note %q", asked[q.Title], w.noteOf(t, 3))
	}
	w.offer(t, 0, 0, "1080p", "R")
	w.search(t)
	w.finish(t)
	if got := w.holds(t); got != "1R 2R 3R" {
		t.Errorf("library %q, want the whole pack", got)
	}
	w.steady(t)
}

// The pack of the whole series is told, never taken, for an episode.
func TestTheSeriesIsOnlyTold(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 3, 3)
	w.thereAs(t, 2, 2, "1080p", "A", "torrent")
	r := rel("Serie.Finta.S01-S03.1080p.WEB-DL.x264.ITA-ALL", 9<<30, 10)
	w.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{r} }
	w.search(t)
	if len(w.qbt.added) != 0 {
		t.Errorf("sent %v", w.qbt.added)
	}
	if got := w.noteOf(t, 1); !strings.Contains(got, "serie completa") {
		t.Errorf("note = %q", got)
	}
}

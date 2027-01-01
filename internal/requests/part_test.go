package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A part of a season that does not say its episodes ("S01 Parte 1") is not the
// whole season (message 548, 4): it comes after the whole packs, on the same
// side of the size limit, and is not left out.

// season puts on the site a release "S01" + tag with the episodes first to
// last, a file for each.
func (w *namedWorld) season(t *testing.T, tag, quality, group string, first, last int) indexer.Release {
	t.Helper()
	var files []namedFile
	for e := first; e <= last; e++ {
		files = append(files, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
	}
	return w.put(t, "Serie.Finta.S01"+tag+"."+quality+".WEB-DL.x264.ITA-"+group, files, false)
}

func TestAPartOfASeasonComesAfterTheWholeOnes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		there []int // in the library at 1080p, one by one
		offer func(t *testing.T, w *namedWorld)
		sent  string // the groups, in order
		holds string
	}{
		{"nothing there, the whole one is worse", nil, func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "2160p", "P", 1, 2)
			w.season(t, "", "720p", "W", 1, 4)
		}, "W", "1W 2W 3W 4W"},
		{"nothing there, no whole one", nil, func(t *testing.T, w *namedWorld) {
			w.season(t, ".Parte.1", "1080p", "P", 1, 2)
		}, "P", "1P 2P"},
		// Then the whole one, the last choice for the episodes missing (message 656, 1).
		{"nothing there, the whole one over the size limit", nil, func(t *testing.T, w *namedWorld) {
			w.season(t, ".(02/04)", "1080p", "P", 1, 2)
			w.season(t, "", "1080p", "W", 1, 4)
			w.site[1].Size = 400 << 30
		}, "P W", "1W 2W 3W 4W"},
		{"one there, better than the whole one", []int{1}, func(t *testing.T, w *namedWorld) {
			w.season(t, ".Vol.1", "1080p", "P", 1, 2)
			w.season(t, "", "720p", "W", 1, 4)
		}, "W", "1A 2W 3W 4W"},
		{"one there, no whole one", []int{1}, func(t *testing.T, w *namedWorld) {
			w.season(t, ".Vol.1", "1080p", "P", 1, 2)
		}, "P", "1P 2P"},
		{"one there, the whole one does not say its files", []int{1}, func(t *testing.T, w *namedWorld) {
			w.season(t, ".Vol.1", "1080p", "P", 1, 2)
			r := w.season(t, "", "720p", "W", 1, 4)
			w.ix.payloads[r.Title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}
		}, "W", "1A 2W 3W 4W"}, // a magnet: it says them once it is sent (message 552, 3)
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 4, 4)
			for _, e := range c.there {
				w.thereAs(t, e, e, "1080p", "A", "torrent")
			}
			c.offer(t, w)
			w.search(t)
			w.arrive(t)
			w.search(t)
			w.arrive(t)
			if got := w.groups(t); got != c.sent {
				t.Errorf("sent %q, want %q", got, c.sent)
			}
			if got := w.holds(t); got != c.holds {
				t.Errorf("library %q, want %q", got, c.holds)
			}
		})
	}
}

// groups are the groups of the releases sent, in order.
func (w *namedWorld) groups(t *testing.T) string {
	t.Helper()
	var out []string
	for _, h := range w.qbt.added {
		for _, r := range w.site {
			if r.InfoHash == h {
				out = append(out, r.Title[strings.LastIndex(r.Title, "-")+1:])
			}
		}
	}
	return strings.Join(out, " ")
}

// «Release trovate» says it is a part, and has it after the others.
func TestAPartOfASeasonIsSaidInTheReleasesFound(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	p := w.season(t, ".[IN.CORSO]", "2160p", "P", 1, 2)
	s := w.season(t, "E01", "720p", "S", 1, 1)
	whole := w.season(t, "", "720p", "W", 1, 4)
	w.qbt.AddErr = download.ErrRejected // nothing is sent: only the lists matter
	w.search(t)
	for episode, want := range map[int][]string{0: {whole.Title, p.Title}, 1: {whole.Title, s.Title, p.Title}} {
		found, err := w.st.Found(ctx, w.req.ID, 1, episode)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range found {
			if f.Status == store.FoundAccepted {
				got = append(got, f.Title)
			}
			if said := strings.Contains(f.Note, "solo una parte della stagione (in corso)"); said != (f.Title == p.Title) {
				t.Errorf("%s: note %q", f.Title, f.Note)
			}
		}
		slices.Sort(got[:len(got)-1]) // the part is the last one
		slices.Sort(want[:len(want)-1])
		if !slices.Equal(got, want) {
			t.Errorf("search of %d: %q, want %q", episode, got, want)
		}
	}
}

// The automatic replacement (D48) does not take a part for a whole pack: it
// does not say that it has its episodes.
func TestAPartDoesNotReplaceAWholePack(t *testing.T) {
	t.Parallel()
	p := newPartialWorld(t, 3)
	pack := p.grabOf(t, 0, 0, "720p", "torrent")
	p.done(t, pack, each(1, 3)...)
	p.check(t)
	p.sw.results = []indexer.Release{up1080(".Parte.1")}
	if res := p.upgrade(t, 0); res.Status != UpgradeNone || len(p.qbt.added) != 0 {
		t.Errorf("result = %+v, sent %d; want nothing", res, len(p.qbt.added))
	}
	p.sw.results = append(p.sw.results, up1080(""))
	if res := p.upgrade(t, 0); res.Status != UpgradeSent {
		t.Errorf("result = %+v, want the whole one", res)
	}
}
